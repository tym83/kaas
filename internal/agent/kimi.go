package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Completer is a model that answers one system + user turn.
type Completer interface {
	Complete(ctx context.Context, system, user string, temperature float64, maxTokens int) (string, error)
}

// readier is implemented by writers that can be unavailable for a while
// (the Kimi CLI before login or with an exhausted quota).
type readier interface {
	Ready() error
}

var (
	// ErrWriterNotReady means the writer cannot run yet (CLI missing or
	// not logged in): long texts fall back to the local model, the blog
	// waits.
	ErrWriterNotReady = errors.New("writer: not ready")
	// ErrQuota means the writer's quota is exhausted: writer routines are
	// skipped and retried after a backoff.
	ErrQuota = errors.New("writer: quota exhausted")
)

// KimiCLI writes long texts with the official Kimi Code CLI in print mode
// (`kimi -p`), logged in to the owner's account with `kimi login`. Each
// call runs in a fresh empty work directory with an agent file that allows
// no tools, so the CLI only answers with text. One call at a time.
type KimiCLI struct {
	Home    string        // KIMI_CODE_HOME (binary in bin/, login, sessions)
	Timeout time.Duration // per call (default 10m)
	Log     *slog.Logger

	// QuotaBackoff is the first wait after "reason: failed" (default 30m);
	// it doubles up to MaxQuotaBackoff (default 4h) and resets on success.
	QuotaBackoff, MaxQuotaBackoff time.Duration
	// LoginHint is logged at most every HintEvery (default 10m) while the
	// CLI is missing or not logged in.
	LoginHint string
	HintEvery time.Duration

	// Run executes the CLI; replaceable in tests.
	Run func(ctx context.Context, dir string, env, args []string) (stdout, stderr []byte, err error)
	Now func() time.Time

	mu        sync.Mutex // one CLI call at a time
	stateMu   sync.Mutex
	quotaTill time.Time
	backoff   time.Duration
	hintAt    time.Time
}

func (k *KimiCLI) bin() string { return filepath.Join(k.Home, "bin", "kimi") }

func (k *KimiCLI) now() time.Time {
	if k.Now != nil {
		return k.Now()
	}
	return time.Now()
}

// loggedIn mirrors drift-evolver: `kimi login` stores OAuth credentials
// under credentials/ and a provider entry in config.toml.
func (k *KimiCLI) loggedIn() bool {
	if m, _ := filepath.Glob(filepath.Join(k.Home, "credentials", "*")); len(m) > 0 {
		return true
	}
	cfg, err := os.ReadFile(filepath.Join(k.Home, "config.toml"))
	return err == nil && reProvider.Match(cfg)
}

// Ready reports ErrWriterNotReady before install/login, ErrQuota during a
// quota backoff, nil otherwise. While not ready it logs the login hint
// every HintEvery.
func (k *KimiCLI) Ready() error {
	k.stateMu.Lock()
	defer k.stateMu.Unlock()
	now := k.now()
	var reason string
	if st, err := os.Stat(k.bin()); err != nil || st.Mode()&0o111 == 0 {
		reason = "kimi CLI is not installed in " + k.bin()
	} else if !k.loggedIn() {
		reason = "kimi CLI is not logged in"
	}
	if reason != "" {
		every := k.HintEvery
		if every <= 0 {
			every = 10 * time.Minute
		}
		if k.Log != nil && (k.hintAt.IsZero() || now.Sub(k.hintAt) >= every) {
			k.hintAt = now
			k.Log.Warn(reason+": writer routines skipped (blog off, ideas and reports on the local model)", "login", k.LoginHint)
		}
		return fmt.Errorf("%w: %s", ErrWriterNotReady, reason)
	}
	if now.Before(k.quotaTill) {
		return fmt.Errorf("%w until %s", ErrQuota, k.quotaTill.Format(time.RFC3339))
	}
	return nil
}

func (k *KimiCLI) quotaHit() time.Time {
	k.stateMu.Lock()
	defer k.stateMu.Unlock()
	first, maxB := k.QuotaBackoff, k.MaxQuotaBackoff
	if first <= 0 {
		first = 30 * time.Minute
	}
	if maxB <= 0 {
		maxB = 4 * time.Hour
	}
	if k.backoff == 0 {
		k.backoff = first
	} else {
		k.backoff = min(2*k.backoff, maxB)
	}
	k.quotaTill = k.now().Add(k.backoff)
	return k.quotaTill
}

func (k *KimiCLI) quotaReset() {
	k.stateMu.Lock()
	defer k.stateMu.Unlock()
	k.backoff, k.quotaTill = 0, time.Time{}
}

// agentFile is the Kimi agent definition for one call: the voice brief as
// its system prompt and no tools at all.
func agentFile(system string) string {
	return "---\nname: kvaps-writer\ndescription: Writes texts for the virtual kvaps site; answers with text only.\ntools: []\n---\n\n" + system + "\n"
}

// Complete runs `kimi --agent-file <file> -p <user>` and returns the
// cleaned answer. temperature and maxTokens are not settable in the CLI.
func (k *KimiCLI) Complete(ctx context.Context, system, user string, _ float64, _ int) (string, error) {
	if err := k.Ready(); err != nil {
		return "", err
	}
	k.mu.Lock()
	defer k.mu.Unlock()

	timeout := k.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dir, err := os.MkdirTemp("", "kimi-writer-")
	if err != nil {
		return "", fmt.Errorf("kimi: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	af := filepath.Join(dir, ".kvaps-writer.md")
	if err := os.WriteFile(af, []byte(agentFile(system)), 0o600); err != nil {
		return "", fmt.Errorf("kimi: %w", err)
	}
	home := filepath.Join(k.Home, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return "", fmt.Errorf("kimi: %w", err)
	}
	// A clean environment, like drift-evolver's `env -i`: nothing of the
	// sidecar's own configuration reaches the CLI.
	env := []string{
		"HOME=" + home,
		"USER=nonroot",
		"LANG=C.UTF-8",
		"TERM=dumb",
		"TZ=UTC",
		"TMPDIR=" + os.TempDir(),
		"PATH=" + filepath.Join(k.Home, "bin") + ":/usr/local/bin:/usr/bin:/bin",
		"KIMI_CODE_HOME=" + k.Home,
	}
	args := []string{"--agent-file", af, "-p", user}
	run := k.Run
	if run == nil {
		run = k.exec
	}
	start := k.now()
	stdout, stderr, err := run(ctx, dir, env, args)
	if q := quotaFailed(stdout, stderr); q {
		till := k.quotaHit()
		if k.Log != nil {
			k.Log.Warn("kimi quota exhausted, writer paused", "until", till.Format(time.RFC3339))
		}
		return "", fmt.Errorf("%w: kimi reported reason: failed", ErrQuota)
	}
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("kimi: %w after %s", ctx.Err(), k.now().Sub(start).Round(time.Second))
		}
		return "", fmt.Errorf("kimi: %w: %s", err, tail(stderr, 300))
	}
	out := ParseKimiOutput(string(stdout))
	if out == "" {
		return "", fmt.Errorf("kimi: empty answer: %s", tail(stderr, 300))
	}
	k.quotaReset()
	if k.Log != nil {
		k.Log.Info("kimi answered", "took", k.now().Sub(start).Round(time.Second).String(), "chars", len(out))
	}
	return Clean(out), nil
}

// exec runs the CLI in its own process group so a timeout kills whatever
// it started too.
func (k *KimiCLI) exec(ctx context.Context, dir string, env, args []string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, k.bin(), args...) //nolint:gosec // fixed binary, args are ours
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdin = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 30 * time.Second
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	return so.Bytes(), se.Bytes(), err
}

func quotaFailed(outs ...[]byte) bool {
	for _, o := range outs {
		if bytes.Contains(o, []byte("reason: failed")) {
			return true
		}
	}
	return false
}

func tail(b []byte, n int) string {
	s := strings.TrimSpace(string(b))
	if r := []rune(s); len(r) > n {
		s = "…" + string(r[len(r)-n:])
	}
	return s
}

var (
	reResume   = regexp.MustCompile(`(?m)^\s*To resume this session:.*$`)
	reProvider = regexp.MustCompile(`(?m)^\[providers\.`)
)

// ParseKimiOutput turns `kimi -p` text output into the answer: the resume
// trailer goes, and the UI bullet ("• ") in front of the reply is removed
// together with the two-space indent of its continuation lines.
func ParseKimiOutput(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if loc := reResume.FindStringIndex(s); loc != nil {
		s = s[:loc[0]]
	}
	lines := strings.Split(strings.Trim(s, "\n"), "\n")
	first := -1
	for i, l := range lines {
		if strings.TrimSpace(l) != "" {
			first = i
			break
		}
	}
	if first < 0 {
		return ""
	}
	if rest, ok := strings.CutPrefix(lines[first], "• "); ok {
		lines[first] = rest
		indented := true
		for _, l := range lines[first+1:] {
			if l != "" && !strings.HasPrefix(l, "  ") {
				indented = false
				break
			}
		}
		if indented {
			for i := first + 1; i < len(lines); i++ {
				lines[i] = strings.TrimPrefix(lines[i], "  ")
			}
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseKimiOutput(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"bullet and trailer": {
			in:   "• pong\n\nTo resume this session: kimi -r session_x\n",
			want: "pong",
		},
		"multi-line bullet with indent": {
			in:   "• TITLE: Заголовок\n  SLUG: zagolovok\n  ---\n  ## Что это\n\n  Текст.\n\nTo resume this session: kimi -r session_abc123\n",
			want: "TITLE: Заголовок\nSLUG: zagolovok\n---\n## Что это\n\nТекст.",
		},
		"plain stdout (trailer on stderr)": {
			in:   "RU: строка\nEN: line\n",
			want: "RU: строка\nEN: line",
		},
		"bullet without indent keeps lines": {
			in:   "• first\nsecond\n- item\n",
			want: "first\nsecond\n- item",
		},
		"crlf": {
			in:   "• ok\r\n\r\nTo resume this session: kimi -r s\r\n",
			want: "ok",
		},
		"only trailer": {
			in:   "\nTo resume this session: kimi -r s\n",
			want: "",
		},
	} {
		if got := ParseKimiOutput(tc.in); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

// kimiHome lays out an installed (and optionally logged in) KIMI_CODE_HOME.
func kimiHome(t *testing.T, login bool) string {
	t.Helper()
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "bin", "kimi"), []byte("#!/bin/sh\n"), 0o755); err != nil { //nolint:gosec // test binary
		t.Fatal(err)
	}
	if login {
		if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("[providers.kimi]\ntype = \"oauth\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func TestKimiReady(t *testing.T) {
	k := &KimiCLI{Home: t.TempDir()}
	if err := k.Ready(); !errors.Is(err, ErrWriterNotReady) {
		t.Fatalf("missing binary: %v", err)
	}
	k.Home = kimiHome(t, false)
	if err := k.Ready(); !errors.Is(err, ErrWriterNotReady) || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("not logged in: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(k.Home, "credentials"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(k.Home, "credentials", "kimi-code.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := k.Ready(); err != nil {
		t.Fatalf("credentials file: %v", err)
	}
	if err := (&KimiCLI{Home: kimiHome(t, true)}).Ready(); err != nil {
		t.Fatalf("provider in config.toml: %v", err)
	}
}

func TestKimiComplete(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	var gotArgs, gotEnv []string
	var agentSpec string
	k := &KimiCLI{
		Home: kimiHome(t, true),
		Now:  func() time.Time { return now },
		Run: func(_ context.Context, dir string, env, args []string) ([]byte, []byte, error) {
			gotArgs, gotEnv = args, env
			b, err := os.ReadFile(args[1])
			if err != nil {
				t.Fatal(err)
			}
			if filepath.Dir(args[1]) != dir {
				t.Errorf("agent file %s outside the work dir %s", args[1], dir)
			}
			agentSpec = string(b)
			return []byte("• pong\n\nTo resume this session: kimi -r session_x\n"), nil, nil
		},
	}
	out, err := k.Complete(context.Background(), "SYSTEM", "ping", 0.8, 100)
	if err != nil || out != "pong" {
		t.Fatalf("got %q, %v", out, err)
	}
	if gotArgs[0] != "--agent-file" || gotArgs[2] != "-p" || gotArgs[3] != "ping" {
		t.Errorf("args %q", gotArgs)
	}
	if !strings.Contains(agentSpec, "tools: []") || !strings.Contains(agentSpec, "\nSYSTEM\n") {
		t.Errorf("agent file %q", agentSpec)
	}
	if !slices.Contains(gotEnv, "KIMI_CODE_HOME="+k.Home) || slices.ContainsFunc(gotEnv, func(e string) bool { return strings.HasPrefix(e, "WRITER_") }) {
		t.Errorf("env %q", gotEnv)
	}
}

func TestKimiQuotaBackoff(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	calls := 0
	fail := true
	k := &KimiCLI{
		Home: kimiHome(t, true),
		Now:  func() time.Time { return now },
		Run: func(context.Context, string, []string, []string) ([]byte, []byte, error) {
			calls++
			if fail {
				return []byte("• \n"), []byte("Prompt turn ended with reason: failed\n"), errors.New("exit status 1")
			}
			return []byte("ok\n"), nil, nil
		},
	}
	if _, err := k.Complete(context.Background(), "s", "u", 0, 0); !errors.Is(err, ErrQuota) {
		t.Fatalf("first: %v", err)
	}
	if err := k.Ready(); !errors.Is(err, ErrQuota) {
		t.Fatalf("ready in backoff: %v", err)
	}
	if _, err := k.Complete(context.Background(), "s", "u", 0, 0); !errors.Is(err, ErrQuota) || calls != 1 {
		t.Fatalf("in backoff: %v, calls %d", err, calls)
	}
	now = now.Add(31 * time.Minute)
	if _, err := k.Complete(context.Background(), "s", "u", 0, 0); !errors.Is(err, ErrQuota) || calls != 2 {
		t.Fatalf("second: %v, calls %d", err, calls)
	}
	now = now.Add(31 * time.Minute) // the backoff doubled to an hour
	if err := k.Ready(); !errors.Is(err, ErrQuota) {
		t.Fatalf("doubled backoff: %v", err)
	}
	now = now.Add(30 * time.Minute)
	fail = false
	if out, err := k.Complete(context.Background(), "s", "u", 0, 0); err != nil || out != "ok" {
		t.Fatalf("after backoff: %q, %v", out, err)
	}
	if k.backoff != 0 {
		t.Fatal("success did not reset the backoff")
	}
}

// fakeWriter is a writer with a settable readiness.
type fakeWriter struct {
	ready error
	calls int
}

func (f *fakeWriter) Ready() error { return f.ready }
func (f *fakeWriter) Complete(context.Context, string, string, float64, int) (string, error) {
	f.calls++
	return "writer", nil
}

func TestWriterFallback(t *testing.T) {
	llm := &LLM{BaseURL: "http://127.0.0.1:1"}
	w := &fakeWriter{ready: ErrWriterNotReady}
	a := &Agent{cfg: Config{LLM: llm, Writer: w, Blog: true}}
	if a.writer() != Completer(llm) {
		t.Fatal("not logged in: long texts must fall back to the local model")
	}
	if a.blogEligible() {
		t.Fatal("blog eligible while the writer is not ready")
	}
	w.ready = ErrQuota
	if a.writer() != Completer(w) {
		t.Fatal("quota: the writer must be kept so the routine is skipped")
	}
	if a.blogEligible() {
		t.Fatal("blog eligible while the quota is exhausted")
	}
	w.ready = nil
	if a.writer() != Completer(w) || !a.blogEligible() {
		t.Fatal("ready writer not used")
	}
}

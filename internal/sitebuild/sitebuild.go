// Package sitebuild rebuilds the Hugo site inside the running pod: it stages
// the site sources plus the agent's overlay, runs hugo into a fresh
// directory and swaps the served file system atomically.
package sitebuild

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tym83/kaas/internal/overlay"
)

// SwapFS is an fs.FS whose backing file system can be replaced at any time.
// Requests that already opened a file keep reading the old tree.
type SwapFS struct {
	cur atomic.Pointer[fsBox]
}

type fsBox struct{ fs fs.FS }

// NewSwapFS returns a SwapFS serving initial.
func NewSwapFS(initial fs.FS) *SwapFS {
	s := &SwapFS{}
	s.Swap(initial)
	return s
}

// Swap replaces the served tree.
func (s *SwapFS) Swap(next fs.FS) { s.cur.Store(&fsBox{fs: next}) }

// Open implements fs.FS.
func (s *SwapFS) Open(name string) (fs.File, error) { return s.cur.Load().fs.Open(name) }

// Builder builds the site from Src (the Hugo project with its base content
// and data) and Overlay (see package overlay) into directories under Out.
type Builder struct {
	Hugo    string // hugo binary
	Src     string // site sources: hugo.yaml, layouts, pages, content, data, ...
	Overlay string // overlay directory; may be missing
	Out     string // work and output root, e.g. an emptyDir
	Log     *slog.Logger

	// Debounce is how long the overlay must stay unchanged before a
	// rebuild (default 30s); Poll is how often it is checked (default 5s).
	Debounce time.Duration
	Poll     time.Duration

	seq int
}

// skipped top-level entries of Src: generated, merged separately, or Go code.
func skipSrc(name string) bool {
	switch name {
	case "content", "data", "public", "resources", ".hugo_build.lock":
		return true
	}
	return strings.HasSuffix(name, ".go")
}

// Stage assembles a Hugo project in dir: everything from Src except content
// and data, then Src/content with Overlay/content on top, then Src/data with
// Overlay/data on top and activity.json merged from both.
func (b *Builder) Stage(dir string) error {
	entries, err := os.ReadDir(b.Src)
	if err != nil {
		return fmt.Errorf("sitebuild: read sources: %w", err)
	}
	for _, e := range entries {
		if skipSrc(e.Name()) {
			continue
		}
		if err := copyTree(filepath.Join(b.Src, e.Name()), filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	for _, sub := range []string{"content", "data", "assets"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil { //nolint:gosec // public site files
			return err
		}
	}
	for _, src := range []string{filepath.Join(b.Src, "content"), filepath.Join(b.Overlay, overlay.ContentDir)} {
		if err := copyTree(src, filepath.Join(dir, "content")); err != nil {
			return err
		}
	}
	for _, src := range []string{filepath.Join(b.Src, "data"), filepath.Join(b.Overlay, "data")} {
		if err := copyTree(src, filepath.Join(dir, "data")); err != nil {
			return err
		}
	}
	base, err := overlay.ReadOptional(filepath.Join(b.Src, "data", "activity.json"))
	if err != nil {
		return err
	}
	over, err := overlay.ReadOptional(filepath.Join(b.Overlay, overlay.ActivityFile))
	if err != nil {
		return err
	}
	merged, err := overlay.MergeActivity(base, over)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "data", "activity.json"), merged, 0o644) //nolint:gosec // public site data
}

// Build stages the project and runs hugo into a new directory under Out,
// returning its path.
func (b *Builder) Build(ctx context.Context) (string, error) {
	if err := os.MkdirAll(b.Out, 0o755); err != nil { //nolint:gosec // public site files
		return "", err
	}
	stage, err := os.MkdirTemp(b.Out, "stage-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	if err := b.Stage(stage); err != nil {
		return "", err
	}
	b.seq++
	dest := filepath.Join(b.Out, fmt.Sprintf("build-%d-%d", time.Now().Unix(), b.seq))
	hugo := b.Hugo
	if hugo == "" {
		hugo = "hugo"
	}
	cmd := exec.CommandContext(ctx, hugo, //nolint:gosec // binary path comes from operator config
		"--source", stage, "--destination", dest, "--cleanDestinationDir", "--minify", "--logLevel", "warn")
	cmd.Env = append(os.Environ(), "HUGO_CACHEDIR="+filepath.Join(b.Out, ".hugo-cache"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		_ = os.RemoveAll(dest)
		return "", fmt.Errorf("sitebuild: hugo: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if _, err := os.Stat(filepath.Join(dest, "index.html")); err != nil {
		_ = os.RemoveAll(dest)
		return "", fmt.Errorf("sitebuild: build has no index.html: %w", err)
	}
	return dest, nil
}

// Run builds once, swaps target to the result and then rebuilds whenever the
// overlay has changed and stayed unchanged for Debounce. Old builds are
// removed except the current and the previous one (requests may still read
// it). A failed build keeps the current tree. Run returns when ctx is done.
func (b *Builder) Run(ctx context.Context, target *SwapFS) {
	log := b.Log
	if log == nil {
		log = slog.Default()
	}
	debounce, poll := b.Debounce, b.Poll
	if debounce <= 0 {
		debounce = 30 * time.Second
	}
	if poll <= 0 {
		poll = 5 * time.Second
	}
	var current, previous string
	rebuild := func(reason string) {
		start := time.Now()
		dir, err := b.Build(ctx)
		if err != nil {
			log.Error("site rebuild failed", "reason", reason, "err", err)
			return
		}
		target.Swap(os.DirFS(dir))
		if previous != "" {
			_ = os.RemoveAll(previous)
		}
		previous, current = current, dir
		log.Info("site rebuilt", "reason", reason, "dir", dir, "dur_ms", time.Since(start).Milliseconds())
	}

	sig, _ := Signature(b.Overlay)
	rebuild("startup")
	var changedAt time.Time
	t := time.NewTicker(poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			s, err := Signature(b.Overlay)
			if err != nil {
				log.Warn("overlay scan failed", "err", err)
				continue
			}
			if s != sig {
				sig, changedAt = s, now
				continue
			}
			if !changedAt.IsZero() && now.Sub(changedAt) >= debounce {
				changedAt = time.Time{}
				rebuild("overlay changed")
			}
		}
	}
}

// Signature fingerprints a directory tree by path, size and modification
// time. A missing directory has an empty signature.
func Signature(dir string) (string, error) {
	h := sha256.New()
	var lines []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return filepath.SkipAll
			}
			return err
		}
		if d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil //nolint:nilerr // file vanished between readdir and stat
		}
		rel, _ := filepath.Rel(dir, p)
		if filepath.ToSlash(rel) == overlay.AgentStateFile {
			return nil // agent mood, not site content: no rebuild
		}
		lines = append(lines, rel+"\x00"+strconv.FormatInt(fi.Size(), 10)+"\x00"+strconv.FormatInt(fi.ModTime().UnixNano(), 10))
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(lines)
	for _, l := range lines {
		_, _ = io.WriteString(h, l+"\n")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// copyTree copies src (file or directory) to dst, merging into existing
// directories and overwriting files. A missing src is not an error. Hidden
// temporary files (".name.*") are skipped.
func copyTree(src, dst string) error {
	fi, err := os.Stat(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return copyFile(src, dst)
	}
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755) //nolint:gosec // public site files
		}
		if strings.HasPrefix(d.Name(), ".") && d.Name() != ".gitkeep" {
			return nil
		}
		return copyFile(p, target)
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src) //nolint:gosec // paths come from the site tree
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil { //nolint:gosec // public site files
		return err
	}
	out, err := os.Create(dst) //nolint:gosec // paths come from the site tree
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

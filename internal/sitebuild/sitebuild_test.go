package sitebuild

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) (src, ov string) {
	t.Helper()
	root := t.TempDir()
	src, ov = filepath.Join(root, "src"), filepath.Join(root, "overlay")
	write(t, filepath.Join(src, "hugo.yaml"), "title: t\n")
	write(t, filepath.Join(src, "layouts", "home.html"), "home")
	write(t, filepath.Join(src, "site.go"), "package site")
	write(t, filepath.Join(src, "public", "old.html"), "stale")
	write(t, filepath.Join(src, "content", "ideas", "a.md"), "base idea")
	write(t, filepath.Join(src, "content", "blog", "x.md"), "base post")
	write(t, filepath.Join(src, "data", "status.json"), `{"status":"base"}`)
	write(t, filepath.Join(src, "data", "activity.json"), `[{"id":"b1","ts":"2026-11-24T10:00:00Z"}]`)
	write(t, filepath.Join(ov, "content", "ideas", "b.md"), "agent idea")
	write(t, filepath.Join(ov, "content", "blog", "x.md"), "agent post")
	write(t, filepath.Join(ov, "content", "blog", ".x.md.123"), "temp")
	write(t, filepath.Join(ov, "data", "status.json"), `{"status":"agent"}`)
	write(t, filepath.Join(ov, "data", "activity.json"), `[{"id":"a1","ts":"2026-11-28T10:00:00Z"}]`)
	return src, ov
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // test paths
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestStage(t *testing.T) {
	src, ov := fixture(t)
	stage := t.TempDir()
	b := &Builder{Src: src, Overlay: ov}
	if err := b.Stage(stage); err != nil {
		t.Fatal(err)
	}
	checks := map[string]string{
		"hugo.yaml":          "title: t\n",
		"layouts/home.html":  "home",
		"content/ideas/a.md": "base idea",
		"content/ideas/b.md": "agent idea",
		"content/blog/x.md":  "agent post",
		"data/status.json":   `{"status":"agent"}`,
	}
	for rel, want := range checks {
		if got := read(t, filepath.Join(stage, rel)); got != want {
			t.Errorf("%s = %q, want %q", rel, got, want)
		}
	}
	for _, rel := range []string{"site.go", "public", "content/blog/.x.md.123"} {
		if _, err := os.Stat(filepath.Join(stage, rel)); err == nil {
			t.Errorf("%s must not be staged", rel)
		}
	}
	var act []map[string]any
	if err := json.Unmarshal([]byte(read(t, filepath.Join(stage, "data", "activity.json"))), &act); err != nil {
		t.Fatal(err)
	}
	if len(act) != 2 || act[0]["id"] != "b1" || act[1]["id"] != "a1" {
		t.Fatalf("merged activity = %v", act)
	}
}

func TestStageWithoutOverlay(t *testing.T) {
	src, _ := fixture(t)
	stage := t.TempDir()
	b := &Builder{Src: src, Overlay: filepath.Join(t.TempDir(), "none")}
	if err := b.Stage(stage); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(stage, "data", "status.json")); got != `{"status":"base"}` {
		t.Fatalf("status = %q", got)
	}
}

func TestSignature(t *testing.T) {
	_, ov := fixture(t)
	s1, err := Signature(ov)
	if err != nil {
		t.Fatal(err)
	}
	if s2, _ := Signature(ov); s2 != s1 {
		t.Fatal("signature not stable")
	}
	write(t, filepath.Join(ov, "content", "blog", ".tmp"), "ignored")
	if s2, _ := Signature(ov); s2 != s1 {
		t.Fatal("hidden temp file changed the signature")
	}
	write(t, filepath.Join(ov, "data", "agent-state.json"), `{"mood":{}}`)
	if s2, _ := Signature(ov); s2 != s1 {
		t.Fatal("the agent's mood file must not trigger a rebuild")
	}
	write(t, filepath.Join(ov, "data", "activity.json"), `[{"id":"a1","ts":"2026-11-28T10:00:00Z"},{"id":"a2"}]`)
	if s3, _ := Signature(ov); s3 == s1 {
		t.Fatal("change not detected")
	}
	if s, err := Signature(filepath.Join(ov, "missing")); err != nil || s == "" {
		t.Fatalf("missing dir = %q, %v", s, err)
	}
}

func TestSwapFS(t *testing.T) {
	a := fstest.MapFS{"index.html": {Data: []byte("a")}}
	b := fstest.MapFS{"index.html": {Data: []byte("b")}}
	s := NewSwapFS(a)
	if got, _ := fs.ReadFile(s, "index.html"); string(got) != "a" {
		t.Fatalf("got %q", got)
	}
	s.Swap(b)
	if got, _ := fs.ReadFile(s, "index.html"); string(got) != "b" {
		t.Fatalf("got %q after swap", got)
	}
}

// TestRunRebuildsOnChange uses a fake hugo that copies the staged
// activity.json into the destination as index.html.
func TestRunRebuildsOnChange(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	src, ov := fixture(t)
	fake := filepath.Join(t.TempDir(), "hugo")
	write(t, fake, "#!/bin/sh\n# --source S --destination D ...\nmkdir -p \"$4\" && cp \"$2/data/activity.json\" \"$4/index.html\"\n")
	if err := os.Chmod(fake, 0o700); err != nil { //nolint:gosec // test helper must be executable
		t.Fatal(err)
	}
	out := t.TempDir()
	b := &Builder{Hugo: fake, Src: src, Overlay: ov, Out: out, Debounce: 50 * time.Millisecond, Poll: 10 * time.Millisecond}
	target := NewSwapFS(fstest.MapFS{"index.html": {Data: []byte("embedded")}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx, target)

	waitFor := func(want string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if got, _ := fs.ReadFile(target, "index.html"); json.Valid(got) && containsID(got, want) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("site never showed %s", want)
	}
	waitFor("a1")
	write(t, filepath.Join(ov, "data", "activity.json"), `[{"id":"a2","ts":"2026-11-28T11:00:00Z"}]`)
	waitFor("a2")

	builds, _ := filepath.Glob(filepath.Join(out, "build-*"))
	if len(builds) > 2 {
		t.Fatalf("old builds not cleaned: %v", builds)
	}
}

func containsID(data []byte, id string) bool {
	var es []map[string]any
	if json.Unmarshal(data, &es) != nil {
		return false
	}
	for _, e := range es {
		if e["id"] == id {
			return true
		}
	}
	return false
}

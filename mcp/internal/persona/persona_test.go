package persona

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// skillDir is skill/kvaps at the repository root, relative to this package.
const skillDir = "../../../skill/kvaps"

func listFiles(t *testing.T, fsys fs.FS) []string {
	t.Helper()
	var files []string
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	sort.Strings(files)
	return files
}

func TestAssetsInSync(t *testing.T) {
	if _, err := os.Stat(filepath.Join(skillDir, "SKILL.md")); err != nil {
		t.Skipf("skill source not found at %s (module used outside the repository): %v", skillDir, err)
	}
	src := os.DirFS(skillDir)
	want := listFiles(t, src)
	got := listFiles(t, FS())
	if strings.Join(want, "\n") != strings.Join(got, "\n") {
		t.Fatalf("embedded assets drifted from skill/kvaps, run `make sync`\nskill:    %v\nembedded: %v", want, got)
	}
	for _, p := range want {
		a, err := fs.ReadFile(src, p)
		if err != nil {
			t.Fatal(err)
		}
		b, err := fs.ReadFile(FS(), p)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a, b) {
			t.Errorf("%s differs from skill/kvaps, run `make sync`", p)
		}
	}
}

func TestDocs(t *testing.T) {
	docs := Docs()
	names := make([]string, 0, len(docs))
	for _, d := range docs {
		names = append(names, d.Name)
		if strings.TrimSpace(d.Text) == "" {
			t.Errorf("%s is empty", d.Name)
		}
	}
	want := []string{"persona", "controllers", "drbd-linstor", "etcd", "pki", "postmortem-template", "stretched-cluster"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("docs = %v, want %v", names, want)
	}
}

func TestBodyHasNoFrontmatter(t *testing.T) {
	if !strings.HasPrefix(Skill(), "---\nname: kvaps\n") {
		t.Fatal("SKILL.md must start with frontmatter declaring name: kvaps")
	}
	body := Body()
	if strings.HasPrefix(body, "---") || !strings.HasPrefix(body, "# kvaps") {
		t.Fatalf("unexpected body start: %q", body[:min(40, len(body))])
	}
}

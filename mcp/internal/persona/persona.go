// Package persona exposes the kvaps skill (SKILL.md and its references) that
// is embedded into the binary. The files under assets/ are a synced copy of
// skill/kvaps at the repository root; run `make sync` after editing the skill.
package persona

import (
	"embed"
	"io/fs"
	"path"
	"sort"
	"strings"
)

//go:generate rsync -a --delete ../../../skill/kvaps/ assets/

//go:embed assets
var assets embed.FS

// Doc is one embedded markdown document.
type Doc struct {
	// Name is a short identifier, e.g. "persona" or "etcd".
	Name string
	// Path is the path inside the skill directory, e.g. "references/etcd.md".
	Path string
	// Text is the file content.
	Text string
}

// FS returns the embedded skill tree rooted at the skill directory.
func FS() fs.FS {
	sub, err := fs.Sub(assets, "assets")
	if err != nil {
		panic(err) // the embed directive guarantees the directory exists
	}
	return sub
}

// Skill returns the full SKILL.md, including frontmatter.
func Skill() string {
	return mustRead("SKILL.md")
}

// Body returns SKILL.md without its YAML frontmatter.
func Body() string {
	return StripFrontmatter(Skill())
}

// Docs returns the persona followed by every reference, sorted by name.
func Docs() []Doc {
	docs := []Doc{{Name: "persona", Path: "SKILL.md", Text: Skill()}}
	entries, err := fs.ReadDir(FS(), "references")
	if err != nil {
		return docs
	}
	refs := make([]Doc, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || path.Ext(e.Name()) != ".md" {
			continue
		}
		p := path.Join("references", e.Name())
		refs = append(refs, Doc{
			Name: strings.TrimSuffix(e.Name(), ".md"),
			Path: p,
			Text: mustRead(p),
		})
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].Name < refs[j].Name })
	return append(docs, refs...)
}

// StripFrontmatter removes a leading "---" delimited YAML block.
func StripFrontmatter(s string) string {
	const delim = "---\n"
	if !strings.HasPrefix(s, delim) {
		return s
	}
	rest := s[len(delim):]
	end := strings.Index(rest, "\n"+delim)
	if end < 0 {
		return s
	}
	return strings.TrimLeft(rest[end+len("\n"+delim):], "\n")
}

func mustRead(p string) string {
	b, err := fs.ReadFile(FS(), p)
	if err != nil {
		panic(err) // embedded at build time; a missing file is a build bug
	}
	return string(b)
}

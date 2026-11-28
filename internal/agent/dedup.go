package agent

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// IdeaRef is an existing idea used for deduplication.
type IdeaRef struct {
	Slug  string
	Title string
}

// DupThreshold is the title similarity above which a new idea counts as a
// repeat of an old one.
const DupThreshold = 0.45

var stopwords = map[string]bool{
	"для": true, "без": true, "который": true, "которые": true, "как": true, "что": true,
	"это": true, "или": true, "под": true, "над": true, "при": true, "его": true,
	"the": true, "and": true, "for": true, "with": true, "that": true, "which": true, "from": true,
}

// tokens returns crude stems: lowercase words of 3+ letters without stop
// words, cut to 5 runes so Russian inflections («тома», «томов») match.
func tokens(s string) map[string]bool {
	out := map[string]bool{}
	words := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for _, w := range words {
		r := []rune(w)
		if len(r) < 3 || stopwords[w] {
			continue
		}
		if len(r) > 5 {
			r = r[:5]
		}
		out[string(r)] = true
	}
	return out
}

// Similarity is the Jaccard index of the stem sets of two titles.
func Similarity(a, b string) float64 {
	ta, tb := tokens(a), tokens(b)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	inter := 0
	for t := range ta {
		if tb[t] {
			inter++
		}
	}
	return float64(inter) / float64(len(ta)+len(tb)-inter)
}

// Duplicate returns the existing idea closest to title/slug when it is a
// repeat: same slug, or title similarity at or above DupThreshold.
func Duplicate(title, slug string, existing []IdeaRef) (IdeaRef, bool) {
	best, bestScore := IdeaRef{}, 0.0
	for _, e := range existing {
		if slug != "" && e.Slug == slug {
			return e, true
		}
		if s := Similarity(title, e.Title); s > bestScore {
			best, bestScore = e, s
		}
	}
	return best, bestScore >= DupThreshold
}

var (
	reFMTitle = regexp.MustCompile(`(?m)^title:\s*"?(.*?)"?\s*$`)
	reFMSlug  = regexp.MustCompile(`(?m)^slug:\s*"?(.*?)"?\s*$`)
)

// LoadIdeas reads the Russian idea pages (not *.en.md) in the given
// content/ideas directories.
func LoadIdeas(dirs ...string) []IdeaRef {
	var out []IdeaRef
	for _, dir := range dirs {
		files, _ := filepath.Glob(filepath.Join(dir, "*.md"))
		for _, f := range files {
			base := filepath.Base(f)
			if strings.HasSuffix(base, ".en.md") || strings.HasPrefix(base, "_") {
				continue
			}
			data, err := os.ReadFile(f) //nolint:gosec // site content
			if err != nil {
				continue
			}
			ref := IdeaRef{}
			if m := reFMTitle.FindSubmatch(data); m != nil {
				ref.Title = string(m[1])
			}
			if m := reFMSlug.FindSubmatch(data); m != nil {
				ref.Slug = string(m[1])
			}
			if ref.Title != "" {
				out = append(out, ref)
			}
		}
	}
	return out
}

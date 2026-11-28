// Package lang names the site languages and normalizes client input to one
// of them. Russian is the default; English lives under /en/.
package lang

import "strings"

// Supported languages.
const (
	RU = "ru"
	EN = "en"
)

// Normalize maps a client-supplied language tag ("en", "en-US", "RU") to a
// supported language and falls back to Russian for anything else.
func Normalize(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == EN || strings.HasPrefix(s, EN+"-") || strings.HasPrefix(s, EN+"_") {
		return EN
	}
	return RU
}

// Prefix returns the URL prefix of a language: "" for Russian, "/en" for
// English. Site paths are built as Prefix(l) + "/chat/".
func Prefix(l string) string {
	if Normalize(l) == EN {
		return "/" + EN
	}
	return ""
}

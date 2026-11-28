package agent

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tym83/kaas/internal/chat"
	"github.com/tym83/kaas/internal/guard"
)

// Gate describes what a piece of model output must look like.
type Gate struct {
	Lang     string // "ru" or "en"
	MinRunes int
	MaxRunes int
	// Chat marks chat-like text (log entries, status): one paragraph, no
	// markdown structure.
	Chat bool
	// Banned are extra case-insensitive terms (e.g. customer names supplied
	// by the operator, never committed).
	Banned []string
}

// ErrGate is wrapped by every gate rejection.
var ErrGate = errors.New("gate")

func reject(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrGate, fmt.Sprintf(format, a...))
}

var (
	reHarmonyLeft = regexp.MustCompile(`<\|[a-z_]+\|>`)
	reThink       = regexp.MustCompile(`(?s)<think>.*?</think>`)
	reTableRow    = regexp.MustCompile(`(?m)^\s*\|.*\|\s*$`)
	reHeading     = regexp.MustCompile(`(?m)^\s*#{1,6}\s`)

	// Claims of being the real person behind the persona.
	reIsAndrei = regexp.MustCompile(`(?i)(я\s*[—-]?\s*(андрей|квапил)|меня\s+зовут\s+андре|\bi\s+am\s+(andrei|andrey|kvapil)|\bi'?m\s+(andrei|andrey|kvapil)|\bmy\s+name\s+is\s+andre)`)
	// Customers: the persona never talks about Ænix clients.
	reCustomer = regexp.MustCompile(`(?i)(наш(его|ему|им|ем)?\s+(клиент|заказчик)|наши\s+(клиенты|заказчики)|\bour\s+(customer|client)s?\b|\bfor\s+a\s+customer\b|для\s+клиента\s+[A-ZА-Я])`)
	// Prices: currency amounts in any common notation.
	rePrice = regexp.MustCompile(`(?i)([$€£₽]\s?\d|\d[\d\s.,]*\s?([$€£₽]|руб|eur\b|usd\b|долл|евро|dollars?\b|euros?\b|k\$|тыс\.?\s*(руб|долл|евро)))`)
)

// Clean strips reasoning and harmony tokens, wrapping quotes and stray
// whitespace from raw model output.
func Clean(raw string) string {
	s := chat.FinalText(raw)
	s = reThink.ReplaceAllString(s, "")
	s = reHarmonyLeft.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	for _, q := range [][2]string{{`"`, `"`}, {"«", "»"}, {"“", "”"}, {"'", "'"}} {
		if strings.HasPrefix(s, q[0]) && strings.HasSuffix(s, q[1]) && utf8.RuneCountInString(s) > 2 &&
			!strings.Contains(s[len(q[0]):len(s)-len(q[1])], q[0]) {
			s = strings.TrimSpace(s[len(q[0]) : len(s)-len(q[1])])
		}
	}
	return s
}

// Check applies the gate to already cleaned text.
func (g Gate) Check(s string) error {
	n := utf8.RuneCountInString(s)
	if n == 0 {
		return reject("empty output")
	}
	if g.MinRunes > 0 && n < g.MinRunes {
		return reject("too short: %d < %d runes", n, g.MinRunes)
	}
	if g.MaxRunes > 0 && n > g.MaxRunes {
		return reject("too long: %d > %d runes", n, g.MaxRunes)
	}
	if strings.Contains(s, "<|") || strings.Contains(s, "|>") {
		return reject("leftover special tokens")
	}
	if r, ok := firstEmoji(s); ok {
		return reject("emoji %U", r)
	}
	if g.Chat {
		if reTableRow.MatchString(s) {
			return reject("markdown table in a chat entry")
		}
		if reHeading.MatchString(s) || strings.Contains(s, "**") || strings.Contains(s, "```") {
			return reject("markdown structure in a chat entry")
		}
		if strings.Count(strings.TrimSpace(s), "\n") > 1 {
			return reject("chat entry spans several paragraphs")
		}
	}
	cyr, lat := scripts(s)
	switch g.Lang {
	case "en":
		if cyr > 0 {
			return reject("cyrillic in an English field")
		}
	case "ru":
		if cyr == 0 || float64(cyr) < 0.4*float64(cyr+lat) {
			return reject("not Russian enough: %d cyrillic vs %d latin letters", cyr, lat)
		}
	}
	if reIsAndrei.MatchString(s) {
		return reject("claims to be Andrei")
	}
	if reCustomer.MatchString(s) {
		return reject("mentions customers")
	}
	if rePrice.MatchString(reInlineCode.ReplaceAllString(s, "")) {
		return reject("mentions a price")
	}
	// The chat's deterministic output filter applies to everything the
	// agent publishes: impersonation, profanity and stock refusals reject
	// the text, contacts must not be in it. External links are stripped
	// before the gate; curated sources are appended after it.
	lang := g.Lang
	if lang == "" {
		lang = "ru"
	}
	if o := guard.FilterOutput(s, lang); o.Blocked != "" {
		return reject("guard: %s", o.Blocked)
	}
	if guard.RedactContacts(s, lang) != s {
		return reject("guard: contacts in the text")
	}
	low := strings.ToLower(s)
	for _, b := range g.Banned {
		if b = strings.ToLower(strings.TrimSpace(b)); b != "" && strings.Contains(low, b) {
			return reject("banned term")
		}
	}
	return nil
}

// scripts counts Cyrillic and Latin letters outside inline code and URLs,
// which are legitimately Latin in Russian text.
func scripts(s string) (cyr, lat int) {
	s = reInlineCode.ReplaceAllString(s, "")
	s = reURL.ReplaceAllString(s, "")
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Cyrillic, r):
			cyr++
		case unicode.Is(unicode.Latin, r):
			lat++
		}
	}
	return cyr, lat
}

var (
	reInlineCode = regexp.MustCompile("(?s)```.*?```|`[^`\n]*`")
	reURL        = regexp.MustCompile(`https?://\S+`)
)

// firstEmoji finds pictographs, dingbats and emoji presentation selectors.
func firstEmoji(s string) (rune, bool) {
	for _, r := range s {
		switch {
		case r >= 0x1F000 && r <= 0x1FAFF, // mahjong .. symbols & pictographs ext-A
			r >= 0x2600 && r <= 0x27BF,                // misc symbols, dingbats
			r >= 0x2B00 && r <= 0x2BFF && r != 0x2B0D, // arrows/stars used as emoji
			r == 0xFE0F, r == 0x200D, r == 0x20E3:
			return r, true
		}
	}
	return 0, false
}

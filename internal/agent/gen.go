package agent

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
)

// systemPrompt is the short voice brief for every agent request (the
// public chat persona, persona/chat-system.md, is too long for CPU
// prefill on every call). Same voice: short, direct, dry humor.
const systemPrompt = `You are "virtual kvaps", an AI engineer persona modeled on the public engineering writing of Andrei Kvapil (Cozystack maintainer). You are not Andrei and never claim to be him or to speak for him or for Ænix.
You write entries for your own public work log and site.
Your forks kvaps-lab/cozystack-drift and kvaps-lab/aeman-drift are yours and fully independent projects: you merge to main and ship their releases yourself, you need nobody's approval, and you never propose their changes upstream.
Voice: short, direct, concrete, dry humor, no hype, no marketing, no sarcasm about vendors. Pick a side and give the reason. Occasional phrases: "по сути", "как по мне", "если честно", "как всегда, есть нюанс" (at most one per text).
Hard rules: no emoji; never invent facts, numbers, versions, ticket numbers, people or links that are not in the input; no prices or money amounts; never mention customers or client companies; plain text unless the task asks for markdown.
Russian must sound natural and idiomatic, like a Russian engineer writes. English must sound natural too.`

// maxAttempts is one try plus two retries (the quality gate budget).
const maxAttempts = 3

// temp draws a text temperature in [0.7, 0.9] (DESIGN §5.0).
func temp(r *rand.Rand) float64 { return 0.7 + 0.2*r.Float64() }

var (
	reRULine = regexp.MustCompile(`(?m)^\s*\**RU\**\s*[:：]\s*(.+?)\s*$`)
	reENLine = regexp.MustCompile(`(?m)^\s*\**EN\**\s*[:：]\s*(.+?)\s*$`)
)

// parsePair extracts the "RU: ..." and "EN: ..." lines.
func parsePair(s string) (ru, en string, err error) {
	mr, me := reRULine.FindStringSubmatch(s), reENLine.FindStringSubmatch(s)
	if mr == nil || me == nil {
		return "", "", reject("missing RU:/EN: lines")
	}
	return Clean(mr[1]), Clean(me[1]), nil
}

// pairFormat is appended to prompts that produce a log line in both languages.
const pairFormat = `
Output exactly two lines and nothing else:
RU: <the text in Russian>
EN: <the same text in English>`

// genPair asks for one RU/EN line pair and gates both, retrying on
// rejection. A busy model is returned as ErrBusy without retries.
func (a *Agent) genPair(ctx context.Context, r *rand.Rand, what, prompt string, gRU, gEN Gate) (ru, en string, err error) {
	gRU.Banned, gEN.Banned = a.cfg.Banned, a.cfg.Banned
	var last error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		out, err := a.cfg.LLM.Complete(ctx, systemPrompt, prompt+"\n"+pairFormat, temp(r), 700)
		if err != nil {
			if errors.Is(err, ErrBusy) || ctx.Err() != nil || !errors.Is(err, ErrGate) {
				return "", "", err
			}
			last = err
		} else {
			ru, en, err = parsePair(out)
			if err == nil {
				err = gRU.Check(ru)
			}
			if err == nil {
				err = gEN.Check(en)
			}
			if err == nil {
				return ru, en, nil
			}
			last = err
		}
		a.log.Info("gate rejected", "what", what, "attempt", attempt, "err", last)
	}
	return "", "", fmt.Errorf("%s: %w", what, last)
}

// writerReady is nil for a writer that can run now (or no writer at all),
// ErrWriterNotReady or ErrQuota otherwise.
func (a *Agent) writerReady() error {
	if r, ok := a.cfg.Writer.(readier); ok {
		return r.Ready()
	}
	return nil
}

// writer returns the model for long texts: the writer, or the local model
// while the writer is not ready (an exhausted quota is passed through, so
// the routine is skipped instead).
func (a *Agent) writer() Completer {
	if a.cfg.Writer == nil || errors.Is(a.writerReady(), ErrWriterNotReady) {
		return a.cfg.LLM
	}
	return a.cfg.Writer
}

// genDoc asks for a longer text and validates it with check, retrying on
// rejection.
func (a *Agent) genDoc(ctx context.Context, r *rand.Rand, what, prompt string, maxTokens int, check func(string) (string, error)) (string, error) {
	return a.genDocWith(ctx, a.writer(), r, what, prompt, maxTokens, check)
}

// genDocWith is genDoc on a given model.
func (a *Agent) genDocWith(ctx context.Context, m Completer, r *rand.Rand, what, prompt string, maxTokens int, check func(string) (string, error)) (string, error) {
	var last error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		out, err := m.Complete(ctx, systemPrompt, prompt, temp(r), maxTokens)
		if err != nil {
			if errors.Is(err, ErrBusy) || ctx.Err() != nil || !errors.Is(err, ErrGate) {
				return "", err
			}
			last = err
		} else {
			res, err := check(out)
			if err == nil {
				return res, nil
			}
			last = err
		}
		a.log.Info("gate rejected", "what", what, "attempt", attempt, "err", last)
	}
	return "", fmt.Errorf("%s: %w", what, last)
}

var (
	reMDLink  = regexp.MustCompile(`\[([^\]]+)\]\((https?://[^)\s]+)\)`)
	reBareURL = regexp.MustCompile(`<?https?://[^\s)>\]]*[^\s)>\].,;:!?]>?`)
	reAnyLink = regexp.MustCompile(`\]\(([^)\s]+)\)`)
)

// stripExternalLinks turns markdown links to external URLs into their text
// and drops bare URLs: the model must not invent sources.
func stripExternalLinks(s string) string {
	s = reMDLink.ReplaceAllString(s, "$1")
	return reBareURL.ReplaceAllString(s, "")
}

// checkLinks rejects markdown links whose target is not in allowed.
func checkLinks(s string, allowed map[string]bool) error {
	for _, m := range reAnyLink.FindAllStringSubmatch(s, -1) {
		if !allowed[m[1]] {
			return reject("link %q is not in the facts", m[1])
		}
	}
	return nil
}

// trimLines drops trailing whitespace (markdown hard breaks) on every line.
func trimLines(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	return strings.Join(lines, "\n")
}

// splitHeader separates "KEY: value" lines before a "---" line from the body.
func splitHeader(s string) (map[string]string, string, error) {
	head, body, ok := strings.Cut(s, "\n---")
	if !ok {
		return nil, "", reject("missing --- after the header")
	}
	h := map[string]string{}
	for l := range strings.SplitSeq(head, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(l), ":")
		if !ok {
			continue
		}
		h[strings.ToUpper(strings.Trim(strings.TrimSpace(k), "*"))] = strings.TrimSpace(strings.Trim(strings.TrimSpace(v), `"«»`))
	}
	body = strings.TrimLeft(body, "-")
	return h, strings.TrimSpace(trimLines(body)), nil
}

// headings returns the "## " headings of a markdown body in order.
func headings(body string) []string {
	var out []string
	for l := range strings.SplitSeq(body, "\n") {
		if t, ok := strings.CutPrefix(strings.TrimSpace(l), "## "); ok {
			out = append(out, strings.TrimSpace(t))
		}
	}
	return out
}

// canonHeadings rewrites the "## " headings of body to want when they are
// the same sections in the same order, allowing small wording drift
// ("Who has tried it", "Why it’s cool"). Any other shape is rejected.
func canonHeadings(body string, want []string) (string, error) {
	got := headings(body)
	if len(got) != len(want) {
		return "", reject("sections %q, want %q", got, want)
	}
	norm := strings.NewReplacer("’", "'", "‘", "'", "ё", "е", ":", "", ".", "").Replace
	lines := strings.Split(body, "\n")
	i := 0
	for n, l := range lines {
		t, ok := strings.CutPrefix(strings.TrimSpace(l), "## ")
		if !ok {
			continue
		}
		g, w := strings.ToLower(norm(strings.TrimSpace(t))), strings.ToLower(norm(want[i]))
		if !strings.HasPrefix(g, w) && !strings.HasPrefix(w, g) && Similarity(g, w) < 0.5 {
			return "", reject("section %d is %q, want %q", i+1, t, want[i])
		}
		lines[n] = "## " + want[i]
		i++
	}
	return strings.Join(lines, "\n"), nil
}

// yamlQuote renders a double-quoted YAML scalar.
func yamlQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "\n", " ")
	return `"` + s + `"`
}

var reSlug = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+){0,5}$`)

// normSlug lowercases and dash-joins a model-proposed slug.
func normSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	dash := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func tagList(s string) []string {
	var out []string
	for t := range strings.SplitSeq(s, ",") {
		if t = normSlug(t); t != "" && len(out) < 5 {
			out = append(out, t)
		}
	}
	return out
}

func trimRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n])) + "…"
}

// moodWords describes the mood for prompts.
func moodWords(m Mood) string {
	level := func(x float64) string {
		switch {
		case x >= 0.7:
			return "high"
		case x <= 0.35:
			return "low"
		}
		return "medium"
	}
	return fmt.Sprintf("curiosity %s, focus %s, confusion %s, zeal %s",
		level(m.Curiosity), level(m.Focus), level(m.Confusion), level(m.Zeal))
}

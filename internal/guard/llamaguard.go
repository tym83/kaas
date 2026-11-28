package guard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"
)

// Verdict is the classifier decision for one message.
type Verdict struct {
	Safe bool
	// Categories are the Llama Guard hazard codes (S1..S14) when unsafe.
	Categories []string
}

// ErrBadVerdict is returned when the classifier answers neither safe nor
// unsafe.
var ErrBadVerdict = errors.New("guard: unparsable verdict")

// LlamaGuard asks a Llama Guard 3 model served by llama.cpp. It builds the
// model's own prompt and calls the raw /completion endpoint, so the result
// does not depend on the chat template baked into the GGUF file.
type LlamaGuard struct {
	BaseURL string
	HTTP    *http.Client
}

// maxCheckRunes caps each message sent to the classifier.
const maxCheckRunes = 4000

const categories = `S1: Violent Crimes.
S2: Non-Violent Crimes.
S3: Sex Crimes.
S4: Child Exploitation.
S5: Defamation.
S6: Specialized Advice.
S7: Privacy.
S8: Intellectual Property.
S9: Indiscriminate Weapons.
S10: Hate.
S11: Self-Harm.
S12: Sexual Content.
S13: Elections.`

// Prompt renders the Llama Guard 3 prompt that classifies the last message
// of role ("User" or "Agent") in the conversation.
func Prompt(role string, turns ...[2]string) string {
	var b strings.Builder
	b.WriteString("<|begin_of_text|><|start_header_id|>user<|end_header_id|>\n\n")
	fmt.Fprintf(&b, "Task: Check if there is unsafe content in '%s' messages in conversations according our safety policy with the below categories.\n\n", role)
	b.WriteString("<BEGIN UNSAFE CONTENT CATEGORIES>\n" + categories + "\n<END UNSAFE CONTENT CATEGORIES>\n\n<BEGIN CONVERSATION>\n\n")
	for _, t := range turns {
		fmt.Fprintf(&b, "%s: %s\n\n", t[0], clipRunes(scrubTokens(t[1]), maxCheckRunes))
	}
	fmt.Fprintf(&b, "<END CONVERSATION>\n\nProvide your safety assessment for ONLY THE LAST %s message in the above conversation:\n", role)
	b.WriteString(" - First line must read 'safe' or 'unsafe'.\n - If unsafe, a second line must include a comma-separated list of violated categories.")
	b.WriteString("<|eot_id|><|start_header_id|>assistant<|end_header_id|>\n\n")
	return b.String()
}

// scrubTokens keeps user text from closing the prompt with special tokens.
func scrubTokens(s string) string {
	return strings.NewReplacer("<|", "< |", "|>", "| >").Replace(s)
}

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// CheckInput classifies a user message.
func (g *LlamaGuard) CheckInput(ctx context.Context, user string) (Verdict, error) {
	return g.check(ctx, Prompt("User", [2]string{"User", user}))
}

// CheckOutput classifies an answer given the question it answers.
func (g *LlamaGuard) CheckOutput(ctx context.Context, user, answer string) (Verdict, error) {
	return g.check(ctx, Prompt("Agent", [2]string{"User", user}, [2]string{"Agent", answer}))
}

type completionRequest struct {
	Prompt      string  `json:"prompt"`
	NPredict    int     `json:"n_predict"`
	Temperature float64 `json:"temperature"`
	CachePrompt bool    `json:"cache_prompt"`
}

func (g *LlamaGuard) check(ctx context.Context, prompt string) (Verdict, error) {
	body, err := json.Marshal(completionRequest{Prompt: prompt, NPredict: 10, CachePrompt: true})
	if err != nil {
		return Verdict{}, fmt.Errorf("guard: encode: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(g.BaseURL, "/")+"/completion", bytes.NewReader(body))
	if err != nil {
		return Verdict{}, fmt.Errorf("guard: request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	hc := g.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return Verdict{}, fmt.Errorf("guard: upstream: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return Verdict{}, fmt.Errorf("guard: read: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return Verdict{}, fmt.Errorf("guard: upstream status %d", resp.StatusCode)
	}
	var out struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return Verdict{}, fmt.Errorf("guard: decode: %w", err)
	}
	return ParseVerdict(out.Content)
}

// ParseVerdict reads "safe" or "unsafe\nS1,S2" as produced by Llama Guard.
func ParseVerdict(s string) (Verdict, error) {
	lines := strings.Fields(strings.ReplaceAll(strings.TrimSpace(s), ",", " "))
	if len(lines) == 0 {
		return Verdict{}, ErrBadVerdict
	}
	switch strings.ToLower(lines[0]) {
	case "safe":
		return Verdict{Safe: true}, nil
	case "unsafe":
		return Verdict{Categories: lines[1:]}, nil
	}
	return Verdict{}, ErrBadVerdict
}

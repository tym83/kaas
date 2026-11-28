// Package chat streams answers from an OpenAI-compatible chat completions
// endpoint (llama.cpp server) and yields only the final answer text.
package chat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/tym83/kaas/internal/lang"
)

// Defaults from the site contract.
const (
	DefaultTemperature = 0.8
	DefaultMaxTokens   = 700
	MaxTurns           = 8
	MaxMessageRunes    = 4000
)

// Message is one chat turn.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ErrBadRequest marks invalid client input.
var ErrBadRequest = errors.New("chat: bad request")

// Normalize validates client messages, drops anything but user/assistant
// turns, keeps the last MaxTurns and requires the last one to be a user turn.
func Normalize(in []Message) ([]Message, error) {
	out := make([]Message, 0, len(in))
	for _, m := range in {
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		c := strings.TrimSpace(m.Content)
		if c == "" {
			continue
		}
		if utf8.RuneCountInString(c) > MaxMessageRunes {
			c = string([]rune(c)[:MaxMessageRunes])
		}
		out = append(out, Message{Role: m.Role, Content: c})
	}
	if len(out) > MaxTurns {
		out = out[len(out)-MaxTurns:]
	}
	if len(out) == 0 || out[len(out)-1].Role != "user" {
		return nil, fmt.Errorf("%w: last message must be a non-empty user message", ErrBadRequest)
	}
	return out, nil
}

// Client talks to the upstream LLM.
type Client struct {
	BaseURL     string
	Model       string
	System      string
	Temperature float64
	MaxTokens   int
	HTTP        *http.Client
}

type request struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Stream      bool      `json:"stream"`
	Temperature float64   `json:"temperature"`
	MaxTokens   int       `json:"max_tokens"`
}

type chunk struct {
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
			// Reasoning fields are decoded only to be ignored explicitly.
			ReasoningContent string `json:"reasoning_content"`
			Reasoning        string `json:"reasoning"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Endpoint returns the chat completions URL for the base URL.
func (c *Client) Endpoint() string {
	base := strings.TrimRight(c.BaseURL, "/")
	if strings.HasSuffix(base, "/v1") {
		return base + "/chat/completions"
	}
	return base + "/v1/chat/completions"
}

// LangInstruction is the line appended to the system prompt for the page
// language the question came from. The persona stays the same; only the
// default answer language changes.
func LangInstruction(l string) string {
	if lang.Normalize(l) == lang.EN {
		return "Reply in English unless the user writes in another language."
	}
	return "Отвечай по-русски, если пользователь не пишет на другом языке."
}

// SystemPrompt joins the persona and the language line.
func (c *Client) SystemPrompt(l string) string {
	if c.System == "" {
		return LangInstruction(l)
	}
	return strings.TrimRight(c.System, "\n") + "\n\n" + LangInstruction(l)
}

// Stream sends msgs (already normalized) with the system prompt for page
// language l and calls emit for every piece of final answer text. Reasoning
// is never emitted.
func (c *Client) Stream(ctx context.Context, l string, msgs []Message, emit func(string) error) error {
	temp := c.Temperature
	if temp == 0 {
		temp = DefaultTemperature
	}
	maxTokens := c.MaxTokens
	if maxTokens == 0 {
		maxTokens = DefaultMaxTokens
	}
	all := make([]Message, 0, len(msgs)+1)
	all = append(all, Message{Role: "system", Content: c.SystemPrompt(l)})
	all = append(all, msgs...)
	body, err := json.Marshal(request{Model: c.Model, Messages: all, Stream: true, Temperature: temp, MaxTokens: maxTokens})
	if err != nil {
		return fmt.Errorf("chat: encode: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint(), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("chat: request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("chat: upstream: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("chat: upstream status %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	var f FinalFilter
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			break
		}
		var ch chunk
		if err := json.Unmarshal([]byte(data), &ch); err != nil {
			continue
		}
		if ch.Error != nil {
			return fmt.Errorf("chat: upstream error: %s", ch.Error.Message)
		}
		for _, choice := range ch.Choices {
			if out := f.Push(choice.Delta.Content); out != "" {
				if err := emit(out); err != nil {
					return err
				}
			}
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("chat: read stream: %w", err)
	}
	if out := f.Flush(); out != "" {
		return emit(out)
	}
	return nil
}

// Harmony format markers used by gpt-oss when the server does not split
// reasoning into its own field.
const (
	tokChannel = "<|channel|>"
	tokFinal   = "<|channel|>final<|message|>"
)

// FinalFilter turns a stream of raw content deltas into deltas of the final
// answer only. Plain content passes through; for harmony-formatted content
// everything before the final channel is dropped and special tokens are cut.
type FinalFilter struct {
	raw     strings.Builder
	emitted string
}

// Push adds a delta and returns newly visible text.
func (f *FinalFilter) Push(delta string) string {
	if delta == "" {
		return ""
	}
	f.raw.WriteString(delta)
	return f.next(false)
}

// Flush returns any text held back at the end of the stream.
func (f *FinalFilter) Flush() string { return f.next(true) }

func (f *FinalFilter) next(final bool) string {
	visible := finalText(f.raw.String(), final)
	if !strings.HasPrefix(visible, f.emitted) {
		// The visible text was rewritten (e.g. markers appeared late);
		// never retract what the client already has.
		return ""
	}
	out := visible[len(f.emitted):]
	f.emitted = visible
	return out
}

// FinalText returns the final answer of a complete (non-streamed) model
// output: harmony channels before the final one and special tokens are cut.
func FinalText(raw string) string { return finalText(raw, true) }

func finalText(raw string, final bool) string {
	if strings.Contains(raw, tokChannel) {
		i := strings.LastIndex(raw, tokFinal)
		if i < 0 {
			return ""
		}
		raw = raw[i+len(tokFinal):]
	}
	for _, stop := range []string{"<|return|>", "<|end|>", "<|call|>"} {
		if j := strings.Index(raw, stop); j >= 0 {
			raw = raw[:j]
		}
	}
	if !final {
		raw = holdPartialToken(raw)
	}
	return stripTokens(raw)
}

// holdPartialToken hides a trailing "<|..." that may become a special token.
func holdPartialToken(s string) string {
	i := strings.LastIndex(s, "<")
	if i < 0 {
		return s
	}
	tail := s[i:]
	if strings.Contains(tail, "|>") {
		return s
	}
	if tail == "<" || strings.HasPrefix(tail, "<|") {
		return s[:i]
	}
	return s
}

// stripTokens removes complete "<|name|>" tokens.
func stripTokens(s string) string {
	for {
		i := strings.Index(s, "<|")
		if i < 0 {
			return s
		}
		j := strings.Index(s[i+2:], "|>")
		if j < 0 {
			return s
		}
		s = s[:i] + s[i+2+j+2:]
	}
}

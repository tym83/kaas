package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// LLM is a non-streaming client for the OpenAI-compatible llama.cpp server
// that the public chat shares. It never competes with visitors: before each
// request it checks /slots and backs off while any slot is busy.
type LLM struct {
	BaseURL string
	Model   string
	// APIKey, when set, marks a remote OpenAI-compatible provider: requests
	// carry a bearer token and the llama.cpp /slots courtesy wait is skipped.
	APIKey string
	HTTP   *http.Client
	Log    *slog.Logger

	// MaxWait bounds how long one request waits for idle slots before it
	// gives up (default 15m). Backoff starts at 20s and doubles up to 2m.
	MaxWait time.Duration
	// Sleep is replaceable in tests.
	Sleep func(ctx context.Context, d time.Duration) error
}

// ErrBusy means the model stayed busy with chat traffic for MaxWait.
var ErrBusy = errors.New("llm: busy with chat traffic")

func (c *LLM) root() string {
	return strings.TrimSuffix(strings.TrimRight(c.BaseURL, "/"), "/v1")
}

func (c *LLM) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 8 * time.Minute}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// busy reports whether any llama.cpp slot is processing. A server without
// /slots counts as idle.
func (c *LLM) busy(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.root()+"/slots", nil)
	if err != nil {
		return false
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var slots []struct {
		IsProcessing bool `json:"is_processing"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&slots); err != nil {
		return false
	}
	for _, s := range slots {
		if s.IsProcessing {
			return true
		}
	}
	return false
}

func (c *LLM) waitIdle(ctx context.Context) error {
	sleep := c.Sleep
	if sleep == nil {
		sleep = sleepCtx
	}
	maxWait := c.MaxWait
	if maxWait <= 0 {
		maxWait = 15 * time.Minute
	}
	backoff, waited := 20*time.Second, time.Duration(0)
	for c.busy(ctx) {
		if waited >= maxWait {
			return ErrBusy
		}
		if c.Log != nil {
			c.Log.Info("llm busy, backing off", "wait", backoff.String())
		}
		if err := sleep(ctx, backoff); err != nil {
			return err
		}
		waited += backoff
		backoff = min(2*backoff, 2*time.Minute)
	}
	return nil
}

type completionRequest struct {
	Model       string              `json:"model"`
	Messages    []map[string]string `json:"messages"`
	Temperature float64             `json:"temperature"`
	MaxTokens   int                 `json:"max_tokens"`
	Stream      bool                `json:"stream"`
	// gpt-oss: keep the hidden reasoning short; the agent only needs text.
	TemplateKwargs map[string]string `json:"chat_template_kwargs,omitempty"`
}

// Complete sends one system + user turn and returns the cleaned final text.
func (c *LLM) Complete(ctx context.Context, system, user string, temperature float64, maxTokens int) (string, error) {
	if c.APIKey == "" {
		if err := c.waitIdle(ctx); err != nil {
			return "", err
		}
	}
	kwargs := map[string]string{"reasoning_effort": "low"}
	if c.APIKey != "" {
		kwargs = nil
	}
	body, err := json.Marshal(completionRequest{
		Model: c.Model,
		Messages: []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": user},
		},
		Temperature:    temperature,
		MaxTokens:      maxTokens,
		TemplateKwargs: kwargs,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.root()+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("llm: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("llm: status %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
		return "", fmt.Errorf("llm: decode: %w", err)
	}
	if len(out.Choices) == 0 {
		return "", errors.New("llm: no choices")
	}
	if out.Choices[0].FinishReason == "length" {
		return "", fmt.Errorf("%w: output hit max_tokens", ErrGate)
	}
	return Clean(out.Choices[0].Message.Content), nil
}

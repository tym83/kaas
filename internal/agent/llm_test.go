package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRemoteWriterSendsKeyAndSkipsSlots(t *testing.T) {
	var slotsHit, authOK atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/slots") {
			slotsHit.Store(true)
		}
		if r.Header.Get("Authorization") == "Bearer k" {
			authOK.Store(true)
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()
	c := &LLM{BaseURL: srv.URL + "/coding/v1", Model: "kimi-for-coding", APIKey: "k"}
	out, err := c.Complete(context.Background(), "s", "u", 0.7, 10)
	if err != nil || out != "ok" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if slotsHit.Load() || !authOK.Load() {
		t.Fatalf("slots hit=%v auth=%v", slotsHit.Load(), authOK.Load())
	}
}

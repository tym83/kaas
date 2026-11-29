package server

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAgentStateEndpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent-state.json")
	e := newEnv(t, Config{AgentState: path})

	get := func() (*http.Response, map[string]any) {
		t.Helper()
		resp, err := http.Get(e.srv.URL + "/api/agent-state")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		var m map[string]any
		if err := json.Unmarshal(body, &m); err != nil {
			t.Fatalf("not JSON: %s", body)
		}
		return resp, m
	}

	// Before the agent wrote anything: JSON error, not the site 404.
	if resp, m := get(); resp.StatusCode != http.StatusServiceUnavailable || m["error"] == nil {
		t.Fatalf("missing file: %d %v", resp.StatusCode, m)
	}

	state := `{"mood":{"curiosity":0.7,"focus":0.4,"confusion":0.65,"zeal":0.5},
"open":[{"title":"Запутался в приоритетах","where":"kvaps-lab/aeman-drift","seed":12}],
"confused_since":"2026-11-30T13:00:00+01:00","updated":"2026-11-30T13:05:00+01:00",
"token":"secret-should-not-leak"}`
	if err := os.WriteFile(path, []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	resp, m := get()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("CORS header = %q", got)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("content type %q", ct)
	}
	if len(m) != 4 || m["token"] != nil {
		t.Fatalf("fields beyond the contract: %v", m)
	}
	mood := m["mood"].(map[string]any)
	if mood["confusion"] != 0.65 || len(mood) != 4 {
		t.Errorf("mood = %v", mood)
	}
	open := m["open"].([]any)
	if item := open[0].(map[string]any); len(item) != 2 || item["where"] != "kvaps-lab/aeman-drift" {
		t.Errorf("open = %v", open)
	}
	if _, err := time.Parse(time.RFC3339, m["confused_since"].(string)); err != nil {
		t.Errorf("confused_since = %v", m["confused_since"])
	}
	if _, err := time.Parse(time.RFC3339, m["updated"].(string)); err != nil {
		t.Errorf("updated = %v", m["updated"])
	}

	// No episode, no open items: null and an empty array, never missing.
	if err := os.WriteFile(path, []byte(`{"mood":{"curiosity":0.5,"focus":0.5,"confusion":0.2,"zeal":0.5},"confused_since":null,"updated":"2026-11-30T14:00:00Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, m := get(); m["confused_since"] != nil || m["open"] == nil || len(m["open"].([]any)) != 0 {
		t.Fatalf("calm state = %v", m)
	}

	req, _ := http.NewRequest(http.MethodOptions, e.srv.URL+"/api/agent-state", nil)
	pre, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = pre.Body.Close()
	if pre.StatusCode != http.StatusNoContent || pre.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("preflight: %d %v", pre.StatusCode, pre.Header)
	}
}

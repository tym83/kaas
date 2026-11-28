package metrics

import (
	"strings"
	"testing"
)

func TestWrite(t *testing.T) {
	r := New()
	r.Counter("kaas_blocked_total", "Blocked messages.", []string{"stage", "input", "reason", "injection"})
	r.Inc("kaas_blocked_total", "stage", "output", "reason", "unsafe")
	r.Inc("kaas_requests_total")
	r.Gauge("kaas_budget_remaining", "Requests left today.", func() float64 { return 42 })
	var b strings.Builder
	if err := r.Write(&b); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"# TYPE kaas_blocked_total counter",
		`kaas_blocked_total{stage="input",reason="injection"} 0`,
		`kaas_blocked_total{stage="output",reason="unsafe"} 1`,
		"kaas_requests_total 1",
		"# TYPE kaas_budget_remaining gauge\nkaas_budget_remaining 42",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
}

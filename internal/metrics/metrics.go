// Package metrics keeps a few counters and gauges and writes them in the
// Prometheus text exposition format. Labels never carry user content.
package metrics

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
)

// Registry holds labelled counters and gauge callbacks.
type Registry struct {
	mu       sync.Mutex
	help     map[string]string
	counters map[string]map[string]uint64 // name -> rendered labels -> value
	gauges   map[string]func() float64
}

// New returns an empty registry.
func New() *Registry {
	return &Registry{help: map[string]string{}, counters: map[string]map[string]uint64{}, gauges: map[string]func() float64{}}
}

// Counter declares a counter so it is exported at zero before first use.
func (r *Registry) Counter(name, help string, labelSets ...[]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.help[name] = help
	if r.counters[name] == nil {
		r.counters[name] = map[string]uint64{}
	}
	if len(labelSets) == 0 {
		r.counters[name][""] += 0
	}
	for _, ls := range labelSets {
		r.counters[name][labels(ls)] += 0
	}
}

// Gauge registers a callback read at scrape time.
func (r *Registry) Gauge(name, help string, f func() float64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.help[name] = help
	r.gauges[name] = f
}

// Inc adds one to a counter; kv are label name/value pairs.
func (r *Registry) Inc(name string, kv ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.counters[name] == nil {
		r.counters[name] = map[string]uint64{}
	}
	r.counters[name][labels(kv)]++
}

// Value returns a counter value; for tests.
func (r *Registry) Value(name string, kv ...string) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.counters[name][labels(kv)]
}

func labels(kv []string) string {
	if len(kv) == 0 {
		return ""
	}
	parts := make([]string, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		v := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(kv[i+1])
		parts = append(parts, kv[i]+`="`+v+`"`)
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// Write renders all metrics in the Prometheus text format.
func (r *Registry) Write(w io.Writer) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	names := make([]string, 0, len(r.counters)+len(r.gauges))
	for n := range r.counters {
		names = append(names, n)
	}
	for n := range r.gauges {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		if h := r.help[n]; h != "" {
			fmt.Fprintf(&b, "# HELP %s %s\n", n, h)
		}
		if f, ok := r.gauges[n]; ok {
			fmt.Fprintf(&b, "# TYPE %s gauge\n%s %g\n", n, n, f())
			continue
		}
		fmt.Fprintf(&b, "# TYPE %s counter\n", n)
		series := make([]string, 0, len(r.counters[n]))
		for ls := range r.counters[n] {
			series = append(series, ls)
		}
		sort.Strings(series)
		for _, ls := range series {
			fmt.Fprintf(&b, "%s%s %d\n", n, ls, r.counters[n][ls])
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

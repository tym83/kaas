package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeOrg serves an org's repo list and event feed with ETags, and every
// repository's lists through one fakeGitHub.
type fakeOrg struct {
	mu        sync.Mutex
	repos     string
	events    string
	eventsErr bool
	hits      map[string]int // requests per path (any status)
	repo      *fakeGitHub
}

func (f *fakeOrg) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.hits[r.URL.Path]++
	var body string
	switch r.URL.Path {
	case "/orgs/kvaps-lab/repos":
		body = f.repos
	case "/orgs/kvaps-lab/events":
		if f.eventsErr {
			f.mu.Unlock()
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		body = f.events
	default:
		f.mu.Unlock()
		f.repo.ServeHTTP(w, r)
		return
	}
	f.mu.Unlock()
	etag := `W/"` + hash(body) + `"`
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("ETag", etag)
	_, _ = w.Write([]byte(body))
}

func (f *fakeOrg) hit(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits[path]
}

func TestGitHubPollOrg(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	repo := &fakeGitHub{full: map[string]int{}, pulls: "[]", releases: "[]"}
	repo.commits = "[" + commitJSON("a1a1a1a1a1a1", "feat: first", now.Add(-time.Hour), 1) + "]"
	f := &fakeOrg{
		hits: map[string]int{},
		repo: repo,
		repos: `[{"full_name":"kvaps-lab/cozystack-drift"},{"full_name":"kvaps-lab/patroni-go"},` +
			`{"full_name":"kvaps-lab/old","archived":true}]`,
		events: `[{"id":"100","type":"PushEvent","repo":{"name":"kvaps-lab/patroni-go"}}]`,
	}
	srv := httptest.NewServer(f)
	defer srv.Close()
	g := &GitHub{BaseURL: srv.URL, Identity: DriftIdentity}
	ctx := context.Background()

	// The drift fork moved from tym83: what was reported there stays seen.
	st := GHState{
		Baseline: map[string]time.Time{"tym83/cozystack-drift": now.Add(-48 * time.Hour)},
		Seen:     map[string]time.Time{"tym83/cozystack-drift@a1a1a1a1a1a1": now.Add(-time.Hour)},
	}

	// First poll: both live repos are new, so both get a full poll; the
	// feed only sets the high-water mark.
	evs, err := g.PollOrg(ctx, &st, "kvaps-lab", now, 3*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Repo != "kvaps-lab/patroni-go" {
		t.Fatalf("first poll = %+v (the moved fork's commit must not repeat)", evs)
	}
	if strings.Join(st.OrgRepos, ",") != "kvaps-lab/cozystack-drift,kvaps-lab/patroni-go" || st.OrgEventID != 100 {
		t.Fatalf("org state: repos %v, event %d", st.OrgRepos, st.OrgEventID)
	}
	if f.hit("/repos/kvaps-lab/old/commits") != 0 {
		t.Fatal("archived repo polled")
	}

	// Unchanged feed: one events request, no repo lists, no repo list refresh.
	before := f.hit("/repos/kvaps-lab/patroni-go/commits")
	evs, err = g.PollOrg(ctx, &st, "kvaps-lab", now.Add(10*time.Minute), 3*time.Hour)
	if err != nil || len(evs) != 0 {
		t.Fatalf("quiet poll = %+v, %v", evs, err)
	}
	if f.hit("/repos/kvaps-lab/patroni-go/commits") != before || f.hit("/orgs/kvaps-lab/repos") != 1 {
		t.Fatal("a quiet poll requested more than the event feed")
	}

	// A push to the rewrite: only its commit list is requested.
	repo.mu.Lock()
	repo.commits = "[" + commitJSON("b2b2b2b2b2b2", "feat: second", now.Add(15*time.Minute), 1) + "," +
		commitJSON("a1a1a1a1a1a1", "feat: first", now.Add(-time.Hour), 1) + "]"
	repo.mu.Unlock()
	f.mu.Lock()
	f.events = `[{"id":"101","type":"PushEvent","repo":{"name":"kvaps-lab/patroni-go"}},` + f.events[1:]
	f.mu.Unlock()
	pullsBefore := f.hit("/repos/kvaps-lab/patroni-go/pulls")
	evs, err = g.PollOrg(ctx, &st, "kvaps-lab", now.Add(20*time.Minute), 3*time.Hour)
	if err != nil || len(evs) != 1 || evs[0].SHA != "b2b2b2b2b2b2" {
		t.Fatalf("push poll = %+v, %v", evs, err)
	}
	if f.hit("/repos/kvaps-lab/patroni-go/pulls") != pullsBefore || f.hit("/repos/kvaps-lab/cozystack-drift/commits") != 1 {
		t.Fatal("push poll requested lists it did not need")
	}

	// Feed down: every repo is polled.
	f.mu.Lock()
	f.eventsErr = true
	f.mu.Unlock()
	if _, err := g.PollOrg(ctx, &st, "kvaps-lab", now.Add(30*time.Minute), 3*time.Hour); err == nil {
		t.Fatal("feed error not reported")
	}
	if f.hit("/repos/kvaps-lab/cozystack-drift/commits") != 2 {
		t.Fatal("fallback did not poll every repo")
	}
}

func TestCategoryAndFork(t *testing.T) {
	for repo, want := range map[string]string{
		"kvaps-lab/cozystack-drift": "fork",
		"kvaps-lab/aeman-drift":     "aeman",
		"kvaps-lab/patroni-go":      "rewrite",
	} {
		if got := category(repo); got != want {
			t.Errorf("category(%s) = %s, want %s", repo, got, want)
		}
	}
}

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
	if strings.Join(st.OrgRepos, ",") != "kvaps-lab/cozystack-drift,kvaps-lab/patroni-go" || len(st.OrgEvents) != 1 {
		t.Fatalf("org state: repos %v, events %v", st.OrgRepos, st.OrgEvents)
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

// A ReleaseEvent can carry a smaller id than an older PushEvent: the feed
// is diffed by id, so the release is still polled. A state that only has
// the old high-water mark acts on the last day of the feed once.
func TestGitHubPollOrgNonMonotonicIDs(t *testing.T) {
	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	rel := `[{"tag_name":"kvaps-v0.1.0","name":"kvaps-v0.1.0","published_at":"2026-11-30T08:35:53Z","author":{"login":"tym83"}}]`
	push := `{"id":"28672312882","type":"PushEvent","repo":{"name":"kvaps-lab/aeman-drift"},"created_at":"2026-11-28T22:53:25Z"}`
	release := `{"id":"21707458460","type":"ReleaseEvent","repo":{"name":"kvaps-lab/aeman-drift"},"created_at":"2026-11-30T08:35:53Z"}`
	for _, migrate := range []bool{false, true} {
		repo := &fakeGitHub{full: map[string]int{}, commits: "[]", pulls: "[]", releases: "[]"}
		f := &fakeOrg{hits: map[string]int{}, repo: repo, repos: `[{"full_name":"kvaps-lab/aeman-drift"}]`, events: "[" + push + "]"}
		srv := httptest.NewServer(f)
		g := &GitHub{BaseURL: srv.URL, Identity: DriftIdentity}
		st := GHState{Baseline: map[string]time.Time{"kvaps-lab/aeman-drift": now.Add(-72 * time.Hour)}}
		if migrate {
			// An old state: the high-water mark only, and the feed with the
			// release already fetched (its ETag cached), so a conditional
			// request would get a 304.
			st.OrgEventID = 28672312882
			st.ETags = map[string]string{"/orgs/kvaps-lab/events?per_page=100": `W/"` + hash("["+release+","+push+"]") + `"`}
		} else if _, err := g.PollOrg(context.Background(), &st, "kvaps-lab", now.Add(-time.Hour), 3*time.Hour); err != nil {
			t.Fatal(err)
		}
		repo.mu.Lock()
		repo.releases = rel
		repo.mu.Unlock()
		f.mu.Lock()
		f.events = "[" + release + "," + push + "]"
		f.mu.Unlock()
		evs, err := g.PollOrg(context.Background(), &st, "kvaps-lab", now, 3*time.Hour)
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		if len(evs) != 1 || evs[0].Kind != "release" || evs[0].Tag != "kvaps-v0.1.0" {
			t.Fatalf("migrate=%v: events %+v", migrate, evs)
		}
		if st.OrgEventID != 0 || len(st.OrgEvents) != 2 {
			t.Fatalf("migrate=%v: feed state %d %v", migrate, st.OrgEventID, st.OrgEvents)
		}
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

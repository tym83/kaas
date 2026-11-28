package agent

import (
	"context"
	"errors"
	"hash/fnv"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeGitHub serves one repo with ETags and counts unconditional hits.
type fakeGitHub struct {
	mu       sync.Mutex
	commits  string
	pulls    string
	releases string
	full     map[string]int // 200 responses per path
	notMod   int
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("User-Agent") == "" {
		http.Error(w, "user agent required", http.StatusForbidden)
		return
	}
	var body string
	switch {
	case strings.HasSuffix(r.URL.Path, "/commits"):
		body = f.commits
	case strings.Contains(r.URL.Path, "/commits/"):
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"sha":"x","stats":{"additions":12,"deletions":3},"files":[{},{}]}`))
		return
	case strings.HasSuffix(r.URL.Path, "/pulls"):
		body = f.pulls
	case strings.HasSuffix(r.URL.Path, "/releases"):
		body = f.releases
	default:
		http.NotFound(w, r)
		return
	}
	etag := `W/"` + hash(body) + `"`
	w.Header().Set("X-RateLimit-Remaining", "55")
	if r.Header.Get("If-None-Match") == etag {
		f.notMod++
		w.WriteHeader(http.StatusNotModified)
		return
	}
	f.full[r.URL.Path]++
	w.Header().Set("ETag", etag)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(body))
}

func hash(s string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(s))
	return strconv.FormatUint(uint64(h.Sum32()), 16)
}

func rawCommit(sha, msg string, t time.Time, parents int, authorEmail, committerEmail, login string) string {
	ps := strings.TrimSuffix(strings.Repeat(`{},`, parents), ",")
	return `{"sha":"` + sha + `","commit":{"message":"` + msg + `","author":{"name":"x","email":"` + authorEmail + `","date":"` + t.Format(time.RFC3339) +
		`"},"committer":{"email":"` + committerEmail + `","date":"` + t.Format(time.RFC3339) + `"}},"author":{"login":"` + login + `","type":"User"},"parents":[` + ps + `]}`
}

// commitJSON is a commit made by drift-evolver: drift identity as author
// and committer, normalized trailers.
func commitJSON(sha, msg string, t time.Time, parents int) string {
	e := DriftIdentity.Email
	return rawCommit(sha, msg+`\n\nSigned-off-by: tym83 <`+e+`>\nAssisted-by: LLM`, t, parents, e, e, "tym83")
}

func TestGitHubPollETagAndBaseline(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	f := &fakeGitHub{full: map[string]int{}}
	f.commits = "[" + strings.Join([]string{
		commitJSON("bbbbbbbbbbbb", `feat(api): new thing\n\nbody line\nSigned-off-by: x`, now.Add(-time.Hour), 1),
		commitJSON("mmmmmmmmmmmm", "Merge pull request #3", now.Add(-time.Hour), 2),
		commitJSON("aaaaaaaaaaaa", "old commit", now.Add(-48*time.Hour), 1),
	}, ",") + "]"
	f.pulls = `[{"number":3,"title":"feat: thing","state":"closed","created_at":"` + now.Add(-2*time.Hour).Format(time.RFC3339) +
		`","merged_at":"` + now.Add(-time.Hour).Format(time.RFC3339) + `","user":{"login":"tym83","type":"User"}},` +
		`{"number":4,"title":"Bump x","state":"open","created_at":"` + now.Add(-time.Hour).Format(time.RFC3339) +
		`","merged_at":null,"user":{"login":"dependabot[bot]","type":"Bot"}}]`
	f.releases = `[]`
	srv := httptest.NewServer(f)
	defer srv.Close()

	g := &GitHub{BaseURL: srv.URL, Identity: DriftIdentity}
	var st GHState
	ctx := context.Background()
	evs, err := g.Poll(ctx, &st, "tym83/drift", now, 3*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	kinds := []string{}
	for _, e := range evs {
		kinds = append(kinds, e.Kind+":"+e.SHA+e.Title)
	}
	// Old commit is behind the baseline, the merge commit and the bot PR
	// are skipped; the PR shows up as opened and merged.
	if len(evs) != 3 {
		t.Fatalf("events = %v", kinds)
	}
	var commit GHEvent
	for _, e := range evs {
		if e.Kind == "commit" {
			commit = e
		}
	}
	if commit.SHA != "bbbbbbbbbbbb" || commit.Title != "feat(api): new thing" || commit.Body != "body line" || commit.Files != 2 || commit.Additions != 12 {
		t.Fatalf("commit event = %+v", commit)
	}
	if st.OpenPRs["tym83/drift"] != 0 {
		t.Fatalf("bot PRs counted as open: %v", st.OpenPRs)
	}

	// Second poll: nothing changed, every list request is conditional.
	evs, err = g.Poll(ctx, &st, "tym83/drift", now.Add(10*time.Minute), 3*time.Hour)
	if err != nil || len(evs) != 0 {
		t.Fatalf("second poll = %v, %v", evs, err)
	}
	if f.notMod != 3 {
		t.Fatalf("conditional 304s = %d, want 3", f.notMod)
	}

	// A new commit arrives: only it is reported.
	f.mu.Lock()
	f.commits = "[" + commitJSON("cccccccccccc", "fix: newer", now.Add(5*time.Minute), 1) + "," + strings.TrimPrefix(f.commits, "[")
	f.mu.Unlock()
	evs, err = g.Poll(ctx, &st, "tym83/drift", now.Add(20*time.Minute), 3*time.Hour)
	if err != nil || len(evs) != 1 || evs[0].SHA != "cccccccccccc" {
		t.Fatalf("third poll = %+v, %v", evs, err)
	}
	if got := len(st.Since(now.Add(-3 * time.Hour))); got != 4 {
		t.Fatalf("recent events = %d, want 4", got)
	}
}

func TestGitHubRateLimit(t *testing.T) {
	reset := time.Now().Add(30 * time.Minute).Unix()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset, 10))
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	g := &GitHub{BaseURL: srv.URL}
	var st GHState
	if _, err := g.Poll(context.Background(), &st, "a/b", time.Now(), time.Hour); err == nil {
		t.Fatal("rate limit not reported")
	}
	if st.PausedUntil.Unix() != reset {
		t.Fatalf("paused until %v, want %v", st.PausedUntil.Unix(), reset)
	}
	if _, err := g.Poll(context.Background(), &st, "a/b", time.Now(), time.Hour); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("poll during pause = %v", err)
	}
}

func TestGroupEvents(t *testing.T) {
	t0 := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	ev := func(repo, kind string, min int) GHEvent {
		return GHEvent{Repo: repo, Kind: kind, Time: t0.Add(time.Duration(min) * time.Minute)}
	}
	groups := groupEvents([]GHEvent{
		ev("a", "commit", 0), ev("a", "commit", 10), ev("a", "commit", 35),
		ev("a", "commit", 200), ev("b", "commit", 201), ev("a", "pr-merged", 202),
	})
	sizes := []int{}
	for _, g := range groups {
		sizes = append(sizes, len(g.events))
	}
	if len(groups) != 4 || sizes[0] != 3 || sizes[1] != 1 {
		t.Fatalf("group sizes = %v", sizes)
	}
	var many []GHEvent
	for i := range 10 {
		many = append(many, ev("a", "commit", i*100))
	}
	if got := groupEvents(many); len(got) != maxGroupsPerPoll || len(got[maxGroupsPerPoll-1].events) != 10-maxGroupsPerPoll+1 {
		t.Fatalf("overflow not folded: %d groups", len(got))
	}
}

func TestTrimBody(t *testing.T) {
	in := "## What this PR does\n\nKeeps the image.\n<!-- bot -->\n- [x] checkbox\nSigned-off-by: a\nAssisted-by: LLM"
	if got := trimBody(in); got != "Keeps the image." {
		t.Fatalf("trimBody = %q", got)
	}
}

// TestGitHubOnlyDriftCommits: mirrored upstream history must never be
// reported as kvaps' work.
func TestGitHubOnlyDriftCommits(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	e := DriftIdentity.Email
	at := now.Add(-time.Hour)
	f := &fakeGitHub{full: map[string]int{}, releases: "[]"}
	f.commits = "[" + strings.Join([]string{
		commitJSON("d1d1d1d1d1d1", "feat(drift): evolver change", at, 1),
		// upstream squash merge by a real person
		rawCommit("u1u1u1u1u1u1", `fix(ci): build images (#5463)\n\nSigned-off-by: Aleksei <a@example.org>`, at, 1, "a@example.org", "noreply@github.com", "kvaps"),
		// upstream commit by the drift owner, squash-merged: committer GitHub
		rawCommit("u2u2u2u2u2u2", `docs: upstream work\n\nAssisted-by: LLM`, at, 1, e, "noreply@github.com", "tym83"),
		// same identity but no evolver trailer: a hand-made commit
		rawCommit("u3u3u3u3u3u3", "chore: manual", at, 1, e, e, "tym83"),
		// a real person on a side branch
		rawCommit("u4u4u4u4u4u4", `fix(postgres): keep image\n\nAssisted-by: LLM`, at, 1, "kolkov@example.org", "kolkov@example.org", "lllamnyp"),
	}, ",") + "]"
	f.pulls = `[{"number":7,"title":"upstream PR","state":"open","created_at":"` + at.Format(time.RFC3339) + `","user":{"login":"lllamnyp","type":"User"}}]`
	srv := httptest.NewServer(f)
	defer srv.Close()

	evs, err := (&GitHub{BaseURL: srv.URL, Identity: DriftIdentity}).Poll(context.Background(), &GHState{}, "kvaps-lab/cozystack-drift", now, 3*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].SHA != "d1d1d1d1d1d1" {
		t.Fatalf("events = %+v, want only the drift commit", evs)
	}

	// Without an identity nothing is attributed at all.
	f.mu.Lock()
	f.commits += " " // new ETag
	f.mu.Unlock()
	evs, err = (&GitHub{BaseURL: srv.URL}).Poll(context.Background(), &GHState{}, "kvaps-lab/cozystack-drift", now, 3*time.Hour)
	if err != nil || len(evs) != 0 {
		t.Fatalf("no identity: events = %+v, %v", evs, err)
	}
}

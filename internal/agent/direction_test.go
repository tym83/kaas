package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeForkGitHub serves the API and raw.githubusercontent.com paths of
// the forks with ETags.
type fakeForkGitHub struct {
	mu     sync.Mutex
	files  map[string]string // path -> body; missing -> 404
	hits   map[string]int    // 200 responses per path
	notMod map[string]int
}

func newFakeForkGitHub() *fakeForkGitHub {
	return &fakeForkGitHub{files: map[string]string{}, hits: map[string]int{}, notMod: map[string]int{}}
}

func (f *fakeForkGitHub) set(path, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[path] = body
}

func (f *fakeForkGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, ok := f.files[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	etag := `"` + hash(body) + `"`
	if r.Header.Get("If-None-Match") == etag {
		f.notMod[r.URL.Path]++
		w.WriteHeader(http.StatusNotModified)
		return
	}
	f.hits[r.URL.Path]++
	w.Header().Set("ETag", etag)
	_, _ = w.Write([]byte(body))
}

// dirWriter answers direction prompts with a fixed post.
type dirWriter struct {
	mu    sync.Mutex
	calls int
	ready error
}

func (d *dirWriter) Ready() error { return d.ready }

func (d *dirWriter) Complete(_ context.Context, _, user string, _ float64, _ int) (string, error) {
	d.mu.Lock()
	d.calls++
	d.mu.Unlock()
	if strings.Contains(user, "Translate this blog post") {
		return "SUMMARY: The fork keeps etcd honest and next learns to pick a live apiserver by zone.\n---\n" +
			strings.Repeat("The fork now knows when etcd quorum is really reachable, and the next step is choosing an apiserver endpoint by readiness and zone. ", 6), nil
	}
	return "SUMMARY: Форк честно видит кворум etcd, а дальше научится выбирать живой apiserver с учётом зон.\n---\n" +
		strings.Repeat("Форк уже понимает, когда кворум etcd на самом деле доступен, а следующий шаг — выбирать эндпоинт apiserver по готовности и по зоне. ", 6), nil
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newForkAgent(t *testing.T, llmURL, ghURL string, c *clock, w Completer) (*Agent, string) {
	t.Helper()
	dir := t.TempDir()
	loc, _ := time.LoadLocation("Europe/Prague")
	a, err := New(Config{
		Overlay:   filepath.Join(dir, "overlay"),
		StatePath: filepath.Join(dir, "state.json"),
		SiteSrc:   filepath.Join(dir, "site"),
		Repos:     []string{"kvaps-lab/cozystack-drift", "kvaps-lab/aeman-drift"},
		LLM:       &LLM{BaseURL: llmURL + "/v1", Sleep: func(context.Context, time.Duration) error { return nil }},
		Writer:    w,
		GitHub:    &GitHub{BaseURL: ghURL, RawURL: ghURL + "/raw", Identity: DriftIdentity},
		Loc:       loc,
		Lookback:  3 * time.Hour,
		Seed:      7,
		Now:       c.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	return a, dir
}

func readEntries(t *testing.T, dir string) []Entry {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "overlay", "data", "activity.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var es []Entry
	if err := json.Unmarshal(data, &es); err != nil {
		t.Fatal(err)
	}
	return es
}

func TestDirectionPost(t *testing.T) {
	gh := newFakeForkGitHub()
	gh.set("/raw/kvaps-lab/cozystack-drift/HEAD/DIRECTION.md", "# Direction\n\nStretched clusters that survive a lost zone.")
	gh.set("/raw/kvaps-lab/cozystack-drift/HEAD/EVOLUTION.md", "## v1.7.0-kvaps.2\nendpoint selection by /readyz")
	gh.set("/repos/kvaps-lab/cozystack-drift/releases/latest", `{"tag_name":"v1.7.0-kvaps.2","name":"endpoint selection","body":"Picks a live apiserver.","published_at":"2026-11-28T12:00:00Z","author":{"login":"tym83"}}`)
	srv := httptest.NewServer(gh)
	defer srv.Close()
	llm, _ := fakeLLM(t, false)
	c := &clock{t: time.Date(2026, 11, 29, 17, 30, 0, 0, time.UTC)}
	w := &dirWriter{}
	a, dir := newForkAgent(t, llm.URL, srv.URL, c, w)

	if err := a.Once(context.Background(), []string{"direction"}); err != nil {
		t.Fatal(err)
	}
	ru, err := os.ReadFile(filepath.Join(dir, "overlay", "content", "blog", "2026-11-29-fork-direction-cozystack-drift.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`title: "Куда я веду форк Cozystack"`, "slug: 2026-11-29-fork-direction-cozystack-drift", "doc_kind: direction", "generated: true", "кворум etcd"} {
		if !strings.Contains(string(ru), want) {
			t.Errorf("Russian post lacks %q:\n%s", want, ru)
		}
	}
	en, err := os.ReadFile(filepath.Join(dir, "overlay", "content", "blog", "2026-11-29-fork-direction-cozystack-drift.en.md"))
	if err != nil || !strings.Contains(string(en), `title: "Where I'm taking the Cozystack fork"`) {
		t.Fatalf("English post = %s (%v)", en, err)
	}
	// aeman-drift has no DIRECTION.md yet: skipped quietly, no page.
	if _, err := os.Stat(filepath.Join(dir, "overlay", "content", "blog", "2026-11-29-fork-direction-aeman-drift.md")); err == nil {
		t.Fatal("post without DIRECTION.md")
	}
	es := readEntries(t, dir)
	if len(es) != 2 {
		t.Fatalf("entries = %+v", es)
	}
	if e := es[0]; e.Channel != "#articles" || e.Milestone != "article" || e.Link != "/blog/2026-11-29-fork-direction-cozystack-drift/" {
		t.Errorf("post entry = %+v", e)
	}
	if e := es[1]; e.Channel != "#general" || e.Link != es[0].Link || e.Where != "kvaps-lab/cozystack-drift" ||
		!strings.HasPrefix(e.What, "Написал, куда веду форк Cozystack: ") || !strings.HasPrefix(e.WhatEN, "Wrote down where I'm taking the Cozystack fork: ") {
		t.Errorf("general entry = %+v", e)
	}
	for _, e := range es {
		for _, bad := range []string{"апстрим", "upstream", "CNCF", "одобрен", "approv"} {
			if strings.Contains(e.What+e.WhatEN, bad) {
				t.Errorf("entry mentions %q: %s", bad, e.What)
			}
		}
	}

	// Next week, nothing changed in the fork: conditional requests, no post.
	calls := w.calls
	c.t = c.t.Add(7 * 24 * time.Hour)
	if err := a.Once(context.Background(), []string{"direction"}); err != nil {
		t.Fatal(err)
	}
	if w.calls != calls || len(readEntries(t, dir)) != 2 {
		t.Fatal("posted again without anything new")
	}
	if gh.notMod["/raw/kvaps-lab/cozystack-drift/HEAD/DIRECTION.md"] != 1 || gh.notMod["/repos/kvaps-lab/cozystack-drift/releases/latest"] != 1 {
		t.Fatalf("not conditional: 304s = %v", gh.notMod)
	}
}

func TestDirectionSkipsWithoutWriter(t *testing.T) {
	gh := newFakeForkGitHub()
	gh.set("/raw/kvaps-lab/cozystack-drift/HEAD/DIRECTION.md", "Stretched clusters.")
	srv := httptest.NewServer(gh)
	defer srv.Close()
	llm, calls := fakeLLM(t, false)
	c := &clock{t: time.Date(2026, 11, 29, 18, 0, 0, 0, time.UTC)}
	a, dir := newForkAgent(t, llm.URL, srv.URL, c, nil)
	if err := a.doDirection(context.Background(), "kvaps-lab/cozystack-drift"); !errors.Is(err, errSkipped) {
		t.Fatalf("no writer: err = %v", err)
	}
	if calls.Load() != 0 || gh.hits["/raw/kvaps-lab/cozystack-drift/HEAD/DIRECTION.md"] != 0 || readEntries(t, dir) != nil {
		t.Fatal("no writer must mean no requests and no post (the local model never writes it)")
	}
	b, _ := newForkAgent(t, llm.URL, srv.URL, c, &dirWriter{ready: ErrWriterNotReady})
	if err := b.doDirection(context.Background(), "kvaps-lab/cozystack-drift"); !errors.Is(err, errSkipped) {
		t.Fatalf("writer not logged in: err = %v", err)
	}
	q, _ := newForkAgent(t, llm.URL, srv.URL, c, &dirWriter{ready: ErrQuota})
	if err := q.doDirection(context.Background(), "kvaps-lab/cozystack-drift"); !errors.Is(err, ErrQuota) {
		t.Fatalf("quota: err = %v", err)
	}
}

func TestReleaseSchedulesDirection(t *testing.T) {
	gh := newFakeForkGitHub()
	gh.set("/raw/kvaps-lab/aeman-drift/HEAD/DIRECTION.md", "A plan that is short and honest.")
	srv := httptest.NewServer(gh)
	defer srv.Close()
	llm, _ := fakeLLM(t, false)
	c := &clock{t: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
	a, dir := newForkAgent(t, llm.URL, srv.URL, c, &dirWriter{})
	rel := GHEvent{Repo: "kvaps-lab/aeman-drift", Kind: "release", Tag: "v0.9.0-kvaps.3", Time: c.t}
	a.scheduleDirections([]GHEvent{rel, {Repo: "kvaps-lab/go-rewrite", Kind: "release", Time: c.t}})
	at, ok := a.st.DirectionDue["kvaps-lab/aeman-drift"]
	if !ok || len(a.st.DirectionDue) != 1 {
		t.Fatalf("due = %v", a.st.DirectionDue)
	}
	if d := at.Sub(c.t); d < directionDelayMin || d > directionDelayMax {
		t.Fatalf("post planned %v after the release", d)
	}
	a.runDueDirections(context.Background())
	if readEntries(t, dir) != nil {
		t.Fatal("posted before the delay")
	}
	c.t = at
	a.runDueDirections(context.Background())
	if len(a.st.DirectionDue) != 0 {
		t.Fatal("due post not cleared")
	}
	es := readEntries(t, dir)
	if len(es) != 2 || !strings.Contains(es[1].What, "форк aeman") {
		t.Fatalf("entries = %+v", es)
	}
}

func TestGitHubReleaseOfForkIsForkCategory(t *testing.T) {
	llm, _ := fakeLLM(t, false)
	gh := newFakeForkGitHub()
	srv := httptest.NewServer(gh)
	defer srv.Close()
	c := &clock{t: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
	a, _ := newForkAgent(t, llm.URL, srv.URL, c, nil)
	e, err := a.githubEntry(context.Background(), group{repo: "kvaps-lab/aeman-drift", events: []GHEvent{
		{Repo: "kvaps-lab/aeman-drift", Kind: "release", Tag: "v0.9.0-kvaps.3", Title: "WIP limit", Body: "The plan refuses a fifth task.", Time: c.t},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if e.Channel != "#github" || e.Category != "fork" || e.Event != "release" || !strings.HasPrefix(e.What, "release v0.9.0-kvaps.3: ") {
		t.Fatalf("release entry = %+v", e)
	}
}

func TestConfusionEpisode(t *testing.T) {
	llm, _ := fakeLLM(t, false)
	c := &clock{t: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
	a, dir := newForkAgent(t, llm.URL, "http://127.0.0.1:1", c, nil)
	readState := func() map[string]any {
		t.Helper()
		if err := a.save(); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, "overlay", "data", "agent-state.json"))
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	a.setMood(Mood{Curiosity: 0.5, Focus: 0.5, Confusion: 0.55, Zeal: 0.5})
	if st := readState(); st["confused_since"] != nil || a.confusionPending() {
		t.Fatalf("episode below the threshold: %v", st)
	}
	for _, k := range []string{"mood", "open", "confused_since", "updated"} {
		if _, ok := readState()[k]; !ok {
			t.Fatalf("agent-state.json lacks %q", k)
		}
	}
	a.nudge(Mood{Confusion: 0.1}) // 0.65: crosses upwards
	since := a.st.ConfusedSince
	if since.IsZero() || !a.confusionPending() {
		t.Fatal("crossing 0.6 did not start an episode")
	}
	if st := readState(); st["confused_since"] != since.In(a.cfg.Loc).Format(time.RFC3339) {
		t.Fatalf("confused_since = %v", st["confused_since"])
	}
	// «Запутался…» goes out once per episode, and does not end it.
	if err := a.doAeman(context.Background()); err != nil {
		t.Fatal(err)
	}
	a.st.ConfusionPosted = true
	if a.st.Mood.Confusion < ConfusedHigh || a.confusionPending() {
		t.Fatalf("after the post: confusion %v, pending %v", a.st.Mood.Confusion, a.confusionPending())
	}
	// «Запутался…» is chatter about the work, not work: never an open item.
	if open := readState()["open"].([]any); len(open) != 0 {
		t.Fatalf("open = %v", open)
	}
	c.t = c.t.Add(time.Hour)
	a.setMood(Mood{Curiosity: 0.5, Focus: 0.5, Confusion: 0.45, Zeal: 0.5}) // between the thresholds
	if !a.st.ConfusedSince.Equal(since) {
		t.Fatal("episode ended above 0.4")
	}
	a.setMood(Mood{Curiosity: 0.5, Focus: 0.5, Confusion: 0.35, Zeal: 0.5})
	if !a.st.ConfusedSince.IsZero() || a.st.ConfusionPosted {
		t.Fatal("falling below 0.4 did not end the episode")
	}
	if st := readState(); st["confused_since"] != nil {
		t.Fatalf("confused_since kept: %v", st["confused_since"])
	}
}

func TestPrioritiesUpdatePostsToAeman(t *testing.T) {
	gh := newFakeForkGitHub()
	gh.set("/raw/kvaps-lab/aeman-drift/HEAD/PRIORITIES.md", "# Priorities\n\n1. **QuorumReachable** epic in the fork\n2. Patroni port\n3. [The site](https://x)\n4. Thesis\n")
	srv := httptest.NewServer(gh)
	defer srv.Close()
	llm, _ := fakeLLM(t, false)
	c := &clock{t: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
	a, dir := newForkAgent(t, llm.URL, srv.URL, c, nil)

	// A confusion episode with «запутался…» out.
	a.setMood(Mood{Curiosity: 0.5, Focus: 0.5, Confusion: 0.7, Zeal: 0.5})
	if err := a.doAeman(context.Background()); err != nil {
		t.Fatal(err)
	}
	commit := GHEvent{Repo: "kvaps-lab/aeman-drift", Kind: "commit", SHA: "abc1234", Title: "feat(plan): order the plan by impact and priorities", Time: c.t}
	if err := a.checkPriorities(context.Background(), []GHEvent{commit}); err != nil {
		t.Fatal(err)
	}
	es := readEntries(t, dir)
	if len(es) != 2 {
		t.Fatalf("entries = %+v", es)
	}
	if es[0].Result != "done" {
		t.Errorf("«запутался» not resolved: %+v", es[0])
	}
	e := es[1]
	if e.Channel != "#aeman" || e.Where != "kvaps-lab/aeman-drift" ||
		!strings.HasPrefix(e.What, "Доработал aeman: ") ||
		!strings.HasSuffix(e.What, "Теперь порядок такой: 1) QuorumReachable epic in the fork 2) Patroni port 3) The site") ||
		!strings.HasSuffix(e.WhatEN, "Now the order is: 1) QuorumReachable epic in the fork 2) Patroni port 3) The site") {
		t.Fatalf("priorities entry = %+v", e)
	}
	if a.st.Mood.Confusion >= ConfusedLow || !a.st.ConfusedSince.IsZero() {
		t.Fatalf("confusion %v after the update, episode %v", a.st.Mood.Confusion, a.st.ConfusedSince)
	}

	// Same file, an unrelated commit: nothing new.
	other := GHEvent{Repo: "kvaps-lab/aeman-drift", Kind: "commit", Title: "docs: typo", Time: c.t}
	if err := a.checkPriorities(context.Background(), []GHEvent{other}); err != nil {
		t.Fatal(err)
	}
	if n := len(readEntries(t, dir)); n != 2 {
		t.Fatalf("posted again: %d entries", n)
	}
	// PRIORITIES.md changes without a priorities commit: posted too.
	gh.set("/raw/kvaps-lab/aeman-drift/HEAD/PRIORITIES.md", "- Patroni port\n- QuorumReachable\n")
	if err := a.checkPriorities(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	es = readEntries(t, dir)
	if len(es) != 3 || !strings.HasSuffix(es[2].What, "Теперь порядок такой: 1) Patroni port 2) QuorumReachable") {
		t.Fatalf("entries after the file change = %+v", es[len(es)-1])
	}
}

func TestPrioritiesIgnoresOtherRepos(t *testing.T) {
	llm, calls := fakeLLM(t, false)
	c := &clock{t: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
	a, _ := newTestAgent(t, llm.URL, "http://127.0.0.1:1", c.t) // watches only cozystack-drift
	ev := GHEvent{Repo: "kvaps-lab/cozystack-drift", Kind: "commit", Title: "reorder priorities", Time: c.t}
	if err := a.checkPriorities(context.Background(), []GHEvent{ev}); err != nil || calls.Load() != 0 {
		t.Fatalf("unwatched aeman: err %v, model calls %d", err, calls.Load())
	}
}

func TestParsePriorities(t *testing.T) {
	cases := map[string][]string{
		"1. A\n2) B.\n3. C\n4. D":          {"A", "B", "C"},
		"- [x] `one`\n* two\n":             {"one", "two"},
		"intro\n- bullet\n1. first\n":      {"first"},
		"no list here":                     nil,
		"1. [link](https://example.com) x": {"link x"},
		"1. Запутался в приоритетах: WIP. Пойду доработаю aeman.\n2. Добавить тёмную тему. А какой у этого бизнес-импакт?\n3. Patroni port\n": {"Patroni port"},
	}
	for in, want := range cases {
		if got := parsePriorities(in); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("parsePriorities(%q) = %q, want %q", in, got, want)
		}
	}
}

// Open items are real work: in-progress work entries of the last 72 h and
// the latest commit of every repo active in the last 48 h, deduplicated,
// at most eight; chatter, confusion, ideas and #aeman never.
func TestOpenItemsAreRealWork(t *testing.T) {
	llm, _ := fakeLLM(t, false)
	c := &clock{t: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
	a, _ := newForkAgent(t, llm.URL, "http://127.0.0.1:1", c, nil)
	add := func(ago time.Duration, channel, category, what, where string) {
		e := a.newEntry(1, c.t.Add(-ago))
		e.Channel, e.Category, e.What, e.Where, e.Result = channel, category, what, where, "in-progress"
		if err := a.appendEntries(e); err != nil {
			t.Fatal(err)
		}
	}
	add(time.Hour, "#general", "process", "Добавить тёмную тему к странице логов. А какой у этого бизнес-импакт?", "")
	add(time.Hour, "#aeman", "aeman", "Запутался в приоритетах: WIP. Пойду доработаю aeman.", "kvaps-lab/aeman-drift")
	add(time.Hour, "#ideas", "idea", "Идея для стартапа", "")
	add(2*time.Hour, "#github", "fork", "PR #7 открыт: порт Patroni", "kvaps-lab/cozystack-drift")
	add(3*time.Hour, "#github", "fork", "PR #7  открыт: порт patroni.", "kvaps-lab/cozystack-drift") // duplicate
	add(4*time.Hour, "#lab", "rewrite", "Переписываю patroni на Go", "kvaps-lab/patroni-go")
	add(5*time.Hour, "#incidents", "incident", "Разбираю падение etcd", "")
	add(80*time.Hour, "#articles", "article", "Старая статья", "")
	a.st.GitHub.Recent = []GHEvent{
		{Repo: "kvaps-lab/aeman-drift", Kind: "commit", Title: "docs: cycle 3 diary", Time: c.t.Add(-20 * time.Hour)},
		{Repo: "kvaps-lab/aeman-drift", Kind: "commit", Title: "feat(boardservice): a write door for a person's wip limit", Time: c.t.Add(-90 * time.Minute)},
		{Repo: "kvaps-lab/aeman-drift", Kind: "commit", Title: "feat(mcpserver): set_wip tool", Time: c.t.Add(-90 * time.Minute)},
		{Repo: "kvaps-lab/cozystack-drift", Kind: "commit", Title: "fix: old", Time: c.t.Add(-50 * time.Hour)},
		{Repo: "kvaps-lab/aeman-drift", Kind: "release", Tag: "kvaps-v0.1.0", Title: "kvaps-v0.1.0", Time: c.t.Add(-time.Hour)},
	}
	var got []string
	for _, it := range a.openItems() {
		got = append(got, it.Title+" @"+it.Where)
	}
	want := []string{
		"Продолжить: a write door for a person's wip limit @kvaps-lab/aeman-drift",
		"PR #7 открыт: порт Patroni @kvaps-lab/cozystack-drift",
		"Переписываю patroni на Go @kvaps-lab/patroni-go",
		"Разбираю падение etcd @",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("open items:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

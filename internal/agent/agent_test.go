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
	"sync/atomic"
	"testing"
	"time"

	"github.com/tym83/kaas/internal/agent/topics"
)

const fakeIdeaRU = `TITLE: Отладчик сети для KubeVirt
SLUG: kubevirt-net-debugger
ONELINER: Инструмент, который показывает путь пакета от виртуалки до сервиса.
TAGS: kubevirt, networking, debugging
---
## Проблема
%[1]s
## Почему сейчас
%[1]s
## Почему это круто
%[1]s
## Как сделать
%[1]s
## Кто уже пробовал
%[1]s
## Первые клиенты
%[1]s
## Что убьёт идею
%[1]s`

const fakeIdeaEN = `TITLE: A network debugger for KubeVirt
SLUG: kubevirt-net-debugger
ONELINER: A tool that shows the packet path from a VM to a service.
TAGS: kubevirt, networking, debugging
---
## Problem
%[1]s
## Why now
%[1]s
## Why it’s cool
%[1]s
## How to build it
%[1]s
## Who has tried it
%[1]s
## First customers
%[1]s
## What kills it
%[1]s`

// fakeLLM answers by looking at the prompt.
func fakeLLM(t *testing.T, busyFirst bool) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls, slotsCalls atomic.Int32
	ru := strings.Repeat("Пакет теряется где-то между виртуалкой и сервисом, и никто не знает где. ", 4)
	en := strings.Repeat("The packet gets lost somewhere between the VM and the service, and nobody knows where. ", 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slots" {
			n := slotsCalls.Add(1)
			_, _ = w.Write([]byte(`[{"id":0,"is_processing":` + map[bool]string{true: "true", false: "false"}[busyFirst && n == 1] + `}]`))
			return
		}
		calls.Add(1)
		var req struct {
			Messages []map[string]string `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		user := req.Messages[1]["content"]
		var out string
		switch {
		case strings.Contains(user, "Translate this startup idea"):
			out = strings.ReplaceAll(fakeIdeaEN, "%[1]s", en)
		case strings.Contains(user, "Придумай одну новую идею"):
			out = strings.ReplaceAll(fakeIdeaRU, "%[1]s", ru)
		case strings.Contains(user, "Translate this report"):
			out = "**Done.** Went through the forks.\n- **Forks.** Two commits in cozystack-drift.\n- **Working on.** The idea.\n- **Blockers.** None."
		case strings.Contains(user, "отчёт"):
			out = "- **Сделал.** Разобрал форки.\n- **Форки.** Два коммита в cozystack-drift.\n- **Делаю.** Идею.\n- **Мешает.** Ничего."
		default:
			out = "<|channel|>analysis<|message|>think<|end|><|start|>assistant<|channel|>final<|message|>RU: форк научился новому, и это по сути правильно.\nEN: the fork learned something new, and that is basically right."
		}
		resp := map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": out}, "finish_reason": "stop"}}}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func newTestAgent(t *testing.T, llmURL, ghURL string, now time.Time) (*Agent, string) {
	t.Helper()
	dir := t.TempDir()
	loc, _ := time.LoadLocation("Europe/Prague")
	a, err := New(Config{
		Overlay:   filepath.Join(dir, "overlay"),
		StatePath: filepath.Join(dir, "state.json"),
		SiteSrc:   filepath.Join(dir, "site"),
		Repos:     []string{"kvaps-lab/cozystack-drift"},
		LLM:       &LLM{BaseURL: llmURL + "/v1", Sleep: func(context.Context, time.Duration) error { return nil }},
		GitHub:    &GitHub{BaseURL: ghURL, Identity: DriftIdentity},
		Loc:       loc,
		Lookback:  3 * time.Hour,
		Seed:      42,
		Now:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	return a, dir
}

func TestOnceWritesOverlay(t *testing.T) {
	now := time.Date(2026, 11, 30, 10, 5, 0, 0, time.UTC)
	llm, _ := fakeLLM(t, true)
	gh := &fakeGitHub{full: map[string]int{}, pulls: "[]", releases: "[]"}
	gh.commits = "[" + commitJSON("cccccccccccc", "fix(postgres): keep the image", now.Add(-time.Hour), 1) + "," +
		commitJSON("dddddddddddd", "fix(postgres): check the locale", now.Add(-50*time.Minute), 1) + "]"
	ghSrv := httptest.NewServer(gh)
	defer ghSrv.Close()

	a, dir := newTestAgent(t, llm.URL, ghSrv.URL, now)
	if err := a.Once(context.Background(), []string{"github", "idea", "daily", "chatter", "bizimpact", "aeman"}); err != nil {
		t.Fatal(err)
	}
	ov := filepath.Join(dir, "overlay")
	var entries []Entry
	data, err := os.ReadFile(filepath.Join(ov, "data", "activity.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &entries); err != nil {
		t.Fatal(err)
	}
	channels := []string{}
	for _, e := range entries {
		channels = append(channels, e.Channel)
		if e.Seed == 0 || !e.Generated || e.What == "" || e.WhatEN == "" {
			t.Errorf("incomplete entry %+v", e)
		}
	}
	if strings.Join(channels, " ") != "#github #ideas #reports #general #general #aeman" {
		t.Fatalf("channels = %v", channels)
	}
	if e := entries[0]; e.Event != "commit" || e.SHA != "ddddddd" || !strings.HasPrefix(e.What, "commit ddddddd и ещё 1: ") {
		t.Errorf("github entry = %+v", e)
	}
	if e := entries[1]; e.Milestone != "idea" || e.Link != "/ideas/kubevirt-net-debugger/" {
		t.Errorf("idea entry = %+v", e)
	}
	if !strings.Contains(entries[4].What, "бизнес-импакт") || !strings.HasPrefix(entries[5].What, "Запутался в приоритетах: ") {
		t.Errorf("biz/aeman entries = %q / %q", entries[4].What, entries[5].What)
	}

	idea, err := os.ReadFile(filepath.Join(ov, "content", "ideas", "2026-11-30-kubevirt-net-debugger.en.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"generated: true", "slug: kubevirt-net-debugger", "## Why it's cool", "## Who has tried\n"} {
		if !strings.Contains(string(idea), want) {
			t.Errorf("English idea lacks %q", want)
		}
	}
	report, err := os.ReadFile(filepath.Join(ov, "content", "reports", "2026-11-30-daily.en.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(report), "doc_kind: daily") || !strings.Contains(string(report), "- **Done.**") ||
		!strings.Contains(string(report), "- **Links.** [A network debugger for KubeVirt](/en/ideas/kubevirt-net-debugger/).") {
		t.Errorf("report = %s", report)
	}
	var st Status
	data, _ = os.ReadFile(filepath.Join(ov, "data", "status.json"))
	if err := json.Unmarshal(data, &st); err != nil || st.Status == "" || st.StatusEN == "" {
		t.Fatalf("status = %s (%v)", data, err)
	}

	// The state survives a restart with the same seed and RNG position.
	restored, err := New(Config{
		Overlay: ov, StatePath: filepath.Join(dir, "state.json"), LLM: a.cfg.LLM, GitHub: a.cfg.GitHub, Now: a.cfg.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if restored.st.Seed != 42 || restored.st.SeqDay != "2026-11-30" || len(restored.st.GitHub.Recent) != 2 {
		t.Fatalf("restored state = seed %d day %s recent %d", restored.st.Seed, restored.st.SeqDay, len(restored.st.GitHub.Recent))
	}
	s1, _ := restored.actionSeed()
	s2, _ := a.actionSeed()
	if s1 != s2 {
		t.Fatalf("rng not restored: %d vs %d", s1, s2)
	}
}

func TestIdeaDuplicateIsRejected(t *testing.T) {
	now := time.Date(2026, 11, 30, 9, 30, 0, 0, time.UTC)
	llm, calls := fakeLLM(t, false)
	a, dir := newTestAgent(t, llm.URL, "http://127.0.0.1:1", now)
	write := filepath.Join(dir, "site", "content", "ideas", "2026-11-01-x.md")
	if err := os.MkdirAll(filepath.Dir(write), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(write, []byte("---\ntitle: \"Отладчик сети для KubeVirt\"\nslug: other\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.doIdea(context.Background()); err == nil {
		t.Fatal("duplicate idea published")
	}
	if got := calls.Load(); got != maxAttempts {
		t.Fatalf("model calls = %d, want %d", got, maxAttempts)
	}
}

func TestTopics(t *testing.T) {
	ts, err := topics.All()
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) < 15 {
		t.Fatalf("%d topics, want at least 15", len(ts))
	}
	seen := map[string]bool{}
	for _, tp := range ts {
		if seen[tp.Slug] || !reSlug.MatchString(tp.Slug) || tp.TitleRU == "" || tp.TitleEN == "" || tp.Notes == "" || len(tp.Tags) == 0 {
			t.Errorf("bad topic %+v", tp)
		}
		seen[tp.Slug] = true
		if len(tp.Sources) == 0 {
			t.Errorf("topic %s has no sources", tp.ID)
		}
		for _, s := range tp.Sources {
			if !strings.HasPrefix(s, "https://") {
				t.Errorf("topic %s: source %q", tp.ID, s)
			}
		}
	}
}

func TestLLMBacksOffWhileBusy(t *testing.T) {
	var slots atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slots" {
			slots.Add(1)
			_, _ = w.Write([]byte(`[{"is_processing":true},{"is_processing":false}]`))
			return
		}
		t.Error("completion sent while busy")
	}))
	defer srv.Close()
	var slept time.Duration
	c := &LLM{BaseURL: srv.URL, MaxWait: 3 * time.Minute, Sleep: func(_ context.Context, d time.Duration) error { slept += d; return nil }}
	if _, err := c.Complete(context.Background(), "s", "u", 0.7, 10); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v, want ErrBusy", err)
	}
	if slept < 3*time.Minute || slots.Load() < 3 {
		t.Fatalf("slept %v over %d checks", slept, slots.Load())
	}
}

func TestBlogOffByDefault(t *testing.T) {
	llm, calls := fakeLLM(t, false)
	a, _ := newTestAgent(t, llm.URL, "http://127.0.0.1:1", time.Date(2026, 11, 30, 21, 0, 0, 0, time.UTC))
	if a.blogEligible() || Weights(a.st.Mood, a.blogEligible())[RoutineBlog] != 0 {
		t.Fatal("blog eligible while off")
	}
	if err := a.runRoutine(context.Background(), RoutineBlog); err == nil || calls.Load() != 0 {
		t.Fatalf("blog ran while off: err=%v calls=%d", err, calls.Load())
	}
	a.cfg.Blog = true
	if a.blogEligible() {
		t.Fatal("blog eligible without a writer model")
	}
	a.cfg.Writer = a.cfg.LLM
	if !a.blogEligible() {
		t.Fatal("blog not eligible when on with a writer")
	}
}

// A restart after the anchor time runs today's report at once; a report
// marked done whose page is missing runs once more, and only once.
func TestRunDueAnchorsCatchUp(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Prague")
	llm, calls := fakeLLM(t, false)
	c := &clock{t: time.Date(2026, 11, 30, 9, 30, 0, 0, loc)}
	a, dir := newForkAgent(t, llm.URL, "http://127.0.0.1:1", c, nil)
	ov := filepath.Join(dir, "overlay", "content")
	if err := os.MkdirAll(filepath.Join(ov, "ideas"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ov, "ideas", "2026-11-30-x.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.st.Done = map[string]string{"idea": "2026-11-30", "daily": "2026-11-28", "weekly": "2026-W48", "direction": "2026-W48"}
	report := filepath.Join(ov, "reports", "2026-11-30-daily.md")

	// Before today's anchor time nothing runs, and yesterday is not backfilled.
	a.runDueAnchors(context.Background())
	if calls.Load() != 0 || a.st.Done["daily"] != "2026-11-28" {
		t.Fatalf("ran before the anchor time: %d calls, done %v", calls.Load(), a.st.Done)
	}
	// Restarted at noon, past the ~10:00 anchor: the report runs now.
	c.t = time.Date(2026, 11, 30, 12, 0, 0, 0, loc)
	a.runDueAnchors(context.Background())
	if _, err := os.Stat(report); err != nil || a.st.Done["daily"] != "2026-11-30" {
		t.Fatalf("daily not caught up: %v, done %v", err, a.st.Done)
	}
	// Done but the page is gone: one more run.
	if err := os.Remove(report); err != nil {
		t.Fatal(err)
	}
	a.runDueAnchors(context.Background())
	if _, err := os.Stat(report); err != nil || a.st.CatchUp["daily"] != "2026-11-30" {
		t.Fatalf("missing daily not rewritten: %v, catch-up %v", err, a.st.CatchUp)
	}
	// ...and only one.
	if err := os.Remove(report); err != nil {
		t.Fatal(err)
	}
	n := calls.Load()
	a.runDueAnchors(context.Background())
	if calls.Load() != n {
		t.Fatal("catch-up ran twice in one day")
	}
}

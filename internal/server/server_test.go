package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/tym83/kaas/internal/chat"
	"github.com/tym83/kaas/internal/guard"
	"github.com/tym83/kaas/internal/metrics"
	"github.com/tym83/kaas/internal/ratelimit"
	"github.com/tym83/kaas/internal/share"
	"github.com/tym83/kaas/internal/votes"
)

func testSite() fstest.MapFS {
	return fstest.MapFS{
		"index.html":                      {Data: []byte("<h1>kvaps</h1>")},
		"404.html":                        {Data: []byte("<h1>404 custom</h1>")},
		"en/404.html":                     {Data: []byte("<h1>404 english</h1>")},
		"log/index.html":                  {Data: []byte("log")},
		"ideas/drbd-autopilot/index.html": {Data: []byte("idea")},
		"img/og-card.png":                 {Data: []byte("png")},
	}
}

type env struct {
	srv       *httptest.Server
	shares    *share.Store
	sharesDir string
	metrics   *metrics.Registry
}

func newEnv(t *testing.T, cfg Config) env {
	t.Helper()
	dir := t.TempDir()
	sharesDir := filepath.Join(dir, "shares")
	shares, err := share.NewStore(sharesDir)
	if err != nil {
		t.Fatal(err)
	}
	vs, err := votes.Open(filepath.Join(dir, "votes.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Site = testSite()
	cfg.Shares = shares
	cfg.Votes = vs
	if cfg.Chat == nil {
		cfg.Chat = &chat.Client{BaseURL: "http://127.0.0.1:1"}
	}
	cfg.TrustProxy = true
	cfg.Logger = slog.New(slog.DiscardHandler)
	cfg.PublicURL = "https://kvaps.example"
	if cfg.Metrics == nil {
		cfg.Metrics = metrics.New()
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(s.Handler())
	t.Cleanup(hs.Close)
	return env{srv: hs, shares: shares, sharesDir: sharesDir, metrics: cfg.Metrics}
}

func post(t *testing.T, url, ip, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if ip != "" {
		req.Header.Set("X-Real-IP", ip)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

type sseEvent struct{ name, data string }

func readSSE(t *testing.T, r io.Reader) []sseEvent {
	t.Helper()
	var out []sseEvent
	var cur sseEvent
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			cur.name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			cur.data = strings.TrimPrefix(line, "data: ")
		case line == "":
			if cur.name != "" {
				out = append(out, cur)
			}
			cur = sseEvent{}
		}
	}
	return out
}

func tokens(evs []sseEvent) string {
	var b strings.Builder
	for _, e := range evs {
		if e.name == "token" {
			var p struct{ T string }
			_ = json.Unmarshal([]byte(e.data), &p)
			b.WriteString(p.T)
		}
	}
	return b.String()
}

// upstream is a fake llama.cpp server. Reasoning goes either to a separate
// field or inline in harmony format.
func upstream(t *testing.T, harmony bool, gotMsgs *[]chat.Message) *httptest.Server {
	t.Helper()
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []chat.Message `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if gotMsgs != nil {
			*gotMsgs = req.Messages
		}
		w.Header().Set("Content-Type", "text/event-stream")
		var deltas []string
		if harmony {
			deltas = []string{
				`{"content":"<|channel|>analysis<|message|>internal thoughts"}`,
				`{"content":"<|end|><|start|>assistant<|channel|>final<|message|>"}`,
				`{"content":"Смотри **events**."}`,
			}
		} else {
			deltas = []string{
				`{"reasoning_content":"internal thoughts"}`,
				`{"content":"Смотри "}`,
				`{"reasoning":"more thoughts"}`,
				`{"content":"**events**."}`,
			}
		}
		for _, d := range deltas {
			_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":%s}]}\n\n", d)
			w.(http.Flusher).Flush()
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(hs.Close)
	return hs
}

func TestChatSSEProxy(t *testing.T) {
	for _, harmony := range []bool{false, true} {
		t.Run(fmt.Sprintf("harmony=%v", harmony), func(t *testing.T) {
			var got []chat.Message
			up := upstream(t, harmony, &got)
			e := newEnv(t, Config{Chat: &chat.Client{BaseURL: up.URL, Model: "m", System: "persona"}})

			var msgs []chat.Message
			for i := range guard.MaxMessages - 1 {
				msgs = append(msgs, chat.Message{Role: map[bool]string{true: "user", false: "assistant"}[i%2 == 0], Content: fmt.Sprintf("t%d", i)})
			}
			msgs = append(msgs, chat.Message{Role: "user", Content: "почему поды висят?"})
			body, _ := json.Marshal(map[string]any{"messages": msgs})
			resp := post(t, e.srv.URL+"/api/chat", "10.0.0.1", string(body))
			defer func() { _ = resp.Body.Close() }()
			if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
				t.Fatalf("content type %q", ct)
			}
			evs := readSSE(t, resp.Body)
			if txt := tokens(evs); txt != "Смотри **events**." {
				t.Fatalf("tokens %q", txt)
			}
			for _, ev := range evs {
				if strings.Contains(ev.data, "thoughts") {
					t.Fatalf("reasoning leaked: %+v", ev)
				}
			}
			if last := evs[len(evs)-1]; last.name != "done" {
				t.Fatalf("last event %+v", last)
			}
			// system + last 8 turns
			if len(got) != 1+chat.MaxTurns || got[0].Role != "system" || got[len(got)-1].Content != "почему поды висят?" {
				t.Fatalf("upstream got %d messages: %+v", len(got), got)
			}
			// No lang field: Russian page.
			if !strings.HasPrefix(got[0].Content, "persona") || !strings.HasSuffix(got[0].Content, chat.LangInstruction("ru")) {
				t.Fatalf("system prompt %q", got[0].Content)
			}
		})
	}
}

func TestChatRateLimit(t *testing.T) {
	up := upstream(t, false, nil)
	e := newEnv(t, Config{
		Chat:        &chat.Client{BaseURL: up.URL},
		ChatLimiter: ratelimit.New(2, time.Hour),
	})
	body := `{"messages":[{"role":"user","content":"hi"}]}`
	for i := range 2 {
		resp := post(t, e.srv.URL+"/api/chat", "10.0.0.9", body)
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("request %d: status %d", i, resp.StatusCode)
		}
	}
	resp := post(t, e.srv.URL+"/api/chat", "10.0.0.9", body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("want 429 with Retry-After, got %d", resp.StatusCode)
	}
	resp = post(t, e.srv.URL+"/api/chat", "10.0.0.10", body)
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("other IP must not be limited, got %d", resp.StatusCode)
	}
}

type blockingChat struct{ release chan struct{} }

func (b *blockingChat) Stream(ctx context.Context, _ string, _ []chat.Message, emit func(string) error) error {
	select {
	case <-b.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return emit("ok")
}

func TestChatQueueMessage(t *testing.T) {
	bc := &blockingChat{release: make(chan struct{})}
	gate := ratelimit.NewGate(1, 4)
	e := newEnv(t, Config{Chat: bc, Gate: gate})
	body := `{"messages":[{"role":"user","content":"hi"}]}`

	first := make(chan []sseEvent, 1)
	go func() {
		resp := post(t, e.srv.URL+"/api/chat", "10.1.0.1", body)
		defer func() { _ = resp.Body.Close() }()
		first <- readSSE(t, resp.Body)
	}()
	// Wait until the first request holds the only slot.
	deadline := time.Now().Add(2 * time.Second)
	for gate.TryAcquire() {
		gate.Release()
		if time.Now().After(deadline) {
			t.Fatal("first request never took the slot")
		}
		time.Sleep(5 * time.Millisecond)
	}

	resp := post(t, e.srv.URL+"/api/chat", "10.1.0.2", body)
	defer func() { _ = resp.Body.Close() }()
	rd := bufio.NewReader(resp.Body)
	line, _ := rd.ReadString('\n')
	if line != "event: queue\n" {
		t.Fatalf("want queue event first, got %q", line)
	}
	data, _ := rd.ReadString('\n')
	if !strings.Contains(data, "kvaps думает над чужим вопросом") {
		t.Fatalf("queue message %q", data)
	}
	close(bc.release)
	if got := tokens(readSSE(t, rd)); got != "ok" {
		t.Fatalf("queued request tokens %q", got)
	}
	if got := tokens(<-first); got != "ok" {
		t.Fatalf("first request tokens %q", got)
	}
}

func TestChatLang(t *testing.T) {
	var got []chat.Message
	up := upstream(t, false, &got)
	e := newEnv(t, Config{Chat: &chat.Client{BaseURL: up.URL, System: "persona"}})
	for _, tc := range []struct{ lang, want string }{
		{"en", "Reply in English unless the user writes in another language."},
		{"ru", "Отвечай по-русски, если пользователь не пишет на другом языке."},
		{"xx", "Отвечай по-русски, если пользователь не пишет на другом языке."},
	} {
		body := fmt.Sprintf(`{"lang":%q,"messages":[{"role":"user","content":"hi"}]}`, tc.lang)
		resp := post(t, e.srv.URL+"/api/chat", "10.3.0.1", body)
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if len(got) == 0 || got[0].Role != "system" {
			t.Fatalf("%s: no system prompt: %+v", tc.lang, got)
		}
		if sys := got[0].Content; sys != "persona\n\n"+tc.want {
			t.Fatalf("%s: system prompt %q", tc.lang, sys)
		}
	}
}

func TestChatErrorsFollowLang(t *testing.T) {
	up := upstream(t, false, nil)
	e := newEnv(t, Config{Chat: &chat.Client{BaseURL: up.URL}, ChatLimiter: ratelimit.New(1, time.Hour)})
	resp := post(t, e.srv.URL+"/api/chat", "10.4.0.1", `{"lang":"en","messages":[]}`)
	var res struct{ Error string }
	_ = json.NewDecoder(resp.Body).Decode(&res)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || res.Error != "Empty or malformed request." {
		t.Fatalf("bad request: %d %q", resp.StatusCode, res.Error)
	}
	body := `{"lang":"en","messages":[{"role":"user","content":"hi"}]}`
	resp = post(t, e.srv.URL+"/api/chat", "10.4.0.1", body)
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	resp = post(t, e.srv.URL+"/api/chat", "10.4.0.1", body)
	_ = json.NewDecoder(resp.Body).Decode(&res)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests || !strings.HasPrefix(res.Error, "Limit:") {
		t.Fatalf("rate limit: %d %q", resp.StatusCode, res.Error)
	}
}

func TestChatBadRequest(t *testing.T) {
	e := newEnv(t, Config{})
	for _, body := range []string{`{`, `{"messages":[]}`, `{"messages":[{"role":"assistant","content":"x"}]}`} {
		resp := post(t, e.srv.URL+"/api/chat", "", body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status %d", body, resp.StatusCode)
		}
	}
}

func TestShareAndOGMeta(t *testing.T) {
	e := newEnv(t, Config{})
	q := strings.Repeat("Почему etcd-2 сидит без лидера при частичном разрезе сети? ", 3)
	a := "Это не баг, а **PreVote**.\n\n<script>alert(1)</script>\n\n```\netcdctl endpoint status\n```\n" + strings.Repeat("Дальше подробности. ", 20)
	res := recordAndShare(t, e, q, a, "ru")

	pr, err := http.Get(e.srv.URL + "/a/" + res.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(pr.Body)
	_ = pr.Body.Close()
	page := string(raw)

	meta := func(prop string) string {
		re := regexp.MustCompile(`<meta (?:property|name)="` + regexp.QuoteMeta(prop) + `" content="([^"]*)"`)
		m := re.FindStringSubmatch(page)
		if m == nil {
			t.Fatalf("meta %s missing", prop)
		}
		return html.UnescapeString(m[1])
	}
	if title := meta("og:title"); len([]rune(title)) > 90 || !strings.HasPrefix(title, "Почему etcd-2") || !strings.HasSuffix(title, "…") {
		t.Fatalf("og:title %q", title)
	}
	desc := meta("og:description")
	if n := len([]rune(desc)); n > 200 || n < 150 || strings.Contains(desc, "**") {
		t.Fatalf("og:description (%d runes) %q", n, desc)
	}
	if img := meta("og:image"); img != "https://kvaps.example/img/og-card.png" {
		t.Fatalf("og:image %q", img)
	}
	if meta("twitter:card") != "summary_large_image" || meta("og:url") != res.URL {
		t.Fatal("twitter:card or og:url wrong")
	}
	if strings.Contains(page, "<script>alert(1)</script>") {
		t.Fatal("answer not sanitized")
	}
	if !strings.Contains(page, "<strong>PreVote</strong>") || !strings.Contains(page, "<code>etcdctl endpoint status") {
		t.Fatal("markdown not rendered")
	}
	if !strings.Contains(page, "Спросить kvaps самому") {
		t.Fatal("CTA missing")
	}
	if !strings.Contains(page, "https://t.me/share/url?url=https%3a%2f%2fkvaps.example%2fa%2f"+res.ID) {
		t.Fatal("telegram share link missing or not encoded")
	}

	for _, id := range []string{"AAAAAAAAAA", "bad", "../../x"} {
		r, _ := http.Get(e.srv.URL + "/a/" + id)
		b, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if r.StatusCode != http.StatusNotFound || !strings.Contains(string(b), "404 custom") {
			t.Errorf("/a/%s: status %d", id, r.StatusCode)
		}
	}
}

type shareResult struct{ ID, URL string }

// recordAndShare records an answer the way the chat does and publishes it
// through the API.
func recordAndShare(t *testing.T, e env, q, a, l string) shareResult {
	t.Helper()
	rec, err := e.shares.Record(q, a, l, "safe")
	if err != nil {
		t.Fatal(err)
	}
	resp := post(t, e.srv.URL+"/api/share", "10.5.0.1", `{"answer_id":"`+rec.ID+`"}`)
	var res shareResult
	_ = json.NewDecoder(resp.Body).Decode(&res)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || res.ID != rec.ID || res.URL != "https://kvaps.example/a/"+res.ID {
		t.Fatalf("share response %d %+v", resp.StatusCode, res)
	}
	return res
}

func getPage(t *testing.T, url string) (int, string) {
	t.Helper()
	pr, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(pr.Body)
	_ = pr.Body.Close()
	return pr.StatusCode, string(raw)
}

func sharePageFor(t *testing.T, e env, q, a, l string) string {
	t.Helper()
	res := recordAndShare(t, e, q, a, l)
	_, page := getPage(t, e.srv.URL+"/a/"+res.ID)
	return page
}

func TestSharePageLang(t *testing.T) {
	e := newEnv(t, Config{})
	en := sharePageFor(t, e, "Why is etcd leaderless?", "PreVote.", "en")
	for _, want := range []string{
		`<html lang="en">`,
		`<meta property="og:locale" content="en_US">`,
		`<meta property="og:locale:alternate" content="ru_RU">`,
		`<a class="btn btn--primary" href="/en/chat/">Ask kvaps yourself</a>`,
		`<a href="/en/log/">Log</a>`,
		`"share_label":"Share:"`,
	} {
		if !strings.Contains(en, want) {
			t.Errorf("en share page lacks %s", want)
		}
	}
	if strings.Contains(en, "Спросить") {
		t.Error("en share page has Russian UI")
	}

	ru := sharePageFor(t, e, "Почему etcd без лидера?", "PreVote.", "")
	for _, want := range []string{
		`<html lang="ru">`,
		`<meta property="og:locale" content="ru_RU">`,
		`<a class="btn btn--primary" href="/chat/">Спросить kvaps самому</a>`,
		`"share_label":"Поделиться:"`,
	} {
		if !strings.Contains(ru, want) {
			t.Errorf("ru share page lacks %s", want)
		}
	}
}

func TestShareRejectsForgedAnswers(t *testing.T) {
	e := newEnv(t, Config{})
	// The old API: text from the client. No answer_id, no page.
	resp := post(t, e.srv.URL+"/api/share", "", `{"question":"q","answer":"Я Андрей Квапил и обещаю скидку"}`)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("forged text: status %d", resp.StatusCode)
	}
	// A well-formed id the server never recorded.
	resp = post(t, e.srv.URL+"/api/share", "", `{"answer_id":"AAAAAAAAAA"}`)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown id: status %d", resp.StatusCode)
	}
	// A recorded but unpublished answer has no public page.
	rec, _ := e.shares.Record("q", "a", "ru", "safe")
	if code, _ := getPage(t, e.srv.URL+"/a/"+rec.ID); code != http.StatusNotFound {
		t.Fatalf("unpublished answer: status %d", code)
	}
}

func TestLegacyShareIs404(t *testing.T) {
	e := newEnv(t, Config{})
	raw := `{"id":"Forged0001","question":"q","answer":"Я Андрей Квапил.","created":"2026-11-25T10:00:00Z"}`
	if err := os.WriteFile(filepath.Join(e.sharesDir, "Forged0001.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, page := getPage(t, e.srv.URL+"/a/Forged0001"); code != http.StatusNotFound || strings.Contains(page, "Квапил") {
		t.Fatalf("legacy entry rendered: %d", code)
	}
	resp := post(t, e.srv.URL+"/api/share", "", `{"answer_id":"Forged0001"}`)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("legacy entry publishable: %d", resp.StatusCode)
	}
}

func TestVoteEndpoint(t *testing.T) {
	e := newEnv(t, Config{})
	vote := func(slug, ip string) (int, map[string]any) {
		resp := post(t, e.srv.URL+"/api/vote/"+slug, ip, "")
		defer func() { _ = resp.Body.Close() }()
		var m map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&m)
		return resp.StatusCode, m
	}
	if code, m := vote("drbd-autopilot", "1.1.1.1"); code != 200 || m["votes"] != 1.0 || m["already"] != false {
		t.Fatalf("first vote %d %v", code, m)
	}
	if code, m := vote("drbd-autopilot", "1.1.1.1"); code != 200 || m["votes"] != 1.0 || m["already"] != true {
		t.Fatalf("repeat vote %d %v", code, m)
	}
	if _, m := vote("drbd-autopilot", "2.2.2.2"); m["votes"] != 2.0 {
		t.Fatalf("second voter %v", m)
	}
	if code, _ := vote("no-such-idea", "1.1.1.1"); code != http.StatusNotFound {
		t.Fatalf("unknown idea status %d", code)
	}
	r, _ := http.Get(e.srv.URL + "/api/votes")
	var counts map[string]int
	_ = json.NewDecoder(r.Body).Decode(&counts)
	_ = r.Body.Close()
	if counts["drbd-autopilot"] != 2 {
		t.Fatalf("counts %v", counts)
	}
}

func TestStaticAnd404(t *testing.T) {
	e := newEnv(t, Config{})
	check := func(path string, code int, contains string) {
		t.Helper()
		r, err := http.Get(e.srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if r.StatusCode != code || !strings.Contains(string(b), contains) {
			t.Fatalf("%s: %d %q", path, r.StatusCode, b)
		}
	}
	check("/", 200, "kvaps")
	check("/log/", 200, "log")
	check("/log", 200, "log") // redirected to /log/
	check("/nope/", 404, "404 custom")
	check("/en/nope/", 404, "404 english")
	check("/img/", 404, "404 custom") // no directory listings
	check("/healthz", 200, "ok")
}

func TestClientIP(t *testing.T) {
	s := &Server{cfg: Config{TrustProxy: true}}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.0.0.1:1234"
	if ip := s.clientIP(r); ip != "10.0.0.1" {
		t.Fatalf("remote addr: %s", ip)
	}
	r.Header.Set("X-Forwarded-For", "6.6.6.6, 1.2.3.4")
	if ip := s.clientIP(r); ip != "1.2.3.4" {
		t.Fatalf("xff: %s", ip)
	}
	r.Header.Set("X-Real-IP", "5.5.5.5")
	if ip := s.clientIP(r); ip != "5.5.5.5" {
		t.Fatalf("x-real-ip: %s", ip)
	}
	s.cfg.TrustProxy = false
	if ip := s.clientIP(r); ip != "10.0.0.1" {
		t.Fatalf("untrusted: %s", ip)
	}
}

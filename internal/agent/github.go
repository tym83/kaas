package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// GitHub reads public repositories through the REST API without a token.
// Every list request is conditional (If-None-Match), so an unchanged repo
// costs nothing against the 60 requests/hour anonymous limit.
type GitHub struct {
	BaseURL string // default https://api.github.com
	// RawURL serves file contents (default https://raw.githubusercontent.com).
	RawURL string
	HTTP   *http.Client
	// MaxDetails caps per-poll commit detail requests (for the diffstat).
	MaxDetails int
	// Identity is the drift bot: only its commits, PRs and releases are
	// kvaps' work. Mirrored upstream history by real people is never
	// reported. An empty identity reports nothing.
	Identity Identity

	lastRemaining int // X-RateLimit-Remaining of the last response, -1 unknown
}

// Identity names the drift-evolver commit identity. drift-evolver sets
// author and committer to the same name and email and normalizes every
// message to end with an "Assisted-by:" trailer.
type Identity struct {
	Email string // author and committer email of drift commits
	Login string // GitHub login of drift PRs and releases
}

// DriftIdentity is what drift-evolver (tenant-kuberoot, evolve.sh) uses.
var DriftIdentity = Identity{Email: "90071493+tym83@users.noreply.github.com", Login: "tym83"}

// isDrift reports whether a commit was made by drift-evolver itself: author
// and committer are the drift identity (upstream squash merges have the
// committer "GitHub") and the message carries the trailer it adds.
func (id Identity) isDrift(c ghCommit) bool {
	e := strings.ToLower(id.Email)
	return e != "" &&
		strings.ToLower(c.Commit.Author.Email) == e &&
		strings.ToLower(c.Commit.Committer.Email) == e &&
		strings.Contains(c.Commit.Message, "\nAssisted-by:")
}

// GHEvent is one thing that happened in a watched repository.
type GHEvent struct {
	Repo      string    `json:"repo"`
	Kind      string    `json:"kind"` // commit | pr-opened | pr-merged | release
	SHA       string    `json:"sha,omitempty"`
	Number    int       `json:"number,omitempty"`
	Tag       string    `json:"tag,omitempty"`
	Title     string    `json:"title"`
	Body      string    `json:"body,omitempty"`
	Author    string    `json:"author,omitempty"`
	Time      time.Time `json:"time"`
	Additions int       `json:"additions,omitempty"`
	Deletions int       `json:"deletions,omitempty"`
	Files     int       `json:"files,omitempty"`
}

// GHState is what the poller remembers between polls.
type GHState struct {
	ETags map[string]string `json:"etags,omitempty"`
	// Seen keys ("repo@sha", "repo#12:opened", "repo!tag") with the time
	// they were first seen; pruned after 30 days.
	Seen map[string]time.Time `json:"seen,omitempty"`
	// Baseline is when a repo was first polled: older items are only
	// marked seen, not reported.
	Baseline map[string]time.Time `json:"baseline,omitempty"`
	// OpenPRs counts open human pull requests per repo (last 200 response).
	OpenPRs map[string]int `json:"open_prs,omitempty"`
	// PausedUntil is set when the rate limit is exhausted.
	PausedUntil time.Time `json:"paused_until,omitzero"`
	// Recent keeps the last week of events for reports and chatter.
	Recent []GHEvent `json:"recent,omitempty"`

	// Org mode (GITHUB_ORG): the org's public repos, refreshed hourly,
	// and the org feed events already handled (id -> when). OrgEventID is
	// the old high-water mark, read once to migrate a state.
	OrgRepos   []string             `json:"org_repos,omitempty"`
	OrgReposAt time.Time            `json:"org_repos_at,omitzero"`
	OrgEvents  map[string]time.Time `json:"org_events,omitempty"`
	OrgEventID int64                `json:"org_event_id,omitempty"`

	// Cache keeps the last body of conditional file and release requests
	// (keyed like ETags), so a 304 still has content.
	Cache map[string]string `json:"cache,omitempty"`
}

func (s *GHState) init() {
	if s.ETags == nil {
		s.ETags = map[string]string{}
	}
	if s.Seen == nil {
		s.Seen = map[string]time.Time{}
	}
	if s.Baseline == nil {
		s.Baseline = map[string]time.Time{}
	}
	if s.OpenPRs == nil {
		s.OpenPRs = map[string]int{}
	}
	if s.Cache == nil {
		s.Cache = map[string]string{}
	}
}

// ErrRateLimited means the anonymous quota is spent until PausedUntil.
var ErrRateLimited = errors.New("github: rate limited")

// ErrNotFound is a 404 from the API.
var ErrNotFound = errors.New("github: not found")

func (g *GitHub) base() string {
	if g.BaseURL == "" {
		return "https://api.github.com"
	}
	return strings.TrimRight(g.BaseURL, "/")
}

func (g *GitHub) client() *http.Client {
	if g.HTTP != nil {
		return g.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// get fetches path; with etag it is conditional. notModified is true on 304.
func (g *GitHub) get(ctx context.Context, st *GHState, path string, conditional bool, v any) (notModified bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.base()+path, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "kaas-agent")
	if et := st.ETags[path]; conditional && et != "" {
		req.Header.Set("If-None-Match", et)
	}
	resp, err := g.client().Do(req)
	if err != nil {
		return false, fmt.Errorf("github: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	g.lastRemaining = remaining(resp.Header)
	if g.lastRemaining == 0 {
		if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			st.PausedUntil = time.Unix(reset, 0)
		}
	}
	switch resp.StatusCode {
	case http.StatusNotModified:
		return true, nil
	case http.StatusOK:
	case http.StatusNotFound:
		return false, fmt.Errorf("%w: %s", ErrNotFound, path)
	case http.StatusForbidden, http.StatusTooManyRequests:
		if st.PausedUntil.IsZero() {
			st.PausedUntil = time.Now().Add(15 * time.Minute)
		}
		return false, ErrRateLimited
	default:
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return false, fmt.Errorf("github: %s: status %d: %s", path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(v); err != nil {
		return false, fmt.Errorf("github: decode %s: %w", path, err)
	}
	if conditional {
		if et := resp.Header.Get("ETag"); et != "" {
			st.ETags[path] = et
		}
	}
	return false, nil
}

func remaining(h http.Header) int {
	n, err := strconv.Atoi(h.Get("X-RateLimit-Remaining"))
	if err != nil {
		return -1
	}
	return n
}

type ghCommit struct {
	SHA    string `json:"sha"`
	Commit struct {
		Message string `json:"message"`
		Author  struct {
			Name  string    `json:"name"`
			Email string    `json:"email"`
			Date  time.Time `json:"date"`
		} `json:"author"`
		Committer struct {
			Email string    `json:"email"`
			Date  time.Time `json:"date"`
		} `json:"committer"`
	} `json:"commit"`
	Author *struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"author"`
	Parents []struct{} `json:"parents"`
	Stats   *struct {
		Additions int `json:"additions"`
		Deletions int `json:"deletions"`
	} `json:"stats"`
	Files []struct{} `json:"files"`
}

type ghPull struct {
	Number    int        `json:"number"`
	Title     string     `json:"title"`
	Body      string     `json:"body"`
	State     string     `json:"state"`
	CreatedAt time.Time  `json:"created_at"`
	MergedAt  *time.Time `json:"merged_at"`
	User      struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"user"`
}

type ghRelease struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	Draft       bool      `json:"draft"`
	PublishedAt time.Time `json:"published_at"`
	Author      struct {
		Login string `json:"login"`
	} `json:"author"`
}

func isBot(login, typ string) bool {
	return typ == "Bot" || strings.HasSuffix(login, "[bot]")
}

// Poll checks one repo for new commits on the default branch, opened and
// merged pull requests and releases. On the first poll of a repo, items
// older than now-lookback are only remembered. Bot activity (dependabot) is
// ignored. Events come back oldest first.
func (g *GitHub) Poll(ctx context.Context, st *GHState, repo string, now time.Time, lookback time.Duration) ([]GHEvent, error) {
	return g.pollRepo(ctx, st, repo, now, lookback, wantAll)
}

// wants selects which lists pollRepo requests.
type wants uint8

const (
	wantCommits wants = 1 << iota
	wantPulls
	wantReleases
	wantAll = wantCommits | wantPulls | wantReleases
)

func (g *GitHub) pollRepo(ctx context.Context, st *GHState, repo string, now time.Time, lookback time.Duration, want wants) ([]GHEvent, error) {
	st.init()
	if now.Before(st.PausedUntil) {
		return nil, ErrRateLimited
	}
	baseline, ok := st.Baseline[repo]
	if !ok {
		baseline = now.Add(-lookback)
		st.Baseline[repo] = baseline
	}
	fresh := func(key string, t time.Time) bool {
		if _, seen := st.Seen[key]; seen {
			return false
		}
		st.Seen[key] = now
		return !t.Before(baseline)
	}
	var events []GHEvent
	// finish returns whatever was collected: items already marked seen
	// must not be lost when a later request fails.
	finish := func(err error) ([]GHEvent, error) {
		sort.SliceStable(events, func(i, j int) bool { return events[i].Time.Before(events[j].Time) })
		st.remember(events, now)
		return events, err
	}

	var (
		commits []ghCommit
		nm      = true
		err     error
	)
	if want&wantCommits != 0 {
		nm, err = g.get(ctx, st, "/repos/"+repo+"/commits?per_page=30", true, &commits)
	}
	if err != nil {
		return finish(err)
	}
	if !nm {
		details := 0
		maxDetails := g.MaxDetails
		if maxDetails == 0 {
			maxDetails = 6
		}
		for _, c := range commits {
			t := c.Commit.Committer.Date
			if t.IsZero() {
				t = c.Commit.Author.Date
			}
			if !fresh(repo+"@"+c.SHA, t) || len(c.Parents) > 1 {
				continue // merges show up as merged PRs
			}
			if !g.Identity.isDrift(c) || (c.Author != nil && isBot(c.Author.Login, c.Author.Type)) {
				continue // upstream history, real people, dependabot
			}
			title, body, _ := strings.Cut(strings.TrimSpace(c.Commit.Message), "\n")
			ev := GHEvent{Repo: repo, Kind: "commit", SHA: c.SHA, Title: title, Body: trimBody(body), Author: c.Commit.Author.Name, Time: t}
			// Diffstats cost one request each; keep a reserve for list polls.
			if details < maxDetails && (g.lastRemaining < 0 || g.lastRemaining > 20) {
				details++
				var d ghCommit
				if _, err := g.get(ctx, st, "/repos/"+repo+"/commits/"+c.SHA, false, &d); err == nil && d.Stats != nil {
					ev.Additions, ev.Deletions, ev.Files = d.Stats.Additions, d.Stats.Deletions, len(d.Files)
				}
			}
			events = append(events, ev)
		}
	}

	var pulls []ghPull
	nm = true
	if want&wantPulls != 0 {
		nm, err = g.get(ctx, st, "/repos/"+repo+"/pulls?state=all&sort=updated&direction=desc&per_page=30", true, &pulls)
	}
	if err != nil {
		return finish(err)
	}
	if !nm {
		open := 0
		for _, p := range pulls {
			if isBot(p.User.Login, p.User.Type) || g.Identity.Login == "" || !strings.EqualFold(p.User.Login, g.Identity.Login) {
				continue
			}
			if p.State == "open" {
				open++
			}
			key := fmt.Sprintf("%s#%d", repo, p.Number)
			if fresh(key+":opened", p.CreatedAt) {
				events = append(events, GHEvent{Repo: repo, Kind: "pr-opened", Number: p.Number, Title: p.Title, Body: trimBody(p.Body), Author: p.User.Login, Time: p.CreatedAt})
			}
			if p.MergedAt != nil && fresh(key+":merged", *p.MergedAt) {
				events = append(events, GHEvent{Repo: repo, Kind: "pr-merged", Number: p.Number, Title: p.Title, Body: trimBody(p.Body), Author: p.User.Login, Time: *p.MergedAt})
			}
		}
		st.OpenPRs[repo] = open
	}

	var releases []ghRelease
	nm = true
	if want&wantReleases != 0 {
		nm, err = g.get(ctx, st, "/repos/"+repo+"/releases?per_page=10", true, &releases)
	}
	if err != nil {
		return finish(err)
	}
	if !nm {
		for _, r := range releases {
			if r.Draft || r.PublishedAt.IsZero() || g.Identity.Login == "" || !strings.EqualFold(r.Author.Login, g.Identity.Login) {
				continue
			}
			if fresh(repo+"!"+r.TagName, r.PublishedAt) {
				title := r.Name
				if title == "" {
					title = r.TagName
				}
				events = append(events, GHEvent{Repo: repo, Kind: "release", Tag: r.TagName, Title: title, Body: trimBody(r.Body), Author: r.Author.Login, Time: r.PublishedAt})
			}
		}
	}

	return finish(nil)
}

// remember appends events to Recent, keeping one week, and prunes Seen.
func (s *GHState) remember(events []GHEvent, now time.Time) {
	s.Recent = append(s.Recent, events...)
	cut := now.Add(-7 * 24 * time.Hour)
	kept := s.Recent[:0]
	for _, e := range s.Recent {
		if e.Time.After(cut) {
			kept = append(kept, e)
		}
	}
	if len(kept) > 400 {
		kept = kept[len(kept)-400:]
	}
	s.Recent = kept
	for k, t := range s.Seen {
		if now.Sub(t) > 30*24*time.Hour {
			delete(s.Seen, k)
		}
	}
}

// Since returns recent events at or after t.
func (s *GHState) Since(t time.Time) []GHEvent {
	var out []GHEvent
	for _, e := range s.Recent {
		if !e.Time.Before(t) {
			out = append(out, e)
		}
	}
	return out
}

// trimBody keeps the human part of a commit or PR body: no HTML comments,
// checklists or trailers, at most ~500 characters.
func trimBody(s string) string {
	var lines []string
	for l := range strings.SplitSeq(s, "\n") {
		t := strings.TrimSpace(l)
		switch {
		case t == "",
			strings.HasPrefix(t, "<!--"),
			strings.HasPrefix(t, "- ["),
			strings.HasPrefix(t, "Signed-off-by:"),
			strings.HasPrefix(t, "Assisted-by:"),
			strings.HasPrefix(t, "Co-authored-by:"),
			strings.HasPrefix(t, "#"):
			continue
		}
		lines = append(lines, t)
	}
	out := strings.Join(lines, " ")
	if r := []rune(out); len(r) > 500 {
		out = string(r[:500]) + "…"
	}
	return out
}

func (g *GitHub) rawBase() string {
	if g.RawURL == "" {
		return "https://raw.githubusercontent.com"
	}
	return strings.TrimRight(g.RawURL, "/")
}

// RawFile reads a file of the default branch from raw.githubusercontent.com
// (no API quota), conditionally with the cached ETag. The text is cut to
// limit runes, keeping the tail when tail is set (journals grow at the
// end). found is false when the file does not exist.
func (g *GitHub) RawFile(ctx context.Context, st *GHState, repo, file string, limit int, tail bool) (text string, found bool, err error) {
	st.init()
	key := "raw:" + repo + "/" + file
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.rawBase()+"/"+repo+"/HEAD/"+file, nil)
	if err != nil {
		return "", false, err
	}
	req.Header.Set("User-Agent", "kaas-agent")
	if et := st.ETags[key]; et != "" {
		req.Header.Set("If-None-Match", et)
	}
	resp, err := g.client().Do(req)
	if err != nil {
		return "", false, fmt.Errorf("github raw: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusNotModified:
		if c, ok := st.Cache[key]; ok {
			return c, true, nil
		}
		delete(st.ETags, key) // cache lost: fetch in full next time
		return "", false, fmt.Errorf("github raw: %s: 304 without a cached copy", file)
	case http.StatusOK:
	case http.StatusNotFound:
		delete(st.ETags, key)
		delete(st.Cache, key)
		return "", false, nil
	default:
		return "", false, fmt.Errorf("github raw: %s/%s: status %d", repo, file, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", false, fmt.Errorf("github raw: read %s: %w", file, err)
	}
	text = strings.TrimSpace(string(data))
	if r := []rune(text); limit > 0 && len(r) > limit {
		if tail {
			text = "…" + string(r[len(r)-limit:])
		} else {
			text = string(r[:limit]) + "…"
		}
	}
	st.Cache[key] = text
	if et := resp.Header.Get("ETag"); et != "" {
		st.ETags[key] = et
	}
	return text, true, nil
}

// LatestRelease returns the newest published release of repo, with a
// conditional request and a cached copy. found is false without releases.
func (g *GitHub) LatestRelease(ctx context.Context, st *GHState, repo string) (rel ghRelease, found bool, err error) {
	st.init()
	path := "/repos/" + repo + "/releases/latest"
	var raw json.RawMessage
	nm, err := g.get(ctx, st, path, true, &raw)
	switch {
	case errors.Is(err, ErrNotFound):
		delete(st.ETags, path)
		delete(st.Cache, path)
		return ghRelease{}, false, nil
	case err != nil:
		return ghRelease{}, false, err
	case nm:
		c, ok := st.Cache[path]
		if !ok {
			delete(st.ETags, path)
			return ghRelease{}, false, fmt.Errorf("github: %s: 304 without a cached copy", path)
		}
		raw = json.RawMessage(c)
	default:
		var r ghRelease
		if err := json.Unmarshal(raw, &r); err != nil {
			return ghRelease{}, false, fmt.Errorf("github: decode %s: %w", path, err)
		}
		r.Body = trimRunes(r.Body, 3000)
		b, _ := json.Marshal(r)
		st.Cache[path] = string(b)
		return r, true, nil
	}
	if err := json.Unmarshal(raw, &rel); err != nil {
		return ghRelease{}, false, err
	}
	return rel, true, nil
}

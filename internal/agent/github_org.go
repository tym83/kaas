package agent

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"
)

// orgReposEvery is how often the org's repository list is refreshed.
const orgReposEvery = time.Hour

type ghRepo struct {
	FullName string `json:"full_name"`
	Private  bool   `json:"private"`
	Archived bool   `json:"archived"`
	Fork     bool   `json:"fork"`
}

type ghOrgEvent struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Repo struct {
		Name string `json:"name"`
	} `json:"repo"`
	CreatedAt time.Time `json:"created_at"`
}

// Org feed bookkeeping: handled event ids are kept this long, and a state
// that only knows the old high-water mark acts on the events of the last
// orgMigrateWindow once.
const (
	orgEventsKeep    = 7 * 24 * time.Hour
	orgMigrateWindow = 24 * time.Hour
)

// orgRepos returns the org's public, non-archived repositories, refreshed
// at most every orgReposEvery (one conditional request).
func (g *GitHub) orgRepos(ctx context.Context, st *GHState, org string, now time.Time) ([]string, error) {
	if len(st.OrgRepos) > 0 && now.Sub(st.OrgReposAt) < orgReposEvery {
		return st.OrgRepos, nil
	}
	var repos []ghRepo
	nm, err := g.get(ctx, st, "/orgs/"+org+"/repos?type=public&sort=full_name&per_page=100", true, &repos)
	if err != nil {
		return st.OrgRepos, err // keep polling the known list
	}
	st.OrgReposAt = now
	if nm {
		return st.OrgRepos, nil
	}
	var names []string
	for _, r := range repos {
		if !r.Private && !r.Archived && r.FullName != "" {
			names = append(names, r.FullName)
		}
	}
	sort.Strings(names)
	st.OrgRepos = names
	return names, nil
}

// PollOrg polls every public repository of org. One conditional request to
// /orgs/<org>/events per poll finds the repositories that changed (pushes,
// pull requests, releases, new repositories); only those are polled with
// Poll's lists, and only the lists their events call for. Repositories
// seen for the first time get a full poll (baseline: now - lookback). When
// the org events endpoint fails, every repository is polled.
func (g *GitHub) PollOrg(ctx context.Context, st *GHState, org string, now time.Time, lookback time.Duration) ([]GHEvent, error) {
	st.init()
	if now.Before(st.PausedUntil) {
		return nil, ErrRateLimited
	}
	repos, rerr := g.orgRepos(ctx, st, org, now)
	if errors.Is(rerr, ErrRateLimited) {
		return nil, rerr
	}

	todo := map[string]wants{}
	for _, r := range repos {
		if _, ok := st.Baseline[r]; !ok {
			migrateSeen(st, r)
			todo[r] = wantAll
		}
	}

	var events []ghOrgEvent
	feed := "/orgs/" + org + "/events?per_page=100"
	// A state with only the old high-water mark must read the whole feed
	// once: a 304 would hide the events it skipped.
	conditional := len(st.OrgEvents) > 0 || st.OrgEventID == 0
	nm, err := g.get(ctx, st, feed, conditional, &events)
	switch {
	case errors.Is(err, ErrRateLimited):
		return nil, errors.Join(rerr, err)
	case err != nil:
		// Fallback: the org feed is unavailable, poll every repository.
		for _, r := range repos {
			todo[r] = wantAll
		}
	case !nm:
		// Event ids are not monotonic across event types (a ReleaseEvent
		// can carry a smaller id than an older PushEvent), so the feed is
		// diffed against the ids already handled, not a high-water mark.
		first := len(st.OrgEvents) == 0 && st.OrgEventID == 0
		migrate := len(st.OrgEvents) == 0 && st.OrgEventID != 0
		if st.OrgEvents == nil {
			st.OrgEvents = map[string]time.Time{}
		}
		for _, e := range events {
			if e.ID == "" {
				continue
			}
			if _, done := st.OrgEvents[e.ID]; done {
				continue
			}
			st.OrgEvents[e.ID] = now
			if first || (migrate && now.Sub(e.CreatedAt) > orgMigrateWindow) {
				continue // first feed: the full polls of new repos cover it
			}
			if !strings.HasPrefix(e.Repo.Name, org+"/") {
				continue
			}
			switch e.Type {
			case "PushEvent":
				todo[e.Repo.Name] |= wantCommits
			case "PullRequestEvent":
				todo[e.Repo.Name] |= wantPulls
			case "ReleaseEvent":
				todo[e.Repo.Name] |= wantReleases
			case "CreateEvent", "PublicEvent":
				todo[e.Repo.Name] = wantAll
			}
		}
		st.OrgEventID = 0
		for id, t := range st.OrgEvents {
			if now.Sub(t) > orgEventsKeep {
				delete(st.OrgEvents, id)
			}
		}
	}

	names := make([]string, 0, len(todo))
	for r := range todo {
		names = append(names, r)
	}
	sort.Strings(names)
	var out []GHEvent
	errs := []error{rerr, err}
	for _, r := range names {
		evs, perr := g.pollRepo(ctx, st, r, now, lookback, todo[r])
		out = append(out, evs...)
		if perr != nil {
			errs = append(errs, perr)
			if errors.Is(perr, ErrRateLimited) {
				break
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.Before(out[j].Time) })
	return out, errors.Join(errs...)
}

// migrateSeen carries the seen keys of a repository that moved into the
// org ("tym83/cozystack-drift" -> "kvaps-lab/cozystack-drift",
// "tym83/kvaps-lab-x" -> "kvaps-lab/x") over to its new name, so already
// reported commits, PRs and releases are not reported again.
func migrateSeen(st *GHState, repo string) {
	org, name, ok := strings.Cut(repo, "/")
	if !ok {
		return
	}
	olds := map[string]bool{}
	for k := range st.Baseline {
		_, n, ok := strings.Cut(k, "/")
		if ok && k != repo && (n == name || n == org+"-"+name) {
			olds[k] = true
		}
	}
	if len(olds) == 0 {
		return
	}
	for k, t := range st.Seen {
		for old := range olds {
			if rest, ok := strings.CutPrefix(k, old); ok && rest != "" && strings.ContainsRune("@#!", rune(rest[0])) {
				st.Seen[repo+rest] = t
			}
		}
	}
	for old := range olds {
		if b := st.Baseline[old]; !b.IsZero() {
			st.Baseline[repo] = b
		}
	}
}

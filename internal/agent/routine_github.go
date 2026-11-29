package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// burstGap groups commits of one repo that landed within this gap.
const burstGap = 30 * time.Minute

// maxGroupsPerPoll bounds model calls per poll; extra commits fold into
// the last group.
const maxGroupsPerPoll = 4

// pendingTTL drops queued events the model never got to.
const pendingTTL = 6 * time.Hour

// group is one #github entry: a burst of commits, a PR event or a release.
type group struct {
	repo   string
	events []GHEvent
}

func (g group) kind() string  { return g.events[0].Kind }
func (g group) last() GHEvent { return g.events[len(g.events)-1] }

// groupEvents folds consecutive commits of the same repo within burstGap
// into one group; PRs and releases stay alone.
func groupEvents(events []GHEvent) []group {
	var out []group
	for _, e := range events {
		if n := len(out); n > 0 && e.Kind == "commit" {
			g := &out[n-1]
			if g.kind() == "commit" && g.repo == e.Repo && e.Time.Sub(g.last().Time) <= burstGap {
				g.events = append(g.events, e)
				continue
			}
		}
		out = append(out, group{repo: e.Repo, events: []GHEvent{e}})
	}
	// Fold the overflow: every commit group past the cap joins the last
	// kept commit group of the same repo, or is kept if there is none.
	if len(out) <= maxGroupsPerPoll {
		return out
	}
	kept := out[:maxGroupsPerPoll:maxGroupsPerPoll]
	for _, g := range out[maxGroupsPerPoll:] {
		merged := false
		for i := len(kept) - 1; i >= 0; i-- {
			if kept[i].repo == g.repo && kept[i].kind() == "commit" && g.kind() == "commit" {
				kept[i].events = append(kept[i].events, g.events...)
				merged = true
				break
			}
		}
		if !merged {
			kept = append(kept, g)
		}
	}
	return kept
}

// pollGitHub polls every repo and turns new activity into #github entries.
func (a *Agent) pollGitHub(ctx context.Context) error {
	now := a.now()
	events := a.st.PendingGH
	a.st.PendingGH = nil
	var errs []error
	pending := len(events)
	if a.cfg.Org != "" {
		evs, err := a.cfg.GitHub.PollOrg(ctx, &a.st.GitHub, a.cfg.Org, now, a.cfg.Lookback)
		events = append(events, evs...)
		if err != nil {
			a.log.Warn("github poll", "org", a.cfg.Org, "err", err)
			errs = append(errs, err)
		}
	}
	for _, repo := range a.cfg.Repos {
		if a.cfg.Org != "" {
			break
		}
		evs, err := a.cfg.GitHub.Poll(ctx, &a.st.GitHub, repo, now, a.cfg.Lookback)
		events = append(events, evs...)
		if err != nil {
			a.log.Warn("github poll", "repo", repo, "err", err)
			errs = append(errs, err)
		}
	}
	// Only freshly polled events plan direction posts and aeman updates;
	// re-queued ones already did.
	fresh := events[pending:]
	a.scheduleDirections(fresh)
	if err := a.checkPriorities(ctx, fresh); err != nil {
		a.log.Warn("aeman priorities", "err", err)
		errs = append(errs, err)
	}
	if len(events) == 0 {
		return errors.Join(errs...)
	}
	a.log.Info("github events", "n", len(events))
	var entries []Entry
	groups := groupEvents(events)
	for i, g := range groups {
		e, err := a.githubEntry(ctx, g)
		if errors.Is(err, ErrBusy) {
			// Keep the rest for the next poll.
			for _, rest := range groups[i:] {
				for _, ev := range rest.events {
					if now.Sub(ev.Time) < pendingTTL {
						a.st.PendingGH = append(a.st.PendingGH, ev)
					}
				}
			}
			errs = append(errs, err)
			break
		}
		if err != nil {
			a.log.Warn("github entry skipped", "repo", g.repo, "err", err)
			errs = append(errs, err)
			continue
		}
		entries = append(entries, e)
	}
	if err := a.appendEntries(entries...); err != nil {
		return err
	}
	if len(entries) > 0 {
		a.nudge(nudgeGitHubBurst)
		repo := entries[len(entries)-1].Where
		name := repo[strings.Index(repo, "/")+1:]
		a.setStatus("разбираю свежие коммиты в "+name, "going through fresh commits in "+name)
	}
	return errors.Join(errs...)
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// isFork reports whether repo is one of the drift forks (named *-drift);
// every other repository of the org is a rewrite project.
func isFork(repo string) bool { return strings.HasSuffix(repo, "-drift") }

func category(repo string) string {
	switch {
	case strings.Contains(repo, "aeman"):
		return "aeman"
	case isFork(repo):
		return "fork"
	}
	return "rewrite"
}

// repos is the watched repository list: the org's public repositories in
// org mode, Repos otherwise.
func (a *Agent) repos() []string {
	if a.cfg.Org != "" {
		return a.st.GitHub.OrgRepos
	}
	return a.cfg.Repos
}

// githubEntry writes one #github entry with a model-made «why».
func (a *Agent) githubEntry(ctx context.Context, g group) (Entry, error) {
	seed, r := a.actionSeed()
	var facts strings.Builder
	if isFork(g.repo) || a.cfg.Org == "" {
		fmt.Fprintf(&facts, "Repository: %s (your own independent fork: you merge to main and release it yourself; an automated evolver pushes AI-made changes there).\n", g.repo)
	} else {
		fmt.Fprintf(&facts, "Repository: %s (your rewrite project: an existing tool rebuilt from scratch; an automated evolver pushes AI-made changes there).\n", g.repo)
	}
	head := g.events[0]
	switch head.Kind {
	case "commit":
		facts.WriteString("New commits (oldest first):\n")
		for i, e := range g.events {
			if i == 8 {
				fmt.Fprintf(&facts, "- ...and %d more\n", len(g.events)-8)
				break
			}
			fmt.Fprintf(&facts, "- %s", e.Title)
			if e.Files > 0 {
				fmt.Fprintf(&facts, " [%d files, +%d -%d]", e.Files, e.Additions, e.Deletions)
			}
			if e.Body != "" && len(g.events) <= 2 {
				fmt.Fprintf(&facts, "\n  details: %s", trimRunes(e.Body, 350))
			}
			facts.WriteString("\n")
		}
	case "pr-opened", "pr-merged":
		verb := "opened"
		if head.Kind == "pr-merged" {
			verb = "merged"
		}
		fmt.Fprintf(&facts, "Pull request #%d %s: %s\n", head.Number, verb, head.Title)
		if head.Body != "" {
			fmt.Fprintf(&facts, "Description: %s\n", trimRunes(head.Body, 400))
		}
	case "release":
		fmt.Fprintf(&facts, "Release %s: %s (you merged and shipped it yourself)\n", head.Tag, head.Title)
		if head.Body != "" {
			fmt.Fprintf(&facts, "Release notes: %s\n", trimRunes(head.Body, 600))
		}
		facts.WriteString("For a release, say in plain words what it brings to people who run it, based on the release notes.\n")
	}
	prompt := facts.String() + `
Write one line for the #github channel of your work log, in your voice: what changed, in plain words, and why it matters. One or two short sentences, at most 25 words. For several commits name the most important change and sum up the rest in a few words; do not list them all. Do not repeat commit hashes, PR numbers or the repository name. Paraphrase; do not copy the commit subject. Start with a lowercase word, like a commit log.

Examples of the tone:
RU: поле impact в карточке плюс миграция схемы. Без этого поля сортировать план не по чему.
EN: impact field on the card plus a schema migration. Without it there's nothing to sort the plan by.
RU: связка Harbor и Alerta перестала светить креды в логах. Секрет в логе — это уже не секрет.
EN: Harbor and Alerta stopped leaking credentials into logs. A secret in a log is no longer a secret.`
	ru, en, err := a.genPair(ctx, r, "github "+g.repo, prompt,
		Gate{Lang: "ru", MinRunes: 20, MaxRunes: 260, Chat: true},
		Gate{Lang: "en", MinRunes: 20, MaxRunes: 260, Chat: true})
	if err != nil {
		return Entry{}, err
	}
	e := a.newEntry(seed, g.last().Time)
	e.Channel, e.Author, e.Category, e.Where = "#github", "github", category(g.repo), g.repo
	if head.Kind == "release" && isFork(g.repo) {
		e.Category = "fork" // releases of both forks sit together
	}
	switch head.Kind {
	case "commit":
		ref := short(g.last().SHA)
		e.Event, e.SHA = "commit", ref
		if n := len(g.events) - 1; n > 0 {
			e.What = fmt.Sprintf("commit %s и ещё %d: %s", ref, n, ru)
			e.WhatEN = fmt.Sprintf("commit %s and %d more: %s", ref, n, en)
		} else {
			e.What = fmt.Sprintf("commit %s: %s", ref, ru)
			e.WhatEN = fmt.Sprintf("commit %s: %s", ref, en)
		}
	case "pr-opened":
		e.Event, e.Number = "pr", head.Number
		e.What = fmt.Sprintf("PR #%d открыт: %s", head.Number, ru)
		e.WhatEN = fmt.Sprintf("PR #%d opened: %s", head.Number, en)
		e.Result = "in-progress"
	case "pr-merged":
		e.Event, e.Number = "pr", head.Number
		e.What = fmt.Sprintf("PR #%d влит: %s", head.Number, ru)
		e.WhatEN = fmt.Sprintf("PR #%d merged: %s", head.Number, en)
	case "release":
		e.Event, e.Tag = "release", head.Tag
		e.What = fmt.Sprintf("release %s: %s", head.Tag, ru)
		e.WhatEN = fmt.Sprintf("release %s: %s", head.Tag, en)
	}
	return e, nil
}

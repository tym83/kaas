package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// prioUpdate is an aeman increment that changed the order of work.
type prioUpdate struct {
	Repo  string    `json:"repo"`
	Title string    `json:"title,omitempty"` // commit subject, empty when unknown
	Body  string    `json:"body,omitempty"`
	At    time.Time `json:"at"`
}

// rePriorities spots commits and journal entries about priorities.
var rePriorities = regexp.MustCompile(`(?i)priorit|приоритет`)

var (
	rePrioItem   = regexp.MustCompile(`^\s*(?:\d+[.)]|[-*+])\s+(.+)$`)
	reNumbered   = regexp.MustCompile(`^\s*\d+[.)]\s`)
	reMDEmphasis = regexp.MustCompile("[*_`]+")
	reConvPrefix = regexp.MustCompile(`^[a-z]+(\([^)]*\))?!?:\s*`)
	reCheckbox   = regexp.MustCompile(`^\[[ xX]\]\s*`)
)

// parsePriorities returns the first three items of PRIORITIES.md: the
// numbered list when there is one, the bullets otherwise. Lines that are
// the agent's own chatter («запутался в приоритетах…», «…бизнес-импакт?»)
// are not work and are dropped.
func parsePriorities(md string) []string {
	var numbered, bullets []string
	for l := range strings.SplitSeq(md, "\n") {
		m := rePrioItem.FindStringSubmatch(l)
		if m == nil || isMetaLine(m[1]) {
			continue
		}
		item := reCheckbox.ReplaceAllString(m[1], "")
		item = reMDLink.ReplaceAllString(item, "$1")
		item = reAnyMDLink.ReplaceAllString(item, "$1")
		item = strings.TrimSpace(reMDEmphasis.ReplaceAllString(item, ""))
		item = strings.TrimRight(item, ".;,")
		if item == "" {
			continue
		}
		item = trimRunes(item, 90)
		if reNumbered.MatchString(l) {
			numbered = append(numbered, item)
		} else {
			bullets = append(bullets, item)
		}
	}
	items := numbered
	if len(items) == 0 {
		items = bullets
	}
	if len(items) > 3 {
		items = items[:3]
	}
	return items
}

func orderLine(items []string) string {
	parts := make([]string, len(items))
	for i, it := range items {
		parts[i] = fmt.Sprintf("%d) %s", i+1, it)
	}
	return strings.Join(parts, " ")
}

func textHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:8])
}

// watchesAeman reports whether the aeman fork is among the watched repos.
func (a *Agent) watchesAeman() bool { return slices.Contains(a.repos(), a.aemanRepo()) }

// checkPriorities runs after every poll: a new aeman-fork commit about
// priorities, a priorities entry at the end of EVOLUTION.md, or a new or
// changed PRIORITIES.md is an aeman increment that sorted the work out.
// It is posted to #aeman with the new order and lowers confusion.
func (a *Agent) checkPriorities(ctx context.Context, events []GHEvent) error {
	if !a.watchesAeman() {
		return nil
	}
	repo := a.aemanRepo()
	gh, st := a.cfg.GitHub, &a.st.GitHub
	var trig *prioUpdate
	var last *GHEvent
	for i := range events {
		e := &events[i]
		if e.Repo != repo || e.Kind != "commit" {
			continue
		}
		last = e
		if rePriorities.MatchString(e.Title + "\n" + e.Body) {
			trig = &prioUpdate{Repo: repo, Title: e.Title, Body: e.Body, At: e.Time}
		}
	}
	var errs []error
	if last != nil && trig == nil {
		// The journal may name the priorities when the subject does not.
		key := "raw:" + repo + "/EVOLUTION.md"
		before := st.Cache[key]
		evo, found, err := gh.RawFile(ctx, st, repo, "EVOLUTION.md", 3500, true)
		if err != nil {
			errs = append(errs, err)
		} else if found && evo != before && rePriorities.MatchString(newTail(before, evo, 800)) {
			trig = &prioUpdate{Repo: repo, Title: last.Title, Body: last.Body, At: last.Time}
		}
	}
	prio, found, err := gh.RawFile(ctx, st, repo, "PRIORITIES.md", 3000, false)
	switch {
	case err != nil:
		errs = append(errs, err)
	case !found:
		a.st.PrioHash = ""
	case textHash(prio) != a.st.PrioHash:
		a.st.PrioHash = textHash(prio)
		if trig == nil {
			trig = &prioUpdate{Repo: repo, At: a.now()}
			if last != nil {
				trig.Title, trig.Body, trig.At = last.Title, last.Body, last.Time
			} else if ev, ok := a.latestCommit(repo); ok {
				trig.Title, trig.Body = ev.Title, ev.Body
			}
		}
	}
	if trig != nil {
		a.st.PrioPending = trig
	}
	if a.st.PrioPending != nil {
		if found {
			err = a.postPriorities(ctx, *a.st.PrioPending, parsePriorities(prio))
		} else {
			err = a.postPriorities(ctx, *a.st.PrioPending, nil)
		}
		if !errors.Is(err, ErrBusy) {
			a.st.PrioPending = nil
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// newTail is the part of the journal tail that was not there before
// (at most n runes from the end when the old tail is not a prefix).
func newTail(before, after string, n int) string {
	if rest, ok := strings.CutPrefix(after, before); ok && before != "" {
		return rest
	}
	return trimTail(after, n)
}

func trimTail(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

// latestCommit is the newest recent commit of repo.
func (a *Agent) latestCommit(repo string) (GHEvent, bool) {
	evs := a.st.GitHub.Since(a.now().Add(-24 * time.Hour))
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Repo == repo && evs[i].Kind == "commit" {
			return evs[i], true
		}
	}
	return GHEvent{}, false
}

// incrementLine says in one clause what the aeman increment did: the
// model paraphrases the commit, falling back to its subject.
func (a *Agent) incrementLine(ctx context.Context, u prioUpdate) (ru, en string, err error) {
	if u.Title == "" {
		return "пересобрал приоритеты", "reworked the priorities", nil
	}
	_, r := a.actionSeed()
	facts := "Commit in your aeman fork: " + u.Title
	if u.Body != "" {
		facts += "\nDetails: " + trimRunes(u.Body, 350)
	}
	ru, en, err = a.genPair(ctx, r, "priorities "+u.Repo, facts+`
Say what this change does for planning in one short clause (at most 15 words), lowercase start, no final period, no commit hash. It is inserted after "Доработал aeman:" / "Improved aeman:".`,
		Gate{Lang: "ru", MinRunes: 8, MaxRunes: 160, Chat: true},
		Gate{Lang: "en", MinRunes: 8, MaxRunes: 160, Chat: true})
	if errors.Is(err, ErrBusy) {
		return "", "", err
	}
	if err != nil {
		subj := strings.TrimSpace(reConvPrefix.ReplaceAllString(u.Title, ""))
		a.log.Info("priorities: model line rejected, using the commit subject", "err", err)
		return subj, subj, nil
	}
	return strings.TrimRight(ru, ". "), strings.TrimRight(en, ". "), nil
}

// postPriorities writes «Доработал aeman: … Теперь порядок такой: 1) …».
func (a *Agent) postPriorities(ctx context.Context, u prioUpdate, order []string) error {
	ru, en, err := a.incrementLine(ctx, u)
	if err != nil {
		return err
	}
	seed, _ := a.actionSeed()
	e := a.newEntry(seed, time.Time{})
	e.Channel, e.Author, e.Category, e.Where = "#aeman", "kvaps", "aeman", u.Repo
	e.What = "Доработал aeman: " + lowerFirst(ru) + "."
	e.WhatEN = "Improved aeman: " + lowerFirst(en) + "."
	if len(order) > 0 {
		e.What += " Теперь порядок такой: " + orderLine(order)
		e.WhatEN += " Now the order is: " + orderLine(order)
	}
	a.nudge(nudgePriorities)
	// The «запутался… пойду доработаю aeman» entries are resolved now.
	if err := a.resolveEntries(func(o Entry) bool { return o.Channel == "#aeman" }); err != nil {
		a.log.Warn("resolve aeman entries", "err", err)
	}
	if err := a.appendEntries(e); err != nil {
		return err
	}
	a.setStatus("разобрался с приоритетами, работаю по новому порядку", "sorted out the priorities, working in the new order")
	return nil
}

package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/tym83/kaas/internal/overlay"
)

// Confusion episode thresholds: an episode starts when confusion crosses
// ConfusedHigh upwards and ends when it falls below ConfusedLow (the gap
// keeps a noisy walk from flapping).
const (
	ConfusedHigh = 0.6
	ConfusedLow  = 0.4
)

// Open items in agent-state.json: real work only, in-progress work entries
// of openWindow and the latest commit of every repo active in signalWindow.
const (
	openWindow   = 72 * time.Hour
	signalWindow = 48 * time.Hour
	openMax      = 8
)

// openChannels are the channels whose in-progress entries are work.
// #general (chatter, «бизнес-импакт?»), #aeman («запутался…») and #ideas
// never are.
var openChannels = map[string]bool{"#github": true, "#lab": true, "#incidents": true, "#articles": true}

// isWorkEntry reports whether an in-progress entry is real work.
func isWorkEntry(e Entry) bool {
	switch e.Channel {
	case "#general", "#aeman", "#ideas":
		return false
	}
	if e.Category == "bizimpact" || isMetaLine(e.What) {
		return false
	}
	return openChannels[e.Channel] || e.Category == "fork" || e.Category == "rewrite"
}

// reMetaLine spots the agent's own chatter about priorities: confusion
// posts and «а какой у этого бизнес-импакт?» questions.
var reMetaLine = regexp.MustCompile(`(?i)запутался в приоритетах|got lost in priorities|пойду доработаю aeman|бизнес-импакт|business impact`)

func isMetaLine(s string) bool { return reMetaLine.MatchString(s) }

// PublicState is data/agent-state.json in the overlay, served by kaas-site
// as GET /api/agent-state (drift-evolver reads it). The field set is a
// fixed contract; it carries nothing secret.
type PublicState struct {
	Mood          Mood       `json:"mood"`
	Open          []OpenItem `json:"open"`
	ConfusedSince *time.Time `json:"confused_since"`
	Updated       time.Time  `json:"updated"`
}

// OpenItem is one thing the agent is in the middle of.
type OpenItem struct {
	Title string `json:"title"`
	Where string `json:"where"`
}

// setMood replaces the mood and tracks the confusion episode.
func (a *Agent) setMood(m Mood) {
	a.st.Mood = m
	switch {
	case a.st.ConfusedSince.IsZero() && m.Confusion >= ConfusedHigh:
		a.st.ConfusedSince, a.st.ConfusionPosted = a.now(), false
		a.log.Info("confusion episode started", "confusion", m.Confusion)
	case !a.st.ConfusedSince.IsZero() && m.Confusion < ConfusedLow:
		a.st.ConfusedSince, a.st.ConfusionPosted = time.Time{}, false
		a.log.Info("confusion episode ended", "confusion", m.Confusion)
	}
}

// confusionPending reports an episode whose «запутался…» is not out yet.
func (a *Agent) confusionPending() bool {
	return !a.st.ConfusedSince.IsZero() && !a.st.ConfusionPosted
}

// openItems are what the agent is really working on, newest first, at
// most openMax, without duplicates: in-progress work entries of the last
// openWindow, and for every watched repo with commits in the last
// signalWindow its latest commit, phrased as a task.
func (a *Agent) openItems() []OpenItem {
	type cand struct {
		item OpenItem
		at   time.Time
	}
	var cs []cand
	now := a.now()
	for _, e := range a.ownEntries(now.Add(-openWindow)) {
		if e.Result != "in-progress" || !isWorkEntry(e) {
			continue
		}
		t, _ := time.Parse(time.RFC3339, e.TS)
		cs = append(cs, cand{OpenItem{Title: trimRunes(e.What, 160), Where: e.Where}, t})
	}
	for _, ev := range a.latestCommits(now.Add(-signalWindow)) {
		cs = append(cs, cand{OpenItem{Title: commitTask(ev.Title), Where: ev.Repo}, ev.Time})
	}
	sort.SliceStable(cs, func(i, j int) bool { return cs[i].at.After(cs[j].at) })
	out := []OpenItem{}
	seen := map[string]bool{}
	for _, c := range cs {
		key := dedupKey(c.item.Title)
		if c.item.Title == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, c.item)
		if len(out) == openMax {
			break
		}
	}
	return out
}

// latestCommits is the newest commit of every watched repo since t. A
// burst shares one timestamp; GitHub lists it newest first, so the first
// commit at the newest time wins.
func (a *Agent) latestCommits(since time.Time) []GHEvent {
	watched := map[string]bool{}
	for _, r := range a.repos() {
		watched[r] = true
	}
	latest := map[string]GHEvent{}
	var order []string
	for _, ev := range a.st.GitHub.Since(since) {
		if ev.Kind != "commit" || !watched[ev.Repo] || strings.TrimSpace(ev.Title) == "" {
			continue
		}
		cur, ok := latest[ev.Repo]
		if !ok {
			order = append(order, ev.Repo)
		}
		if !ok || ev.Time.After(cur.Time) {
			latest[ev.Repo] = ev
		}
	}
	out := make([]GHEvent, 0, len(order))
	for _, r := range order {
		out = append(out, latest[r])
	}
	return out
}

// commitTask phrases a commit subject as a task: «Продолжить: <subject>»
// without the conventional-commit prefix.
func commitTask(subject string) string {
	s := strings.TrimSpace(reConvPrefix.ReplaceAllString(strings.TrimSpace(subject), ""))
	if s == "" {
		return ""
	}
	return trimRunes("Продолжить: "+s, 160)
}

// dedupKey folds case, punctuation and spacing (and ё) so near-identical
// titles count once.
func dedupKey(s string) string {
	s = strings.ReplaceAll(strings.ToLower(s), "ё", "е")
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// writeAgentState writes data/agent-state.json when its content changed;
// "updated" is the time of that change.
func (a *Agent) writeAgentState() {
	s := PublicState{Mood: a.st.Mood, Open: a.openItems()}
	if !a.st.ConfusedSince.IsZero() {
		t := a.st.ConfusedSince.In(a.cfg.Loc)
		s.ConfusedSince = &t
	}
	body, err := json.Marshal(s.Open)
	if err != nil {
		return
	}
	since := ""
	if s.ConfusedSince != nil {
		since = s.ConfusedSince.Format(time.RFC3339)
	}
	sum := sha256.Sum256(fmt.Appendf(body, "|%v|%s", s.Mood, since))
	sig := hex.EncodeToString(sum[:8])
	path := a.overlayPath(overlay.AgentStateFile)
	if sig == a.st.AgentStateSig {
		if data, _ := overlay.ReadOptional(path); data != nil {
			return
		}
	}
	s.Updated = a.now()
	data, err := marshalNoEscape(s)
	if err == nil {
		err = overlay.WriteAtomic(path, data)
	}
	if err != nil {
		a.log.Error("write agent state", "err", err)
		return
	}
	a.st.AgentStateSig = sig
}

// resolveEntries sets result "done" on the overlay entries match selects.
func (a *Agent) resolveEntries(match func(Entry) bool) error {
	path := a.overlayPath(overlay.ActivityFile)
	data, err := overlay.ReadOptional(path)
	if err != nil || len(data) == 0 {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var all []map[string]any
	if err := dec.Decode(&all); err != nil {
		return fmt.Errorf("agent: overlay activity: %w", err)
	}
	changed := false
	for _, raw := range all {
		b, _ := json.Marshal(raw)
		var e Entry
		if json.Unmarshal(b, &e) == nil && e.Result == "in-progress" && match(e) {
			raw["result"] = "done"
			changed = true
		}
	}
	if !changed {
		return nil
	}
	out, err := marshalNoEscape(all)
	if err != nil {
		return err
	}
	return overlay.WriteAtomic(path, out)
}

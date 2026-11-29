package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/tym83/kaas/internal/overlay"
)

// Confusion episode thresholds: an episode starts when confusion crosses
// ConfusedHigh upwards and ends when it falls below ConfusedLow (the gap
// keeps a noisy walk from flapping).
const (
	ConfusedHigh = 0.6
	ConfusedLow  = 0.4
)

// Open items in agent-state.json: in-progress entries of this window.
const (
	openWindow = 48 * time.Hour
	openMax    = 8
)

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

// openItems are the agent's in-progress entries of the last openWindow,
// newest first, at most openMax.
func (a *Agent) openItems() []OpenItem {
	out := []OpenItem{}
	es := a.ownEntries(a.now().Add(-openWindow))
	for i := len(es) - 1; i >= 0 && len(out) < openMax; i-- {
		if e := es[i]; e.Result == "in-progress" {
			out = append(out, OpenItem{Title: trimRunes(e.What, 160), Where: e.Where})
		}
	}
	return out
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

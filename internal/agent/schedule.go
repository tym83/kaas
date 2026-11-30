package agent

import (
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"time"
)

// Routine is one thing kvaps can decide to do on a scheduler tick.
type Routine string

// Mood-weighted routines. Ideas and reports are anchors, GitHub is polled
// on its own timer.
const (
	RoutineChatter   Routine = "chatter"   // #general remark
	RoutineBizImpact Routine = "bizimpact" // «а какой у этого бизнес-импакт?» about a real commit
	RoutineAeman     Routine = "aeman"     // «запутался в приоритетах…»
	RoutineBlog      Routine = "blog"      // short deep-dive post, once or twice a week
)

// routineOrder fixes iteration order so a seed reproduces the same pick.
var routineOrder = []Routine{RoutineChatter, RoutineBizImpact, RoutineAeman, RoutineBlog}

// Tick interval bounds (DESIGN §5.0: every 20–90 minutes).
const (
	TickMin = 20 * time.Minute
	TickMax = 90 * time.Minute
)

// BlogGap is the minimum time between two blog posts; with the weight below
// a post follows within a few ticks of becoming eligible, about twice a week.
const BlogGap = 84 * time.Hour

// Weights returns the routine distribution for a mood: base frequency ×
// mood. High confusion lifts aeman, curiosity and zeal lift the blog.
func Weights(m Mood, blogEligible bool) map[Routine]float64 {
	w := map[Routine]float64{
		RoutineChatter:   3.0 * (0.4 + 0.6*m.Curiosity + 0.4*m.Zeal),
		RoutineBizImpact: 1.2 * (0.4 + m.Focus),
		RoutineAeman:     0.15 + 5*m.Confusion*m.Confusion*m.Confusion,
		RoutineBlog:      0,
	}
	if blogEligible {
		w[RoutineBlog] = 2.0 * (0.3 + m.Curiosity + 0.5*m.Zeal)
	}
	return w
}

// Pick draws a routine from the weights.
func Pick(r *rand.Rand, w map[Routine]float64) Routine {
	var total float64
	for _, k := range routineOrder {
		total += w[k]
	}
	if total <= 0 {
		return RoutineChatter
	}
	x := r.Float64() * total
	for _, k := range routineOrder {
		if x < w[k] {
			return k
		}
		x -= w[k]
	}
	return routineOrder[len(routineOrder)-1]
}

// NextTick returns a uniformly random interval in [TickMin, TickMax].
func NextTick(r *rand.Rand) time.Duration {
	return TickMin + time.Duration(r.Int64N(int64(TickMax-TickMin)+1))
}

// Anchor is a fixed-ish daily or weekly action with jitter.
type Anchor struct {
	Name    string
	Hour    int
	Minute  int
	Jitter  time.Duration // ± around the base time
	Weekday *time.Weekday // nil: every day
}

var (
	saturday = time.Saturday
	sunday   = time.Sunday
)

// Anchors are the fixed-ish actions: startup idea ~09:00±20m, daily report
// ~10:00±15m, weekly report Saturday ~19:00±40m, fork direction posts
// Sunday ~18:00±60m, all in the agent's time zone (Europe/Prague).
var Anchors = []Anchor{
	{Name: "idea", Hour: 9, Jitter: 20 * time.Minute},
	{Name: "daily", Hour: 10, Jitter: 15 * time.Minute},
	{Name: "weekly", Hour: 19, Jitter: 40 * time.Minute, Weekday: &saturday},
	{Name: "direction", Hour: 18, Jitter: 60 * time.Minute, Weekday: &sunday},
}

// Period is the key that marks an anchor done: the date for daily anchors,
// the ISO week for weekly ones.
func (a Anchor) Period(t time.Time) string {
	if a.Weekday != nil {
		y, w := t.ISOWeek()
		return fmt.Sprintf("%d-W%02d", y, w)
	}
	return t.Format("2006-01-02")
}

// At returns the anchor's time on the day of t (in t's location), jittered
// deterministically by seed and date so a restart keeps the same time. ok
// is false on days the anchor does not run.
func (a Anchor) At(t time.Time, seed int64) (at time.Time, ok bool) {
	if a.Weekday != nil && t.Weekday() != *a.Weekday {
		return time.Time{}, false
	}
	base := time.Date(t.Year(), t.Month(), t.Day(), a.Hour, a.Minute, 0, 0, t.Location())
	if a.Jitter <= 0 {
		return base, true
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(a.Name + "|" + t.Format("2006-01-02")))
	_, _ = h.Write(binary.LittleEndian.AppendUint64(nil, uint64(seed))) //nolint:gosec // bit pattern only
	span := int64(2*a.Jitter) + 1
	off := time.Duration(int64(h.Sum64()%uint64(span))) - a.Jitter //nolint:gosec // span is positive and small
	return base.Add(off), true
}

// Last returns the anchor's time in the current period of now: today's
// time for daily anchors, this ISO week's run day for weekly ones. ok is
// false when that time is still ahead (or the week's run day is too).
// Earlier periods are never looked at, so nothing is backfilled.
func (a Anchor) Last(now time.Time, seed int64) (at time.Time, ok bool) {
	day := now
	if a.Weekday != nil {
		day = now.AddDate(0, 0, -((int(now.Weekday()) - int(*a.Weekday) + 7) % 7))
		if a.Period(day) != a.Period(now) {
			return time.Time{}, false
		}
	}
	at, ok = a.At(day, seed)
	return at, ok && !now.Before(at)
}

// Due reports whether the anchor should run at now given the period it last
// ran in: its time in the current period has passed and it has not run in
// this period yet (a restart after the anchor time catches up).
func (a Anchor) Due(now time.Time, seed int64, lastPeriod string) bool {
	_, ok := a.Last(now, seed)
	return ok && lastPeriod != a.Period(now)
}

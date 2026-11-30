package agent

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

func TestMoodWalkStaysInBounds(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	m := Mood{Curiosity: MoodMax, Focus: MoodMin, Confusion: 0.5, Zeal: 0.5}
	for range 20000 {
		m = m.Step(r, r.Float64()*6)
		for _, x := range m.vec() {
			if x < MoodMin || x > MoodMax || math.IsNaN(x) {
				t.Fatalf("mood out of bounds: %+v", m)
			}
		}
	}
}

func TestMoodRevertsToMean(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	var sum [4]float64
	m := Mood{Curiosity: MoodMax, Focus: MoodMax, Confusion: MoodMax, Zeal: MoodMax}
	const n = 5000
	for range n {
		m = m.Step(r, 1)
		for i, x := range m.vec() {
			sum[i] += x
		}
	}
	for i, mu := range moodMean.vec() {
		if avg := sum[i] / n; math.Abs(avg-mu) > 0.07 {
			t.Errorf("component %d: long-run mean %.3f, want ~%.2f", i, avg, mu)
		}
	}
}

func TestMoodStepIsReproducible(t *testing.T) {
	a := DefaultMood().Step(rand.New(rand.NewPCG(9, 9)), 2)
	b := DefaultMood().Step(rand.New(rand.NewPCG(9, 9)), 2)
	if a != b {
		t.Fatalf("same seed, different moods: %+v vs %+v", a, b)
	}
}

func TestMoodNudgeClamps(t *testing.T) {
	m := DefaultMood().Nudge(Mood{Confusion: 5, Focus: -5})
	if m.Confusion != MoodMax || m.Focus != MoodMin {
		t.Fatalf("nudge not clamped: %+v", m)
	}
}

func TestWeightsFollowMood(t *testing.T) {
	calm := Weights(Mood{Curiosity: 0.5, Focus: 0.5, Confusion: 0.1, Zeal: 0.5}, false)
	lost := Weights(Mood{Curiosity: 0.5, Focus: 0.5, Confusion: 0.9, Zeal: 0.5}, false)
	if lost[RoutineAeman] <= 5*calm[RoutineAeman] {
		t.Errorf("high confusion should lift aeman a lot: %.2f vs %.2f", lost[RoutineAeman], calm[RoutineAeman])
	}
	if calm[RoutineBlog] != 0 {
		t.Errorf("blog weight %.2f while not eligible", calm[RoutineBlog])
	}
	curious := Weights(Mood{Curiosity: 0.9, Zeal: 0.9}, true)
	dull := Weights(Mood{Curiosity: 0.1, Zeal: 0.1}, true)
	if curious[RoutineBlog] <= dull[RoutineBlog] {
		t.Errorf("curiosity should lift the blog")
	}
}

func TestPickMatchesWeights(t *testing.T) {
	w := map[Routine]float64{RoutineChatter: 6, RoutineBizImpact: 3, RoutineAeman: 1, RoutineBlog: 0}
	r := rand.New(rand.NewPCG(5, 6))
	counts := map[Routine]int{}
	const n = 30000
	for range n {
		counts[Pick(r, w)]++
	}
	if counts[RoutineBlog] != 0 {
		t.Fatalf("zero-weight routine picked %d times", counts[RoutineBlog])
	}
	for k, want := range map[Routine]float64{RoutineChatter: 0.6, RoutineBizImpact: 0.3, RoutineAeman: 0.1} {
		if got := float64(counts[k]) / n; math.Abs(got-want) > 0.02 {
			t.Errorf("%s: share %.3f, want %.2f", k, got, want)
		}
	}
}

func TestNextTickBounds(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 8))
	for range 10000 {
		if d := NextTick(r); d < TickMin || d > TickMax {
			t.Fatalf("tick %v outside [%v, %v]", d, TickMin, TickMax)
		}
	}
}

func TestAnchorsJitterAndDue(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Prague")
	if err != nil {
		t.Fatal(err)
	}
	idea := Anchors[0]
	day := time.Date(2026, 11, 30, 0, 0, 0, 0, loc)
	at, ok := idea.At(day, 42)
	if !ok {
		t.Fatal("idea anchor must run every day")
	}
	base := time.Date(2026, 11, 30, 9, 0, 0, 0, loc)
	if d := at.Sub(base); d < -idea.Jitter || d > idea.Jitter {
		t.Fatalf("jitter %v outside ±%v", d, idea.Jitter)
	}
	if again, _ := idea.At(day.Add(5*time.Hour), 42); !again.Equal(at) {
		t.Fatalf("anchor time not stable within a day: %v vs %v", again, at)
	}
	if idea.Due(at.Add(-time.Second), 42, "") {
		t.Fatal("due before its time")
	}
	if !idea.Due(at, 42, "") {
		t.Fatal("not due at its time")
	}
	if idea.Due(at.Add(time.Hour), 42, idea.Period(at)) {
		t.Fatal("due twice on one day")
	}

	weekly := Anchors[2]
	if _, ok := weekly.At(day, 42); ok { // Monday
		t.Fatal("weekly anchor on a Monday")
	}
	sat := time.Date(2026, 12, 5, 23, 0, 0, 0, loc)
	if !weekly.Due(sat, 42, "") {
		t.Fatal("weekly report not due on Saturday night")
	}
	if p := weekly.Period(sat); p != "2026-W49" {
		t.Fatalf("weekly period %q", p)
	}
	// A restart on Sunday catches up Saturday's report of the same ISO
	// week; Monday starts a new week and does not backfill.
	if !weekly.Due(time.Date(2026, 12, 6, 10, 0, 0, 0, loc), 42, "2026-W48") {
		t.Fatal("weekly report not caught up on Sunday")
	}
	if weekly.Due(time.Date(2026, 12, 7, 10, 0, 0, 0, loc), 42, "2026-W48") {
		t.Fatal("weekly report backfilled on Monday")
	}
	daily := Anchors[1]
	if daily.Due(time.Date(2026, 11, 30, 9, 30, 0, 0, loc), 42, "2026-11-28") {
		t.Fatal("daily report backfilled before today's anchor time")
	}
	if !daily.Due(time.Date(2026, 11, 30, 23, 0, 0, 0, loc), 42, "2026-11-29") {
		t.Fatal("daily report not caught up late in the day")
	}
}

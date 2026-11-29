// Package agent is the virtual kvaps: a long-running loop that watches his
// drift forks on GitHub, publishes startup ideas, reports, blog posts and
// chatter into the site overlay, in Russian and English.
//
// Behaviour follows DESIGN §5.0 «Характер, а не расписание»: a mood vector
// drifts as a bounded random walk, the scheduler picks the next routine from
// a mood-weighted distribution every 20–90 minutes, and every log entry
// carries the seed of the action that produced it.
package agent

import (
	"math"
	"math/rand/v2"
)

// Mood is the curiosity / focus / confusion / zeal vector, each in [MoodMin, MoodMax].
type Mood struct {
	Curiosity float64 `json:"curiosity"`
	Focus     float64 `json:"focus"`
	Confusion float64 `json:"confusion"`
	Zeal      float64 `json:"zeal"`
}

// Bounds of every mood component.
const (
	MoodMin = 0.05
	MoodMax = 0.95
)

// Walk parameters: an Ornstein–Uhlenbeck-like walk per hour of elapsed time.
var (
	moodMean      = Mood{Curiosity: 0.65, Focus: 0.5, Confusion: 0.3, Zeal: 0.55}
	moodReversion = 0.12 // pull towards the mean per hour
	moodNoise     = 0.07 // standard deviation per sqrt(hour)
)

// DefaultMood is the resting mood.
func DefaultMood() Mood { return moodMean }

func (m Mood) vec() [4]float64 { return [4]float64{m.Curiosity, m.Focus, m.Confusion, m.Zeal} }

func fromVec(v [4]float64) Mood {
	return Mood{Curiosity: v[0], Focus: v[1], Confusion: v[2], Zeal: v[3]}
}

// Step advances the walk by hours of elapsed time: mean reversion plus
// Gaussian noise, clamped to the bounds. Long gaps are capped at a day so a
// restart after downtime does not teleport the mood.
func (m Mood) Step(r *rand.Rand, hours float64) Mood {
	if hours <= 0 {
		return m.Clamp()
	}
	hours = math.Min(hours, 24)
	v, mu := m.vec(), moodMean.vec()
	pull := 1 - math.Exp(-moodReversion*hours)
	for i := range v {
		v[i] += (mu[i]-v[i])*pull + r.NormFloat64()*moodNoise*math.Sqrt(hours)
	}
	return fromVec(v).Clamp()
}

// Nudge adds an event's push (DESIGN §5.0: an incident raises focus, a
// third task without business impact raises confusion, ...).
func (m Mood) Nudge(d Mood) Mood {
	v, dv := m.vec(), d.vec()
	for i := range v {
		v[i] += dv[i]
	}
	return fromVec(v).Clamp()
}

// Clamp keeps every component within the bounds and rounds it to two
// decimals, the precision stored in the log.
func (m Mood) Clamp() Mood {
	v := m.vec()
	for i := range v {
		if math.IsNaN(v[i]) {
			v[i] = moodMean.vec()[i]
		}
		v[i] = math.Round(math.Max(MoodMin, math.Min(MoodMax, v[i]))*100) / 100
	}
	return fromVec(v)
}

// Mood pushes of the events the agent reacts to.
var (
	nudgeGitHubBurst = Mood{Focus: 0.04, Zeal: 0.03}
	nudgeIdea        = Mood{Curiosity: 0.05, Zeal: 0.03}
	nudgeReport      = Mood{Focus: 0.05, Confusion: -0.03}
	nudgeArticle     = Mood{Curiosity: -0.08, Zeal: 0.08}
	nudgeChatter     = Mood{Curiosity: 0.02}
	nudgeBizAsked    = Mood{Confusion: 0.06}
	nudgeBizThird    = Mood{Confusion: 0.2, Focus: -0.05}
	// Saying «пойду доработаю aeman» does not untangle anything yet; the
	// relief comes with the aeman increment and its new order.
	nudgeAeman      = Mood{Focus: 0.05}
	nudgePriorities = Mood{Confusion: -0.35, Focus: 0.1}
)

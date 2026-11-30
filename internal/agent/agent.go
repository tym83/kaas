package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tym83/kaas/internal/agent/topics"
	"github.com/tym83/kaas/internal/overlay"
)

// Config wires the agent.
type Config struct {
	Overlay   string   // overlay root (content/ and data/)
	StatePath string   // persisted State
	SiteSrc   string   // base site sources, read for dedup and existing pages
	Repos     []string // watched GitHub repos, owner/name (when Org is empty)
	// Org, when set, watches every public repository of this GitHub org
	// instead of Repos (*-drift repos are forks, the rest rewrites).
	Org string
	LLM *LLM
	// Writer, when set, writes the long texts (ideas, reports, blog posts);
	// short log lines stay on LLM. A writer that is not ready yet (Kimi CLI
	// not logged in) hands ideas and reports back to LLM and keeps the
	// blog off; one with an exhausted quota pauses them all.
	Writer Completer
	GitHub *GitHub
	Loc    *time.Location // Europe/Prague
	Log    *slog.Logger
	// Lookback is how far back the first poll of a repo reports items.
	Lookback time.Duration
	// PollEvery is the GitHub poll interval (default 10m).
	PollEvery time.Duration
	// Seed fixes the master seed of a fresh state (0: random).
	Seed int64
	// Banned are extra terms the gates reject (operator-supplied).
	Banned []string
	// Blog enables review posts. Off by default: the CPU model makes
	// factual slips in hardcore topics.
	Blog bool
	// Force writes pages even when the base sources already have one at
	// the same path (dry runs into a temporary overlay).
	Force bool
	Now   func() time.Time
}

// State is persisted between runs.
type State struct {
	Seed       int64             `json:"seed"`
	RNG        []byte            `json:"rng"`
	Mood       Mood              `json:"mood"`
	MoodAt     time.Time         `json:"mood_at"`
	NextTick   time.Time         `json:"next_tick"`
	NextPoll   time.Time         `json:"next_poll"`
	Done       map[string]string `json:"done"`
	LastBlog   time.Time         `json:"last_blog,omitzero"`
	UsedTopics []string          `json:"used_topics,omitempty"`
	BizAsked   int               `json:"biz_asked"`
	SeqDay     string            `json:"seq_day"`
	Seq        int               `json:"seq"`
	PendingGH  []GHEvent         `json:"pending_gh,omitempty"`
	GitHub     GHState           `json:"github"`

	// ConfusedSince starts a confusion episode (confusion crossed
	// ConfusedHigh upwards) and is cleared below ConfusedLow;
	// ConfusionPosted is set once «запутался…» is out for the episode.
	ConfusedSince   time.Time `json:"confused_since,omitzero"`
	ConfusionPosted bool      `json:"confusion_posted,omitempty"`
	// DirectionDue is when a fork's direction post is due after a new
	// release; DirectionHash fingerprints the inputs of its last post.
	DirectionDue  map[string]time.Time `json:"direction_due,omitempty"`
	DirectionHash map[string]string    `json:"direction_hash,omitempty"`
	// PrioHash fingerprints PRIORITIES.md of the aeman fork; PrioPending
	// is a priorities update not posted yet (the model was busy).
	PrioHash    string      `json:"prio_hash,omitempty"`
	PrioPending *prioUpdate `json:"prio_pending,omitempty"`
	// CatchUp is the period of an anchor's one catch-up run: an anchor
	// marked done whose page was never written runs once more.
	CatchUp map[string]string `json:"catch_up,omitempty"`
	// AgentStateSig fingerprints the last written agent-state.json.
	AgentStateSig string `json:"agent_state_sig,omitempty"`
}

// Agent is the running kvaps.
type Agent struct {
	cfg    Config
	log    *slog.Logger
	st     State
	pcg    *rand.PCG
	rng    *rand.Rand
	topics []topics.Topic
}

// New loads the state (or starts a fresh one) and the topic seed list.
func New(cfg Config) (*Agent, error) {
	if cfg.Loc == nil {
		cfg.Loc = time.Local
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.PollEvery <= 0 {
		cfg.PollEvery = 10 * time.Minute
	}
	if cfg.Lookback <= 0 {
		cfg.Lookback = 3 * time.Hour
	}
	if cfg.LLM == nil || cfg.GitHub == nil {
		return nil, errors.New("agent: LLM and GitHub are required")
	}
	t, err := topics.All()
	if err != nil {
		return nil, fmt.Errorf("agent: topics: %w", err)
	}
	a := &Agent{cfg: cfg, log: cfg.Log, topics: t}
	if err := a.load(); err != nil {
		return nil, err
	}
	return a, nil
}

func (a *Agent) now() time.Time { return a.cfg.Now().In(a.cfg.Loc) }

func (a *Agent) load() error {
	data, err := overlay.ReadOptional(a.cfg.StatePath)
	if err != nil {
		return fmt.Errorf("agent: read state: %w", err)
	}
	if data != nil {
		if err := json.Unmarshal(data, &a.st); err != nil {
			return fmt.Errorf("agent: decode state: %w", err)
		}
	}
	if a.st.Seed == 0 {
		a.st.Seed = a.cfg.Seed
		if a.st.Seed == 0 {
			a.st.Seed = time.Now().UnixNano() & (1<<31 - 1)
		}
		a.st.Mood = DefaultMood()
		a.st.MoodAt = a.now()
	}
	a.pcg = rand.NewPCG(uint64(a.st.Seed), 0x6b76617073) //nolint:gosec // seed is non-negative
	if len(a.st.RNG) > 0 {
		if err := a.pcg.UnmarshalBinary(a.st.RNG); err != nil {
			return fmt.Errorf("agent: restore rng: %w", err)
		}
	}
	a.rng = rand.New(a.pcg) //nolint:gosec // personality, not security
	if a.st.Done == nil {
		a.st.Done = map[string]string{}
	}
	if a.st.CatchUp == nil {
		a.st.CatchUp = map[string]string{}
	}
	if a.st.DirectionDue == nil {
		a.st.DirectionDue = map[string]time.Time{}
	}
	if a.st.DirectionHash == nil {
		a.st.DirectionHash = map[string]string{}
	}
	a.st.GitHub.init()
	a.log.Info("agent state", "seed", a.st.Seed, "mood", a.st.Mood, "restored", data != nil)
	return nil
}

func (a *Agent) save() error {
	rng, err := a.pcg.MarshalBinary()
	if err != nil {
		return err
	}
	a.st.RNG = rng
	a.writeAgentState()
	data, err := json.MarshalIndent(a.st, "", "  ")
	if err != nil {
		return err
	}
	return overlay.WriteAtomic(a.cfg.StatePath, data)
}

// actionSeed draws the seed of one action; everything random inside the
// action comes from the returned generator, so the seed in the log entry
// reproduces it.
func (a *Agent) actionSeed() (int64, *rand.Rand) {
	seed := a.rng.Int64N(1 << 31)
	return seed, rand.New(rand.NewPCG(uint64(seed), 0x6b76617073)) //nolint:gosec // see above
}

// stepMood advances the walk to now.
func (a *Agent) stepMood() {
	now := a.now()
	if !a.st.MoodAt.IsZero() {
		a.setMood(a.st.Mood.Step(a.rng, now.Sub(a.st.MoodAt).Hours()))
	}
	a.st.MoodAt = now
}

func (a *Agent) nudge(d Mood) { a.setMood(a.st.Mood.Nudge(d)) }

// Run is the main loop: GitHub every PollEvery, anchors when due, a
// weighted routine every 20–90 minutes. One thing at a time, so the model
// never gets two agent requests at once.
func (a *Agent) Run(ctx context.Context) error {
	if a.st.NextTick.IsZero() {
		a.st.NextTick = a.now().Add(time.Duration(a.rng.Int64N(int64(10 * time.Minute))))
	}
	for {
		now := a.now()
		if !now.Before(a.st.NextPoll) {
			a.st.NextPoll = now.Add(a.cfg.PollEvery)
			_ = a.pollGitHub(ctx) // logged inside
		}
		if a.confusionPending() {
			// Confusion just crossed ConfusedHigh: say so now, not on a
			// random tick. A busy model is retried on the next pass.
			if err := a.runRoutine(ctx, RoutineAeman); !errors.Is(err, ErrBusy) {
				a.st.ConfusionPosted = true
			}
		}
		quota := errors.Is(a.writerReady(), ErrQuota)
		if !quota {
			a.runDueDirections(ctx)
		}
		if !quota {
			// Every anchor writes long texts: while the writer's quota is
			// exhausted they wait for the backoff to pass.
			a.runDueAnchors(ctx)
		}
		if !a.now().Before(a.st.NextTick) {
			a.stepMood()
			r := Pick(a.rng, Weights(a.st.Mood, a.blogEligible()))
			if r == RoutineAeman && a.st.ConfusionPosted {
				r = RoutineChatter // already said it this episode
			}
			_ = a.runRoutine(ctx, r) // logged inside
			a.st.NextTick = a.now().Add(NextTick(a.rng))
			a.log.Info("next tick", "at", a.st.NextTick.Format(time.RFC3339))
		}
		if err := a.save(); err != nil {
			a.log.Error("save state", "err", err)
		}
		wake := minTime(a.st.NextPoll, a.st.NextTick, a.now().Add(time.Minute))
		if err := sleepCtx(ctx, time.Until(wake)); err != nil {
			return nil //nolint:nilerr // context cancelled: clean shutdown
		}
	}
}

// runDueAnchors runs every anchor whose time in the current period has
// passed: once when it has not run in this period (also right after a
// restart past its time), and once more when it ran but its page is
// missing. A busy model or an exhausted quota is retried on the next pass;
// any other failure (gates, duplicates) gives up for this period.
func (a *Agent) runDueAnchors(ctx context.Context) {
	for _, an := range Anchors {
		now := a.now()
		period := an.Period(now)
		switch {
		case an.Due(now, a.st.Seed, a.st.Done[an.Name]):
			a.log.Info("anchor due", "anchor", an.Name, "period", period, "last", a.st.Done[an.Name])
		case a.st.Done[an.Name] == period && a.st.CatchUp[an.Name] != period && !a.anchorWritten(an.Name, now):
			if _, ok := an.Last(now, a.st.Seed); !ok {
				continue
			}
			a.st.CatchUp[an.Name] = period
			a.log.Info("anchor catch-up: done but nothing written", "anchor", an.Name, "period", period)
		default:
			continue
		}
		if err := a.runAnchor(ctx, an.Name); !errors.Is(err, ErrBusy) && !errors.Is(err, ErrQuota) {
			a.st.Done[an.Name] = an.Period(a.now())
		}
	}
}

// anchorWritten reports whether the anchor's page for the period of now
// exists: today's idea or daily report, this ISO week's weekly report.
// Anchors without one page (direction) count as written.
func (a *Agent) anchorWritten(name string, now time.Time) bool {
	switch name {
	case "idea":
		date := now.Format("2006-01-02")
		for _, root := range a.contentRoots() {
			if m, _ := filepath.Glob(filepath.Join(root, "ideas", date+"-*.md")); len(m) > 0 {
				return true
			}
		}
		return false
	case "daily":
		return a.pageExists("reports/" + now.Format("2006-01-02") + "-daily.md")
	case "weekly":
		_, w := now.ISOWeek()
		for d := now; ; d = d.AddDate(0, 0, -1) {
			if _, dw := d.ISOWeek(); dw != w {
				return false
			}
			if a.pageExists("reports/" + d.Format("2006-01-02") + "-weekly.md") {
				return true
			}
		}
	}
	return true
}

func minTime(ts ...time.Time) time.Time {
	m := ts[0]
	for _, t := range ts[1:] {
		if t.Before(m) {
			m = t
		}
	}
	return m
}

func (a *Agent) blogEligible() bool {
	if !a.cfg.Blog || a.cfg.Writer == nil || a.writerReady() != nil {
		return false
	}
	return a.st.LastBlog.IsZero() || a.now().Sub(a.st.LastBlog) >= BlogGap
}

// Once runs the named steps one after another ("github", "idea", "daily",
// "weekly", "direction", "chatter", "bizimpact", "aeman", "blog") and saves
// the state.
func (a *Agent) Once(ctx context.Context, steps []string) error {
	var errs []error
	for _, s := range steps {
		a.stepMood()
		var err error
		switch s {
		case "github":
			err = a.pollGitHub(ctx)
		case "idea", "daily", "weekly", "direction":
			err = a.runAnchor(ctx, s)
		case string(RoutineChatter), string(RoutineBizImpact), string(RoutineAeman), string(RoutineBlog):
			err = a.runRoutine(ctx, Routine(s))
		default:
			err = fmt.Errorf("unknown step %q", s)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", s, err))
		}
	}
	if err := a.save(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (a *Agent) runAnchor(ctx context.Context, name string) error {
	var err error
	switch name {
	case "idea":
		err = a.doIdea(ctx)
	case "daily":
		err = a.doReport(ctx, false)
	case "weekly":
		err = a.doReport(ctx, true)
	case "direction":
		err = a.doDirections(ctx)
	}
	if err != nil {
		a.log.Warn("anchor skipped", "anchor", name, "err", err)
	}
	return err
}

func (a *Agent) runRoutine(ctx context.Context, r Routine) error {
	a.log.Info("routine", "name", string(r), "mood", a.st.Mood)
	var err error
	switch r {
	case RoutineChatter:
		err = a.doChatter(ctx)
	case RoutineBizImpact:
		err = a.doBizImpact(ctx)
	case RoutineAeman:
		err = a.doAeman(ctx)
	case RoutineBlog:
		if !a.cfg.Blog || a.cfg.Writer == nil {
			err = errors.New("blog is off (AGENT_BLOG) or no writer model (WRITER_*)")
			break
		}
		if err = a.writerReady(); err != nil {
			break
		}
		err = a.doBlog(ctx)
	}
	if err != nil {
		a.log.Warn("routine skipped", "name", string(r), "err", err)
	}
	return err
}

// Entry is one log record in data/activity.json (see SPEC-site.md).
type Entry struct {
	ID        string `json:"id"`
	TS        string `json:"ts"`
	Channel   string `json:"channel"`
	Author    string `json:"author"`
	Category  string `json:"category"`
	Where     string `json:"where"`
	WhereEN   string `json:"where_en,omitempty"`
	What      string `json:"what"`
	WhatEN    string `json:"what_en"`
	Result    string `json:"result"`
	Link      string `json:"link"`
	Seed      int64  `json:"seed"`
	Mood      Mood   `json:"mood"`
	Milestone string `json:"milestone,omitempty"`
	Event     string `json:"event,omitempty"`
	SHA       string `json:"sha,omitempty"`
	Tag       string `json:"tag,omitempty"`
	Number    int    `json:"number,omitempty"`
	Generated bool   `json:"generated"`
}

// newEntry fills id, time, mood and seed. ts may be zero for "now".
func (a *Agent) newEntry(seed int64, ts time.Time) Entry {
	now := a.now()
	if ts.IsZero() || ts.After(now) {
		ts = now
	}
	ts = ts.In(a.cfg.Loc)
	day := now.Format("2006-01-02")
	if a.st.SeqDay != day {
		a.st.SeqDay, a.st.Seq = day, 0
	}
	a.st.Seq++
	return Entry{
		ID:        fmt.Sprintf("%s-a%03d", day, a.st.Seq),
		TS:        ts.Format(time.RFC3339),
		Result:    "done",
		Seed:      seed,
		Mood:      a.st.Mood,
		Generated: true,
	}
}

func (a *Agent) overlayPath(rel string) string { return filepath.Join(a.cfg.Overlay, rel) }

// appendEntries adds entries to the overlay log.
func (a *Agent) appendEntries(es ...Entry) error {
	if len(es) == 0 {
		return nil
	}
	path := a.overlayPath(overlay.ActivityFile)
	data, err := overlay.ReadOptional(path)
	if err != nil {
		return err
	}
	var all []json.RawMessage
	if len(data) > 0 {
		if err := json.Unmarshal(data, &all); err != nil {
			return fmt.Errorf("agent: overlay activity: %w", err)
		}
	}
	for _, e := range es {
		raw, err := marshalNoEscape(e)
		if err != nil {
			return err
		}
		all = append(all, raw)
	}
	out, err := marshalNoEscape(all)
	if err != nil {
		return err
	}
	for _, e := range es {
		a.log.Info("entry", "id", e.ID, "channel", e.Channel, "seed", e.Seed, "what", e.What, "what_en", e.WhatEN)
	}
	return overlay.WriteAtomic(path, out)
}

func marshalNoEscape(v any) ([]byte, error) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return []byte(b.String()), nil
}

// ownEntries returns the agent's entries since t.
func (a *Agent) ownEntries(since time.Time) []Entry {
	data, err := overlay.ReadOptional(a.overlayPath(overlay.ActivityFile))
	if err != nil || len(data) == 0 {
		return nil
	}
	var all []Entry
	if err := json.Unmarshal(data, &all); err != nil {
		return nil
	}
	var out []Entry
	for _, e := range all {
		if t, err := time.Parse(time.RFC3339, e.TS); err == nil && !t.Before(since) {
			out = append(out, e)
		}
	}
	return out
}

// Status is data/status.json.
type Status struct {
	Updated  string `json:"updated"`
	Status   string `json:"status"`
	StatusEN string `json:"status_en"`
	Mood     Mood   `json:"mood"`
}

func (a *Agent) setStatus(ru, en string) {
	s := Status{Updated: a.now().Format(time.RFC3339), Status: ru, StatusEN: en, Mood: a.st.Mood}
	data, err := marshalNoEscape(s)
	if err == nil {
		err = overlay.WriteAtomic(a.overlayPath(overlay.StatusFile), data)
	}
	if err != nil {
		a.log.Error("write status", "err", err)
	}
}

// pageExists reports whether a content page exists in the base sources or
// the overlay. With Force, only the overlay counts.
func (a *Agent) pageExists(rel string) bool {
	for _, root := range a.contentRoots() {
		if _, err := os.Stat(filepath.Join(root, rel)); err == nil {
			return true
		}
	}
	return false
}

// contentRoots are the overlay's content/ and, without Force, the base
// sources' content/.
func (a *Agent) contentRoots() []string {
	roots := []string{filepath.Join(a.cfg.Overlay, overlay.ContentDir)}
	if !a.cfg.Force && a.cfg.SiteSrc != "" {
		roots = append(roots, filepath.Join(a.cfg.SiteSrc, "content"))
	}
	return roots
}

func (a *Agent) writePage(rel string, body string) error {
	return overlay.WriteAtomic(filepath.Join(a.cfg.Overlay, overlay.ContentDir, rel), []byte(body))
}

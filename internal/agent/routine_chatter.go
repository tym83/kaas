package agent

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
	"unicode"
)

// chatterThemes are convictions kvaps talks about in #general when nothing
// concrete is going on (persona/chat-system.md, CONVICTIONS).
var chatterThemes = []string{
	"simpler systems are more stable; tools should simplify work",
	"Ready does not mean it works: ask what question a green signal really answers",
	"your own forks move at your own pace: green gates, merge to main, ship the release yourself",
	"a snapshot is not a backup, a backup is not DR",
	"an AI agent without tests and a linter creates chaos faster than a human",
	"there are no three priorities, there is one order",
	"finishing work beats starting new work",
	"nodes are cattle; Talos for reproducibility",
	"replicate at one layer only",
	"a process change is a small reversible experiment",
	"a rule held by a technical barrier beats a rule held by discipline",
	"every task has one owner",
}

// chatterStatus are status lines after chatter (RU, EN).
var chatterStatus = [][2]string{
	{"разбираю, что накоммитил форк за утро", "going through what the fork committed this morning"},
	{"читаю диффы в cozystack-drift", "reading diffs in cozystack-drift"},
	{"смотрю план дня в aeman", "looking at today's plan in aeman"},
	{"думаю, что выкинуть из бэклога", "thinking about what to drop from the backlog"},
	{"гоняю тесты форка локально", "running the fork's tests locally"},
}

// recentEvent picks a random real event from the last window, if any.
func (a *Agent) recentEvent(r *rand.Rand, window time.Duration) (GHEvent, bool) {
	evs := a.st.GitHub.Since(a.now().Add(-window))
	if len(evs) == 0 {
		return GHEvent{}, false
	}
	return evs[r.IntN(len(evs))], true
}

func describeEvent(e GHEvent) string {
	switch e.Kind {
	case "commit":
		return fmt.Sprintf("commit %s in %s: %s", short(e.SHA), e.Repo, e.Title)
	case "release":
		return fmt.Sprintf("release %s in %s", e.Tag, e.Repo)
	default:
		return fmt.Sprintf("pull request #%d in %s: %s", e.Number, e.Repo, e.Title)
	}
}

// doChatter posts a short #general remark.
func (a *Agent) doChatter(ctx context.Context) error {
	seed, r := a.actionSeed()
	var subject string
	where := ""
	if ev, ok := a.recentEvent(r, 48*time.Hour); ok && r.Float64() < 0.5 {
		subject = "this recent change in your fork: " + describeEvent(ev) + ". Say what you think of it."
		where = ev.Repo
	} else {
		subject = "this conviction of yours: " + chatterThemes[r.IntN(len(chatterThemes))] + ". Tie it to something concrete from daily work, not a slogan."
	}
	prompt := fmt.Sprintf(`Your mood: %s.
Write one short remark for the #general channel of your work log about %s
One or two sentences, at most 30 words, like a message to colleagues: an opinion or an observation, not a description of a change. No greeting, no hashtags.

Examples of the tone:
RU: Две P1 в одном плане. Ну... как будто бы это уже сигнал. Пока работаю.
EN: Two P1s in one plan. Well... that already feels like a signal. Working for now.
RU: Не дали запушить в main, открыл PR :) Main там защищён, и это правильно.
EN: Wasn't allowed to push to main, opened a PR :) Main is protected there, and that's right.`, moodWords(a.st.Mood), subject)
	ru, en, err := a.genPair(ctx, r, "chatter", prompt,
		Gate{Lang: "ru", MinRunes: 15, MaxRunes: 260, Chat: true},
		Gate{Lang: "en", MinRunes: 15, MaxRunes: 260, Chat: true})
	if err != nil {
		return err
	}
	e := a.newEntry(seed, time.Time{})
	e.Channel, e.Author, e.Category, e.Where = "#general", "kvaps", "process", where
	e.What, e.WhatEN = upperFirst(ru), upperFirst(en)
	a.nudge(nudgeChatter)
	if err := a.appendEntries(e); err != nil {
		return err
	}
	s := chatterStatus[r.IntN(len(chatterStatus))]
	a.setStatus(s[0], s[1])
	return nil
}

// bizFallback are mundane tasks to ask about when the forks were quiet.
var bizFallback = []string{
	"rename the sandbox tenant",
	"repaint the vote button on the site",
	"bump Cilium in the sandbox to the latest patch",
	"add a dark theme to the log page",
	"move the CI runners to bigger nodes",
}

// doBizImpact asks «а какой у этого бизнес-импакт?» about a real recent
// change (DESIGN §5.7). Every third question without an answer confuses him.
func (a *Agent) doBizImpact(ctx context.Context) error {
	seed, r := a.actionSeed()
	where := ""
	var subject string
	if ev, ok := a.recentEvent(r, 72*time.Hour); ok {
		subject = "this change that just landed in your fork: " + describeEvent(ev)
		where = ev.Repo
	} else {
		subject = "this task someone just gave you: " + bizFallback[r.IntN(len(bizFallback))]
	}
	prompt := fmt.Sprintf(`You are about to question %s.
Write one sentence (at most 20 words) that names the change or task in your own words, as a lead-in to asking about its business impact. Do not ask the question itself, it is appended automatically.

Examples of the tone:
RU: Пришла задача «перекрасить кнопку голосования на сайте».
EN: A task came in: "repaint the vote button on the site".
RU: Форк научил Alerta сбрасывать пароль админа при каждом старте.
EN: The fork taught Alerta to reset the admin password on every start.`, subject)
	ru, en, err := a.genPair(ctx, r, "bizimpact", prompt,
		Gate{Lang: "ru", MinRunes: 10, MaxRunes: 200, Chat: true},
		Gate{Lang: "en", MinRunes: 10, MaxRunes: 200, Chat: true})
	if err != nil {
		return err
	}
	e := a.newEntry(seed, time.Time{})
	e.Channel, e.Author, e.Category, e.Where = "#general", "kvaps", "process", where
	e.What = upperFirst(sentence(ru)) + " А какой у этого бизнес-импакт?"
	e.WhatEN = upperFirst(sentence(en)) + " What's the business impact of this?"
	e.Result = "in-progress"
	a.st.BizAsked++
	if a.st.BizAsked%3 == 0 {
		a.nudge(nudgeBizThird)
	} else {
		a.nudge(nudgeBizAsked)
	}
	if err := a.appendEntries(e); err != nil {
		return err
	}
	a.setStatus("жду ответа про бизнес-импакт", "waiting for an answer about business impact")
	return nil
}

// sentence makes sure a model line ends like a sentence.
func sentence(s string) string {
	s = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(s), "?"))
	if s == "" {
		return s
	}
	if !strings.ContainsAny(s[len(s)-1:], ".!…") {
		s += "."
	}
	return s
}

// doAeman is priorityConfusion (DESIGN §5.4): «запутался в приоритетах,
// пойду доработаю aeman».
func (a *Agent) doAeman(ctx context.Context) error {
	seed, r := a.actionSeed()
	var facts []string
	if a.st.BizAsked > 0 {
		facts = append(facts, fmt.Sprintf("%d of your business impact questions got no answer", a.st.BizAsked))
	}
	for _, repo := range a.repos() {
		if n := a.st.GitHub.OpenPRs[repo]; n > 0 {
			facts = append(facts, fmt.Sprintf("%d open pull requests in %s", n, repo))
		}
		if n := len(a.st.GitHub.Since(a.now().Add(-24 * time.Hour))); n > 0 && strings.Contains(repo, "cozystack") {
			facts = append(facts, fmt.Sprintf("%d new events in the forks over the last day, none of them prioritized", n))
		}
	}
	facts = append(facts, "the day plan has more tasks in progress than the WIP limit")
	prompt := fmt.Sprintf(`Facts: %s.
You got lost in priorities. Write the reason in one short clause (at most 18 words) based only on these facts, without an introduction. It is inserted after "Запутался в приоритетах:" / "Got lost in priorities:".`, strings.Join(facts, "; "))
	ru, en, err := a.genPair(ctx, r, "aeman", prompt,
		Gate{Lang: "ru", MinRunes: 10, MaxRunes: 200, Chat: true},
		Gate{Lang: "en", MinRunes: 10, MaxRunes: 200, Chat: true})
	if err != nil {
		return err
	}
	e := a.newEntry(seed, time.Time{})
	e.Channel, e.Author, e.Category, e.Where = "#aeman", "kvaps", "aeman", a.aemanRepo()
	e.What = "Запутался в приоритетах: " + lowerFirst(sentence(ru)) + " Пойду доработаю aeman."
	e.WhatEN = "Got lost in priorities: " + lowerFirst(sentence(en)) + " Going to improve aeman."
	e.Result = "in-progress"
	a.st.BizAsked = 0
	a.nudge(nudgeAeman)
	if err := a.appendEntries(e); err != nil {
		return err
	}
	a.setStatus("дорабатываю aeman: сортировка плана по импакту", "improving aeman: sorting the plan by impact")
	return nil
}

func upperFirst(s string) string {
	r := []rune(s)
	if len(r) > 0 {
		r[0] = unicode.ToUpper(r[0])
	}
	return string(r)
}

func lowerFirst(s string) string {
	r := []rune(s)
	if len(r) > 1 && !unicode.IsUpper(r[1]) {
		r[0] = []rune(strings.ToLower(string(r[0])))[0]
	}
	return string(r)
}

// aemanRepo is the watched aeman fork (kvaps-lab/aeman-drift by default).
func (a *Agent) aemanRepo() string {
	for _, r := range a.repos() {
		if strings.Contains(r, "aeman") {
			return r
		}
	}
	return "kvaps-lab/aeman-drift"
}

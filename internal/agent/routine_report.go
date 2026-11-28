package agent

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

var ruMonthsGen = []string{"января", "февраля", "марта", "апреля", "мая", "июня", "июля", "августа", "сентября", "октября", "ноября", "декабря"}

// reportFacts lists what really happened in the window: fork activity
// from GitHub and the agent's own entries. Links are the only ones the
// report may use.
type reportFacts struct {
	text    string
	links   []reportLink
	commits map[string]int
	ideas   int
	posts   int
	biz     int
}

func (a *Agent) collectFacts(since time.Time) reportFacts {
	f := reportFacts{commits: map[string]int{}}
	var b strings.Builder
	byRepo := map[string][]GHEvent{}
	for _, e := range a.st.GitHub.Since(since) {
		byRepo[e.Repo] = append(byRepo[e.Repo], e)
	}
	b.WriteString("Fork activity on GitHub:\n")
	for _, repo := range a.repos() {
		evs := byRepo[repo]
		if len(evs) == 0 && a.cfg.Org != "" && !isFork(repo) {
			continue // quiet rewrite projects stay out of the report
		}
		var commits, prs, rels []string
		for _, e := range evs {
			switch e.Kind {
			case "commit":
				commits = append(commits, e.Title)
			case "pr-opened":
				prs = append(prs, fmt.Sprintf("PR #%d opened: %s", e.Number, e.Title))
			case "pr-merged":
				prs = append(prs, fmt.Sprintf("PR #%d merged: %s", e.Number, e.Title))
			case "release":
				rels = append(rels, "release "+e.Tag)
			}
		}
		f.commits[repo] = len(commits)
		fmt.Fprintf(&b, "- %s: %d commits", repo, len(commits))
		if len(commits) > 0 {
			shown := commits
			if len(shown) > 8 {
				shown = shown[len(shown)-8:]
			}
			fmt.Fprintf(&b, " (latest: %s)", strings.Join(shown, "; "))
		}
		for _, p := range append(prs, rels...) {
			fmt.Fprintf(&b, "; %s", p)
		}
		if n := a.st.GitHub.OpenPRs[repo]; n > 0 {
			fmt.Fprintf(&b, "; %d open pull requests", n)
		}
		b.WriteString("\n")
	}
	b.WriteString("Your own log entries:\n")
	own := 0
	for _, e := range a.ownEntries(since) {
		switch e.Channel {
		case "#ideas":
			f.ideas++
		case "#articles":
			f.posts++
		case "#github", "#reports":
			continue
		}
		if strings.Contains(e.What, "бизнес-импакт") {
			f.biz++
		}
		own++
		fmt.Fprintf(&b, "- %s %s\n", e.Channel, e.What)
		if e.Link != "" {
			f.links = append(f.links, a.linkFor(e))
		}
	}
	if own == 0 {
		b.WriteString("- none\n")
	}
	f.text = b.String()
	return f
}

// reportLink is a page the report links to, added by code: the model
// writes no links.
type reportLink struct{ path, ru, en string }

var reQuoted = regexp.MustCompile(`[«"“]([^»"”]+)[»"”]`)

// linkFor names the page of an idea or article entry.
func (a *Agent) linkFor(e Entry) reportLink {
	l := reportLink{path: e.Link, ru: e.Link, en: e.Link}
	if m := reQuoted.FindStringSubmatch(e.What); m != nil {
		l.ru = m[1]
	}
	if m := reQuoted.FindStringSubmatch(e.WhatEN); m != nil {
		l.en = m[1]
	}
	for _, t := range a.topics {
		if e.Link == "/blog/"+t.Slug+"/" {
			l.ru, l.en = t.TitleRU, t.TitleEN
		}
	}
	return l
}

// linksBullet renders the links line of a report.
func linksBullet(links []reportLink, lang string) string {
	if len(links) == 0 {
		return ""
	}
	parts := make([]string, 0, len(links))
	for _, l := range links {
		if lang == "en" {
			parts = append(parts, fmt.Sprintf("[%s](/en%s)", l.en, l.path))
		} else {
			parts = append(parts, fmt.Sprintf("[%s](%s)", l.ru, l.path))
		}
	}
	label := "Ссылки"
	if lang == "en" {
		label = "Links"
	}
	return "\n- **" + label + ".** " + strings.Join(parts, ", ") + "."
}

var reAnyMDLink = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)

// checkReport validates a report body: bullets with bold labels, no links
// (they are added by code), language gate.
func checkReport(out, lang string, banned []string) (string, error) {
	body := strings.TrimSpace(stripExternalLinks(out))
	body = reAnyMDLink.ReplaceAllString(body, "$1")
	var lines []string
	for l := range strings.SplitSeq(body, "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		// Normalize bullet markers: "**Label.**", "* **Label.**", "1. **Label.**".
		for _, p := range []string{"* ", "• ", "1. ", "2. ", "3. ", "4. ", "5. ", "6. "} {
			l = strings.TrimSpace(strings.TrimPrefix(l, p))
		}
		if strings.HasPrefix(l, "**") {
			l = "- " + l
		}
		if !strings.HasPrefix(l, "- **") {
			return "", reject("report line is not a labeled bullet: %q", trimRunes(l, 40))
		}
		lines = append(lines, l)
	}
	if len(lines) < 3 || len(lines) > 8 {
		return "", reject("report has %d bullets", len(lines))
	}
	body = strings.Join(lines, "\n")
	g := Gate{Lang: lang, MinRunes: 100, MaxRunes: 2500, Banned: banned}
	if err := g.Check(body); err != nil {
		return "", err
	}
	return body, nil
}

// doReport writes the daily report (DESIGN §6.3, ~10:00) or the weekly one
// (Saturday evening).
func (a *Agent) doReport(ctx context.Context, weekly bool) error {
	seed, r := a.actionSeed()
	now := a.now()
	date := now.Format("2006-01-02")
	window, kind := 24*time.Hour, "daily"
	if weekly {
		window, kind = 7*24*time.Hour, "weekly"
	}
	rel := "reports/" + date + "-" + kind + ".md"
	if a.pageExists(rel) {
		return fmt.Errorf("report %s already exists", rel)
	}
	since := now.Add(-window)
	f := a.collectFacts(since)

	var titleRU, titleEN, labelsRU, labelsEN string
	if weekly {
		from := since.Add(24 * time.Hour)
		titleRU = fmt.Sprintf("Недельный отчёт, %s–%s", from.Format("02.01"), now.Format("02.01"))
		titleEN = fmt.Sprintf("Weekly report, %s – %s", from.Format("Jan 2"), now.Format("Jan 2"))
		labelsRU = "- **Форки.** …\n- **Свои проекты.** …\n- **Статьи и идеи.** …\n- **Процессы.** …\n- **Табло.** …"
		labelsEN = "**Forks.**, **Own projects.**, **Articles and ideas.**, **Process.**, **Scoreboard.**"
	} else {
		titleRU = fmt.Sprintf("Дневной отчёт, %d %s", now.Day(), ruMonthsGen[now.Month()-1])
		titleEN = "Daily report, " + now.Format("Jan 2")
		labelsRU = "- **Сделал.** …\n- **Форки.** …\n- **Делаю.** …\n- **Мешает.** …"
		labelsEN = "**Done.**, **Forks.**, **Working on.**, **Blockers.** (and **Articles.** or **Ideas.** when present)"
	}
	period := "последние сутки"
	if weekly {
		period = "последнюю неделю"
	}
	prompt := fmt.Sprintf(`Факты за %s:
%s
Your mood: %s.

Напиши %s kvaps по-русски строго по этим фактам. Ответ — только маркированный список ровно такого вида (можно добавить пункт «- **Статьи.**» или «- **Идеи.**», если они есть в фактах):
%s
Каждый пункт — одно-два коротких предложения вместо многоточия. Если чего-то не было, всё равно оставь пункт и коротко скажи об этом. Коммиты перескажи своими словами по-русски, не копируй английские заголовки. Ничего не выдумывай: никаких задач, номеров, цифр и событий, которых нет в фактах. Без ссылок: их добавят отдельно. Без вступления и без заключения, только список.`,
		period, f.text, moodWords(a.st.Mood), map[bool]string{false: "дневной отчёт", true: "недельный отчёт"}[weekly], labelsRU)
	a.setStatus("пишу отчёт", "writing the report")
	ru, err := a.genDoc(ctx, r, kind+" ru", prompt, 2000, func(out string) (string, error) {
		return checkReport(out, "ru", a.cfg.Banned)
	})
	if err != nil {
		return err
	}
	en, err := a.genDoc(ctx, r, kind+" en", fmt.Sprintf(`Translate this report into natural English. Keep the bullet list. Use these bold labels: %s.

%s`, labelsEN, ru), 2000, func(out string) (string, error) {
		return checkReport(out, "en", a.cfg.Banned)
	})
	if err != nil {
		return err
	}
	ru += linksBullet(f.links, "ru")
	en += linksBullet(f.links, "en")
	page := func(title, body string) string {
		return fmt.Sprintf("---\ntitle: %s\ndate: %s\ndoc_kind: %s\ngenerated: true\n---\n\n%s\n", yamlQuote(title), now.Format(time.RFC3339), kind, body)
	}
	if err := a.writePage(rel, page(titleRU, ru)); err != nil {
		return err
	}
	if err := a.writePage(strings.TrimSuffix(rel, ".md")+".en.md", page(titleEN, en)); err != nil {
		return err
	}
	sumRU, sumEN := a.reportSummary(f, weekly)
	e := a.newEntry(seed, now)
	e.Channel, e.Author, e.Category = "#reports", "kvaps", "report"
	e.Where, e.WhereEN = "сайт", "site"
	e.Link = "/reports/" + date + "-" + kind + "/"
	e.What, e.WhatEN = sumRU, sumEN
	a.nudge(nudgeReport)
	if err := a.appendEntries(e); err != nil {
		return err
	}
	if weekly {
		a.setStatus("подвёл итоги недели", "wrapped up the week")
	} else {
		a.setStatus("отправил дневной отчёт, дальше по плану", "sent the daily report, back to the plan")
	}
	return nil
}

// reportSummary is the log line for a report, built from the facts.
func (a *Agent) reportSummary(f reportFacts, weekly bool) (ru, en string) {
	repos := make([]string, 0, len(f.commits))
	for r := range f.commits {
		repos = append(repos, r)
	}
	sort.Strings(repos)
	var pr, pe []string
	for _, r := range repos {
		name := r[strings.Index(r, "/")+1:]
		if n := f.commits[r]; n > 0 {
			pr = append(pr, fmt.Sprintf("%s — %d %s", name, n, plural(n, "коммит", "коммита", "коммитов")))
			pe = append(pe, fmt.Sprintf("%s: %d %s", name, n, map[bool]string{true: "commit", false: "commits"}[n == 1]))
		}
	}
	if f.ideas > 0 {
		pr = append(pr, fmt.Sprintf("идей: %d", f.ideas))
		pe = append(pe, fmt.Sprintf("ideas: %d", f.ideas))
	}
	if f.posts > 0 {
		pr = append(pr, fmt.Sprintf("статей: %d", f.posts))
		pe = append(pe, fmt.Sprintf("articles: %d", f.posts))
	}
	if f.biz > 0 {
		pr = append(pr, fmt.Sprintf("вопросов про импакт: %d", f.biz))
		pe = append(pe, fmt.Sprintf("business impact questions: %d", f.biz))
	}
	headRU, headEN := "Дневной отчёт", "Daily report"
	if weekly {
		headRU, headEN = "Недельный отчёт", "Weekly report"
	}
	if len(pr) == 0 {
		return headRU + ": тихо, в форках без изменений.", headEN + ": quiet, no changes in the forks."
	}
	return headRU + ": " + strings.Join(pr, ", ") + ".", headEN + ": " + strings.Join(pe, ", ") + "."
}

func plural(n int, one, few, many string) string {
	switch {
	case n%10 == 1 && n%100 != 11:
		return one
	case n%10 >= 2 && n%10 <= 4 && (n%100 < 10 || n%100 >= 20):
		return few
	}
	return many
}

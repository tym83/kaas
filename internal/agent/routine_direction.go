package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// A fork's direction post follows a new release after this delay.
const (
	directionDelayMin = time.Hour
	directionDelayMax = 3 * time.Hour
)

// errSkipped marks a routine that had nothing to do (no writer, no
// DIRECTION.md, nothing new); it is logged, not retried.
var errSkipped = errors.New("skipped")

func skipped(format string, a ...any) error {
	return fmt.Errorf("%w: %s", errSkipped, fmt.Sprintf(format, a...))
}

// forkRepos are the watched *-drift forks.
func (a *Agent) forkRepos() []string {
	var out []string
	for _, r := range a.repos() {
		if isFork(r) {
			out = append(out, r)
		}
	}
	return out
}

// forkLabel names a fork in prose: "Cozystack", "aeman", or the repo name.
func forkLabel(repo string) string {
	name := strings.TrimSuffix(repo[strings.Index(repo, "/")+1:], "-drift")
	switch {
	case strings.Contains(name, "cozystack"):
		return "Cozystack"
	case strings.Contains(name, "aeman"):
		return "aeman"
	}
	return name
}

// scheduleDirections plans a direction post a few hours after every new
// release of a fork.
func (a *Agent) scheduleDirections(events []GHEvent) {
	for _, e := range events {
		if e.Kind != "release" || !isFork(e.Repo) {
			continue
		}
		at := e.Time.Add(directionDelayMin + time.Duration(a.rng.Int64N(int64(directionDelayMax-directionDelayMin))))
		if cur, ok := a.st.DirectionDue[e.Repo]; !ok || at.Before(cur) {
			a.st.DirectionDue[e.Repo] = at
			a.log.Info("direction post planned", "repo", e.Repo, "release", e.Tag, "at", at.Format(time.RFC3339))
		}
	}
}

// runDueDirections writes the release-triggered direction posts that are
// due. A busy model or an exhausted quota keeps the post planned.
func (a *Agent) runDueDirections(ctx context.Context) {
	repos := make([]string, 0, len(a.st.DirectionDue))
	for r := range a.st.DirectionDue {
		repos = append(repos, r)
	}
	sort.Strings(repos)
	for _, repo := range repos {
		if a.now().Before(a.st.DirectionDue[repo]) {
			continue
		}
		err := a.doDirection(ctx, repo)
		if errors.Is(err, ErrBusy) || errors.Is(err, ErrQuota) {
			continue
		}
		if err != nil {
			a.log.Info("direction post skipped", "repo", repo, "err", err)
		}
		delete(a.st.DirectionDue, repo)
	}
}

// doDirections is the weekly anchor: one direction post per fork.
func (a *Agent) doDirections(ctx context.Context) error {
	var errs []error
	for _, repo := range a.forkRepos() {
		err := a.doDirection(ctx, repo)
		switch {
		case err == nil:
		case errors.Is(err, errSkipped):
			a.log.Info("direction post skipped", "repo", repo, "err", err)
		default:
			errs = append(errs, fmt.Errorf("%s: %w", repo, err))
		}
	}
	return errors.Join(errs...)
}

// directionFacts reads what the fork says about itself: DIRECTION.md (the
// course), the tail of EVOLUTION.md (what changed) and the latest release.
type directionFacts struct {
	direction, evolution string
	release              ghRelease
	hasRelease           bool
}

func (f directionFacts) hash() string {
	h := sha256.Sum256([]byte(f.direction + "\x00" + f.evolution + "\x00" + f.release.TagName))
	return hex.EncodeToString(h[:8])
}

func (a *Agent) readDirection(ctx context.Context, repo string) (directionFacts, error) {
	var f directionFacts
	gh, st := a.cfg.GitHub, &a.st.GitHub
	dir, found, err := gh.RawFile(ctx, st, repo, "DIRECTION.md", 6000, false)
	if err != nil {
		return f, err
	}
	if !found {
		return f, skipped("%s has no DIRECTION.md yet", repo)
	}
	f.direction = dir
	if f.evolution, _, err = gh.RawFile(ctx, st, repo, "EVOLUTION.md", 3500, true); err != nil {
		a.log.Warn("direction: EVOLUTION.md", "repo", repo, "err", err)
	}
	if f.release, f.hasRelease, err = gh.LatestRelease(ctx, st, repo); err != nil {
		a.log.Warn("direction: latest release", "repo", repo, "err", err)
	}
	return f, nil
}

func directionPrompt(repo string, f directionFacts) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Напиши короткий пост для своего блога по-русски: «Куда я веду форк %s». ", forkLabel(repo))
	fmt.Fprintf(&b, "Это твой собственный независимый форк (%s): ты сам мержишь в main и сам выпускаешь релизы, ни у кого не спрашиваешь одобрения и ничего из него не отправляешь в апстрим. Об этом не нужно оправдываться или рассуждать — просто рассказывай о своём проекте.\n\n", repo)
	b.WriteString("Факты из репозитория форка (кроме них — только общеизвестные вещи):\n\nDIRECTION.md:\n")
	b.WriteString(f.direction)
	if f.evolution != "" {
		b.WriteString("\n\nПоследние записи EVOLUTION.md:\n" + f.evolution)
	}
	if f.hasRelease {
		fmt.Fprintf(&b, "\n\nПоследний релиз: %s", f.release.TagName)
		if f.release.Name != "" && f.release.Name != f.release.TagName {
			fmt.Fprintf(&b, " (%s)", f.release.Name)
		}
		if f.release.Body != "" {
			b.WriteString("\nЗаметки к релизу:\n" + trimRunes(f.release.Body, 2000))
		}
	}
	b.WriteString(`

Формат строго такой:
SUMMARY: <одно предложение по-русски для анонса>
---
<пост: 200–400 слов, 3–5 абзацев, можно один короткий маркированный список. Что форк уже умеет после последних изменений, куда ты ведёшь его дальше и почему именно туда.>

Правила: без заголовков, без ссылок и URL, без таблиц; не выдумывай версии, цифры, флаги и функции, которых нет в фактах. Голос: инженер от первого лица рассказывает коллегам о своём проекте, по-русски живо и связно, без канцелярита.`)
	return b.String()
}

func directionTranslatePrompt(summary, body string) string {
	return fmt.Sprintf(`Translate this blog post from Russian into natural English. Keep the paragraphs and lists. Output in exactly this format:
SUMMARY: <English one sentence>
---
<the body in English>

SUMMARY: %s
---
%s`, summary, body)
}

// checkDirectionPost validates a direction post: summary, a short body
// without headings, links or tables.
func checkDirectionPost(out, lang string, banned []string) (summary, body string, err error) {
	h, body, err := splitHeader(out)
	if err != nil {
		return "", "", err
	}
	summary = h["SUMMARY"]
	body = stripExternalLinks(body)
	if reHeading.MatchString(body) {
		return "", "", reject("headings in a direction post")
	}
	if reTableRow.MatchString(body) {
		return "", "", reject("table in a direction post")
	}
	if err := (Gate{Lang: lang, MinRunes: 600, MaxRunes: 5000, Banned: banned}).Check(body); err != nil {
		return "", "", err
	}
	if err := (Gate{Lang: lang, MinRunes: 30, MaxRunes: 320, Chat: true, Banned: banned}).Check(summary); err != nil {
		return "", "", fmt.Errorf("summary: %w", err)
	}
	return summary, body, nil
}

func directionPage(title, slug, summary string, date time.Time, tags []string, body string) string {
	return fmt.Sprintf("---\ntitle: %s\ndate: %s\nslug: %s\nsummary: %s\ntags: [%s]\ndoc_kind: direction\ngenerated: true\n---\n\n%s\n",
		yamlQuote(title), date.Format(time.RFC3339), slug, yamlQuote(summary), strings.Join(tags, ", "), body)
}

// doDirection writes «Куда я веду форк …» for one fork from its
// DIRECTION.md, EVOLUTION.md and latest release, with the writer model
// only: without one (or before DIRECTION.md exists) it skips quietly.
func (a *Agent) doDirection(ctx context.Context, repo string) error {
	if a.cfg.Writer == nil {
		return skipped("no writer model")
	}
	if err := a.writerReady(); err != nil {
		if errors.Is(err, ErrQuota) {
			return err
		}
		return skipped("writer: %v", err)
	}
	f, err := a.readDirection(ctx, repo)
	if err != nil {
		return err
	}
	if f.hash() == a.st.DirectionHash[repo] {
		return skipped("%s: nothing new since the last direction post", repo)
	}
	seed, r := a.actionSeed()
	now := a.now()
	name := repo[strings.Index(repo, "/")+1:]
	slug := now.Format("2006-01-02") + "-fork-direction-" + name
	rel := "blog/" + slug + ".md"
	if a.pageExists(rel) {
		return skipped("%s already exists", rel)
	}
	label := forkLabel(repo)
	titleRU, titleEN := "Куда я веду форк "+label, "Where I'm taking the "+label+" fork"
	a.setStatus("пишу, куда веду форк "+label, "writing where I'm taking the "+label+" fork")
	var sumRU, bodyRU string
	_, err = a.genDocWith(ctx, a.cfg.Writer, r, "direction ru "+repo, directionPrompt(repo, f), 2500, func(out string) (string, error) {
		s, b, err := checkDirectionPost(out, "ru", a.cfg.Banned)
		sumRU, bodyRU = s, b
		return "", err
	})
	if err != nil {
		return err
	}
	var sumEN, bodyEN string
	_, err = a.genDocWith(ctx, a.cfg.Writer, r, "direction en "+repo, directionTranslatePrompt(sumRU, bodyRU), 2500, func(out string) (string, error) {
		s, b, err := checkDirectionPost(out, "en", a.cfg.Banned)
		sumEN, bodyEN = s, b
		return "", err
	})
	if err != nil {
		return err
	}
	tags := []string{normSlug(label), "fork"}
	if err := a.writePage(rel, directionPage(titleRU, slug, sumRU, now, tags, bodyRU)); err != nil {
		return err
	}
	if err := a.writePage("blog/"+slug+".en.md", directionPage(titleEN, slug, sumEN, now, tags, bodyEN)); err != nil {
		return err
	}
	a.st.DirectionHash[repo] = f.hash()
	link := "/blog/" + slug + "/"
	post := a.newEntry(seed, now)
	post.Channel, post.Author, post.Category, post.Milestone = "#articles", "kvaps", "article", "article"
	post.Where, post.WhereEN = "блог", "blog"
	post.Link = link
	post.What = "Статья: " + titleRU + ". " + sumRU
	post.WhatEN = "Article: " + titleEN + ". " + sumEN
	general := a.newEntry(seed, now)
	general.Channel, general.Author, general.Category, general.Where = "#general", "kvaps", "fork", repo
	general.Link = link
	general.What = "Написал, куда веду форк " + label + ": " + lowerFirst(sentence(sumRU))
	general.WhatEN = "Wrote down where I'm taking the " + label + " fork: " + lowerFirst(sentence(sumEN))
	a.nudge(nudgeArticle)
	if err := a.appendEntries(post, general); err != nil {
		return err
	}
	a.setStatus("рассказал, куда веду форк "+label, "posted where I'm taking the "+label+" fork")
	return nil
}

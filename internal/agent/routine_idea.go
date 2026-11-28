package agent

import (
	"context"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Idea sections, in order (SPEC-site.md).
var (
	ideaSectionsRU = []string{"Проблема", "Почему сейчас", "Почему это круто", "Как сделать", "Кто уже пробовал", "Первые клиенты", "Что убьёт идею"}
	ideaSectionsEN = []string{"Problem", "Why now", "Why it's cool", "How to build it", "Who has tried", "First customers", "What kills it"}
)

// ideaAngles spread daily ideas over infrastructure areas.
var ideaAngles = []string{
	"storage and backups for small providers",
	"networking and multi-datacenter operation",
	"GPU and AI inference infrastructure",
	"observability that does not lie",
	"developer platforms on Kubernetes",
	"bare-metal and hardware lifecycle",
	"databases as a managed service",
	"security and compliance automation for infrastructure",
	"edge and on-premise clusters",
	"energy and cost of running compute",
	"operating AI agents on real infrastructure",
	"open source maintainership and supply chain",
	"incident response and postmortems",
	"virtualization and VM workloads on Kubernetes",
	"testing and chaos engineering for platforms",
}

// reHype rejects the buzzword ideas a small model likes to fall back to.
var reHype = regexp.MustCompile(`(?i)(токен|блокчейн|nft|крипт|web3|token|blockchain|crypto|метавселен|metaverse)`)

// reClaim catches invented quantitative claims: percentages, «в N раз»,
// "10x", "N times". Go's \b is ASCII-only, so Russian words anchor on spaces. Ideas have no sources, so no such figure can be backed
// by one; money amounts are caught by the price gate.
var reClaim = regexp.MustCompile(`(?i)(\d+([.,]\d+)?\s?(%|процент|percent)|(^|\s)в\s+\d+([.,]\d+)?\s+раз|\d+([.,]\d+)?\s?-?кратн|\b\d+([.,]\d+)?\s?[x×]\b|\b\d+([.,]\d+)?\s+times\b|\b\d+-fold\b|(^|\s)(в|на)\s+(два|три|четыре|пять|десять)\s+раз|\b(two|three|four|five|ten)\s+times\b)`)

type idea struct {
	title, slug, oneliner string
	tags                  []string
	body                  string
}

// parseIdea checks a generated idea page: header fields, the fixed
// sections in order, length and the language gate.
func parseIdea(out string, sections []string, lang string, banned []string) (idea, error) {
	h, body, err := splitHeader(out)
	if err != nil {
		return idea{}, err
	}
	body = stripExternalLinks(body)
	it := idea{title: h["TITLE"], slug: normSlug(h["SLUG"]), oneliner: h["ONELINER"], tags: tagList(h["TAGS"]), body: body}
	if it.title == "" || it.oneliner == "" {
		return idea{}, reject("missing TITLE or ONELINER")
	}
	if reHype.MatchString(it.title + " " + it.oneliner) {
		return idea{}, reject("hype instead of engineering: %q", it.title)
	}
	if m := reClaim.FindString(reInlineCode.ReplaceAllString(it.title+"\n"+it.oneliner+"\n"+body, "")); m != "" {
		return idea{}, reject("unsupported quantitative claim %q", m)
	}
	if it.body, err = canonHeadings(body, sections); err != nil {
		return idea{}, err
	}
	body = it.body
	g := Gate{Lang: lang, MinRunes: 1500, MaxRunes: 9000, Banned: banned}
	if err := g.Check(body); err != nil {
		return idea{}, err
	}
	line := Gate{Lang: lang, MinRunes: 5, MaxRunes: 300, Chat: true, Banned: banned}
	if err := line.Check(it.title); err != nil {
		return idea{}, fmt.Errorf("title: %w", err)
	}
	if err := line.Check(it.oneliner); err != nil {
		return idea{}, fmt.Errorf("oneliner: %w", err)
	}
	return it, nil
}

func ideaPrompt(angle string, avoid []IdeaRef) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Придумай одну новую идею технологического стартапа в области: %s.\n", angle)
	b.WriteString("Она не должна повторять уже опубликованные идеи:\n")
	for _, e := range avoid {
		fmt.Fprintf(&b, "- %s\n", e.Title)
	}
	b.WriteString(`
Напиши страницу идеи по-русски. Формат строго такой:
TITLE: <название идеи по-русски, до 8 слов>
SLUG: <2–4 английских слова латиницей через дефис>
ONELINER: <одно предложение по-русски: что это>
TAGS: <3–5 коротких тегов латиницей через запятую>
---
## Проблема
<кто страдает и чем это ему обходится>
## Почему сейчас
<что изменилось в технологиях или на рынке>
## Почему это круто
<нечестное преимущество, тот самый поворот>
## Как сделать
<архитектура и стек, MVP за 2–4 недели нумерованными шагами, первый работающий срез>
## Кто уже пробовал
<только проекты, в существовании которых ты уверен, и чем идея отличается; если не уверен, честно скажи, что прямых аналогов не знаешь>
## Первые клиенты
<кому продать и как до них дойти, без названий конкретных компаний>
## Что убьёт идею
<главные риски, один раз, без перестраховки>

Идея должна быть технически грамотной и реальной для маленькой команды: простая архитектура, стандартные примитивы Kubernetes и Linux там, где они уместны, понятный первый срез. Никакого блокчейна, токенов, NFT и модных слов ради модных слов: как по мне, простые системы стабильнее.
Правила: 500–800 слов; никаких выдуманных цифр: ни процентов, ни «в N раз», ни сумм — масштаб описывай словами; абзацы и списки, без таблиц и без ссылок; никаких цен и денежных сумм; заголовки разделов ровно как в шаблоне.`)
	return b.String()
}

func ideaTranslatePrompt(ru idea) string {
	return fmt.Sprintf(`Translate this startup idea page from Russian into natural English. Output in exactly this format:
TITLE: <English title>
SLUG: %s
ONELINER: <English one sentence>
TAGS: %s
---
<the body in English, same markdown, with these section headings in this order: ## Problem, ## Why now, ## Why it's cool, ## How to build it, ## Who has tried, ## First customers, ## What kills it>

TITLE: %s
ONELINER: %s
---
%s`, ru.slug, strings.Join(ru.tags, ", "), ru.title, ru.oneliner, ru.body)
}

func ideaPage(it idea, date time.Time) string {
	return fmt.Sprintf("---\ntitle: %s\ndate: %s\nslug: %s\noneliner: %s\ntags: [%s]\ngenerated: true\n---\n\n%s\n",
		yamlQuote(it.title), date.Format(time.RFC3339), it.slug, yamlQuote(it.oneliner), strings.Join(it.tags, ", "), it.body)
}

// doIdea publishes the startup idea of the day (DESIGN §5.10).
func (a *Agent) doIdea(ctx context.Context) error {
	seed, r := a.actionSeed()
	now := a.now()
	date := now.Format("2006-01-02")
	ideasDirs := []string{filepath.Join(a.cfg.Overlay, "content", "ideas")}
	if a.cfg.SiteSrc != "" {
		ideasDirs = append(ideasDirs, filepath.Join(a.cfg.SiteSrc, "content", "ideas"))
	}
	existing := LoadIdeas(ideasDirs...)
	angle := ideaAngles[r.IntN(len(ideaAngles))]
	a.setStatus("думаю над идеей для стартапа", "thinking about a startup idea")

	ru, err := a.genIdeaRU(ctx, r, angle, existing)
	if err != nil {
		return err
	}
	en, err := a.genDoc(ctx, r, "idea en", ideaTranslatePrompt(ru), 4500, func(out string) (string, error) {
		it, err := parseIdea(out, ideaSectionsEN, "en", a.cfg.Banned)
		if err != nil {
			return "", err
		}
		return ideaPage(idea{title: it.title, slug: ru.slug, oneliner: it.oneliner, tags: ru.tags, body: it.body}, now), nil
	})
	if err != nil {
		return err
	}
	name := date + "-" + ru.slug
	if err := a.writePage("ideas/"+name+".md", ideaPage(ru, now)); err != nil {
		return err
	}
	if err := a.writePage("ideas/"+name+".en.md", en); err != nil {
		return err
	}
	enTitle := headerValue(en, "title")
	enOne := headerValue(en, "oneliner")
	e := a.newEntry(seed, now)
	e.Channel, e.Author, e.Category, e.Milestone = "#ideas", "kvaps", "idea", "idea"
	e.Where, e.WhereEN = "сайт", "site"
	e.Link = "/ideas/" + ru.slug + "/"
	e.What = fmt.Sprintf("Идея для стартапа: «%s». %s", ru.title, ru.oneliner)
	e.WhatEN = fmt.Sprintf("Startup idea: \"%s\". %s", enTitle, enOne)
	a.nudge(nudgeIdea)
	if err := a.appendEntries(e); err != nil {
		return err
	}
	a.setStatus("выложил идею для стартапа: «"+ru.title+"»", "posted a startup idea: \""+enTitle+"\"")
	return nil
}

func (a *Agent) genIdeaRU(ctx context.Context, r *rand.Rand, angle string, existing []IdeaRef) (idea, error) {
	var it idea
	_, err := a.genDoc(ctx, r, "idea ru", ideaPrompt(angle, existing), 4500, func(out string) (string, error) {
		got, err := parseIdea(out, ideaSectionsRU, "ru", a.cfg.Banned)
		if err != nil {
			return "", err
		}
		if !reSlug.MatchString(got.slug) || len(got.slug) > 48 {
			return "", reject("bad slug %q", got.slug)
		}
		if dup, ok := Duplicate(got.title, got.slug, existing); ok {
			return "", reject("repeats the idea %q", dup.Title)
		}
		if len(got.tags) == 0 {
			got.tags = []string{"startup"}
		}
		it = got
		return "", nil
	})
	return it, err
}

// headerValue reads a front matter value written by this package.
func headerValue(page, key string) string {
	for l := range strings.SplitSeq(page, "\n") {
		if v, ok := strings.CutPrefix(l, key+": "); ok {
			v = strings.TrimPrefix(strings.TrimSuffix(v, `"`), `"`)
			return strings.ReplaceAll(strings.ReplaceAll(v, `\"`, `"`), `\\`, `\`)
		}
	}
	return ""
}

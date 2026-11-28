package agent

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/tym83/kaas/internal/agent/topics"
)

// Required review sections (DESIGN §5.9: why → how it works → what it
// means → what it cannot do yet).
var (
	blogSectionsRU = []string{"Зачем это нужно", "Как устроено", "Что это значит на практике", "Чего пока не умеет", "Вывод"}
	blogSectionsEN = []string{"Why it matters", "How it works", "What it means in practice", "What it cannot do yet", "Conclusion"}
)

// pickTopic returns an unused topic whose page does not exist yet. When
// all are used the list starts over.
func (a *Agent) pickTopic(r *rand.Rand) (topics.Topic, bool) {
	var free []topics.Topic
	for _, t := range a.topics {
		if !slices.Contains(a.st.UsedTopics, t.ID) && !a.pageExists("blog/"+t.Slug+".md") {
			free = append(free, t)
		}
	}
	if len(free) == 0 {
		return topics.Topic{}, false
	}
	return free[r.IntN(len(free))], true
}

func checkPost(out string, sections []string, lang string, banned []string) (summary, body string, err error) {
	h, body, err := splitHeader(out)
	if err != nil {
		return "", "", err
	}
	summary = h["SUMMARY"]
	body = stripExternalLinks(body)
	// The model must not write its own sources; they come from the seed.
	for _, cut := range []string{"\n## Источники", "\n## Sources", "\n## Литература", "\n## References"} {
		if i := strings.Index(body, cut); i >= 0 {
			body = strings.TrimSpace(body[:i])
		}
	}
	if body, err = canonHeadings(body, sections); err != nil {
		return "", "", err
	}
	if lang == "ru" && strings.HasPrefix(strings.TrimSpace(body), "## ") {
		return "", "", reject("no introduction before the first section")
	}
	if err := (Gate{Lang: lang, MinRunes: 3000, MaxRunes: 18000, Banned: banned}).Check(body); err != nil {
		return "", "", err
	}
	if err := (Gate{Lang: lang, MinRunes: 30, MaxRunes: 320, Chat: true, Banned: banned}).Check(summary); err != nil {
		return "", "", fmt.Errorf("summary: %w", err)
	}
	return summary, body, nil
}

func blogPrompt(t topics.Topic) string {
	return fmt.Sprintf(`Напиши обзорную статью для своего блога по-русски на тему «%s».

Факты, на которые можно опираться (кроме них — только общеизвестные базовые вещи):
%s

Формат строго такой:
SUMMARY: <одно предложение по-русски для анонса>
---
<1–2 абзаца вступления без заголовка: зачем об этом говорить и честная пометка, что это обзор по документации и первоисточникам, без собственных замеров>
## Зачем это нужно
## Как устроено
<2–3 подраздела ###>
## Что это значит на практике
<для нод Kubernetes, платформ и тех, кто их эксплуатирует>
## Чего пока не умеет
## Вывод
<твой вывод: что бы ты сделал, и почему>

Правила: 900–1300 слов; без ссылок и URL; без раздела источников, его добавят отдельно; не выдумывай версии, цифры, флаги, пути и бенчмарки, которых нет в фактах, а если не уверен, так и скажи; блоки кода только с командами и путями из фактов; без таблиц; заголовки ровно как в шаблоне. Голос: инженер объясняет коллегам, по-русски живо и связно, без канцелярита.`, t.TitleRU, t.Notes)
}

func blogTranslatePrompt(summary, body string) string {
	return fmt.Sprintf(`Translate this blog post from Russian into natural English. Keep the markdown, code blocks and ### subsections. Output in exactly this format:
SUMMARY: <English one sentence>
---
<the body in English: first the introduction paragraphs that come before the first heading (keep them, they have no heading), then these ## headings in this order: Why it matters, How it works, What it means in practice, What it cannot do yet, Conclusion>

SUMMARY: %s
---
%s`, summary, body)
}

func postPage(title, slug, summary string, date time.Time, tags []string, body, sourcesHeading string, sources []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "---\ntitle: %s\ndate: %s\nslug: %s\nsummary: %s\ntags: [%s]\ndoc_kind: review\ngenerated: true\n---\n\n",
		yamlQuote(title), date.Format(time.RFC3339), slug, yamlQuote(summary), strings.Join(tags, ", "))
	b.WriteString(body)
	b.WriteString("\n\n## " + sourcesHeading + "\n\n")
	for _, s := range sources {
		b.WriteString("- " + s + "\n")
	}
	return b.String()
}

// doBlog writes a review post from the seed list (DESIGN §5.9), RU + EN.
func (a *Agent) doBlog(ctx context.Context) error {
	seed, r := a.actionSeed()
	t, ok := a.pickTopic(r)
	if !ok {
		a.st.UsedTopics = nil
		return errors.New("no free blog topics")
	}
	now := a.now()
	a.setStatus("пишу статью: «"+t.TitleRU+"»", "writing an article: \""+t.TitleEN+"\"")
	var sumRU, bodyRU string
	_, err := a.genDoc(ctx, r, "blog ru "+t.ID, blogPrompt(t), 7000, func(out string) (string, error) {
		s, b, err := checkPost(out, blogSectionsRU, "ru", a.cfg.Banned)
		sumRU, bodyRU = s, b
		return "", err
	})
	if err != nil {
		return err
	}
	var sumEN, bodyEN string
	_, err = a.genDoc(ctx, r, "blog en "+t.ID, blogTranslatePrompt(sumRU, bodyRU), 7000, func(out string) (string, error) {
		s, b, err := checkPost(out, blogSectionsEN, "en", a.cfg.Banned)
		sumEN, bodyEN = s, b
		return "", err
	})
	if err != nil {
		return err
	}
	if err := a.writePage("blog/"+t.Slug+".md", postPage(t.TitleRU, t.Slug, sumRU, now, t.Tags, bodyRU, "Источники", t.Sources)); err != nil {
		return err
	}
	if err := a.writePage("blog/"+t.Slug+".en.md", postPage(t.TitleEN, t.Slug, sumEN, now, t.Tags, bodyEN, "Sources", t.Sources)); err != nil {
		return err
	}
	a.st.UsedTopics = append(a.st.UsedTopics, t.ID)
	a.st.LastBlog = now
	e := a.newEntry(seed, now)
	e.Channel, e.Author, e.Category, e.Milestone = "#articles", "kvaps", "article", "article"
	e.Where, e.WhereEN = "блог", "blog"
	e.Link = "/blog/" + t.Slug + "/"
	e.What = "Статья: " + t.TitleRU + ". " + sumRU
	e.WhatEN = "Article: " + t.TitleEN + ". " + sumEN
	a.nudge(nudgeArticle)
	if err := a.appendEntries(e); err != nil {
		return err
	}
	a.setStatus("опубликовал статью: «"+t.TitleRU+"»", "published an article: \""+t.TitleEN+"\"")
	return nil
}

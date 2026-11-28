package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"

	"github.com/tym83/kaas/internal/lang"
	"github.com/tym83/kaas/internal/share"
)

var (
	md        = goldmark.New(goldmark.WithExtensions(extension.Linkify, extension.Strikethrough))
	sanitizer = bluemonday.UGCPolicy().RequireNoFollowOnLinks(true).AddTargetBlankToFullyQualifiedLinks(true)

	htmlTag = regexp.MustCompile(`<[^>]*>`)
	mdFence = regexp.MustCompile("```[a-zA-Z0-9_-]*")
	mdMarks = regexp.MustCompile("(?m)^\\s*(#{1,6}|>)\\s+|[`*]+")
	spaces  = regexp.MustCompile(`\s+`)
)

// renderMarkdown converts untrusted markdown into sanitized HTML.
func renderMarkdown(src string) template.HTML {
	var buf bytes.Buffer
	if err := md.Convert([]byte(src), &buf); err != nil {
		return template.HTML(template.HTMLEscapeString(src)) //nolint:gosec // escaped above
	}
	return template.HTML(sanitizer.SanitizeBytes(buf.Bytes())) //nolint:gosec // sanitized by bluemonday
}

// plain flattens markdown into one line of text for meta tags.
func plain(src string) string {
	src = htmlTag.ReplaceAllString(src, " ")
	src = mdMarks.ReplaceAllString(mdFence.ReplaceAllString(src, " "), "")
	return strings.TrimSpace(spaces.ReplaceAllString(src, " "))
}

// clip cuts s to at most n runes, ending with an ellipsis when cut.
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:4])
}

// shareUI holds the share page strings for one language. JS carries the
// strings site.js and share.js need on this page (the Hugo pages emit the
// same keys from site/i18n).
type shareUI struct {
	HTMLLang, Locale, AltLocale string
	Skip, Sections, Theme       string
	Nav                         []navItem
	Question, Answer, Ask, What string
	Disclaimer, Footer, Connect string
	JS                          map[string]string
	DateLayout                  string
}

type navItem struct{ Href, Label string }

var shareUIs = map[string]shareUI{
	lang.RU: {
		HTMLLang: "ru", Locale: "ru_RU", AltLocale: "en_US",
		Skip: "К содержимому", Sections: "Разделы", Theme: "Переключить тему",
		Nav: []navItem{
			{"/log/", "Лог"}, {"/blog/", "Блог"}, {"/ideas/", "Идеи"},
			{"/reports/", "Отчёты"}, {"/chat/", "Чат"}, {"/connect/", "Подключить"},
		},
		Question: "Вопрос", Answer: "Ответ kvaps", Ask: "Спросить kvaps самому", What: "Что это за kvaps",
		Disclaimer: "Ответ ИИ-персоны, собранной по публичному инженерному стилю Андрея Квапила. Не Андрей и не говорит за него.",
		Footer:     "kvaps — виртуальный инженер.", Connect: "Подключить к своей нейронке",
		JS: map[string]string{
			"copy": "копировать", "copied": "скопировано", "failed": "не вышло",
			"share_label": "Поделиться:", "copy_link": "Скопировать ссылку", "link_prompt": "Ссылка на ответ:",
		},
		DateLayout: "02.01.2006",
	},
	lang.EN: {
		HTMLLang: "en", Locale: "en_US", AltLocale: "ru_RU",
		Skip: "Skip to content", Sections: "Sections", Theme: "Toggle theme",
		Nav: []navItem{
			{"/en/log/", "Log"}, {"/en/blog/", "Blog"}, {"/en/ideas/", "Ideas"},
			{"/en/reports/", "Reports"}, {"/en/chat/", "Chat"}, {"/en/connect/", "Connect"},
		},
		Question: "Question", Answer: "kvaps answers", Ask: "Ask kvaps yourself", What: "Who is kvaps",
		Disclaimer: "An answer from an AI persona modeled on Andrei Kvapil's public engineering style. Not Andrei and does not speak for him.",
		Footer:     "kvaps is a virtual engineer.", Connect: "Connect it to your own AI",
		JS: map[string]string{
			"copy": "copy", "copied": "copied", "failed": "failed",
			"share_label": "Share:", "copy_link": "Copy link", "link_prompt": "Link to the answer:",
		},
		DateLayout: "2 Jan 2006",
	},
}

type sharePage struct {
	UI          shareUI
	Lang        string
	Prefix      string // "" or "/en"
	JSStrings   template.JS
	URL         string
	Origin      string
	Title       string
	Description string
	Image       string
	Question    string
	Answer      template.HTML
	Created     string
	Version     string
}

func (s *Server) handleSharePage(w http.ResponseWriter, r *http.Request) {
	e, err := s.cfg.Shares.Public(r.PathValue("id"))
	if errors.Is(err, share.ErrInvalid) || errors.Is(err, share.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.log.Error("share load", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	origin := s.origin(r)
	l := lang.Normalize(e.Lang)
	ui := shareUIs[l]
	js, err := json.Marshal(ui.JS)
	if err != nil {
		s.log.Error("share strings", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	page := sharePage{
		UI:          ui,
		Lang:        l,
		Prefix:      lang.Prefix(l),
		JSStrings:   template.JS(js), //nolint:gosec // static strings marshalled by encoding/json
		URL:         origin + "/a/" + e.ID,
		Origin:      origin,
		Title:       clip(plain(e.Question), 90),
		Description: clip(plain(e.Answer), 200),
		Image:       origin + "/img/og-card.png",
		Question:    e.Question,
		Answer:      renderMarkdown(e.Answer),
		Created:     e.Created.Format(ui.DateLayout),
		Version:     s.version,
	}
	var buf bytes.Buffer
	if err := s.share.Execute(&buf, page); err != nil {
		s.log.Error("share render", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(buf.Bytes())
}

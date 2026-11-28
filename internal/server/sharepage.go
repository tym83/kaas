package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"html/template"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"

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

type sharePage struct {
	URL         string
	Origin      string
	Title       string
	Description string
	Image       string
	Question    string
	Answer      template.HTML
	Created     string
}

func (s *Server) handleSharePage(w http.ResponseWriter, r *http.Request) {
	e, err := s.cfg.Shares.Get(r.PathValue("id"))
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
	page := sharePage{
		URL:         origin + "/a/" + e.ID,
		Origin:      origin,
		Title:       clip(plain(e.Question), 90),
		Description: clip(plain(e.Answer), 200),
		Image:       origin + "/img/og-card.png",
		Question:    e.Question,
		Answer:      renderMarkdown(e.Answer),
		Created:     e.Created.Format("02.01.2006"),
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

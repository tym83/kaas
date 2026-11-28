package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/tym83/kaas/internal/chat"
	"github.com/tym83/kaas/internal/lang"
	"github.com/tym83/kaas/internal/ratelimit"
	"github.com/tym83/kaas/internal/share"
	"github.com/tym83/kaas/internal/votes"
)

// User-facing API messages, keyed by page language.
type apiMessages struct {
	Queued, Busy, Rate, Upstream, BadInput, QueueWait, ShareRate, ShareFail string
}

var messages = map[string]apiMessages{
	lang.RU: {
		Queued:    "kvaps думает над чужим вопросом, подожди",
		Busy:      "Очередь переполнена. Попробуй через минуту.",
		Rate:      "Лимит: 20 сообщений в час. Вернись позже.",
		Upstream:  "Модель не ответила. Попробуй ещё раз чуть позже.",
		BadInput:  "Пустой или некорректный запрос.",
		QueueWait: "Слишком долго ждали свободного места. Попробуй ещё раз.",
		ShareRate: "Слишком много ссылок за час.",
		ShareFail: "Не удалось сохранить.",
	},
	lang.EN: {
		Queued:    "kvaps is thinking about someone else's question, hold on",
		Busy:      "The queue is full. Try again in a minute.",
		Rate:      "Limit: 20 messages per hour. Come back later.",
		Upstream:  "The model did not answer. Try again a bit later.",
		BadInput:  "Empty or malformed request.",
		QueueWait: "Waited too long for a free slot. Try again.",
		ShareRate: "Too many links in an hour.",
		ShareFail: "Could not save.",
	},
}

func msgs(l string) apiMessages { return messages[lang.Normalize(l)] }

type chatRequest struct {
	Messages []chat.Message `json:"messages"`
	// Lang is the page language ("ru" or "en"); it sets the default answer
	// language and the language of error messages.
	Lang string `json:"lang"`
}

func retryAfter(w http.ResponseWriter, d time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(d.Seconds()))))
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	var req chatRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, msgs(r.URL.Query().Get("lang")).BadInput)
		return
	}
	l := lang.Normalize(req.Lang)
	m := msgs(l)
	turns, err := chat.Normalize(req.Messages)
	if err != nil {
		writeError(w, http.StatusBadRequest, m.BadInput)
		return
	}
	ip := s.clientIP(r)
	if ok, wait := s.cfg.ChatLimiter.Allow(ip); !ok {
		retryAfter(w, wait)
		writeError(w, http.StatusTooManyRequests, m.Rate)
		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	send := func(event string, payload any) error {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, raw); err != nil {
			return err
		}
		return rc.Flush()
	}

	if !s.cfg.Gate.TryAcquire() {
		_ = send("queue", map[string]string{"message": m.Queued})
		qctx, cancel := context.WithTimeout(r.Context(), s.cfg.QueueWait)
		err := s.cfg.Gate.Acquire(qctx)
		cancel()
		switch {
		case errors.Is(err, ratelimit.ErrQueueFull):
			_ = send("error", map[string]string{"message": m.Busy})
			return
		case err != nil:
			if r.Context().Err() == nil {
				_ = send("error", map[string]string{"message": m.QueueWait})
			}
			return
		}
	}
	defer s.cfg.Gate.Release()

	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.UpstreamTimeout)
	defer cancel()
	start := time.Now()
	n := 0
	err = s.cfg.Chat.Stream(ctx, l, turns, func(text string) error {
		n += len(text)
		return send("token", map[string]string{"t": text})
	})
	if err != nil {
		if r.Context().Err() != nil {
			s.log.Info("chat client gone", "ip_hash", shortHash(ip))
			return
		}
		s.log.Error("chat upstream", "err", err)
		_ = send("error", map[string]string{"message": m.Upstream})
		return
	}
	s.log.Info("chat answered", "lang", l, "turns", len(turns), "bytes", n, "dur_ms", time.Since(start).Milliseconds())
	_ = send("done", map[string]bool{"ok": true})
}

type shareRequest struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
	// Lang is the page language; the share page renders in it.
	Lang string `json:"lang"`
}

func (s *Server) handleShare(w http.ResponseWriter, r *http.Request) {
	if ok, wait := s.cfg.ShareLimiter.Allow(s.clientIP(r)); !ok {
		retryAfter(w, wait)
		writeError(w, http.StatusTooManyRequests, msgs(r.URL.Query().Get("lang")).ShareRate)
		return
	}
	var req shareRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, msgs(r.URL.Query().Get("lang")).BadInput)
		return
	}
	m := msgs(req.Lang)
	e, err := s.cfg.Shares.Save(req.Question, req.Answer, req.Lang)
	if errors.Is(err, share.ErrInvalid) {
		writeError(w, http.StatusBadRequest, m.BadInput)
		return
	}
	if err != nil {
		s.log.Error("share save", "err", err)
		writeError(w, http.StatusInternalServerError, m.ShareFail)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": e.ID, "url": s.origin(r) + "/a/" + e.ID})
}

func (s *Server) handleVote(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if !votes.ValidSlug(slug) {
		writeError(w, http.StatusNotFound, "Нет такой идеи.")
		return
	}
	if _, err := fs.Stat(s.cfg.Site, "ideas/"+slug+"/index.html"); err != nil {
		writeError(w, http.StatusNotFound, "Нет такой идеи.")
		return
	}
	n, already, err := s.cfg.Votes.Vote(slug, s.clientIP(r))
	if err != nil {
		s.log.Error("vote", "err", err)
		writeError(w, http.StatusInternalServerError, "Не удалось сохранить голос.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"votes": n, "already": already})
}

func (s *Server) handleVotes(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.cfg.Votes.Counts())
}

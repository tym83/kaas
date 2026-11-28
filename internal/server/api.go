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
	"github.com/tym83/kaas/internal/ratelimit"
	"github.com/tym83/kaas/internal/share"
	"github.com/tym83/kaas/internal/votes"
)

// User-facing messages (Russian UI).
const (
	msgQueued    = "kvaps думает над чужим вопросом, подожди"
	msgBusy      = "Очередь переполнена. Попробуй через минуту."
	msgRate      = "Лимит: 20 сообщений в час. Вернись позже."
	msgUpstream  = "Модель не ответила. Попробуй ещё раз чуть позже."
	msgBadInput  = "Пустой или некорректный запрос."
	msgQueueWait = "Слишком долго ждали свободного места. Попробуй ещё раз."
)

type chatRequest struct {
	Messages []chat.Message `json:"messages"`
}

func retryAfter(w http.ResponseWriter, d time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(d.Seconds()))))
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	var req chatRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, msgBadInput)
		return
	}
	msgs, err := chat.Normalize(req.Messages)
	if err != nil {
		writeError(w, http.StatusBadRequest, msgBadInput)
		return
	}
	ip := s.clientIP(r)
	if ok, wait := s.cfg.ChatLimiter.Allow(ip); !ok {
		retryAfter(w, wait)
		writeError(w, http.StatusTooManyRequests, msgRate)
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
		_ = send("queue", map[string]string{"message": msgQueued})
		qctx, cancel := context.WithTimeout(r.Context(), s.cfg.QueueWait)
		err := s.cfg.Gate.Acquire(qctx)
		cancel()
		switch {
		case errors.Is(err, ratelimit.ErrQueueFull):
			_ = send("error", map[string]string{"message": msgBusy})
			return
		case err != nil:
			if r.Context().Err() == nil {
				_ = send("error", map[string]string{"message": msgQueueWait})
			}
			return
		}
	}
	defer s.cfg.Gate.Release()

	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.UpstreamTimeout)
	defer cancel()
	start := time.Now()
	n := 0
	err = s.cfg.Chat.Stream(ctx, msgs, func(text string) error {
		n += len(text)
		return send("token", map[string]string{"t": text})
	})
	if err != nil {
		if r.Context().Err() != nil {
			s.log.Info("chat client gone", "ip_hash", shortHash(ip))
			return
		}
		s.log.Error("chat upstream", "err", err)
		_ = send("error", map[string]string{"message": msgUpstream})
		return
	}
	s.log.Info("chat answered", "turns", len(msgs), "bytes", n, "dur_ms", time.Since(start).Milliseconds())
	_ = send("done", map[string]bool{"ok": true})
}

type shareRequest struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

func (s *Server) handleShare(w http.ResponseWriter, r *http.Request) {
	if ok, wait := s.cfg.ShareLimiter.Allow(s.clientIP(r)); !ok {
		retryAfter(w, wait)
		writeError(w, http.StatusTooManyRequests, "Слишком много ссылок за час.")
		return
	}
	var req shareRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, msgBadInput)
		return
	}
	e, err := s.cfg.Shares.Save(req.Question, req.Answer)
	if errors.Is(err, share.ErrInvalid) {
		writeError(w, http.StatusBadRequest, msgBadInput)
		return
	}
	if err != nil {
		s.log.Error("share save", "err", err)
		writeError(w, http.StatusInternalServerError, "Не удалось сохранить.")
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

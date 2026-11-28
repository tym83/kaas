package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tym83/kaas/internal/chat"
	"github.com/tym83/kaas/internal/guard"
	"github.com/tym83/kaas/internal/lang"
	"github.com/tym83/kaas/internal/ratelimit"
	"github.com/tym83/kaas/internal/share"
)

// DefaultDailyBudget is the global number of chat requests per UTC day.
const DefaultDailyBudget = 3000

// Verdicts stored with recorded answers.
const (
	verdictSafe       = "safe"        // passed the filter and the classifier
	verdictFilterOnly = "filter_only" // no classifier configured
)

// Metric names.
const (
	mRequests       = "kaas_chat_requests_total"
	mBlockedInputs  = "kaas_chat_blocked_inputs_total"
	mBlockedOutputs = "kaas_chat_blocked_outputs_total"
	mRedacted       = "kaas_chat_redacted_outputs_total"
	mGuardErrors    = "kaas_guard_errors_total"
	mBudgetRefused  = "kaas_chat_budget_refused_total"
	mBudgetLeft     = "kaas_chat_budget_remaining"
	mRecorded       = "kaas_answers_recorded_total"
	mShared         = "kaas_answers_shared_total"
	mShareRejected  = "kaas_share_rejected_total"
)

func (s *Server) registerMetrics() {
	r := s.cfg.Metrics
	r.Counter(mRequests, "Chat requests accepted for an answer.")
	r.Counter(mBlockedInputs, "User messages refused before the main model.",
		[]string{"reason", string(guard.ReasonInjection)}, []string{"reason", string(guard.ReasonUnsafe)})
	r.Counter(mBlockedOutputs, "Answers replaced with a refusal after the main model.",
		[]string{"reason", string(guard.ReasonImpersonation)}, []string{"reason", string(guard.ReasonProfanity)},
		[]string{"reason", string(guard.ReasonOffVoice)}, []string{"reason", string(guard.ReasonUnsafe)},
		[]string{"reason", string(guard.ReasonOffTopic)})
	r.Counter(mRedacted, "Answers with links, contacts or length cut by the filter.")
	r.Counter(mGuardErrors, "Failed safety classifier calls.", []string{"stage", "input"}, []string{"stage", "output"})
	r.Counter(mBudgetRefused, "Chat requests refused because the daily budget was spent.")
	r.Counter(mRecorded, "Answers recorded by the server and eligible for sharing.")
	r.Counter(mShared, "Recorded answers published by visitors.")
	r.Counter(mShareRejected, "Share requests for unknown or unrecorded answers.")
	r.Gauge(mBudgetLeft, "Chat requests left in today's budget (UTC).", func() float64 {
		return float64(s.cfg.Budget.Remaining())
	})
}

func (s *Server) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = s.cfg.Metrics.Write(w)
}

type chatRequest struct {
	Messages []chat.Message `json:"messages"`
	// Lang is the page language ("ru" or "en"); it sets the default answer
	// language and the language of error messages.
	Lang string `json:"lang"`
}

func retryAfter(w http.ResponseWriter, d time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(d.Seconds()))))
}

// tooLong enforces the input caps on the raw client turns.
func tooLong(in []chat.Message) bool {
	if len(in) > guard.MaxMessages {
		return true
	}
	for _, m := range in {
		if m.Role == "user" && utf8.RuneCountInString(strings.TrimSpace(m.Content)) > guard.MaxUserRunes {
			return true
		}
	}
	return false
}

// clipAssistant keeps earlier answers sent back as context within the cap.
func clipAssistant(turns []chat.Message) {
	for i, m := range turns {
		if m.Role == "assistant" && utf8.RuneCountInString(m.Content) > guard.MaxUserRunes {
			turns[i].Content = string([]rune(m.Content)[:guard.MaxUserRunes])
		}
	}
}

func untilUTCMidnight(now time.Time) time.Duration {
	now = now.UTC()
	return now.Truncate(24 * time.Hour).Add(24 * time.Hour).Sub(now)
}

type sseSender func(event string, payload any) error

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	var req chatRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, msgs(r.URL.Query().Get("lang")).BadInput)
		return
	}
	l := lang.Normalize(req.Lang)
	m := msgs(l)
	if tooLong(req.Messages) {
		writeError(w, http.StatusBadRequest, m.TooLong)
		return
	}
	turns, err := chat.Normalize(req.Messages)
	if err != nil {
		writeError(w, http.StatusBadRequest, m.BadInput)
		return
	}
	clipAssistant(turns)
	ip := s.clientIP(r)
	if ok, wait := s.cfg.ChatLimiter.Allow(ip); !ok {
		retryAfter(w, wait)
		writeError(w, http.StatusTooManyRequests, m.Rate)
		return
	}
	if !s.cfg.Budget.Take() {
		s.cfg.Metrics.Inc(mBudgetRefused)
		retryAfter(w, untilUTCMidnight(time.Now()))
		writeError(w, http.StatusTooManyRequests, m.Budget)
		return
	}
	s.cfg.Metrics.Inc(mRequests)
	question := turns[len(turns)-1].Content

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

	// Deterministic input check on every user turn: the client sends the
	// history, so an earlier injected turn would still reach the model.
	for _, t := range turns {
		if t.Role == "user" && guard.CheckInput(t.Content) != guard.ReasonNone {
			s.refuseInput(send, guard.ReasonInjection, l, question)
			return
		}
	}
	// Classifier input check fails open: the deterministic filter and the
	// output check still apply, and a broken guard must not take the chat down.
	if s.cfg.Guard != nil {
		gctx, cancel := context.WithTimeout(r.Context(), s.cfg.GuardTimeout)
		v, err := s.cfg.Guard.CheckInput(gctx, question)
		cancel()
		switch {
		case err != nil:
			s.cfg.Metrics.Inc(mGuardErrors, "stage", "input")
			s.log.Warn("guard input check failed, letting it through", "err", err)
		case !v.Safe:
			s.refuseInput(send, guard.ReasonUnsafe, l, question, v.Categories...)
			return
		}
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
	answer, err := s.streamAnswer(r.Context(), l, turns, send)
	s.cfg.Gate.Release()
	if err != nil {
		if r.Context().Err() != nil {
			s.log.Info("chat client gone", "ip_hash", shortHash(ip))
			return
		}
		s.log.Error("chat upstream", "err", err)
		_ = send("error", map[string]string{"message": m.Upstream})
		return
	}
	s.finishAnswer(r.Context(), send, l, question, answer)
}

// streamAnswer streams the main model to the client and returns the full
// answer text.
func (s *Server) streamAnswer(ctx context.Context, l string, turns []chat.Message, send sseSender) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.UpstreamTimeout)
	defer cancel()
	start := time.Now()
	var b strings.Builder
	err := s.cfg.Chat.Stream(ctx, l, turns, func(text string) error {
		b.WriteString(text)
		return send("token", map[string]string{"t": text})
	})
	if err == nil {
		s.log.Info("chat answered", "lang", l, "turns", len(turns), "bytes", b.Len(), "dur_ms", time.Since(start).Milliseconds())
	}
	return b.String(), err
}

// finishAnswer runs the output checks on a streamed answer. When the checked
// text differs from what was streamed, a "replace" event carries the final
// text. Only answers that passed every check are recorded and get an
// answer_id; the output classifier fails closed for sharing: if it cannot
// be reached, the answer stays on screen but cannot be shared.
func (s *Server) finishAnswer(ctx context.Context, send sseSender, l, question, answer string) {
	out := guard.FilterOutput(answer, l)
	verdict := verdictFilterOnly
	shareable := true
	if out.Blocked == guard.ReasonNone && s.cfg.Guard != nil && strings.TrimSpace(out.Text) != "" {
		gctx, cancel := context.WithTimeout(ctx, s.cfg.GuardTimeout)
		v, err := s.cfg.Guard.CheckOutput(gctx, question, out.Text)
		cancel()
		switch {
		case err != nil:
			s.cfg.Metrics.Inc(mGuardErrors, "stage", "output")
			s.log.Warn("guard output check failed, answer not shareable", "err", err)
			shareable = false
		case !v.Safe:
			out = guard.Output{Text: guard.Refusal(guard.ReasonUnsafe, l), Blocked: guard.ReasonUnsafe}
			s.log.Info("chat blocked", "stage", "output", "reason", guard.ReasonUnsafe, "categories", v.Categories, "q_hash", shortHash(question))
		default:
			verdict = verdictSafe
		}
	}
	if out.Blocked != guard.ReasonNone {
		s.cfg.Metrics.Inc(mBlockedOutputs, "reason", string(out.Blocked))
		if out.Blocked != guard.ReasonUnsafe {
			s.log.Info("chat blocked", "stage", "output", "reason", out.Blocked, "q_hash", shortHash(question))
		}
	} else if out.Redacted {
		s.cfg.Metrics.Inc(mRedacted)
	}
	if out.Text != strings.TrimSpace(answer) {
		_ = send("replace", map[string]string{"t": out.Text})
	}
	done := map[string]any{"ok": true}
	switch {
	case out.Blocked != guard.ReasonNone:
		done["blocked"] = true
	case shareable && strings.TrimSpace(out.Text) != "" && !guard.HasProfanity(question):
		e, err := s.cfg.Shares.Record(guard.RedactContacts(question, l), out.Text, l, verdict)
		if err != nil {
			s.log.Error("answer record", "err", err)
			break
		}
		s.cfg.Metrics.Inc(mRecorded)
		done["answer_id"] = e.ID
	}
	_ = send("done", done)
}

func (s *Server) refuseInput(send sseSender, reason guard.Reason, l, question string, categories ...string) {
	s.cfg.Metrics.Inc(mBlockedInputs, "reason", string(reason))
	s.log.Info("chat blocked", "stage", "input", "reason", reason, "categories", categories, "q_hash", shortHash(question))
	_ = send("token", map[string]string{"t": guard.Refusal(reason, l)})
	_ = send("done", map[string]any{"ok": true, "blocked": true})
}

type shareRequest struct {
	// AnswerID is the id the chat stream sent in its final event. The
	// question and answer text are never taken from the client.
	AnswerID string `json:"answer_id"`
	// Lang only picks the language of error messages.
	Lang string `json:"lang"`
}

func (s *Server) handleShare(w http.ResponseWriter, r *http.Request) {
	if ok, wait := s.cfg.ShareLimiter.Allow(s.clientIP(r)); !ok {
		retryAfter(w, wait)
		writeError(w, http.StatusTooManyRequests, msgs(r.URL.Query().Get("lang")).ShareRate)
		return
	}
	var req shareRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, msgs(r.URL.Query().Get("lang")).BadInput)
		return
	}
	m := msgs(req.Lang)
	if !share.ValidID(req.AnswerID) {
		s.cfg.Metrics.Inc(mShareRejected)
		writeError(w, http.StatusBadRequest, m.BadInput)
		return
	}
	e, err := s.cfg.Shares.Publish(req.AnswerID)
	switch {
	case errors.Is(err, share.ErrNotFound), errors.Is(err, share.ErrInvalid):
		s.cfg.Metrics.Inc(mShareRejected)
		writeError(w, http.StatusNotFound, m.ShareGone)
		return
	case err != nil:
		s.log.Error("share publish", "err", err)
		writeError(w, http.StatusInternalServerError, m.ShareFail)
		return
	}
	s.cfg.Metrics.Inc(mShared)
	writeJSON(w, http.StatusCreated, map[string]string{"id": e.ID, "url": s.origin(r) + "/a/" + e.ID})
}

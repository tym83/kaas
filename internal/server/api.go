package server

import (
	"io/fs"
	"net/http"

	"github.com/tym83/kaas/internal/lang"
	"github.com/tym83/kaas/internal/votes"
)

// User-facing API messages, keyed by page language.
type apiMessages struct {
	Queued, Busy, Rate, Upstream, BadInput, QueueWait, ShareRate, ShareFail string
	TooLong, Budget, ShareGone                                              string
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
		TooLong:   "Слишком длинно: до 2000 символов в сообщении и до 8 сообщений в разговоре.",
		Budget:    "kvaps на сегодня выговорился: дневной лимит чата исчерпан. Возвращайся завтра.",
		ShareGone: "Этого ответа нет: поделиться можно только ответом из чата.",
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
		TooLong:   "Too long: up to 2000 characters per message and 8 messages per conversation.",
		Budget:    "kvaps has talked enough for today: the daily chat limit is used up. Come back tomorrow.",
		ShareGone: "No such answer: only answers from the chat can be shared.",
	},
}

func msgs(l string) apiMessages { return messages[lang.Normalize(l)] }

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

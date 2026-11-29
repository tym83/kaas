package server

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"time"
)

// agentState is the GET /api/agent-state contract (drift-evolver reads
// it). The file the agent writes is decoded into exactly these fields and
// encoded again, so nothing else ever leaves the pod.
type agentState struct {
	Mood struct {
		Curiosity float64 `json:"curiosity"`
		Focus     float64 `json:"focus"`
		Confusion float64 `json:"confusion"`
		Zeal      float64 `json:"zeal"`
	} `json:"mood"`
	Open          []agentOpenItem `json:"open"`
	ConfusedSince *time.Time      `json:"confused_since"`
	Updated       time.Time       `json:"updated"`
}

type agentOpenItem struct {
	Title string `json:"title"`
	Where string `json:"where"`
}

// handleAgentState serves the agent's mood, open items and confusion
// episode. Readable from any origin: it is public and carries no secrets.
func (s *Server) handleAgentState(w http.ResponseWriter, _ *http.Request) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Allow-Methods", "GET, OPTIONS")
	if s.cfg.AgentState == "" {
		writeError(w, http.StatusNotFound, "agent state is not configured")
		return
	}
	data, err := os.ReadFile(s.cfg.AgentState)
	if errors.Is(err, fs.ErrNotExist) {
		writeError(w, http.StatusServiceUnavailable, "agent state is not written yet")
		return
	}
	var st agentState
	if err == nil {
		err = json.Unmarshal(data, &st)
	}
	if err != nil {
		s.log.Error("agent state", "err", err)
		writeError(w, http.StatusInternalServerError, "agent state is unreadable")
		return
	}
	if st.Open == nil {
		st.Open = []agentOpenItem{}
	}
	writeJSON(w, http.StatusOK, st)
}

// handleAgentStatePreflight answers CORS preflight requests.
func (s *Server) handleAgentStatePreflight(w http.ResponseWriter, _ *http.Request) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Allow-Methods", "GET, OPTIONS")
	h.Set("Access-Control-Max-Age", "86400")
	w.WriteHeader(http.StatusNoContent)
}

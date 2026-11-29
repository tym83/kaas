// Package server wires the static site, the chat proxy, shared answers and
// idea votes into one HTTP handler.
package server

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/tym83/kaas/internal/chat"
	"github.com/tym83/kaas/internal/guard"
	"github.com/tym83/kaas/internal/metrics"
	"github.com/tym83/kaas/internal/ratelimit"
	"github.com/tym83/kaas/internal/share"
	"github.com/tym83/kaas/internal/votes"
)

//go:embed templates/*.html
var templateFS embed.FS

func init() {
	_ = mime.AddExtensionType(".md", "text/markdown; charset=utf-8")
	_ = mime.AddExtensionType(".json", "application/json; charset=utf-8")
	_ = mime.AddExtensionType(".xml", "application/xml; charset=utf-8")
}

// Streamer produces final answer text for a normalized conversation.
type Streamer interface {
	// Stream answers in page language l ("ru" or "en").
	Stream(ctx context.Context, l string, msgs []chat.Message, emit func(string) error) error
}

// Classifier is the safety model asked before and after the main model.
type Classifier interface {
	CheckInput(ctx context.Context, user string) (guard.Verdict, error)
	CheckOutput(ctx context.Context, user, answer string) (guard.Verdict, error)
}

// Config holds the server dependencies.
type Config struct {
	Site   fs.FS // built Hugo site (site/public)
	Shares *share.Store
	Votes  *votes.Store
	Chat   Streamer

	ChatLimiter  *ratelimit.Limiter // per-IP user messages
	ShareLimiter *ratelimit.Limiter // per-IP share writes
	Gate         *ratelimit.Gate    // concurrent upstream requests
	Budget       *ratelimit.Budget  // global chat requests per UTC day

	// Guard is the safety classifier. Nil disables it: answers are then
	// checked by the deterministic filter only and stay shareable.
	Guard Classifier
	// GuardTimeout bounds one classifier call.
	GuardTimeout time.Duration
	// Metrics receives counters; one is created when nil.
	Metrics *metrics.Registry

	QueueWait       time.Duration // max time a request waits for a slot
	UpstreamTimeout time.Duration // max duration of one answer

	// PublicURL is the absolute site origin used in share links and OG
	// tags, e.g. https://kvaps.workshop.aenix.io. Derived from the request
	// when empty.
	PublicURL string
	// TrustProxy enables X-Real-IP / X-Forwarded-For for client addresses.
	TrustProxy bool
	// AgentState is the agent's data/agent-state.json in the overlay,
	// served as GET /api/agent-state; empty disables the endpoint.
	AgentState string

	Logger *slog.Logger
}

// Server is the HTTP application.
type Server struct {
	cfg   Config
	log   *slog.Logger
	share *template.Template
	// version busts browser caches of CSS and JS linked from server-rendered
	// pages, like the ?v= stamp Hugo puts on its own pages.
	version string
}

// New validates cfg and parses templates.
func New(cfg Config) (*Server, error) {
	if cfg.Site == nil || cfg.Shares == nil || cfg.Votes == nil || cfg.Chat == nil {
		return nil, errors.New("server: Site, Shares, Votes and Chat are required")
	}
	if cfg.ChatLimiter == nil {
		cfg.ChatLimiter = ratelimit.New(20, time.Hour)
	}
	if cfg.ShareLimiter == nil {
		cfg.ShareLimiter = ratelimit.New(60, time.Hour)
	}
	if cfg.Gate == nil {
		cfg.Gate = ratelimit.NewGate(2, 16)
	}
	if cfg.Budget == nil {
		cfg.Budget = ratelimit.NewBudget(DefaultDailyBudget)
	}
	if cfg.GuardTimeout == 0 {
		cfg.GuardTimeout = 30 * time.Second
	}
	if cfg.Metrics == nil {
		cfg.Metrics = metrics.New()
	}
	if cfg.QueueWait == 0 {
		cfg.QueueWait = 90 * time.Second
	}
	if cfg.UpstreamTimeout == 0 {
		cfg.UpstreamTimeout = 3 * time.Minute
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	cfg.PublicURL = strings.TrimRight(cfg.PublicURL, "/")
	tpl, err := template.ParseFS(templateFS, "templates/share.html")
	if err != nil {
		return nil, fmt.Errorf("server: parse templates: %w", err)
	}
	s := &Server{cfg: cfg, log: cfg.Logger, share: tpl, version: strconv.FormatInt(time.Now().Unix(), 10)}
	s.registerMetrics()
	return s, nil
}

// Handler returns the root handler with logging and security headers.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /metrics", s.handleMetrics)
	mux.HandleFunc("POST /api/chat", s.handleChat)
	mux.HandleFunc("POST /api/share", s.handleShare)
	mux.HandleFunc("POST /api/vote/{slug}", s.handleVote)
	mux.HandleFunc("GET /api/votes", s.handleVotes)
	mux.HandleFunc("GET /api/agent-state", s.handleAgentState)
	mux.HandleFunc("OPTIONS /api/agent-state", s.handleAgentStatePreflight)
	mux.HandleFunc("GET /a/{id}", s.handleSharePage)
	mux.HandleFunc("GET /", s.handleStatic)
	return s.logRequests(securityHeaders(mux))
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += n
	return n, err
}

// Unwrap lets http.ResponseController reach Flush on the real writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		if r.URL.Path == "/healthz" || r.URL.Path == "/metrics" {
			return
		}
		s.log.Info("http",
			"method", r.Method,
			"path", r.URL.Path,
			"status", sw.status,
			"bytes", sw.bytes,
			"dur_ms", time.Since(start).Milliseconds(),
		)
	})
}

// clientIP returns the client address used for limits and vote dedupe.
func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.TrustProxy {
		if ip := strings.TrimSpace(r.Header.Get("X-Real-IP")); net.ParseIP(ip) != nil {
			return ip
		}
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if ip := strings.TrimSpace(parts[len(parts)-1]); net.ParseIP(ip) != nil {
				return ip
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// origin returns the absolute site origin for links.
func (s *Server) origin(r *http.Request) string {
	if s.cfg.PublicURL != "" {
		return s.cfg.PublicURL
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if p := r.Header.Get("X-Forwarded-Proto"); s.cfg.TrustProxy && (p == "https" || p == "http") {
		scheme = p
	}
	return scheme + "://" + r.Host
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// handleStatic serves the embedded site with the site's own 404 page.
func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" {
		name = "."
	}
	fi, err := fs.Stat(s.cfg.Site, name)
	if err == nil && fi.IsDir() {
		_, err = fs.Stat(s.cfg.Site, path.Join(name, "index.html"))
	}
	if err != nil {
		s.notFound(w, r)
		return
	}
	switch {
	case strings.HasPrefix(name, "img/"):
		w.Header().Set("Cache-Control", "public, max-age=86400")
	case strings.HasPrefix(name, "css/"), strings.HasPrefix(name, "js/"):
		// Not fingerprinted: keep short so deploys show up quickly.
		w.Header().Set("Cache-Control", "public, max-age=300")
	default:
		w.Header().Set("Cache-Control", "no-cache")
	}
	http.FileServerFS(s.cfg.Site).ServeHTTP(w, r)
}

func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	name := "404.html"
	if r.URL.Path == "/en" || strings.HasPrefix(r.URL.Path, "/en/") {
		name = "en/404.html"
	}
	page, err := fs.ReadFile(s.cfg.Site, name)
	if err != nil {
		page, err = fs.ReadFile(s.cfg.Site, "404.html")
	}
	if err != nil {
		http.Error(w, "404: не найдено", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write(page)
}

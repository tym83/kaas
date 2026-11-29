// Command kaas-site serves the kvaps site, the chat proxy and share pages.
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tym83/kaas/internal/chat"
	"github.com/tym83/kaas/internal/guard"
	"github.com/tym83/kaas/internal/overlay"
	"github.com/tym83/kaas/internal/ratelimit"
	"github.com/tym83/kaas/internal/server"
	"github.com/tym83/kaas/internal/share"
	"github.com/tym83/kaas/internal/sitebuild"
	"github.com/tym83/kaas/internal/votes"
	"github.com/tym83/kaas/site"
)

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	v, err := strconv.Atoi(os.Getenv(key))
	if err != nil || v <= 0 {
		return def
	}
	return v
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(log)
	if len(os.Args) > 1 && os.Args[1] == "build" {
		// One-shot build of SITE_SRC + SITE_OVERLAY, for local previews.
		dir, err := builder(log).Build(context.Background())
		if err != nil {
			log.Error("fatal", "err", err)
			os.Exit(1)
		}
		fmt.Println(dir)
		return
	}
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

// builder configures the in-pod site rebuild from the environment.
func builder(log *slog.Logger) *sitebuild.Builder {
	return &sitebuild.Builder{
		Hugo:    env("HUGO_BIN", "hugo"),
		Src:     env("SITE_SRC", "site"),
		Overlay: env("SITE_OVERLAY", "./data/overlay"),
		Out:     env("SITE_BUILD_DIR", filepath.Join(os.TempDir(), "kaas-site")),
		Log:     log,
	}
}

func run(log *slog.Logger) error {
	addr := env("ADDR", ":8080")
	shareDir := env("SHARE_DIR", "./data")
	personaFile := env("PERSONA_FILE", "persona/chat-system.md")

	system, err := os.ReadFile(personaFile) //nolint:gosec // path comes from operator config
	if err != nil {
		return fmt.Errorf("read persona %s: %w", personaFile, err)
	}

	siteFS := site.Public()
	if dir := os.Getenv("SITE_DIR"); dir != "" {
		siteFS = os.DirFS(dir)
	}
	if _, err := fs.Stat(siteFS, "index.html"); err != nil {
		log.Warn("site has no index.html; build it with `make site`")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// With SITE_SRC set the site is rebuilt in the pod from the sources and
	// the agent's overlay; the embedded build is served until the first
	// rebuild finishes.
	if os.Getenv("SITE_SRC") != "" {
		swap := sitebuild.NewSwapFS(siteFS)
		siteFS = swap
		go builder(log).Run(ctx, swap)
	}

	shares, err := share.NewStore(filepath.Join(shareDir, "shares"))
	if err != nil {
		return err
	}
	vs, err := votes.Open(filepath.Join(shareDir, "votes.json"))
	if err != nil {
		return err
	}

	client := &chat.Client{
		BaseURL:     env("LLM_BASE_URL", "http://127.0.0.1:8081"),
		Model:       env("LLM_MODEL", "gpt-oss-20b"),
		System:      string(system),
		Temperature: chat.DefaultTemperature,
		MaxTokens:   chat.DefaultMaxTokens,
		HTTP:        &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 2 * time.Minute}},
	}

	var classifier server.Classifier
	if u := os.Getenv("GUARD_BASE_URL"); u != "" {
		classifier = &guard.LlamaGuard{BaseURL: u, HTTP: &http.Client{Timeout: time.Minute}}
	} else {
		log.Warn("GUARD_BASE_URL is empty: answers are checked by the deterministic filter only")
	}

	srv, err := server.New(server.Config{
		Site:         siteFS,
		Shares:       shares,
		Votes:        vs,
		Chat:         client,
		ChatLimiter:  ratelimit.New(envInt("CHAT_PER_HOUR", 20), time.Hour),
		ShareLimiter: ratelimit.New(60, time.Hour),
		Gate:         ratelimit.NewGate(envInt("LLM_CONCURRENCY", 2), envInt("LLM_QUEUE", 16)),
		Budget:       ratelimit.NewBudget(envInt("CHAT_DAILY_BUDGET", server.DefaultDailyBudget)),
		Guard:        classifier,
		PublicURL:    os.Getenv("PUBLIC_URL"),
		TrustProxy:   env("TRUST_PROXY", "true") == "true",
		AgentState:   env("AGENT_STATE_FILE", filepath.Join(env("SITE_OVERLAY", "./data/overlay"), overlay.AgentStateFile)),
		Logger:       log,
	})
	if err != nil {
		return err
	}

	hs := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go pruneShares(ctx, log, shares)

	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", addr, "llm", client.Endpoint(), "model", client.Model)
		errc <- hs.ListenAndServe()
	}()

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
	}
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := hs.Shutdown(sctx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}

// pruneShares drops recorded answers nobody shared within a day, hourly.
func pruneShares(ctx context.Context, log *slog.Logger, shares *share.Store) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if n, err := shares.Prune(24 * time.Hour); err != nil {
			log.Error("prune answers", "err", err)
		} else if n > 0 {
			log.Info("pruned unshared answers", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Command kaas-agent is the virtual kvaps: it watches his drift forks on
// GitHub and writes log entries, startup ideas, reports and blog posts
// into the site overlay, in Russian and English. It never posts anywhere
// else.
//
//	kaas-agent                       run forever (the pod sidecar)
//	kaas-agent -once github,idea     run the named steps once and exit
//	kaas-agent -once all -overlay /tmp/ov -state /tmp/ov/state.json \
//	  -lookback 48h -now 2026-11-27T19:00:00+01:00 -force
//	                                 dry run of every routine into a temporary overlay
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // Europe/Prague without the system zone database

	"github.com/tym83/kaas/internal/agent"
)

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func list(s string) []string {
	var out []string
	for p := range strings.SplitSeq(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(log)

	dataDir := env("DATA_DIR", "./data")
	var (
		once     = flag.String("once", "", "run these steps once and exit: github,idea,daily,weekly,chatter,bizimpact,aeman,blog (or all)")
		overlay  = flag.String("overlay", env("SITE_OVERLAY", filepath.Join(dataDir, "overlay")), "overlay directory")
		state    = flag.String("state", env("AGENT_STATE", filepath.Join(dataDir, "agent", "state.json")), "state file")
		siteSrc  = flag.String("site", env("SITE_SRC", "site"), "base site sources (dedup, existing pages)")
		lookback = flag.Duration("lookback", 3*time.Hour, "first poll of a repo reports items this old")
		seed     = flag.Int64("seed", 0, "master seed of a fresh state (0: random)")
		force    = flag.Bool("force", false, "write pages even if the base sources have them (dry runs)")
		at       = flag.String("now", "", "fake clock for dry runs (RFC 3339), advancing in real time")
	)
	flag.Parse()

	loc, err := time.LoadLocation(env("TZ", "Europe/Prague"))
	if err != nil {
		log.Error("time zone", "err", err)
		os.Exit(1)
	}
	clock := time.Now
	if *at != "" {
		t0, err := time.Parse(time.RFC3339, *at)
		if err != nil {
			log.Error("bad -now", "err", err)
			os.Exit(1)
		}
		start := time.Now()
		clock = func() time.Time { return t0.Add(time.Since(start)) }
	}
	a, err := agent.New(agent.Config{
		Overlay:   *overlay,
		StatePath: *state,
		SiteSrc:   *siteSrc,
		Repos:     list(env("GITHUB_REPOS", "tym83/cozystack-drift,tym83/aeman-drift")),
		LLM: &agent.LLM{
			BaseURL: env("LLM_BASE_URL", "http://127.0.0.1:8081"),
			Model:   env("LLM_MODEL", "gpt-oss-20b"),
			Log:     log,
		},
		Writer: writerLLM(log),
		GitHub: &agent.GitHub{Identity: agent.Identity{
			Email: env("DRIFT_EMAIL", agent.DriftIdentity.Email),
			Login: env("DRIFT_LOGIN", agent.DriftIdentity.Login),
		}},
		Blog:     env("AGENT_BLOG", "off") == "on",
		Loc:      loc,
		Log:      log,
		Lookback: *lookback,
		Seed:     *seed,
		Banned:   list(os.Getenv("BANNED_TERMS")),
		Force:    *force,
		Now:      clock,
	})
	if err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *once != "" {
		steps := list(*once)
		if *once == "all" {
			steps = []string{"github", "idea", "daily", "weekly", "chatter", "bizimpact", "aeman", "blog"}
		}
		if err := a.Once(ctx, steps); err != nil {
			log.Error("once", "err", err)
			stop()
			os.Exit(1) //nolint:gocritic // stop() already called
		}
		return
	}
	log.Info("kaas-agent started", "overlay", *overlay, "tz", loc.String())
	_ = a.Run(ctx) // returns on SIGTERM
}

// writerLLM configures the optional remote model for long texts from
// WRITER_BASE_URL, WRITER_MODEL and WRITER_API_KEY; nil when unset.
func writerLLM(log *slog.Logger) *agent.LLM {
	base, key := os.Getenv("WRITER_BASE_URL"), os.Getenv("WRITER_API_KEY")
	if base == "" || key == "" {
		return nil
	}
	log.Info("writer model configured", "base", base, "model", env("WRITER_MODEL", "kimi-for-coding"))
	return &agent.LLM{BaseURL: base, Model: env("WRITER_MODEL", "kimi-for-coding"), APIKey: key, Log: log}
}

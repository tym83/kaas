// Command kaas-mcp is a local stdio MCP server that gives any agent the kvaps
// persona, runbooks and read-only Kubernetes, Talos, etcd and LINSTOR tools.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tym83/kaas/mcp/internal/kube"
	"github.com/tym83/kaas/mcp/internal/server"
)

func version() string {
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return bi.Main.Version
	}
	return "devel"
}

func main() {
	var cfg kube.Config
	flag.StringVar(&cfg.Context, "context", "", "kubeconfig context every kubectl call is pinned to (if empty, each call must pass one)")
	flag.StringVar(&cfg.Kubeconfig, "kubeconfig", "", "path to the kubeconfig (default: kubectl's own resolution)")
	flag.StringVar(&cfg.TalosContext, "talos-context", "", "talosconfig context for node_diag (if empty, each call must pass one)")
	flag.StringVar(&cfg.Talosconfig, "talosconfig", "", "path to the talosconfig (default: talosctl's own resolution)")
	flag.IntVar(&cfg.MaxBytes, "max-bytes", kube.DefaultMaxBytes, "maximum bytes of command output returned per tool call")
	flag.StringVar(&cfg.Kubectl, "kubectl", "kubectl", "kubectl binary")
	flag.StringVar(&cfg.Talosctl, "talosctl", "talosctl", "talosctl binary")
	timeout := flag.Duration("timeout", 30*time.Second, "timeout for every command")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println(server.Name, version())
		return
	}
	log.SetOutput(os.Stderr) // stdout is the MCP channel
	log.SetPrefix(server.Name + ": ")
	if cfg.MaxBytes <= 0 {
		log.Fatal("--max-bytes must be positive")
	}
	if cfg.Context == "" {
		log.Print("no --context given: every tool call must pass an explicit context")
	}

	svc := kube.NewService(cfg, kube.ExecRunner{Timeout: *timeout})
	s := server.New(svc, version())

	if err := run(s); err != nil {
		log.Fatal(err)
	}
}

func run(s *mcp.Server) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := s.Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}

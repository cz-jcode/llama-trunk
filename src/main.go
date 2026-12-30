package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// version is stamped at release via -X main.version (see .goreleaser.yaml);
// the literal is the fallback for plain `go build`.
var version = "0.1.0"

func main() {
	runExecChild()
	requireAuth := flag.Bool("require-auth", false, "refuse to serve without a configured client key")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "llama-trunk %s — lightweight OpenAI router front\n\n", version)
		fmt.Fprintf(os.Stderr, "usage: llama-trunk [serve | pair nodes] [config]\n\n")
		fmt.Fprintf(os.Stderr, "commands:\n  serve   run the router (default)\n  pair nodes   discover and add LAN routers (interactive terminal only)\n\n")
		fmt.Fprintf(os.Stderr, "config: positional arg, $LLAMA_TRUNK_CONFIG, or ./config.yaml\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	args := flag.Args()
	pair := len(args) > 0 && args[0] == "pair"
	if pair {
		if len(args) < 2 || args[1] != "nodes" || len(args) > 3 {
			flag.Usage()
			os.Exit(2)
		}
		args = args[2:]
	} else if len(args) > 0 && args[0] == "serve" {
		args = args[1:]
	}
	configPath := ""
	if len(args) > 0 {
		configPath = args[len(args)-1]
	}
	if configPath == "" {
		configPath = os.Getenv("LLAMA_TRUNK_CONFIG")
	}
	if configPath == "" {
		configPath = "config.yaml"
	}

	if pair {
		if err := pairNodes(configPath); err != nil {
			fmt.Fprintln(os.Stderr, "pair nodes:", err)
			os.Exit(1)
		}
		return
	}
	cfg, err := LoadConfig(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		os.Exit(1)
	}

	if *requireAuth && !cfg.Server.hasClientKeys() {
		fmt.Fprintln(os.Stderr, "config error: set server.api_key and export the referenced variables")
		os.Exit(1)
	}
	logger := NewLogger()
	ps := NewProxyServer(cfg, logger, version)

	if cfg.UI.enabled() {
		if cfg.UI.HTML != "" {
			if err := ps.loadChatHTML(cfg.UI.HTML); err != nil {
				logger.Printf("cannot load chat UI: %v", err)
				os.Exit(1)
			}
		}
		if cfg.UI.Assets != "" {
			if err := ps.loadChatAssets(cfg.UI.Assets); err != nil {
				logger.Printf("cannot load chat assets: %v", err)
				os.Exit(1)
			}
		}
	}

	// Graceful shutdown on signal: drain HTTP, then kill the exec trees.
	// sup.Stop() always runs to completion before exit, so no orphan process.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	sup := NewSupervisor(logger)
	sup.Start(cfg)
	ps.sup = sup
	serveErr := make(chan error, 1)
	go func() { serveErr <- ps.ListenAndServe() }()

	select {
	case err := <-serveErr:
		if err != nil {
			logger.Printf("server error: %v", err)
			sup.Stop()
			os.Exit(1)
		}
	case <-sig:
		logger.Printf("shutting down")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = ps.srv.Shutdown(ctx)
		cancel()
		sup.Stop()
	}
}

package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"

	"diana/internal/agent"
	"diana/internal/config"
	"diana/internal/memory"
	"diana/internal/store"
	"diana/internal/web"
)

// serveRequested reports whether the argv asks for web-serve mode:
// the EXACT two-argument form ["diana", "serve"] — "serve" must be the
// only argument. No flag package: one fixed subcommand with no v1
// flags, and exact matching keeps "diana serve extra", "diana Serve"
// and "diana --serve" out of serve mode so they fall through to today's
// TTY/REPL selection unchanged. Port and bind are config-only in v1
// ([web] section): config.toml is the single source of truth,
// restart-to-rebind.
func serveRequested(args []string) bool {
	return len(args) == 2 && args[1] == "serve"
}

// runServe boots the web UI channel: it binds the web confirmer and
// the tool-activity feed hook, listens on web.Addr(cfg.WebPort,
// cfg.WebBind), signals readiness on stdout — only AFTER a successful
// Listen, the 016 F2 fix — and serves until SIGINT or SIGTERM. Binding
// and the hook assignment happen before Listen: no traffic exists yet.
// 018: it also binds the tier-1 memory store (srv.BindMemory) behind
// the read-only /memory browser — the same bind-before-Listen
// guarantee.
// It touches ONLY cfg.WebPort/cfg.WebBind — the API key never reaches
// internal/web (conf carries no secrets either). ag.OnToolUse is wired
// HERE, not in main.go: the web handler needs the server's unexported
// hub, so it can only be a Server method value, and runServe is the
// only place holding both ag and srv.
func runServe(cfg config.Config, ag *agent.Agent, conf *web.Confirmer, tier1 *memory.Store, tier2 *store.Store) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := web.New(ag, cfg.WebPort, cfg.WebBind)
	srv.BindConfirmer(conf)
	srv.BindMemory(tier1)
	srv.BindTier2(tier2)
	ag.OnToolUse = srv.ToolUse

	addr := web.Addr(cfg.WebPort, cfg.WebBind)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("web: listen %s: %w", addr, err)
	}
	fmt.Printf("diana: web UI listening on http://%s\n", addr)
	return srv.Serve(ctx, ln)
}

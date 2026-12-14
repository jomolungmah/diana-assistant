package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"diana/internal/agent"
	"diana/internal/config"
	"diana/internal/shell"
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

// denyConfirmer is the shell confirmer for web-serve mode. 016 has no
// confirm UI (017 scope), so every confirm-tier shell command is
// refused honestly: the model sees "tool shell failed: shell: confirm:
// web UI cannot confirm shell commands yet" and can relay it. The
// alternatives are worse: a nil Confirmer produces the confusing
// "requires confirmation but no confirmer is set" error, and skipping
// shell registration would drift the tool set across channels.
type denyConfirmer struct{}

// Confirm refuses every command.
func (denyConfirmer) Confirm(ctx context.Context, line string) (bool, error) {
	return false, errors.New("web UI cannot confirm shell commands yet")
}

// Compile-time check: denyConfirmer satisfies shell.Confirmer.
var _ shell.Confirmer = denyConfirmer{}

// runServe boots the web UI channel: it signals readiness on stdout
// (only after the config/API-key gate in run() has passed), listens
// on web.Addr(cfg.WebPort, cfg.WebBind), and serves until SIGINT or
// SIGTERM. It touches ONLY cfg.WebPort/cfg.WebBind — the API key
// never reaches internal/web. ag.OnToolUse stays unset: 017 wires it.
func runServe(cfg config.Config, ag *agent.Agent) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fmt.Printf("diana: web UI listening on http://%s\n", web.Addr(cfg.WebPort, cfg.WebBind))
	return web.New(ag, cfg.WebPort, cfg.WebBind).Run(ctx)
}

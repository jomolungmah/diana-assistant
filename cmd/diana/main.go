// Command diana is diana's entry point. It loads configuration, wires
// the model client, both memory tiers, the workspace filesystem and the
// guarded shell into the agent's tool registry, then selects the
// channel: the Bubble Tea v2 TUI (internal/tui) when both stdin and
// stdout are terminals, otherwise the CLI-first chat REPL (internal/cli,
// ARCHITECTURE.md decision 2), which keeps working unchanged for piped
// stdin and redirected output.
//
// Safety (AGENTS.md, verbatim): "Never read, modify, or commit .env
// files, credentials, or secrets." The API key is read from
// DIANA_API_KEY by internal/config and is only ever handed to
// model.Client, which transports it exclusively in the Authorization
// header and never prints or logs it (not even in errors). This
// package never writes cfg.APIKey anywhere.
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"diana/internal/agent"
	"diana/internal/cli"
	"diana/internal/config"
	"diana/internal/filetool"
	"diana/internal/memory"
	"diana/internal/model"
	"diana/internal/shell"
	"diana/internal/store"
	"diana/internal/tools"
	"diana/internal/tui"
	"diana/internal/web"

	"github.com/mattn/go-isatty"
)

// persona is diana's identity text, included in every system prompt.
const persona = "You are Diana, a personal assistant. Be direct, concise and helpful."

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "diana:", err)
		os.Exit(1)
	}
}

// useTUI reports whether diana should run the TUI channel: both stdin
// and stdout must be terminals. Anywhere else (piped stdin, redirected
// output, ...) the line REPL runs unchanged.
func useTUI(stdin, stdout *os.File) bool {
	return isatty.IsTerminal(stdin.Fd()) && isatty.IsTerminal(stdout.Fd())
}

// run wires every component and runs the selected channel. It returns
// nil on a clean session exit (/quit, /exit or stdin EOF).
func run() error {
	// config.Load resolves the XDG paths, validates the config,
	// requires DIANA_API_KEY — its error already names the variable,
	// so the stderr message above mentions it when the key is missing
	// — and creates the data dir and the workspace dir. Because Load
	// creates both directories, store.Open and filetool.New below
	// always find their parent directories; no MkdirAll here.
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	client := model.New(cfg.BaseURL, cfg.APIKey, nil)

	tier1 := memory.New(cfg.DataDir)
	tier2, err := store.Open(filepath.Join(cfg.DataDir, "memory.db"))
	if err != nil {
		return err
	}
	// Close the tier-2 store on every exit path — a clean /quit is the
	// common case, but error returns get the same treatment. A Close
	// error at exit is not actionable, so it is ignored.
	defer tier2.Close()

	files := filetool.New(cfg.Workspace)
	runner := &shell.Runner{WorkDir: cfg.Workspace}

	// The confirmer and the tool-use bridge are the mode-dependent
	// pieces of wiring: the TUI answers shell confirmations through its
	// key handling and receives memory-tool events through its bridge;
	// the line REPL through a prompt on the shared stdin line source
	// and a direct OnToolUse assignment (below). The web server (serve
	// mode) bridges confirmations to its SSE UI: web.Confirmer shows
	// the question as a card and POST /confirm carries the answer
	// (bound in runServe, which also wires the tool-activity feed).
	serveMode := serveRequested(os.Args)
	tuiMode := useTUI(os.Stdin, os.Stdout)
	var tuiConfirmer *tui.Confirmer
	var tuiToolUse *tui.ToolUseBridge
	var webConfirmer *web.Confirmer
	var confirmer shell.Confirmer
	var lines *cli.Lines
	if serveMode {
		webConfirmer = web.NewConfirmer()
		confirmer = webConfirmer
	} else if tuiMode {
		tuiConfirmer = tui.NewConfirmer()
		confirmer = tuiConfirmer
		tuiToolUse = tui.NewToolUseBridge()
	} else {
		// One line source shared by the REPL read loop and the confirm
		// prompt, so a confirmation answer typed after a command request
		// is read from the same stdin stream, in order.
		lines = cli.NewLines(os.Stdin)
		confirmer = cli.NewConfirmPrompt(lines, os.Stdout)
	}

	reg := agent.NewRegistry()
	tools.RegisterAll(reg, tools.Deps{
		Tier1:     tier1,
		Tier2:     tier2,
		Files:     files,
		Shell:     runner,
		Confirmer: confirmer,
	})

	// The spec calls this agent.New(persona, snapshot); internal/agent
	// exposes no such constructor — Agent is a struct of exported
	// fields — so it is built literally here. The tier-1 snapshot func
	// is memory.Store.Render, whose shape matches agent.Snapshot.
	// ModelName is cfg.Model, which config.Load validates non-empty.
	ag := &agent.Agent{
		Model:     client,
		ModelName: cfg.Model,
		Registry:  reg,
		Persona:   persona,
		Snapshot:  tier1.Render,
		MaxIters:  cfg.MaxIters,
	}

	if serveMode {
		return runServe(cfg, ag, webConfirmer, tier1, tier2)
	}

	if tuiMode {
		ag.OnToolUse = tuiToolUse.Handle
		return tui.Run(context.Background(), ag, tuiConfirmer, tuiToolUse)
	}
	repl := cli.NewREPL(lines, os.Stdout, ag)
	ag.OnToolUse = repl.ToolUse
	return repl.Run(context.Background())
}

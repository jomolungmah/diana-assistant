---
id: 12
title: TUI channel (Bubble Tea v2, TTY fallback)
status: done
deps: []
assignee:
created: 2026-12-14
updated: 2026-12-14
commit: 6849a98
evidence: verifier PASSED: 14/14 tui tests, race 3x stable, repo-wide green, CGO=0 static build, deps+imports audited, smoke ACs x2, live pty launch confirmed
---

## Spec

Add a TUI channel to diana using the Charm v2 stack, active only when both stdin and stdout are TTYs; otherwise the existing line REPL runs unchanged (the verbatim smoke ACs pipe stdin, so the fallback is load-bearing).

Evaluation basis: Bubble Tea v2 (charm.land/bubbletea/v2, v2.1.0) is the de-facto pure-Go TUI framework, production-proven for agent chat UIs (Charm's Crush); Elm architecture suits a chat app whose agent loop runs in a goroutine. The dependency-policy amendment is recorded in ARCHITECTURE.md.

Pinned design (lead):
1. Deps: `go get` charm.land/bubbletea/v2 + charm.land/lipgloss/v2 (required); charm.land/bubbles/v2 ONLY if a component is actually used (e.g. textinput) — no dead deps. mattn/go-isatty (already in the module graph as indirect) is promoted to direct for TTY detection. No other new modules. `go mod tidy`. NOTE: v2 import paths are vanity domains (charm.land/...) and the v2 API differs from v1 — View() returns tea.View with declarative fields (no WithAltScreen option), key events are tea.KeyPressMsg. Verify the API against the module source in the module cache after go get, not from memory.
2. ARCHITECTURE.md: amend the "Stack constraints" dependency bullet to record the exceptions: BurntSushi/toml (config), modernc.org/sqlite (pure-Go SQLite), and the Charm v2 stack (TUI channel) — all pure Go, no cgo. Keep it to one or two lines.
3. New package `internal/tui`:
   - `Run(ctx context.Context, ag *agent.Agent, conf *Confirmer) error` — constructs and runs the bubbletea program.
   - Model (Elm): transcript lines + current streaming assistant buffer + input line + state (idle / awaiting agent / awaiting confirm). Keys: printable runes append to input; Enter submits; /quit and /exit quit; /help shows the command list (same command set as the line REPL); empty submit ignored. When awaiting confirm: "y"/"Y" approves, anything else denies (mirrors cli.ConfirmPrompt semantics: only y/yes approves).
   - Agent execution runs as a tea.Cmd (goroutine): each streamed model.Delta content arrives as a msg appended to the current assistant buffer; turn end finalizes the entry. An agent error renders as an "error: ..." transcript line and the session continues (mirrors REPL.chat behavior).
   - Transcript cap: keep the most recent 2000 transcript lines, dropping older ones. Do NOT drive bubbles/viewport per-delta (known O(total-lines)-per-event performance trap); render a plain joined string and rely on bubbletea's render throttling.
   - Lip Gloss v2 styling minimal: role labels ("you"/"diana") and prompt coloring; must not crash or garble output on colorless terminals.
   - `Confirmer` type: `NewConfirmer() *Confirmer` implements shell.Confirmer (compile-time `var _ shell.Confirmer = (*Confirmer)(nil)`). Confirm(ctx, line) sends a tea msg to the program (program reference bound at Run start) and blocks on a channel until the key handler resolves it; ctx cancellation returns an error; Confirm before binding returns an error. The shell Runner consults the confirmer from the agent goroutine, so this bridge must be safe from a non-UI goroutine.
4. `cmd/diana/main.go`: mode selection — `isatty.IsTerminal(os.Stdin.Fd()) && isatty.IsTerminal(os.Stdout.Fd())` → TUI path (tui.NewConfirmer + tui.Run); otherwise the existing line-REPL path unchanged (cli.NewLines/NewConfirmPrompt/REPL). Extract the mode decision into a small testable function. All existing wiring (config, model client, stores, tools, agent) stays; only the Confirmer handed to tools.RegisterAll and the channel run are mode-dependent. Check the exact type of tools.Deps.Confirmer and satisfy it (structurally or via shell.Confirmer).
5. NOT in this task (recorded known limitations, candidate follow-ups): markdown rendering (Glamour), tool-activity display (would need an agent event hook — internal/agent is frozen for this task), esc-to-cancel mid-stream, persistence of sessions across restarts.

Safety (AGENTS.md, verbatim): "Never read, modify, or commit .env files, credentials, or secrets." internal/tui never sees cfg.APIKey; it carries only user text and model output.

## Acceptance criteria

- [ ] `go test ./internal/tui` passes with non-vacuous model-level tests (no real TTY needed): submit routes the message to a fake agent; streamed deltas accumulate into the transcript; confirm flow — command shown, y approves / non-y denies; /quit and /exit end; /help shows commands; empty submit ignored; an agent error renders as a transcript line and the session continues; transcript cap enforced.
- [ ] TUI Confirmer implements shell.Confirmer (compile-time check) and resolves y/n from the model's key handling.
- [ ] Mode selection tested: non-TTY stdin (os.Pipe) selects the line-REPL path; the decision function lives in cmd/diana and is unit-tested.
- [ ] Verbatim smoke ACs still pass after the change: piped `/quit` run exits 0 (fallback path, stale data dir included), unset-key run exits 1 with the DIANA_API_KEY message on stderr.
- [ ] Repo-wide `go test ./...` green; `make lint` green; `gofmt -l .` empty; `CGO_ENABLED=0 make build` exits 0; no existing package's tests modified.
- [ ] Deps: direct additions limited to the charm.land v2 modules actually imported + mattn/go-isatty; `go mod tidy` leaves no further changes; internal/model, internal/agent, internal/cli production code, internal/shell, internal/tools, internal/config, internal/memory, internal/store, internal/filetool all git-clean.
- [ ] ARCHITECTURE.md stack-constraints bullet records the Charm v2 exception (pure Go, no cgo).
- [ ] internal/tui imports only stdlib + charm.land v2 modules + diana/internal/{agent,model,shell}; no API-key handling anywhere in internal/tui.

## Log

- 2026-12-14: status backlog -> ready
- 2026-12-14: status ready -> in_progress
- 2026-12-14: lead filed spec from evaluation: Charm v2 stack (bubbletea+lipgloss, bubbles only if used), go-isatty promoted to direct, internal/tui new package, main.go TTY mode-select with line-REPL fallback (smoke ACs depend on it), confirm via Confirmer bridge, transcript cap 2000 + no per-delta viewport (perf trap), agent/shell/tools/cli frozen, ARCHITECTURE dep-policy amendment included. Builder dispatched
- 2026-12-14: builder DONE: 6 files (internal/tui x5 + cmd/diana/main_test.go) + main.go/ARCHITECTURE/go.mod/go.sum; deps = bubbletea v2.1.0 + lipgloss v2.1.1 + go-isatty promoted (no bubbles — unused); 9 tui tests + confirmer tests race-green; mode-select os.Pipe test; smoke ACs x2 verbatim pass; tidy no-op; frozen pkgs clean. Deviations: chatModel type name (model identifier collision), /help wording, keys ignored while awaitingAgent, isatty module path correction, lipgloss v2.1.1. Reviewer dispatched
- 2026-12-14: reviewer CHANGES REQUESTED (round 1): BLOCKER-1 ctrl+c can never quit — bubbletea v2 captures ^C as keystroke on TTY (no program-level quit; verified tea.go:670-673 + uv key_table.go:62) and onKey drops it in all 3 states -> fix: match ctrl+c before state switch, tea.Quit everywhere + per-state tests. BLOCKER-2 confirm resolution sets stateIdle while agent turn still running -> post-confirm deltas dropped + concurrent-turn race on history -> fix: return to stateAwaitingAgent; update confirmer_test.go:99-101 (asserts the bug); add e2e test. NIT-3 runAgent uses context.Background (thread Run's ctx; UI-cancel stays deferred). NIT-4 ARCHITECTURE bullet 3 lines vs spec 1-2 (compress). Deviations 1,2,4,5 accepted. Builder resumed round 2
- 2026-12-14: review round 2 dispatched to builder (same session, full context)
- 2026-12-14: builder round 2 DONE: BLOCKER-1 fixed (ctrl+c structural match Code=='c'&&ModCtrl BEFORE state switch -> tea.Quit in all states; TestCtrlCQuitsInEveryState x3 states + plain-c sanity); BLOCKER-2 fixed (confirm resolution -> stateAwaitingAgent; confirmer_test assertion corrected; TestConfirmMidTurnKeepsReplyAndBlocksSecondSubmit: one entry 'before after ', second submit ignored, race-green); NIT-3 (session ctx threaded into ag.Run, nil-fallback for tests, cancellation test); NIT-4 (ARCH bullet now 2 lines). 14 tui tests + mode test race-green; repo 11/11 ok; lint/gofmt/CGO=0 build/tidy-noop green; smoke ACs x2 pass; deviations none. Reviewer round 2 dispatched
- 2026-12-14: status in_progress -> review
- 2026-12-14: review round 1 CHANGES REQUESTED (2 blockers: ctrl+c trap, confirm->stateIdle mid-turn; 2 nits); builder round 2 fixed all 4; review round 2 APPROVED, 0 findings — all closures traced against bubbletea v2/ultraviolet source; regressions checked (input editing, denied-confirm, post-confirm error paths); main.go byte-identical since round 1
- 2026-12-14: status review -> verify
- 2026-12-14: verifier dispatched: full mechanical gates + git scope checks (reviewer shell-denied) + deps/imports audit + both smoke ACs verbatim
- 2026-12-14: verifier PASSED: 14 tui tests all non-vacuous; race stable (3x e2e repeats); repo 11/11; lint+gofmt clean; CGO_ENABLED=0 static build; tidy no-op; direct deps exactly toml/sqlite/bubbletea-v2/lipgloss-v2/go-isatty (no bubbles); tui imports audited (stdlib+charm+diana-internal); zero API-key refs; frozen pkgs + internal/cli tests byte-identical to HEAD; smoke ACs verbatim x2 (fallback path, no alt-screen garbage); optional pty check: TUI launched, rendered prompt, /quit exit 0
- 2026-12-14: status verify -> done
- 2026-12-14: committed 6849a98; verify -> done

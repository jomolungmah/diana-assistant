---
id: 10
title: CLI channel (chat REPL, streaming, confirm prompts, main wiring)
status: backlog
deps: [2, 3, 6, 8, 9]
assignee:
created: 2026-12-14
updated: 2026-12-14
commit:
evidence:
---

## Spec
Implement `internal/cli` plus the real `cmd/diana/main.go` wiring: the v1 CLI-first channel (ARCHITECTURE.md decision 2). The API key flows from config (task 2, env-only) into the model client; safety rule (AGENTS.md, quote verbatim): "Never read, modify, or commit .env files, credentials, or secrets." — the CLI never prints, logs, or stores the key.

- `internal/cli/repl.go`: `REPL` driven by injected stdin/stdout (testable without a TTY):
  - Commands: `/quit`, `/exit` → exit cleanly; `/help` → list commands; empty line ignored.
  - Anything else → `agent.Run` with an `onDelta` that writes streamed content to stdout as it arrives.
  - stdin EOF treated as `/quit`.
  - `ConfirmPrompt` implementing `shell.Confirmer` (task 6): print the command, ask `run? [y/N] `, read a line from stdin, accept `y`/`yes`.
- `cmd/diana/main.go`: load config (task 2); on error print to stderr and exit 1 (message mentions `DIANA_API_KEY` when the key is missing). Otherwise construct eagerly: `model.Client` (cfg.BaseURL, cfg.APIKey), `memory.Store` (data dir), `store.Open` (data dir + `memory.db`), `filetool.FS` (cfg.Workspace), `shell.Runner{WorkDir: cfg.Workspace}`, `tools.RegisterAll`, `agent.New` (persona const + tier-1 snapshot func from the memory store), then run the REPL with the confirm prompt wired into the shell tool.

Files: `internal/cli/repl.go`, `internal/cli/repl_test.go`, `cmd/diana/main.go`.

## Acceptance criteria
- [ ] `go test ./internal/cli` passes: REPL tests with in-memory stdin/stdout prove (a) `/quit` and `/exit` exit cleanly; (b) `/help` lists `/quit`, `/exit`, `/help`; (c) a user message is routed to the agent and streamed content appears in output (fake model); (d) confirm flow: answering `y` proceeds, answering `n` makes the shell tool return a denied error and the REPL keeps going; (e) stdin EOF exits cleanly.
- [ ] `make build` exits 0.
- [ ] Smoke: `XDG_CONFIG_HOME=/tmp/diana-smoke-cfg XDG_DATA_HOME=/tmp/diana-smoke-data DIANA_API_KEY=smoke sh -c "printf '/quit\n' | ./bin/diana"` exits 0.
- [ ] `DIANA_API_KEY` unset: `./bin/diana` exits non-zero with a stderr message mentioning `DIANA_API_KEY`.
- [ ] `go test ./...` passes repo-wide.

## Log
- 2026-12-14: created by planner from v1 MVP decomposition (ARCHITECTURE.md: CLI-first chat REPL, streaming, confirmation prompts).
---
id: 10
title: CLI channel (chat REPL, streaming, confirm prompts, main wiring)
status: done
deps: [2, 3, 6, 8, 9]
assignee:
created: 2026-12-14
updated: 2026-12-14
commit: 4189651
evidence: verifier PASSED: 7/7 REPL tests, race clean, make build, verbatim smoke AC x2, unset-key AC, repo-wide suite green, no deps added, API-key non-leakage confirmed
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
- 2026-12-14: status backlog -> ready
- 2026-12-14: status ready -> in_progress
- 2026-12-14: deps done; backlog -> ready -> in_progress; reading spec, preparing builder dispatch
- 2026-12-14: builder reported DONE (repl.go/repl_test.go 7 tests/main.go rewired; verbatim smoke exit 0, unset-key exit 1 w/ DIANA_API_KEY message; 5 deviations: struct-literal Agent (no agent.New in read-only agent pkg), no MkdirAll (config.Load creates dirs), chmod-based confirm test w/ file-mode proof, errors to injected writer, deferred tier2.Close); reviewer dispatched
- 2026-12-14: status in_progress -> review
- 2026-12-14: reviewer APPROVED (2 nits, 0 blockers; all 5 deviations verified sound — notably: agent pkg truly has no constructor, config.Load truly MkdirAlls data+workspace dirs, and the chmod-based confirm test is STRONGER proof than the spec's sudo example. Known limitation recorded (nit 1): bufio.Scanner 64KB default — a >64KB single input line exits the session with an error; out of spec, deferred. Nit 2 (weak 'yes'-path assertion) is compensated by the 0777 mode assertion — no action)
- 2026-12-14: status review -> verify
- 2026-12-14: verifier dispatched (reviewer had no shell; mechanical gates + smoke ACs + sudo-tier discrepancy check are on verifier)
- 2026-12-14: verifier PASSED: 7 REPL tests (AC a-e + empty-line), race clean, smoke AC verbatim x2 exit 0 (stale-DB idempotent), unset-key AC exit 1 w/ DIANA_API_KEY stderr, repo-wide 9 packages green, scope clean, cfg.APIKey reaches model.New only. Sudo-tier discrepancy resolved: sudo is CONFIRM tier (ruleSudo in matchConfirmSegment, guard.go:362-364) — task-10 reviewer's deviation-3 note inaccurate, record-only, no diff impact
- 2026-12-14: status verify -> done
- 2026-12-14: committed 4189651; verify -> done

---
id: 9
title: Tool wiring (memory, file, shell tools exposed as registry tools)
status: done
deps: [4, 5, 6, 7, 8]
assignee:
created: 2026-12-14
updated: 2026-12-14
commit: 383fdf1
evidence: verifier PASSED: real-store round-trips assert on-disk bytes, traversal/marker-proven non-execution, all-nine-tools no-panic matrix, exactly nine registry names, race clean, no deps added
---

## Spec

Implement `internal/tools`: adapters exposing the internal packages from tasks 4–7 as `agent.Tool` implementations (task 8's registry), per ARCHITECTURE.md v1 tool scope.

- `memory.go`: `NewMemoryTools(tier1 *memory.Store, tier2 *store.Store)` returns tools:
  - `memory_add` {file: "profile"|"memory", text} → tier-1 append.
  - `memory_patch` {file, old, new} → tier-1 patch.
  - `memory_remove` {file, text} → tier-1 remove.
  - `memory_write` {kind, title, body} → tier-2 insert, returns the new id.
  - `memory_search` {query, limit?} → tier-2 FTS5 search, formatted result lines (id, kind, title, body excerpt).
- `files.go`: `NewFileTools(fs *filetool.FS)` returns `file_read` {path, max_bytes?}, `file_write` {path, content}, `file_list` {path}.
- `shell.go`: `NewShellTool(runner *shell.Runner, c shell.Confirmer)` returns tool `shell` {command}; `Run` delegates to `runner.Run`; map deny / user-denied errors to clear error strings.
- Every tool validates its JSON arguments; invalid or missing args return an error string, never a panic.
- `RegisterAll(reg *agent.Registry, deps)` registers all nine tools with exactly these names: `memory_add`, `memory_patch`, `memory_remove`, `memory_search`, `memory_write`, `file_read`, `file_write`, `file_list`, `shell`.

Files: `internal/tools/memory.go`, `internal/tools/files.go`, `internal/tools/shell.go`, `internal/tools/tools_test.go`.

## Acceptance criteria

- [ ] `go test ./internal/tools` passes.
- [ ] Tests use real stores in `t.TempDir`: `memory_add` appends to the correct tier-1 file (assert file content); `memory_patch`/`memory_remove` round-trip; `memory_write` returns id ≥ 1 and `memory_search` for an inserted term returns that record.
- [ ] File tools operate within a `t.TempDir` workspace; a traversal attempt (e.g. `../x`) returns an error, not a read/write outside the workspace.
- [ ] Shell tool: deny pattern (e.g. `rm -rf /`) returns an error and executes nothing; an allow-tier command (`echo hi`) executes and returns `hi`.
- [ ] Invalid JSON args to any tool return an error string without panicking.
- [ ] A test asserts the registry ends up with exactly the nine tool names listed above.

## Log

- 2026-12-14: created by planner from v1 MVP decomposition (ARCHITECTURE.md: small tool registry — memory, files, shell).
- 2026-12-14: status backlog -> ready
- 2026-12-14: status ready -> in_progress
- 2026-12-14: dep done; backlog -> ready -> in_progress; reading spec, preparing builder dispatch
- 2026-12-14: builder reported DONE (4 files, 10 test funcs/~40 subtests; design notes: Deps struct, Guard{}.Decide pre-classification for clear deny messages, optional-arg policy missing->default/invalid->error, memory_remove presence pre-check, empty body/content allowed); reviewer dispatched
- 2026-12-14: status in_progress -> review
- 2026-12-14: reviewer APPROVED (0 findings; pre-classification proven safe: pure deterministic function, runner re-checks internally, no divergence possible; all 5 design decisions judged spec-consistent; note: verifier to run gofmt — table alignment may be unclean)
- 2026-12-14: status review -> verify
- 2026-12-14: verifier dispatched
- 2026-12-14: verifier PASSED: 10 test funcs/~40 subtests, race clean, gofmt suspicion unfounded, scope + imports clean, spot checks confirmed
- 2026-12-14: status verify -> done
- 2026-12-14: committed 383fdf1; verify -> done

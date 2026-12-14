---
id: 1
title: Go project skeleton
status: done
deps: []
assignee:
created: 2026-12-14
updated: 2026-12-14
commit: 8ae260a
evidence: verifier PASSED all 6 ACs: fresh make build, one-line placeholder, go test exit 0, lint non-vacuous + gofmt clean, module diana, TBD resolved
---

## Spec

Bootstrap the Go module and build tooling so every later task has a compilable, testable skeleton. Greenfield repo (only docs + .tasks/ exist).

- `go.mod` with module path `diana` (`go mod init diana`); use the toolchain's Go version.
- `cmd/diana/main.go`: minimal `package main` printing a placeholder line (e.g. `diana dev — not wired yet`) and exiting 0. No flags yet.
- `Makefile` targets:
  - `build`: `go build -o bin/diana ./cmd/diana`
  - `test`: `go test ./...`
  - `lint`: gofmt check (`test -z "$(gofmt -l .)"`) followed by `go vet ./...`
  - `fmt`: `gofmt -w .`
  - `run`: `go run ./cmd/diana`
- `.gitignore`: `bin/`, coverage files, editor droppings.
- Update the "Project commands" table in `AGENTS.md` with the real commands (Build: `make build`, Test: `make test`, Lint: `make lint`, Run: `make run`) — replace the `TBD` rows. Do not change anything else in AGENTS.md.

Package layout convention (directories get created by later tasks, not this one): `internal/config`, `internal/model`, `internal/memory` (tier 1), `internal/store` (tier 2), `internal/shell`, `internal/filetool`, `internal/agent`, `internal/tools`, `internal/cli`. Stack constraints per ARCHITECTURE.md: stdlib first, pure-Go deps, no cgo.

## Acceptance criteria

- [ ] `head -1 go.mod` is `module diana`.
- [ ] `make build` exits 0 and produces executable `./bin/diana`.
- [ ] `./bin/diana` prints one placeholder line and exits 0.
- [ ] `go test ./...` exits 0.
- [ ] `make lint` exits 0 and `gofmt -l .` prints no files.
- [ ] `grep -c TBD AGENTS.md` returns 0 (commands table filled in).

## Log

- 2026-12-14: created by planner from v1 MVP decomposition (ARCHITECTURE.md decisions).
- 2026-12-14: status ready -> in_progress
- 2026-12-14: status ready -> in_progress; builder dispatched (skeleton: module, main, Makefile, .gitignore, AGENTS.md commands table)
- 2026-12-14: builder reported DONE (all 6 ACs evidenced, no deviations); reviewer dispatched
- 2026-12-14: reviewer APPROVED (0 findings); verifier dispatched
- 2026-12-14: status in_progress -> review
- 2026-12-14: reviewer APPROVED, 0 findings
- 2026-12-14: status review -> verify
- 2026-12-14: verifier PASSED, all 6 ACs evidenced
- 2026-12-14: status verify -> done
- 2026-12-14: committed 8ae260a; verify -> done

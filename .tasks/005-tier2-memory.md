---
id: 5
title: Tier-2 memory store (SQLite WAL + FTS5)
status: done
deps: [1]
assignee:
created: 2026-12-14
updated: 2026-12-14
commit: 2a7bdb8
evidence: verifier PASSED: 9/9 tests incl. FTS sync + integrity-check, CGO_ENABLED=0 green, race clean, modernc.org/sqlite v1.64.0 direct, bound MATCH param
---

## Spec

Implement `internal/store`: the tier-2 long-term searchable store from ARCHITECTURE.md. Pure-Go SQLite driver `modernc.org/sqlite` (no cgo), per stack constraints.

- `Open(path string) (*Store, error)`: open via `database/sql` with driver `sqlite`; set `PRAGMA journal_mode=WAL` and `foreign_keys=ON`; create schema if missing:
  - `CREATE TABLE memory(id INTEGER PRIMARY KEY, kind TEXT NOT NULL, title TEXT NOT NULL, body TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);`
  - `CREATE VIRTUAL TABLE memory_fts USING fts5(title, body, content=memory, content_rowid=id);`
  - AFTER INSERT / UPDATE / DELETE triggers keeping `memory_fts` in sync.
- `Write(kind, title, body string) (int64, error)` — insert; sets created/updated timestamps (UTC RFC3339).
- `Search(query string, limit int) ([]Record, error)` — FTS5 `MATCH` against `memory_fts`, `ORDER BY bm25(memory_fts)`, `LIMIT limit`; `Record` carries id, kind, title, body.
- `Close() error`.
- The test creating the FTS5 virtual table also proves FTS5 is compiled into the driver.

Files: `internal/store/store.go`, `internal/store/store_test.go`.

## Acceptance criteria

- [ ] `go test ./internal/store` passes.
- [ ] Tests prove: after `Open` in a `t.TempDir`, `PRAGMA journal_mode` returns `wal`; insert + `Search` returns the inserted record for a matching query; a non-matching query returns an empty slice (not an error); `Search` ranks a title match above a body-only mention (bm25 order); `Search` respects `limit`.
- [ ] `CGO_ENABLED=0 go test ./internal/store` passes (proves no cgo).
- [ ] `go.mod` lists `modernc.org/sqlite`.

## Log

- 2026-12-14: created by planner from v1 MVP decomposition (ARCHITECTURE.md: SQLite WAL + FTS5, pure-Go driver, no cgo).
- 2026-12-14: status backlog -> ready
- 2026-12-14: status ready -> in_progress
- 2026-12-14: dep 1 done; backlog -> ready -> in_progress; preparing builder dispatch
- 2026-12-14: builder reported DONE (5 tests, CGO_ENABLED=0 green, modernc.org/sqlite v1.64.0, 4 notes); reviewer dispatched
- 2026-12-14: reviewer CHANGES REQUESTED: 2 blockers (AFTER UPDATE trigger keeps stale old tokens; AFTER DELETE 'DELETE FROM memory_fts' fails silently on external-content table — both need the canonical 'delete'-command pattern) + 1 nit (no created_at/updated_at test); builder fix round 1/3 dispatched
- 2026-12-14: fix round 1/3 DONE: canonical 'delete'-command triggers + 4 new tests (update sync, delete sync, FTS integrity-check, UTC RFC3339 timestamps), 9/9 green + CGO_ENABLED=0 green; re-review dispatched (round 2/3)
- 2026-12-14: status in_progress -> review
- 2026-12-14: re-review round 2/3 APPROVED (0 findings; triggers canonical, 4 tests non-vacuous, no regressions)
- 2026-12-14: status review -> verify
- 2026-12-14: verifier dispatched
- 2026-12-14: verifier PASSED: 9/9 tests, CGO_ENABLED=0 green, race clean, dep confirmed
- 2026-12-14: status verify -> done
- 2026-12-14: committed 2a7bdb8 (2 review rounds: trigger fix); verify -> done

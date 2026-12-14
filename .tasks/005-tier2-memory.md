---
id: 5
title: Tier-2 memory store (SQLite WAL + FTS5)
status: backlog
deps: [1]
assignee:
created: 2026-12-14
updated: 2026-12-14
commit:
evidence:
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
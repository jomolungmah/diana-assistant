---
id: 7
title: Workspace-scoped file tools with traversal protection
status: done
deps: [1]
assignee:
created: 2026-12-14
updated: 2026-12-14
commit: d7f870f
evidence: verifier PASSED: 11 tests incl. symlink/parent-escape matrix, root normalization fix, race clean, stdlib-only, no deps
---

## Spec

Implement `internal/filetool`: filesystem access scoped to a workspace directory, per ARCHITECTURE.md ("files: read/write/list scoped to a workspace directory").

- `FS{Root string}`; `New(root string) *FS`.
- `Resolve(rel string) (string, error)`: reject absolute `rel` and any `rel` containing a `..` component that escapes `Root`; after joining and cleaning, verify the result is `Root` or under `Root` + separator; for existing paths also resolve symlinks (`filepath.EvalSymlinks`) and re-check containment.
- `ReadFile(rel string, maxBytes int64) ([]byte, error)`: missing file → error; size over `maxBytes` → error (caller passes the limit).
- `WriteFile(rel, content string) error`: `MkdirAll` missing parents; refuse if the target (including via symlink) resolves outside `Root`.
- `List(rel string) ([]Entry, error)`: `Entry{Name string, IsDir bool, Size int64}`, sorted by name; missing dir → error.

Files: `internal/filetool/fs.go`, `internal/filetool/fs_test.go`.

## Acceptance criteria

- [ ] `go test ./internal/filetool` passes.
- [ ] Tests cover: read/write/list happy paths inside the root; a `rel` containing `../` that escapes the root returns an error; an absolute `rel` returns an error; a symlink inside the root pointing outside makes `ReadFile`/`WriteFile` fail; `WriteFile` creates missing parent directories; `List` returns entries sorted by name with correct `IsDir`/`Size`; `List` on a missing directory errors.
- [ ] All tests use `t.TempDir` as the workspace root.

## Log

- 2026-12-14: created by planner from v1 MVP decomposition (ARCHITECTURE.md: workspace-scoped file tools).
- 2026-12-14: status backlog -> ready
- 2026-12-14: status ready -> in_progress
- 2026-12-14: dep 1 done; backlog -> ready -> in_progress; preparing builder dispatch
- 2026-12-14: builder reported DONE (10 tests + 6 subtests; notes: unified nearest-existing-ancestor Resolve, non-escaping .. accepted per spec); reviewer dispatched
- 2026-12-14: reviewer APPROVED (security walk-through clean; 2 nits). Lead orders fix round for nit 1: New() must Abs + best-effort EvalSymlinks the root (symlinked/relative workspace currently fails closed with confusing errors). Nit 2 (New('/') degeneracy) deferred as cosmetic. TOCTOU note consciously accepted: spec pins validate-then-operate, Go stdlib lacks openat-style primitives, fails closed
- 2026-12-14: builder fix round dispatched (root normalization)
- 2026-12-14: fix round DONE: normalizeRoot (Abs + best-effort EvalSymlinks, fallback) + TestNewSymlinkedRoot; all 11 tests green, lint clean; verifier dispatched
- 2026-12-14: status in_progress -> review
- 2026-12-14: reviewer APPROVED (security walk-through clean; 2 nits; nit 1 fixed in fix round, nit 2 deferred cosmetic; TOCTOU consciously accepted)
- 2026-12-14: status review -> verify
- 2026-12-14: verifier PASSED: 11 tests, race clean, scope + stdlib-only confirmed
- 2026-12-14: status verify -> done
- 2026-12-14: committed d7f870f (1 review round + nit fix round); verify -> done

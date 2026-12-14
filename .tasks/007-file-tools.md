---
id: 7
title: Workspace-scoped file tools with traversal protection
status: backlog
deps: [1]
assignee:
created: 2026-12-14
updated: 2026-12-14
commit:
evidence:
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
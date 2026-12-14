---
id: 4
title: Tier-1 memory store (curated markdown, char-capped)
status: done
deps: [1]
assignee:
created: 2026-12-14
updated: 2026-12-14
commit: 65fae49
evidence: verifier PASSED: 14/14 tests, race clean, cap checks before disk touch, atomic temp+rename, t.TempDir only, no deps
---

## Spec

Implement `internal/memory`: the tier-1 curated store from ARCHITECTURE.md — always-in-context markdown files, agent-managed.

- Two files in a directory: `profile.md` (user profile) and `memory.md` (agent notes). Missing files are treated as empty.
- Per-file cap of 4000 runes (exported const, overridable via an option). Writes that would exceed the cap are rejected with a descriptive error and the file is left byte-identical.
- Operations:
  - `Load() (Snapshot, error)` — `Snapshot{Profile, Notes string}`.
  - `Append(file FileID, text string) error`.
  - `Patch(file FileID, old, new string) error` — replace the first occurrence of `old`; error if `old` is not present.
  - `Remove(file FileID, text string) error`.
  - `Render() (string, error)` — snapshot rendered for system-prompt injection with section headers (e.g. `## User profile`, `## Agent notes`).
- All writes atomic: write temp file in the same directory, then `os.Rename`.
- `FileID` is a small enum-like type for the two files; unknown file → error.

Files: `internal/memory/store.go`, `internal/memory/store_test.go`.

## Acceptance criteria

- [ ] `go test ./internal/memory` passes.
- [ ] Tests cover: `Append` adds text to the correct file; `Patch` replaces exactly the first occurrence and errors when `old` is absent; `Remove` deletes the exact text; a write exceeding the cap is rejected and the file bytes are unchanged; `Load` with missing files returns an empty snapshot without error; `Render` output contains both section headers and both files' contents.
- [ ] All tests use `t.TempDir`; no writes outside it.

## Log

- 2026-12-14: created by planner from v1 MVP decomposition (ARCHITECTURE.md memory model: tier 1 char-capped markdown, add/patch/remove).
- 2026-12-14: status backlog -> ready
- 2026-12-14: status ready -> in_progress
- 2026-12-14: dep 1 done; backlog -> ready -> in_progress; preparing builder dispatch
- 2026-12-14: builder reported DONE (14 tests, race clean, 3 documented judgment calls); reviewer dispatched
- 2026-12-14: reviewer APPROVED (0 findings; 3 notes: verifier must run tests, Patch-empty-old edge accepted, per-instance concurrency out of scope); verifier dispatched
- 2026-12-14: status in_progress -> review
- 2026-12-14: reviewer APPROVED; verifier PASSED 14/14 tests + race clean
- 2026-12-14: status review -> verify
- 2026-12-14: verifier PASSED: byte-identical cap rejection, boundary + rune tests, atomic rename + cleanup paths, stdlib-only, scope clean
- 2026-12-14: status verify -> done
- 2026-12-14: committed 65fae49; verify -> done

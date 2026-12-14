---
id: 2
title: Config loading (XDG paths, env-only API key)
status: done
deps: [1]
assignee:
created: 2026-12-14
updated: 2026-12-14
commit: 84ad95a
evidence: verifier PASSED: 8 subtests + API-key-never-on-disk test, CGO_ENABLED=0 build, lint/gofmt clean, changeset scope confirmed
---

## Spec

Implement `internal/config`: load configuration from a single TOML file under XDG config, resolve the XDG data dir, and read the API key from the environment only.

Safety rule (AGENTS.md, quote verbatim): "Never read, modify, or commit .env files, credentials, or secrets." The API key is read from an env var into memory; it is never written to any file, never part of any serialized config, and tests must assert it never lands on disk.

- `Config` struct: `BaseURL` (default `https://api.openai.com/v1`), `Model` (default `gpt-4o-mini`), `Workspace` (default `<DataDir>/workspace`), `DataDir`, `ConfigPath`, `APIKey`.
- `Load() (Config, error)`:
  - Config file: `$XDG_CONFIG_HOME/diana/config.toml`, falling back to `$HOME/.config/diana/config.toml`. Missing file is fine → all defaults, no error. Parse with `BurntSushi/toml` (pure Go; the only non-stdlib dep in this task).
  - Data dir: `$XDG_DATA_HOME/diana`, falling back to `$HOME/.local/share/diana` (matches ARCHITECTURE.md). `Load` creates data dir and workspace dir via `os.MkdirAll` (0755).
  - API key: env var `DIANA_API_KEY` only (no fallback, never from the TOML file). Unset or empty → `Load` returns an error mentioning `DIANA_API_KEY`.
  - Validation: `BaseURL` must be an absolute http/https URL with a host; `Model` must be non-empty. Errors must name the offending field.
- No TOML marshalling of `Config` anywhere (so the key cannot be serialized by accident).

Files: `internal/config/config.go`, `internal/config/config_test.go`.

## Acceptance criteria

- [ ] `go test ./internal/config` passes.
- [ ] Table-driven tests cover: (a) no config file → defaults for BaseURL/Model/Workspace under DataDir; (b) `XDG_CONFIG_HOME` and `XDG_DATA_HOME` env overrides honored (use `t.Setenv`); (c) TOML file with `base_url`, `model`, `workspace` overrides parsed correctly; (d) `DIANA_API_KEY` set → `APIKey` populated; (e) `DIANA_API_KEY` unset → error mentioning `DIANA_API_KEY`; (f) malformed TOML → error; (g) `base_url` that is not http/https → error.
- [ ] A test asserts that after `Load`, no file under the config or data dirs contains the API key value.
- [ ] `CGO_ENABLED=0 go build ./...` exits 0 (BurntSushi/toml is pure Go).

## Log

- 2026-12-14: created by planner from v1 MVP decomposition (ARCHITECTURE.md: config single TOML under XDG, secrets via env vars only).
- 2026-12-14: status backlog -> ready
- 2026-12-14: status ready -> in_progress
- 2026-12-14: dep 1 done; backlog -> ready -> in_progress; builder dispatched
- 2026-12-14: builder reported DONE (4 ACs + lint/build/test evidenced, 2 spec notes, no deviations); reviewer dispatched
- 2026-12-14: status in_progress -> review
- 2026-12-14: reviewer APPROVED (0 blockers, 2 nits: tests assert constants not literals; dir mode unasserted)
- 2026-12-14: status review -> verify
- 2026-12-14: verifier dispatched
- 2026-12-14: status verify -> done
- 2026-12-14: verifier PASSED; committed 84ad95a; verify -> done

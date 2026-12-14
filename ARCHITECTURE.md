# Diana — architecture decisions

Diana is a small, fast personal assistant agent for a single user: an alternative to
Hermes Agent (Nous Research) that keeps the core idea — persistent memory about the
user and their affairs, plus tools to help — without the bloat (60+ tools, 20+
channels, plugin marketplace, desktop/cloud tiers).

Status: decisions recorded 2026-12-14. Greenfield implementation.

## Decisions

| # | Decision | Choice |
|---|----------|--------|
| 1 | Runtime | Go (single static binary, pure-Go deps preferred, no cgo) |
| 2 | Interface | CLI-first (chat REPL). Electron GUI later (React or lighter) — deferred |
| 3 | Memory | Two tiers: curated markdown (always in context) + SQLite FTS5 (searchable long-term) |
| 4 | Shell tool | Guarded: potentially-harmful command detection + confirmation for risky ops |
| 5 | Models | OpenAI-compatible chat completions; configurable base URL (remote gateway or local server) |

## Product shape

- Single-user by design: no auth, no tenancy, no isolation.
- One binary; channel adapters (CLI v1; Telegram etc. later) behind one interface.
- Agent loop: system prompt = persona + tier-1 memory snapshot + tool schemas;
  turn loop with tool calls, streaming responses.
- Proactivity (scheduler/reminders) and web search are follow-ups, not v1.

## Memory model

Tier 1 — curated, always injected (like Hermes MEMORY.md / USER.md):
- `profile.md` — user profile: identity, preferences, communication style (char-capped)
- `memory.md` — agent notes: environment facts, conventions, learned things (char-capped)
- Agent-managed via memory tool actions: add / patch / remove.
  Human-readable, editable, git-friendly.

Tier 2 — long-term, searchable:
- SQLite (WAL) + FTS5. Records: facts, contacts, affairs (people / projects /
  commitments), session summaries. Tools: memory_search, memory_write.
- Embeddings (sqlite-vec) deferred; FTS5 first, zero external services.

Data dir: `~/.local/share/diana/` (XDG). Config: single TOML file under XDG config;
secrets via env vars only, never in config files or git.

## Tools (v1 scope)

Small registry, exposed as function-calling tools:
- memory (add/patch/remove on tier 1), memory_search, memory_write (tier 2)
- files: read/write/list scoped to a workspace directory
- shell: guarded execution (see guardrails)

Explicit non-goals for v1: plugin marketplace (MCP client is the future extension
point), other channels, skills auto-generation, subagents, GUI, scheduler, web search.

## Shell guardrails

Three-tier command policy: allow / confirm / deny.
- Deny: dangerous patterns (rm -rf on broad paths, mkfs, dd to devices,
  shutdown/reboot, fork bombs, curl-pipe-to-shell, credential-file access, ...)
- Confirm: side-effecting or outside-workspace operations prompt the user in the
  CLI before running.
- Implement by parsing the command line (shellwords-style) and matching structured
  rules, not raw substring matching alone.

## Stack constraints

- Go stdlib first; minimal dependencies. Pure-Go exceptions (no cgo): BurntSushi/toml (config),
  modernc.org/sqlite (SQLite), Charm v2 stack (charm.land/bubbletea/v2 + lipgloss/v2, TUI).
- gofmt-clean; unit tests for every package with logic.
- Safety (AGENTS.md): never read, modify, or commit .env files, credentials, or secrets.

## Deferred (recorded, not scheduled)

- Electron GUI (React or lighter framework TBD)
- Telegram / other channel adapters
- Scheduler + reminders
- Web search tool
- MCP client integration
- Embedding-based recall (sqlite-vec)
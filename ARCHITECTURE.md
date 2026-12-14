# Diana — architecture decisions

Diana is a small, fast personal assistant agent for a single user: an alternative to
Hermes Agent (Nous Research) that keeps the core idea — persistent memory about the
user and their affairs, plus tools to help — without the bloat (60+ tools, 20+
channels, plugin marketplace, desktop/cloud tiers).

Status: decisions recorded 2026-12-14. Implementation tasks 001–018 complete: CLI + TUI, two-tier memory, guarded tools, web UI v1 (diana serve).

## Decisions

| # | Decision | Choice |
|---|----------|--------|
| 1 | Runtime | Go (single static binary, pure-Go deps preferred, no cgo) |
| 2 | Interface | CLI-first (chat REPL + line-REPL fallback). Web UI shipped (diana serve). Desktop GUI (Electron) — deferred |
| 3 | Memory | Two tiers: curated markdown (always in context) + SQLite FTS5 (searchable long-term) |
| 4 | Shell tool | Guarded: potentially-harmful command detection + confirmation for risky ops |
| 5 | Models | OpenAI-compatible chat completions; configurable base URL (remote gateway or local server) |

## Product shape

- Single-user by design: no auth, no tenancy, no isolation.
- One binary; channel adapters (CLI + web shipped; Telegram etc. later) behind one interface.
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
point), Telegram / other channel adapters, skills auto-generation, subagents,
desktop GUI (the web channel covers browser UI), scheduler, web search.

## Shell guardrails

Three-tier command policy: allow / confirm / deny.
- Deny: dangerous patterns (rm -rf on broad paths, mkfs, dd to devices,
  shutdown/reboot, fork bombs, curl-pipe-to-shell, credential-file access, ...)
- Confirm: side-effecting or outside-workspace operations prompt the user in the
  active channel before running (CLI/TUI prompt; web confirm card).
- Implement by parsing the command line (shellwords-style) and matching structured
  rules, not raw substring matching alone.

## Web channel (`diana serve`, tasks 016–018)

Browser UI over the same agent: stdlib HTTP server + SSE streaming, no SPA.
- Routes: GET / (embedded index + static htmx), GET /events (SSE), POST /chat,
  POST /confirm, GET /memory (read-only tier-1 browser).
- Wire format: SSE events connected / delta / done / error / confirm / tool /
  render. The render event carries STRUCTURED JSON blocks+spans — no HTML ever
  crosses the wire; the client rebuilds bubbles via createElement + textContent,
  so markup injection is structurally impossible. Render fires only when the
  reply is non-plain (skip rule keeps plain streams byte-identical).
- Security: the web confirm path reuses the CLI guard (shell.Guard.Decide) —
  same allow/confirm/deny policy; web confirm cards answer POST /confirm.
  Binds 127.0.0.1:8787 by default (the user's model endpoint occupies :8080);
  no auth — single-user by design — so a LAN bind also exposes memory contents
  via /memory.
- Known limits: no session persistence or replay; reloading mid-turn loses the
  transcript; the markdown renderer is a subset (tables, blockquotes, images
  and nested lists render literally).

## Stack constraints

- Go stdlib first; minimal dependencies. Pure-Go exceptions (no cgo): BurntSushi/toml (config),
  modernc.org/sqlite (SQLite), Charm v2 stack (charm.land/bubbletea/v2 + lipgloss/v2, TUI).
- Web UI: stdlib net/http + html/template + embed.FS; vendored htmx 1.9.12 (static JS, 0BSD) + SSE; no Node toolchain, no SPA framework.
- gofmt-clean; unit tests for every package with logic.
- Safety (AGENTS.md): never read, modify, or commit .env files, credentials, or secrets.

## Deferred (recorded, not scheduled)

- Electron GUI (React or lighter framework TBD)
- Telegram / other channel adapters
- Scheduler + reminders
- Web search tool
- MCP client integration
- Embedding-based recall (sqlite-vec)
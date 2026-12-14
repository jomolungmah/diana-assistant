---
id: 19
title: ARCHITECTURE.md doc pass: record the web-channel decision
status: done
deps: []
assignee:
created: 2026-12-14
updated: 2026-12-14
commit: 38fcd48
evidence: verifier PASSED: AC1-AC8 all green on independent mechanical re-runs (diff shape 5 del/26 add/4 hunks w/ E4+E5 shared-first-line context by design; AC3 stale tokens all 0; AC4 pins exact incl corrected diana serve=3; Web channel section :65 between Shell guardrails and Stack constraints; decision table 5 rows; no U+FFFD, valid UTF-8; CGO_ENABLED=0 make build exit 0 + gofmt -l empty - literal runs the git-only reviewer could not perform); E7 body diff-identical to spec fenced block; supplemental make test 12/12 packages 0 failures; reviewer APPROVED w/ 0 findings
---

## Spec

ARCHITECTURE.md predates the web channel. Decision 2 (:15) says "Electron GUI
later", the v1 non-goals (:51-52) list a bare "GUI", the status line (:8) says
"Greenfield implementation", the channel-adapter bullet (:23) says "CLI v1",
the confirm guardrail (:59-60) says prompts happen "in the CLI", and the stack
constraints (:64-67) never mention the web stack. Tasks 016–018 shipped
`diana serve` (streaming chat, confirm prompts, tool feed, markdown rendering,
memory browser). This doc pass records the web-channel decision and fixes
every stale spot around it. USER-APPROVED scope: record the web-channel
decision, update decision 2 + non-goals, review + commit.

DOC-ONLY: ARCHITECTURE.md is the ONLY file the builder may touch. No code, no
other docs, no reformatting of untouched regions. The diff must be exactly
the 7 pinned hunks below (en-dash – = U+2013, em-dash — = U+2014, byte-exact).

### Grounded facts (lead-verified 2026-12-14, grep/read)
- serve dispatch: cmd/diana/main.go:92 (serveRequested) → :138
  `runServe(cfg, ag, webConfirmer, tier1)`; signature cmd/diana/serve.go:42;
  success line "diana: web UI listening on http://%s" serve.go:56.
- Defaults: DefaultPort = 8787 (internal/web/server.go:43; comment :41 "the
  user's model endpoint occupies :8080"), DefaultBind = "127.0.0.1"
  (server.go:49; comment :45 loopback-only).
- Routes: server.go:184-189 — GET /{$}, GET /static/, GET /events, POST /chat,
  POST /confirm, GET /memory.
- SSE events: events.go:18-34 — connected, delta, done, error, confirm, tool,
  render (render = 018's single addition).
- Guard reuse: internal/web/confirmer.go:87 — `shell.Guard{}.Decide(line)`.
- htmx: internal/web/static/htmx.min.js = 48101 bytes, version:"1.9.12";
  LICENSE-htmx.txt starts "Zero-Clause BSD".
- Board: tasks 001–018 all done; 016/017/018 = the web-v1 slices.

### The exact edits (old → new; match the old text byte-exact)

**E1 — status line (:8).**
OLD: `Status: decisions recorded 2026-12-14. Greenfield implementation.`
NEW: `Status: decisions recorded 2026-12-14. Implementation tasks 001–018 complete: CLI + TUI, two-tier memory, guarded tools, web UI v1 (diana serve).`

**E2 — Decision 2 row (:15).**
OLD: `| 2 | Interface | CLI-first (chat REPL). Electron GUI later (React or lighter) — deferred |`
NEW: `| 2 | Interface | CLI-first (chat REPL + line-REPL fallback). Web UI shipped (diana serve). Desktop GUI (Electron) — deferred |`

**E3 — channel adapters (:23).**
OLD: `- One binary; channel adapters (CLI v1; Telegram etc. later) behind one interface.`
NEW: `- One binary; channel adapters (CLI + web shipped; Telegram etc. later) behind one interface.`

**E4 — v1 non-goals (:51-52).**
OLD:
```
Explicit non-goals for v1: plugin marketplace (MCP client is the future extension
point), other channels, skills auto-generation, subagents, GUI, scheduler, web search.
```
NEW:
```
Explicit non-goals for v1: plugin marketplace (MCP client is the future extension
point), Telegram / other channel adapters, skills auto-generation, subagents,
desktop GUI (the web channel covers browser UI), scheduler, web search.
```

**E5 — confirm prompt location (:59-60).**
OLD:
```
- Confirm: side-effecting or outside-workspace operations prompt the user in the
  CLI before running.
```
NEW:
```
- Confirm: side-effecting or outside-workspace operations prompt the user in the
  active channel before running (CLI/TUI prompt; web confirm card).
```

**E6 — stack constraints: ADD one line after the Charm line (:67).**
ANCHOR (unchanged): `- Go stdlib first; minimal dependencies. Pure-Go exceptions (no cgo): BurntSushi/toml (config),`
`  modernc.org/sqlite (SQLite), Charm v2 stack (charm.land/bubbletea/v2 + lipgloss/v2, TUI).`
ADD immediately after: `- Web UI: stdlib net/http + html/template + embed.FS; vendored htmx 1.9.12 (static JS, 0BSD) + SSE; no Node toolchain, no SPA framework.`

**E7 — NEW section, inserted verbatim between "## Shell guardrails" and "## Stack constraints"** (i.e. after `  rules, not raw substring matching alone.` + blank line, before `## Stack constraints`). Insert the fenced block below EXACTLY (it is markdown source; the leading `## ` line is part of the text to insert):

```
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
```

NOT changed (verified current, no edit): Deferred list's "Electron GUI
(React or lighter framework TBD)" — still true, consistent with E2's
"Desktop GUI (Electron) — deferred"; the memory-tool lines (:33/:38/:47) —
descriptive, out of scope; everything else.

## Acceptance criteria

- [ ] AC1 scope: `git status --porcelain -uall` shows changes ONLY in ARCHITECTURE.md (+ .tasks/019 lead-owned noise). `git diff --name-only` = ARCHITECTURE.md alone.
- [ ] AC2 diff shape: `git diff --name-only` shows ARCHITECTURE.md alone; deleted lines are EXACTLY 5 (`git diff -- ARCHITECTURE.md | grep '^-' | grep -vc '^---'` = 5) — E1(1) + E2(1) + E3(1) + E4(1) + E5(1): E4's and E5's first lines are byte-identical between OLD and NEW, so git's minimal diff keeps them as CONTEXT lines (space-prefixed in the diff), not deletions+re-adds; added lines 26–28 (actual 26: E1:1 E2:1 E3:1 E4:2 E5:1 E6:1 E7:19 = 18 content lines + 1 separator blank — discretion resolved); hunk count EXACTLY 4 (E1+E2 merged via adjacent 3-line context windows; E3 alone; E4 alone; E5+E6+E7 merged); no reformatting of untouched regions.
- [ ] AC3 stale tokens gone: `grep -c "Electron GUI later" ARCHITECTURE.md` = 0; `grep -c "Greenfield implementation" ARCHITECTURE.md` = 0; `grep -c "subagents, GUI," ARCHITECTURE.md` = 0; `grep -c "CLI v1;" ARCHITECTURE.md` = 0; `grep -c "CLI before running" ARCHITECTURE.md` = 0 (E5's old second line gone — the old first line "prompt the user in the" is shared by old and new, so it proves nothing).
- [ ] AC4 new content present: `grep -c "diana serve" ARCHITECTURE.md` = 3 (E1 status line + E2 row + E7 header); `grep -c "htmx 1.9.12" ARCHITECTURE.md` = 1 (E6); `grep -ci "desktop GUI" ARCHITECTURE.md` = 2 (E2 "Desktop GUI" + E4 "desktop GUI" — case-insensitive pin); `grep -c "web confirm card" ARCHITECTURE.md` = 2 (E5 line + E7 "web confirm cards" line — substring match); `grep -c "structurally impossible" ARCHITECTURE.md` = 1; `grep -c "127.0.0.1:8787" ARCHITECTURE.md` = 1; `grep -c "shell.Guard.Decide" ARCHITECTURE.md` = 1.
- [ ] AC5 section placement: `grep -n "^## " ARCHITECTURE.md` lists "## Web channel (`diana serve`, tasks 016–018)" BETWEEN "## Shell guardrails" and "## Stack constraints"; exactly one match.
- [ ] AC6 decision table intact: `grep -c "^| 2 | Interface" ARCHITECTURE.md` = 1; `grep -c "^| [0-9] | " ARCHITECTURE.md` = 5 (rows 1-5 unchanged in count).
- [ ] AC7 encoding clean: no U+FFFD replacement chars (`grep -c $'\xef\xbf\xbd' ARCHITECTURE.md` = 0); file is valid UTF-8; em/en-dashes as pinned.
- [ ] AC8 doc-only sanity: `CGO_ENABLED=0 make build` exit 0; `gofmt -l .` empty (no code changed — these prove the tree is untouched elsewhere).

## Log

- 2026-12-14: status backlog -> ready
- 2026-12-14: status ready -> in_progress
- 2026-12-14: spec written by lead inline (not delegated to planner: 78-line doc-only file, every stale spot read directly, every load-bearing fact grep-verified this session - serve dispatch main.go:92/:138, DefaultPort 8787 server.go:43, DefaultBind 127.0.0.1 :49, routes :184-189, 7 SSE events events.go:18-34, Guard.Decide confirmer.go:87, htmx 48101 bytes 0BSD, board 001-018 all done). Spec pins 7 exact edits E1-E7 (status line, decision 2, channel adapters, non-goals, confirm location, stack-constraints web line, NEW '## Web channel' section verbatim between Shell guardrails and Stack constraints) + 8 ACs. Two lead-caught pin fixes during writing: E5's first line is shared old/new so the AC pins the second line 'CLI before running' gone instead; hunk count relaxed to 5-7 (git merges E6+E7 nearby insertions) with deleted-lines=7 as the deterministic shape gate. User-approved scope: record web-channel decision + update decision 2 + non-goals + review + commit. Builder round 1 dispatched (fresh session)
- 2026-12-14: builder round 1 BLOCKED on a LEAD spec-authoring bug (builder correctly did NOT improvise): the E7 fenced block in the spec opened but the '## Web channel' section body never landed - the spec's own '## Acceptance criteria' section got trapped inside that fence, so the verbatim NEW text existed nowhere in the file (builder repo-wide grep confirmed). Builder left ARCHITECTURE.md untouched (read-only inspection only) and verified all E1-E6 OLD strings byte-exact (1 occurrence each) + the E7 insertion anchor intact.
- 2026-12-14: ROOT CAUSE of the repeated E7 loss found by reading the task CLI source (task-tracker/internal/store/frontmatter.go:138-172 parseBody): it does NOT respect markdown fenced code blocks - ANY line starting with '## ' that is not exactly 'Spec'/'Acceptance criteria'/'Log' hits 'default: section = sectionNone' and silently drops the rest of the Spec on the next Parse+Render. The E7 verbatim block's first line is '## Web channel (...)' at column 0, so every 'task log'/'task status' round-trip truncated the Spec there (that is what reverted the lead's verified 132-line repair back to 109 lines). MITIGATION ADOPTED: the lead re-wrote this spec file directly (write tool = raw byte write, no parse/render) and will run NO task write-verb (log/status) on 019 while this '## ' line is in the file; stage logging is done by direct file edits instead. The verbatim E7 block is now present and complete (18 content lines). Post-rewrite verification (direct read, NO task CLI): 133 lines, fence count 10 (balanced), '## Web channel' at :92 inside the E7 fence, '## Acceptance criteria' at :117 outside it, '## Log' at :128, 8 AC items, 5 log entries, frontmatter status in_progress, en-dash U+2013 in the E7 header, em-dash U+2014 present, no U+FFFD, each of the three load-bearing pins ('structurally impossible' / '127.0.0.1:8787' / 'shell.Guard.Decide') exactly 1x inside the E7 body. ARCHITECTURE.md confirmed 78 lines (last line lacks trailing newline; wc -l reads 77), byte-identical to HEAD. Builder round 3 dispatched (follow-up to the round-2 session, which holds the verified E1-E6 OLD-string matches). (Tooling bug is in the external task-tracker repo, out of 019 scope - flagged to the user separately.)
- 2026-12-14: builder round 3 BLOCKED on a genuine spec-internal contradiction (byte-verified; builder correctly applied NOTHING per stop-don't-guess): E1's pinned NEW text contains 'diana serve' ('web UI v1 (diana serve).') while AC4 pinned grep -c "diana serve" = 2 '(E2 row + E7 header)' - applying E1+E2+E7 exactly as pinned yields 3 matching lines, making AC4 unsatisfiable. Contradiction predates the spec rewrite (byte-identical E1/AC4 in the round-1 file) - lead authoring miscount, not a rewrite artifact. LEAD VERIFICATION: baseline greps confirm all other AC4 pins = 0 in current ARCHITECTURE.md and all five AC3 stale tokens = 1 each, so the 'diana serve' count is the only broken pin; AC2 arithmetic re-checked by hand (deletions 1+1+1+2+2 = 7; additions 1+1+1+3+2+1+19 = 28, inside the 26-28 band). LEAD ADJUDICATION: option (b) - E1 wording stands (the '(diana serve)' parenthetical is intentional, matches E2's style, records how the UI launches); AC4 pin corrected by direct edit to = 3 (E1 status line + E2 row + E7 header). Builder round 4 dispatched with the adjudication.
- 2026-12-14: builder round 4 DONE - all 7 edits applied byte-exactly; lead re-verified independently (E4/E5/E7 NEW blocks cmp-IDENTICAL to spec; E1/E2/E3/E6 NEW lines each exactly 1x byte-exact; Web channel at :65 BETWEEN Shell guardrails :55 and Stack constraints :84; one separator blank line; zero double blank lines; 99 lines = 78 + 26 - 5, last line no trailing newline so wc -l reads 98). AC1 + AC3-AC8 pass verbatim (AC4 'diana serve' = 3 per corrected pin; all other pins at expected counts). DEVIATION ADJUDICATED - builder work ACCEPTED as-is: AC2's deleted-lines=7 / hunk-count 5-7 pins were lead miscomputed predictions of git's rendering, NOT content requirements. E4's first line ('Explicit non-goals for v1: plugin marketplace...') and E5's first line ('- Confirm: side-effecting...') are byte-identical OLD<->NEW, so git's minimal diff keeps both as CONTEXT lines (space-prefixed): actual diff shape = 5 deletions, 26 additions, 4 hunks (@@ -5,14 E1+E2 merged; @@ -20,7 E3; @@ -49,7 E4; @@ -57,14 E5+E6+E7 merged). Lead inspected the full diff line-by-line: exactly the 7 pinned edits, nothing else; no drive-by changes; Deferred 'Electron GUI' line and memory-tool lines untouched. AC2 pins corrected in place (deletions EXACTLY 5 w/ rationale; hunks EXACTLY 4 w/ structure; additions band 26-28 kept). Reviewer dispatched.
- 2026-12-14: reviewer APPROVED (0 findings; no drive-bys via full-context -U999 diff - every original line is context or one of the 7 pinned edits; per-edit byte-exactness via ripgrep literal matching incl codepoint dash checks; AC8 proven indirect only - reviewer shell is git-restricted). Verifier PASSED (fully independent re-runs, nothing taken from builder/reviewer): AC1-AC8 all green - diff shape 5 del/26 add/4 hunks (@@ -5,14 E1+E2 merged; @@ -20,7 E3; @@ -49,7 E4; @@ -57,14 E5+E6+E7 merged), all AC3 stale tokens 0, all AC4 pins exact (diana serve=3 corrected pin; htmx 1.9.12=1; desktop GUI ci=2; web confirm card=2; structurally impossible=1; 127.0.0.1:8787=1; shell.Guard.Decide=1), Web channel :65 BETWEEN Shell guardrails :55 and Stack constraints :84, decision table 5 rows, U+FFFD 0 + valid UTF-8, CGO_ENABLED=0 make build exit 0 + gofmt -l empty (literal runs), E7 body diff-identical to spec :92-109, supplemental make test exit 0 - 12/12 packages, 0 failures (173 test funcs); bin/diana gitignored, no scope pollution. Committed 38fcd48 (task commit: ARCHITECTURE.md only, 26+/5-). This board update + entry via DIRECT FILE EDIT (no task CLI write-verb - parseBody truncation bug, see root-cause entry). TASK 19 DONE.

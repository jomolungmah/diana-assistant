---
id: 21
title: System prompt: memory usage guidance
status: done
deps: []
assignee:
created: 2026-12-14
updated: 2026-12-14
commit: 341aa1f
evidence: verifier PASSED: AC1-AC5 literal runs + full gates (12/12 pkgs, race x2 fresh uncached, CGO_ENABLED=0 build, lint clean, go.mod/go.sum byte-identical); independent three-way byte-exactness: spec fence == prompt.go const == test literal, all 1184 bytes sha256 a8801e5c04eb4b7ed50b709a7e09b63e458e104f33863ba9afc22e7b2861d1a6, cmp IDENTICAL x3, non-ASCII sweep = 7x U+2014 only, no trailing whitespace/CR; reviewer APPROVED (0 blocker/major; 2 spec-level nits)
---

## Spec

User report (b): the agent fumbles memory tool use. Verified root cause: BuildSystemPrompt (internal/agent/prompt.go:11-29, 29 lines) assembles persona + tier-1 snapshot + a BARE tool list (name + Description() only). There is ZERO memory guidance: nothing explains the two tiers, which tool writes where, or that tier-1 is already in context while tier-2 must be searched. For the small local model (Qwen4-35B-A3B) this is fatal: it sees five memory tools with one-line descriptions and the snapshot's "## User profile"/"## Agent notes" headers with no rules connecting them.

This task adds a static memory-usage guidance block to BuildSystemPrompt. It benefits ALL channels: the sole production caller is agent.go:106 (CLI, TUI and web all route through it — grep-verified this session: BuildSystemPrompt is referenced only at agent.go:106 + agent_test.go:89). Task 020 (memory browser) is INDEPENDENT — different packages, no deps between them.

Verified current-state facts (read this session; every guidance claim below is checked against these):

- prompt.go (29 lines): BuildSystemPrompt(persona, tier1Snapshot string, tools []Tool) string — TrimSpace(persona) → "\n\n## Memory\n\n" + TrimSpace(tier1Snapshot) → "\n\n## Available tools\n\n" + "(none)" when no tools, else one "- %s: %s" line per tool (name + Description). Imports: fmt, strings ONLY.
- agent.go:94-120: Run fetches the snapshot ONCE per Run (a.Snapshot(); :98-105, nil Snapshot → ""), builds the system prompt ONCE (:106), and sends it on EVERY iteration's request (:118 requestMessages(systemPrompt)). "Tier-1 is in context on every turn" is exactly true; a mid-turn tier-1 edit becomes visible on the NEXT turn (recorded — the guidance says "every turn", which is accurate).
- The five memory tools (internal/tools/memory.go — verified line by line this session):
  - memory_add (:123-168): appends text verbatim to a tier-1 file; file argument ∈ {"profile","memory"} (memoryFileID :98-107; "profile" → ProfileFile → "profile.md" = the USER PROFILE file, "memory" → NotesFile → "memory.md" = the AGENT NOTES file — internal/memory/store.go:28-29/:40-43/:48-57).
  - memory_patch (:174-224): replaces the FIRST occurrence of old with new; errors if old is absent.
  - memory_remove (:230-291): deletes the first occurrence; a missing text is a no-op, not an error.
  - memory_write (:360-409): inserts a tier-2 record; kind and title REQUIRED, body OPTIONAL ("May be empty" — schema :380/:383); returns the new id.
  - memory_search (:297-354): FTS5 search over the tier-2 store — the FTS5 table indexes title AND body (store.go schema :32); default limit 5 (:31); result line per match `id=%d kind=%s title=%q body=%q` with the body shown via excerpt() — flattened to one line, capped at 120 runes, "…" on truncation (:33-38/:109-118); "no matches" when zero (:346).
  - NO full-body read-back tool exists: RegisterAll registers exactly nine tools (:57-68) — the five memory tools + file_read/file_write/file_list/shell; there is no memory_get / get-by-id. "Search never shows a full body and no tool reads one back" is EXACTLY true — the guidance must not promise otherwise.
- Tier-2 is NOT in the system prompt: the Snapshot func is tier1.Render only (cmd/diana/main.go:133; Render emits "## User profile"/"## Agent notes" headers — internal/memory/store.go:182-196). "Tier 2 ... NOT in context" is exactly true.
- agent_test.go: TestBuildSystemPromptContainsPersonaSnapshotAndToolNames (:83-115) asserts via strings.Index ORDERING ONLY: persona before snapshot, snapshot before "## Available tools", tool names present after the tools heading. No test pins the "## Memory" heading or exact prompt bytes. The file is `package agent` (test code may reference unexported identifiers).
- cmd/diana/main.go:39: the persona const "You are Diana, a personal assistant. Be direct, concise and helpful." — UNCHANGED by this task (the persona stays; only prompt.go's assembly gains the guidance).

Pinned design:

1. Placement — INSIDE the "## Memory" section, after the heading, BEFORE the snapshot. The built prompt becomes:

   ```
   <persona>

   ## Memory

   <guidance text — item 2>

   ## User profile
   <profile.md contents>
   ## Agent notes
   <memory.md contents>

   ## Available tools

   - memory_add: <description>
   ...
   ```

   Justification: (a) instructions BEFORE data — a small model reads the rules before the content they govern; (b) it keeps ONE Memory section — no new "##" heading; Render's "## User profile"/"## Agent notes" headers stay exactly where they are; (c) the guidance's "shown in the sections below" reference points directly at the snapshot. REJECTED: guidance after the snapshot — it would separate the rules from the "## Memory" heading they explain and put data before rules (worse for a small model); REJECTED: a sibling "## Memory usage" heading — a second heading at the same level competes with Render's "##"-level sub-headers (the hierarchy already flattens there — a pre-existing shape quirk) and muddies it further.

2. EXACT guidance text (pinned — the builder writes this byte-exact as the const value; no leading/trailing whitespace or newlines; the section separators are the WriteString calls' job; the 3-space indent on the fenced lines below is a MARKDOWN LIST ARTIFACT — STRIP IT: the const value begins with `You keep two tiers of memory.` and ends with `...references, one-off decisions.`, with the blank lines between paragraphs as single `\n\n`):

   ```
   You keep two tiers of memory.

   Tier 1 — always in context. Two curated files, shown in the sections below on every turn:
   - "profile" (profile.md): durable facts about the user — identity, preferences, ongoing projects, important dates.
   - "memory" (memory.md): your own working notes — observations, decisions, follow-ups.
   Edit them with memory_add (append text), memory_patch (replace the first occurrence of old text) and memory_remove (delete it). Correct a fact with memory_patch or memory_remove instead of appending a correction. Tier-1 facts never need searching — they are already in context.

   Tier 2 — a long-term store, NOT in context. Records with a kind, a title and an optional body, saved with memory_write. Recall them with memory_search: it matches keywords in titles and bodies and returns one line per match — id, kind, title and a short excerpt of the body. Search never shows a full body and no tool reads one back, so put the key point in the title and keep bodies focused.

   Use tier 1 for durable facts about the user and your own working notes. Use tier 2 for specific details worth recalling later — contacts, dates, references, one-off decisions.
   ```

   Every claim verified against the facts above: the five tool names + their exact semantics; the file-argument values "profile"/"memory"; the profile.md/memory.md file names; "on every turn" (agent.go:98-106/:118); kind/title required + body optional (tools/memory.go:380/:383); FTS5 over title+body (store.go:32); one-line results with id/kind/title/excerpt (:350 + :109-118); no full-body read-back (RegisterAll :57-68); tier-2 absent from the prompt (main.go:133). The text promises NOTHING the code lacks (no auto-recall, no full-body read, no tier-2 context, no cross-turn freshness claims). Audience note for the builder: the text is deliberately direct and concrete for a small local model — do not paraphrase, shorten or "improve" it; the test pins an independent byte-exact copy.

3. Code change (prompt.go — the ONLY logic file): new unexported const `memoryGuidance` holding the item-2 text verbatim (its doc comment records: 021, the static-guidance rationale, the small-model audience, and that the claims were verified against internal/tools/memory.go + agent.go + internal/memory/store.go). In BuildSystemPrompt, after `b.WriteString("\n\n## Memory\n\n")`: write memoryGuidance, then `b.WriteString("\n\n")`, then the EXISTING `b.WriteString(strings.TrimSpace(tier1Snapshot))`. Signature UNCHANGED; the persona WriteString, the snapshot TrimSpace WriteString, and the entire Available-tools block byte-identical. The function's doc comment (:8-10) gains the guidance clause (sanctioned comment-only edit).

4. Tests (agent_test.go — PURE ADDITIONS): TestBuildSystemPromptMemoryGuidance — the test holds its OWN literal copy `wantGuidance` of the item-2 text (deliberately NOT referencing prompt.go's memoryGuidance const: a const-referencing assertion is tautological and would not catch text drift — the 018 exact-strings-in-tests discipline). Case 1 (snapshot "## User profile\nMagnus lives in Berlin.\n## Agent notes\nprefers tea.", tools = empty []Tool{} so the tool names appear ONLY via the guidance): assert strings.Contains(got, "## Memory\n\n"+wantGuidance) — adjacency + byte-exact text; strings.Index ordering: persona < guidance < snapshot text < "## Available tools"; each of the five tool names (memory_add, memory_patch, memory_remove, memory_write, memory_search) present (Contains); "profile.md", "memory.md", "NOT in context" present. Case 2 (empty snapshot ""): the guidance is STILL present (Contains "## Memory\n\n"+wantGuidance) and "## Available tools" still present. (The empty-snapshot newline quirk — pre-existing, agent.go:98 — is NOT pinned.) TestBuildSystemPromptContainsPersonaSnapshotAndToolNames: ZERO EDITS — verified still passing: its assertions are ordering-only (persona before snapshot; snapshot before tools), the guidance inserted between persona and snapshot violates none of them, and the guidance text contains neither "You are Diana." nor "User: Magnus." so no strings.Index collision.

5. Scope fence — `git status` shows changes in EXACTLY these 2 files: internal/agent/prompt.go (the memoryGuidance const block + the guidance WriteString lines + the doc-comment line) and internal/agent/agent_test.go (pure addition: wantGuidance + TestBuildSystemPromptMemoryGuidance). UNCHANGED (git-diff empty): cmd/diana/** (the persona const stays byte-identical), internal/agent/agent.go, internal/tools/**, internal/memory/**, internal/web/**, internal/store/**, go.mod, go.sum, ARCHITECTURE.md, every other file. 020 and 021 are independent — no deps between them.

6. Gates: `make build`; `make test` green — 12 packages (021 adds NO new package); `make lint` (gofmt -l . empty + go vet ./...); `go test -race ./internal/agent` green twice; `CGO_ENABLED=0 make build` exit 0; `go mod tidy` leaves no further changes; go.mod/go.sum byte-identical to HEAD.

7. Known limitations (recorded, honest — do NOT fix in this task): (1) the guidance is STATIC — no dynamic tier-2 count/summary in the prompt (a dynamic summary would need the Snapshot signature or a new prompt parameter — out of scope); (2) the guidance text is identical across CLI/TUI/web — by design (BuildSystemPrompt is shared); (3) Render's "## User profile"/"## Agent notes" headers sit at the same markdown level as "## Memory" — a pre-existing shape quirk, untouched; (4) a mid-turn tier-1 edit becomes visible on the NEXT turn (the snapshot is fetched per Run — agent.go:98-105); the guidance's "on every turn" wording is accurate.

## Acceptance criteria

- [ ] AC1 guidance exact + placement (`go test ./internal/agent`): TestBuildSystemPromptMemoryGuidance passes — the built prompt contains "## Memory\n\n"+wantGuidance BYTE-EXACT (wantGuidance is the test-local literal, independent of prompt.go's const); strings.Index ordering persona < guidance < snapshot text < "## Available tools"; all five tool names (memory_add, memory_patch, memory_remove, memory_write, memory_search) + "profile.md" + "memory.md" + "NOT in context" present; the empty-snapshot case still contains the guidance.
- [ ] AC2 existing shape test unchanged: TestBuildSystemPromptContainsPersonaSnapshotAndToolNames passes with ZERO edits (git diff on agent_test.go shows PURE ADDITIONS — the existing test body byte-identical); `go test ./internal/agent` fully green.
- [ ] AC3 assembly untouched: `grep -c "func BuildSystemPrompt(persona, tier1Snapshot string, tools \[\]Tool) string" internal/agent/prompt.go` = 1 (signature unchanged); prompt.go's diff touches ONLY the memoryGuidance const block, the guidance WriteString lines inside the Memory section, and the doc-comment line — the persona WriteString, the snapshot TrimSpace WriteString and the whole Available-tools block are byte-identical (git diff hunks confirm); `grep -c "memoryGuidance" internal/agent/prompt.go` = 2 or 3 (const definition + exactly ONE use inside BuildSystemPrompt; the doc comment MAY mention the name — what is pinned is exactly one USE, not the raw count).
- [ ] AC4 scope: `git status --porcelain -uall` shows changes ONLY in internal/agent/prompt.go + internal/agent/agent_test.go (+ .tasks/ lead-owned noise); `git diff --exit-code cmd/diana/main.go internal/agent/agent.go internal/tools internal/memory` empty; persona const byte-identical: `grep -c "You are Diana, a personal assistant. Be direct, concise and helpful." cmd/diana/main.go` = 1.
- [ ] AC5 repo gates: `make build`; `make test` green (12 packages — no new package); `make lint` green (gofmt -l . empty + go vet ./...); `go test -race ./internal/agent` green twice; `CGO_ENABLED=0 make build` exit 0; `go mod tidy` leaves no further changes; go.mod/go.sum byte-identical to HEAD.

## Log

- 2026-12-14: created by planner from user report (agent fumbles memory tool use: BuildSystemPrompt carries ZERO memory guidance — no tier-1 vs tier-2 rules for the small local model). Spec pins the exact guidance text (every claim verified against internal/tools/memory.go + agent.go + internal/memory/store.go + main.go), placement inside the "## Memory" section before the snapshot, and a byte-exact test with an independent literal copy. Independent of 020 (different packages).
- 2026-12-14: status backlog -> ready
- 2026-12-14: status ready -> in_progress
- 2026-12-14: status in_progress -> review
- 2026-12-14: status review -> verify
- 2026-12-14: status verify -> done
- 2026-12-14: pipeline close: builder DONE (2 files, +81/-2, zero deviations; guidance text extracted programmatically from spec fence, not retyped). reviewer APPROVED (byte-exactness three-way zero drift: U+2014-only non-ASCII, ASCII quotes, exact \n\n paragraph structure, correct bounds; non-vacuity confirmed — independent literal catches paraphrase/misplacement/separator bugs, []Tool{} forces guidance-only content; claim-accuracy sweep: all 7 riskiest claims SUPPORTED vs code; deleted-line audit: only the 2 sanctioned doc-comment replacements). verifier PASSED (AC1-AC5 literal; independent sha256 three-way 1184 bytes identical; gates green with fresh race runs; watch-items: guidance/snapshot separator present at prompt.go:36, gofmt clean, both prompt tests coexist PASS). NIT recorded for any FUTURE prompt-text revision: guidance line 'Search never shows a full body' is mechanism-true (no read-back path exists) but for bodies <=120 runes the excerpt passes through untruncated — string is byte-pinned, untouched in 021. Committed 341aa1f. TASK 21 DONE.

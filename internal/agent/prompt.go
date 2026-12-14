package agent

import (
	"fmt"
	"strings"
)

// memoryGuidance is the static memory-usage guidance block (task 021),
// written into the "## Memory" section of every system prompt. It is
// static by design: the same rules serve the CLI, TUI and web channels
// on every Run, with no dynamic tier-2 summary. The wording targets the
// small local model that runs Diana: direct, concrete rules, no hedging.
// Every claim was verified against internal/tools/memory.go,
// internal/agent/agent.go and internal/memory/store.go.
const memoryGuidance = `You keep two tiers of memory.

Tier 1 — always in context. Two curated files, shown in the sections below on every turn:
- "profile" (profile.md): durable facts about the user — identity, preferences, ongoing projects, important dates.
- "memory" (memory.md): your own working notes — observations, decisions, follow-ups.
Edit them with memory_add (append text), memory_patch (replace the first occurrence of old text) and memory_remove (delete it). Correct a fact with memory_patch or memory_remove instead of appending a correction. Tier-1 facts never need searching — they are already in context.

Tier 2 — a long-term store, NOT in context. Records with a kind, a title and an optional body, saved with memory_write. Recall them with memory_search: it matches keywords in titles and bodies and returns one line per match — id, kind, title and a short excerpt of the body. Search never shows a full body and no tool reads one back, so put the key point in the title and keep bodies focused.

Use tier 1 for durable facts about the user and your own working notes. Use tier 2 for specific details worth recalling later — contacts, dates, references, one-off decisions.`

// BuildSystemPrompt assembles the agent's system prompt: the persona
// text, then the static memory-usage guidance, then the tier-1 memory
// snapshot, then an available-tools section listing every registered
// tool name (with its description).
func BuildSystemPrompt(persona, tier1Snapshot string, tools []Tool) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(persona))

	b.WriteString("\n\n## Memory\n\n")
	b.WriteString(memoryGuidance)
	b.WriteString("\n\n")
	b.WriteString(strings.TrimSpace(tier1Snapshot))

	b.WriteString("\n\n## Available tools\n\n")
	if len(tools) == 0 {
		b.WriteString("(none)")
	}
	for i, t := range tools {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "- %s: %s", t.Name(), t.Description())
	}
	return b.String()
}

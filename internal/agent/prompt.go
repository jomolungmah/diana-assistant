package agent

import (
	"fmt"
	"strings"
)

// BuildSystemPrompt assembles the agent's system prompt: the persona
// text, then the tier-1 memory snapshot, then an available-tools section
// listing every registered tool name (with its description).
func BuildSystemPrompt(persona, tier1Snapshot string, tools []Tool) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(persona))

	b.WriteString("\n\n## Memory\n\n")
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

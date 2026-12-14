package cli

import (
	"fmt"
	"strings"

	"diana/internal/agent"
)

// memoryToolNames are the five memory tools (internal/tools
// NewMemoryTools order). The five-name filter is deliberately
// duplicated per channel: internal/agent cannot filter (internal/tools
// imports internal/agent, so an agent-side filter would be a cycle),
// the agent hook is generic, and each channel's filter is then
// unit-testable in its own package.
var memoryToolNames = map[string]bool{
	"memory_add":    true,
	"memory_patch":  true,
	"memory_remove": true,
	"memory_search": true,
	"memory_write":  true,
}

// isMemoryToolName reports whether name is one of the five memory
// tools. The filter is on the CALLED name, not registration: a call to
// an unregistered memory tool still gets an info line.
func isMemoryToolName(name string) bool {
	return memoryToolNames[name]
}

// formatToolUseInfo renders the info-line text for one memory tool
// dispatch: "<name> → <result>", with the result collapsed to its
// FIRST line (memory_search results are multi-line; the full result
// still goes to the model — the info line is a pointer). An empty
// result with no error renders as "ok"; failures render Result
// verbatim.
func formatToolUseInfo(ev agent.ToolUseEvent) string {
	result := ev.Result
	if i := strings.IndexByte(result, '\n'); i >= 0 {
		result = result[:i]
	}
	if result == "" && ev.Err == nil {
		result = "ok"
	}
	return ev.Name + " → " + result
}

// ToolUse renders one agent tool dispatch event as a "[memory] ..."
// info line. Its shape fits agent.OnToolUse directly; the REPL runs
// agent.Run on its own goroutine, so no bridge is needed: the line is
// written straight to the REPL's writer.
//
// Non-memory tools stay silent. If the output currently ends
// mid-line, a leading newline closes it first; when nothing was
// streamed since the last newline there is no leading newline (the
// common tool-call-without-narration case must not produce a blank
// line).
func (r *REPL) ToolUse(ev agent.ToolUseEvent) {
	if !isMemoryToolName(ev.Name) {
		return
	}
	if r.midLine {
		fmt.Fprint(r.out, "\n")
		r.midLine = false
	}
	fmt.Fprintf(r.out, "[memory] %s\n", formatToolUseInfo(ev))
}

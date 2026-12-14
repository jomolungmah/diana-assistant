package tui

import (
	"strings"
	"sync"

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

// ToolUseBridge bridges agent tool dispatch events to the TUI program,
// the Confirmer precedent: it is created in cmd/diana, bound by Run
// (unexported, like Confirmer.bind), and its Handle is safe to call
// from the agent goroutine.
type ToolUseBridge struct {
	mu   sync.Mutex
	prog program
}

// NewToolUseBridge returns an unbound ToolUseBridge. Bind it (via Run)
// before the agent runs.
func NewToolUseBridge() *ToolUseBridge {
	return &ToolUseBridge{}
}

// bind sets the program reference. Run calls it once, before the
// program starts.
func (b *ToolUseBridge) bind(prog program) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.prog = prog
}

// Handle delivers one tool dispatch event to the bound program as a
// toolUseMsg. It is safe to call from any goroutine; an unbound bridge
// is a silent no-op (production always binds before the agent runs).
func (b *ToolUseBridge) Handle(ev agent.ToolUseEvent) {
	b.mu.Lock()
	prog := b.prog
	b.mu.Unlock()
	if prog == nil {
		return
	}
	prog.Send(toolUseMsg{ev: ev})
}

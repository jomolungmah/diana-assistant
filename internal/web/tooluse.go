package web

import (
	"strings"

	"diana/internal/agent"
)

// formatToolUseInfo renders the display line for one tool dispatch:
// "<name> → <result>", with the result collapsed to its FIRST line
// (multi-line results like memory_search output still go to the model
// in full — the feed line is a pointer). An empty result with no
// error renders as "ok"; failures render Result verbatim ("unknown
// tool <name>" / "tool <name> failed: <err>" — the agent renders
// those itself, so failure information is self-evident in the text).
//
// This is the third copy of the 015 format core (internal/tui and
// internal/cli carry identical copies): the core is deliberately
// duplicated per channel, because internal/agent cannot filter (an
// agent-side filter would be a cycle with internal/tools). Unlike
// those two copies, the web feed carries NO five-name memory filter:
// the feed shows ALL tools — the 015 follow-up this channel fulfils.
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

// ToolUse broadcasts one agent tool dispatch event as a tool frame.
// Its shape fits agent.OnToolUse directly; runServe assigns it as the
// hook (ag.OnToolUse = srv.ToolUse). The asymmetry with the TUI/REPL
// branches (which assign OnToolUse in cmd/diana) is deliberate: the
// web handler needs the server's unexported hub, so it can only be a
// Server method value, and runServe is the only place holding both
// the agent and the server.
//
// FIFO ordering is by construction: OnToolUse fires inline on the
// agent's Run goroutine (tool dispatch is serial within a turn) and
// this handler broadcasts inline — no extra goroutine, no queue: a
// single producer goroutine plus the hub mutex plus FIFO channels.
// Tool frames therefore arrive in dispatch order, interleaved with
// delta/done/error on the same subscriber channels. The hub's
// drop-on-full semantics apply unchanged: a slow client may drop
// tool frames; the turn NEVER blocks on the feed (recorded, not
// solved).
func (s *Server) ToolUse(ev agent.ToolUseEvent) {
	s.hub.broadcast(toolFrame(formatToolUseInfo(ev)))
}

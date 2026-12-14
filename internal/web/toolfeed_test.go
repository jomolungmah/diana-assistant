package web

import (
	"errors"
	"testing"
	"time"

	"diana/internal/agent"
)

// TestFormatToolUseInfo pins the third copy of the 015 format core:
// "<name> → <result>" with the result collapsed to its FIRST line,
// empty+nil rendering "ok", and failures rendering Result verbatim
// (the agent renders "unknown tool <name>" / "tool <name> failed:
// <err>" itself, so failure information is self-evident in the text).
func TestFormatToolUseInfo(t *testing.T) {
	tests := []struct {
		name string
		ev   agent.ToolUseEvent
		want string
	}{
		{
			name: "multiline result collapses to its first line",
			ev:   agent.ToolUseEvent{Name: "shell", Result: "line1\nline2"},
			want: "shell → line1",
		},
		{
			name: "empty result with no error renders ok",
			ev:   agent.ToolUseEvent{Name: "memory_add"},
			want: "memory_add → ok",
		},
		{
			name: "failure renders Result verbatim",
			ev:   agent.ToolUseEvent{Name: "shell", Result: "tool shell failed: boom", Err: errors.New("boom")},
			want: "shell → tool shell failed: boom",
		},
		{
			name: "unknown tool renders the agent's text verbatim",
			ev:   agent.ToolUseEvent{Name: "nope", Result: "unknown tool nope", Err: errors.New("tool not found")},
			want: "nope → unknown tool nope",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatToolUseInfo(tt.ev); got != tt.want {
				t.Errorf("formatToolUseInfo(%+v) = %q, want %q", tt.ev, got, tt.want)
			}
		})
	}
}

// TestServerToolUseBroadcastsAllTools pins the tool-feed wiring:
// Server.ToolUse broadcasts one tool frame per event — for a memory
// tool event AND a non-memory event alike. NO five-name filter
// (contrast: the tui/cli channels filter to five; the web feed shows
// ALL tools — the 015 follow-up this fulfils). The frame data is the
// server-rendered line, in the exact pinned frame format.
func TestServerToolUseBroadcastsAllTools(t *testing.T) {
	srv := New(newTestAgent(&stubModel{}), 0, "")
	sub := srv.hub.subscribe()
	defer srv.hub.unsubscribe(sub)

	tests := []struct {
		name string
		ev   agent.ToolUseEvent
		want string // the exact data payload
	}{
		{
			name: "memory tool event",
			ev:   agent.ToolUseEvent{Name: "memory_add", Result: "ok: appended to profile.md"},
			want: `{"text":"memory_add → ok: appended to profile.md"}`,
		},
		{
			name: "non-memory tool event (no filter)",
			ev:   agent.ToolUseEvent{Name: "file_read", Result: "file contents"},
			want: `{"text":"file_read → file contents"}`,
		},
	}
	for _, tt := range tests {
		srv.ToolUse(tt.ev)
		select {
		case frame := <-sub.ch:
			wantFrame := "event: tool\ndata: " + tt.want + "\n\n"
			if string(frame) != wantFrame {
				t.Errorf("%s: tool frame = %q,\n want %q", tt.name, frame, wantFrame)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: no tool frame arrived within 2s", tt.name)
		}
	}
}

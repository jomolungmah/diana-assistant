package agent

import (
	"context"
	"errors"
	"testing"

	"diana/internal/model"
)

// The nil-hook no-op needs no test here: every existing test in
// agent_test.go runs Run with OnToolUse unset. These tests pin the
// event contract for the set hook (task 015).

// TestToolUseHookFiresOnceOnSuccess: a successful dispatch fires
// OnToolUse once with Name = the called name, Result = the tool's
// output, Err nil.
func TestToolUseHookFiresOnceOnSuccess(t *testing.T) {
	tool := &fakeTool{name: "echo", result: "pong"}
	fm := &fakeModel{responses: []fakeResponse{
		{toolCalls: []model.ToolCall{toolCall("c1", "echo", `{}`)}},
		{chunks: []string{"done"}},
	}}
	ag := newTestAgent(fm, tool)

	var events []ToolUseEvent
	ag.OnToolUse = func(ev ToolUseEvent) { events = append(events, ev) }

	if _, err := ag.Run(context.Background(), "go", nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("OnToolUse fired %d times, want exactly 1", len(events))
	}
	ev := events[0]
	if ev.Name != "echo" {
		t.Errorf("event Name = %q, want %q", ev.Name, "echo")
	}
	if ev.Result != "pong" {
		t.Errorf("event Result = %q, want the tool output %q", ev.Result, "pong")
	}
	if ev.Err != nil {
		t.Errorf("event Err = %v, want nil on success", ev.Err)
	}
}

// TestToolUseHookUnknownTool: a call to an unregistered name fires with
// Result exactly "unknown tool <name>" and a non-nil Err.
func TestToolUseHookUnknownTool(t *testing.T) {
	fm := &fakeModel{responses: []fakeResponse{
		{toolCalls: []model.ToolCall{toolCall("c1", "no_such_tool", `{}`)}},
		{chunks: []string{"recovered"}},
	}}
	ag := newTestAgent(fm)

	var events []ToolUseEvent
	ag.OnToolUse = func(ev ToolUseEvent) { events = append(events, ev) }

	if _, err := ag.Run(context.Background(), "go", nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("OnToolUse fired %d times, want exactly 1", len(events))
	}
	ev := events[0]
	if ev.Name != "no_such_tool" {
		t.Errorf("event Name = %q, want %q", ev.Name, "no_such_tool")
	}
	if want := "unknown tool no_such_tool"; ev.Result != want {
		t.Errorf("event Result = %q, want exactly %q", ev.Result, want)
	}
	if ev.Err == nil {
		t.Error("event Err = nil, want non-nil for an unknown tool")
	}
}

// TestToolUseHookToolError: a failing tool fires with Result exactly
// "tool <name> failed: <err>" and Err = the tool's error.
func TestToolUseHookToolError(t *testing.T) {
	boom := errors.New("disk on fire")
	tool := &fakeTool{name: "echo", err: boom}
	fm := &fakeModel{responses: []fakeResponse{
		{toolCalls: []model.ToolCall{toolCall("c1", "echo", `{}`)}},
		{chunks: []string{"handled"}},
	}}
	ag := newTestAgent(fm, tool)

	var events []ToolUseEvent
	ag.OnToolUse = func(ev ToolUseEvent) { events = append(events, ev) }

	if _, err := ag.Run(context.Background(), "go", nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("OnToolUse fired %d times, want exactly 1", len(events))
	}
	ev := events[0]
	if want := "tool echo failed: disk on fire"; ev.Result != want {
		t.Errorf("event Result = %q, want exactly %q", ev.Result, want)
	}
	if ev.Err != boom {
		t.Errorf("event Err = %v, want the tool's error %v", ev.Err, boom)
	}
}

// TestToolUseHookFiresInCallOrder: two tool calls in one turn fire
// OnToolUse in call order.
func TestToolUseHookFiresInCallOrder(t *testing.T) {
	alpha := &fakeTool{name: "alpha", result: "a-out"}
	beta := &fakeTool{name: "beta", result: "b-out"}
	fm := &fakeModel{responses: []fakeResponse{
		{toolCalls: []model.ToolCall{toolCall("c1", "alpha", `{}`), toolCall("c2", "beta", `{}`)}},
		{chunks: []string{"done"}},
	}}
	ag := newTestAgent(fm, alpha, beta)

	var names []string
	ag.OnToolUse = func(ev ToolUseEvent) { names = append(names, ev.Name) }

	if _, err := ag.Run(context.Background(), "go", nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(names) != 2 || names[0] != "alpha" || names[1] != "beta" {
		t.Errorf("event names = %v, want [alpha beta] (call order)", names)
	}
}

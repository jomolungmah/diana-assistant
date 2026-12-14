package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"diana/internal/agent"
	"diana/internal/model"
)

// fakeModel/fakeResponse/newTestAgent live in repl_test.go (same
// package); the helpers below use distinct names per the task 015 spec.

// stubTool is a scripted agent.Tool returning a canned result, standing
// in for the memory tools in the info-line tests.
type stubTool struct {
	name   string
	result string
	err    error
}

func (s *stubTool) Name() string            { return s.name }
func (s *stubTool) Description() string     { return "stub " + s.name }
func (s *stubTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (s *stubTool) Run(_ context.Context, _ json.RawMessage) (string, error) {
	return s.result, s.err
}

// memoryToolCall builds one scripted call of a memory tool with empty
// JSON args.
func memoryToolCall(id, name string) model.ToolCall {
	return model.ToolCall{ID: id, Function: model.ToolCallFunction{Name: name, Arguments: `{}`}}
}

// runREPL wires fake + tools into an Agent, the REPL over out, and the
// agent hook to repl.ToolUse exactly as cmd/diana wires the CLI branch.
func runREPL(t *testing.T, fake *fakeModel, out *bytes.Buffer, tools ...agent.Tool) {
	t.Helper()
	ag := newTestAgent(fake, tools...)
	repl := NewREPL(NewLines(strings.NewReader("go\n")), out, ag)
	ag.OnToolUse = repl.ToolUse
	if err := repl.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// TestToolUseInfoLineAfterNarration: "checking " streamed, then a
// memory_add call, then "done" — the exact output pins the leading
// newline (the narration ends mid-line) and the info-line format.
func TestToolUseInfoLineAfterNarration(t *testing.T) {
	mem := &stubTool{name: "memory_add", result: "ok: appended to profile.md"}
	fake := &fakeModel{responses: []fakeResponse{
		{chunks: []string{"checking "}, toolCalls: []model.ToolCall{memoryToolCall("c1", "memory_add")}},
		{chunks: []string{"done"}},
	}}
	var out bytes.Buffer
	runREPL(t, fake, &out, mem)

	want := "checking \n[memory] memory_add → ok: appended to profile.md\ndone\n"
	if got := out.String(); got != want {
		t.Errorf("output = %q,\nwant %q", got, want)
	}
}

// TestToolUseInfoLineWithoutNarration: no content streamed before the
// call — no leading newline (the common tool-call-without-narration
// case must not produce a blank line).
func TestToolUseInfoLineWithoutNarration(t *testing.T) {
	mem := &stubTool{name: "memory_add", result: "ok: appended to profile.md"}
	fake := &fakeModel{responses: []fakeResponse{
		{toolCalls: []model.ToolCall{memoryToolCall("c1", "memory_add")}},
		{chunks: []string{"done"}},
	}}
	var out bytes.Buffer
	runREPL(t, fake, &out, mem)

	want := "[memory] memory_add → ok: appended to profile.md\ndone\n"
	if got := out.String(); got != want {
		t.Errorf("output = %q,\nwant %q", got, want)
	}
}

// TestToolUseInfoLineRendersFailure: a failing memory tool renders the
// dispatchTool failure string verbatim on the info line.
func TestToolUseInfoLineRendersFailure(t *testing.T) {
	boom := errors.New("disk on fire")
	mem := &stubTool{name: "memory_add", err: boom}
	fake := &fakeModel{responses: []fakeResponse{
		{toolCalls: []model.ToolCall{memoryToolCall("c1", "memory_add")}},
		{chunks: []string{"done"}},
	}}
	var out bytes.Buffer
	runREPL(t, fake, &out, mem)

	want := "[memory] memory_add → tool memory_add failed: disk on fire\ndone\n"
	if got := out.String(); got != want {
		t.Errorf("output = %q,\nwant %q", got, want)
	}
}

// TestToolUseIgnoresNonMemory: a file_read call produces no "[memory]"
// anywhere in the output (negative AC); file/shell tools stay silent.
func TestToolUseIgnoresNonMemory(t *testing.T) {
	fake := &fakeModel{responses: []fakeResponse{
		{toolCalls: []model.ToolCall{memoryToolCall("c1", "file_read")}},
		{chunks: []string{"done"}},
	}}
	var out bytes.Buffer
	runREPL(t, fake, &out)

	got := out.String()
	if strings.Contains(got, "[memory]") {
		t.Errorf("output contains a memory info line for a file_read call:\n%s", got)
	}
	if want := "done\n"; got != want {
		t.Errorf("output = %q,\nwant %q", got, want)
	}
}

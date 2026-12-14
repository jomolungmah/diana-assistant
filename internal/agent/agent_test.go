package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"diana/internal/model"
)

// fakeResponse is one scripted model turn: content deltas streamed in
// order, then (like internal/model.Stream) each completed tool call
// emitted as one Delta at stream end.
type fakeResponse struct {
	chunks    []string
	toolCalls []model.ToolCall
	err       error
}

// fakeModel is a scripted Model: it serves responses in order, one per
// Stream call, and records every request it receives.
type fakeModel struct {
	responses   []fakeResponse
	requests    []model.ChatRequest
	streamCalls int
}

func (f *fakeModel) Stream(_ context.Context, req model.ChatRequest, onDelta func(model.Delta) error) error {
	f.requests = append(f.requests, req)
	if f.streamCalls >= len(f.responses) {
		return errors.New("fakeModel: unexpected extra Stream call")
	}
	resp := f.responses[f.streamCalls]
	f.streamCalls++
	for _, chunk := range resp.chunks {
		if err := onDelta(model.Delta{Content: chunk}); err != nil {
			return err
		}
	}
	if len(resp.toolCalls) > 0 {
		if err := onDelta(model.Delta{ToolCalls: resp.toolCalls}); err != nil {
			return err
		}
	}
	return resp.err
}

// fakeTool is a scripted Tool that records its calls and parsed args.
type fakeTool struct {
	name     string
	result   string
	err      error
	calls    int
	lastArgs json.RawMessage
}

func (f *fakeTool) Name() string            { return f.name }
func (f *fakeTool) Description() string     { return "test tool " + f.name }
func (f *fakeTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (f *fakeTool) Run(_ context.Context, args json.RawMessage) (string, error) {
	f.calls++
	f.lastArgs = args
	return f.result, f.err
}

func toolCall(id, name, args string) model.ToolCall {
	return model.ToolCall{ID: id, Function: model.ToolCallFunction{Name: name, Arguments: args}}
}

// newTestAgent wires an Agent over the given tools with a fixed persona
// and model name.
func newTestAgent(m Model, tools ...Tool) *Agent {
	reg := NewRegistry()
	for _, t := range tools {
		reg.Register(t)
	}
	return &Agent{Model: m, Registry: reg, Persona: "You are Diana, a personal assistant.", ModelName: "test-model"}
}

func TestBuildSystemPromptContainsPersonaSnapshotAndToolNames(t *testing.T) {
	tools := []Tool{
		&fakeTool{name: "echo"},
		&fakeTool{name: "get_weather"},
		&fakeTool{name: "list_files"},
	}
	got := BuildSystemPrompt("You are Diana.", "User: Magnus.", tools)

	personaIdx := strings.Index(got, "You are Diana.")
	snapshotIdx := strings.Index(got, "User: Magnus.")
	if personaIdx < 0 {
		t.Fatalf("persona text missing from prompt:\n%s", got)
	}
	if snapshotIdx < 0 {
		t.Fatalf("tier-1 snapshot text missing from prompt:\n%s", got)
	}
	if personaIdx > snapshotIdx {
		t.Errorf("persona section must precede the snapshot section:\n%s", got)
	}
	toolsIdx := strings.Index(got, "## Available tools")
	if toolsIdx < 0 {
		t.Fatalf("available-tools section missing from prompt:\n%s", got)
	}
	if snapshotIdx > toolsIdx {
		t.Errorf("snapshot section must precede the tools section:\n%s", got)
	}
	for _, name := range []string{"echo", "get_weather", "list_files"} {
		idx := strings.Index(got[toolsIdx:], name)
		if idx < 0 {
			t.Errorf("tool name %q missing from tools section:\n%s", name, got)
		}
	}
}

func TestBuildSystemPromptMemoryGuidance(t *testing.T) {
	// wantGuidance is the test's OWN literal copy of the pinned guidance
	// text (task 021), deliberately NOT a reference to prompt.go's
	// memoryGuidance const: a const-referencing assertion is tautological
	// and would not catch text drift (the 018 exact-strings-in-tests
	// discipline).
	wantGuidance := `You keep two tiers of memory.

Tier 1 — always in context. Two curated files, shown in the sections below on every turn:
- "profile" (profile.md): durable facts about the user — identity, preferences, ongoing projects, important dates.
- "memory" (memory.md): your own working notes — observations, decisions, follow-ups.
Edit them with memory_add (append text), memory_patch (replace the first occurrence of old text) and memory_remove (delete it). Correct a fact with memory_patch or memory_remove instead of appending a correction. Tier-1 facts never need searching — they are already in context.

Tier 2 — a long-term store, NOT in context. Records with a kind, a title and an optional body, saved with memory_write. Recall them with memory_search: it matches keywords in titles and bodies and returns one line per match — id, kind, title and a short excerpt of the body. Search never shows a full body and no tool reads one back, so put the key point in the title and keep bodies focused.

Use tier 1 for durable facts about the user and your own working notes. Use tier 2 for specific details worth recalling later — contacts, dates, references, one-off decisions.`

	// Case 1: full snapshot, no registered tools - the five memory tool
	// names appear ONLY via the guidance.
	snapshot := "## User profile\nMagnus lives in Berlin.\n## Agent notes\nprefers tea."
	got := BuildSystemPrompt("You are Diana.", snapshot, []Tool{})

	if !strings.Contains(got, "## Memory\n\n"+wantGuidance) {
		t.Fatalf("prompt does not contain \"## Memory\\n\\n\" followed byte-exact by the guidance:\n%s", got)
	}

	personaIdx := strings.Index(got, "You are Diana.")
	guidanceIdx := strings.Index(got, wantGuidance)
	snapshotIdx := strings.Index(got, "Magnus lives in Berlin.")
	toolsIdx := strings.Index(got, "## Available tools")
	if personaIdx < 0 || guidanceIdx < 0 || snapshotIdx < 0 || toolsIdx < 0 {
		t.Fatalf("missing section (persona=%d guidance=%d snapshot=%d tools=%d):\n%s",
			personaIdx, guidanceIdx, snapshotIdx, toolsIdx, got)
	}
	if !(personaIdx < guidanceIdx && guidanceIdx < snapshotIdx && snapshotIdx < toolsIdx) {
		t.Errorf("want order persona < guidance < snapshot < tools, got indices %d/%d/%d/%d:\n%s",
			personaIdx, guidanceIdx, snapshotIdx, toolsIdx, got)
	}

	for _, s := range []string{
		"memory_add", "memory_patch", "memory_remove", "memory_write", "memory_search",
		"profile.md", "memory.md", "NOT in context",
	} {
		if !strings.Contains(got, s) {
			t.Errorf("prompt missing %q:\n%s", s, got)
		}
	}

	// Case 2: empty snapshot - the guidance must STILL be present.
	got = BuildSystemPrompt("You are Diana.", "", []Tool{})
	if !strings.Contains(got, "## Memory\n\n"+wantGuidance) {
		t.Fatalf("empty snapshot: guidance missing from prompt:\n%s", got)
	}
	if !strings.Contains(got, "## Available tools") {
		t.Fatalf("empty snapshot: tools section missing from prompt:\n%s", got)
	}
}

func TestRegistryRegisterToolsGet(t *testing.T) {
	a := &fakeTool{name: "alpha"}
	b := &fakeTool{name: "beta"}
	reg := NewRegistry()
	reg.Register(a)
	reg.Register(b)

	tools := reg.Tools()
	if len(tools) != 2 || tools[0].Name() != "alpha" || tools[1].Name() != "beta" {
		t.Fatalf("Tools() = %v, want registration order [alpha beta]", tools)
	}
	got, err := reg.Get("beta")
	if err != nil {
		t.Fatalf("Get(beta): %v", err)
	}
	if got != b {
		t.Errorf("Get(beta) = %v, want beta", got)
	}
	if _, err := reg.Get("nope"); err == nil {
		t.Error("Get(nope) = nil error, want error for unknown tool")
	}
}

func TestRunSingleToolCallTurn(t *testing.T) {
	tool := &fakeTool{name: "echo", result: "pong"}
	fm := &fakeModel{responses: []fakeResponse{
		{toolCalls: []model.ToolCall{toolCall("call_1", "echo", `{"msg":"ping"}`)}},
		{chunks: []string{"final ", "answer"}},
	}}
	ag := newTestAgent(fm, tool)

	got, err := ag.Run(context.Background(), "say ping", nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got != "final answer" {
		t.Errorf("Run = %q, want %q", got, "final answer")
	}
	if tool.calls != 1 {
		t.Fatalf("tool dispatched %d times, want exactly 1", tool.calls)
	}
	var args map[string]any
	if err := json.Unmarshal(tool.lastArgs, &args); err != nil {
		t.Fatalf("tool args are not valid JSON (%q): %v", string(tool.lastArgs), err)
	}
	if args["msg"] != "ping" {
		t.Errorf("tool args = %v, want msg=ping", args)
	}

	if fm.streamCalls != 2 {
		t.Fatalf("model streamed %d turns, want 2", fm.streamCalls)
	}
	// Every request must carry the agent's configured model name, not
	// an empty string (which OpenAI-compatible servers reject).
	for i, req := range fm.requests {
		if req.Model != ag.ModelName {
			t.Errorf("request %d Model = %q, want %q", i, req.Model, ag.ModelName)
		}
	}
	// The second request must carry the assistant tool-call message and
	// the tool result fed back under the matching call ID.
	msgs := fm.requests[1].Messages
	if len(msgs) != 4 {
		t.Fatalf("second request has %d messages, want 4: %+v", len(msgs), msgs)
	}
	asst := msgs[2]
	if asst.Role != "assistant" || len(asst.ToolCalls) != 1 || asst.ToolCalls[0].ID != "call_1" {
		t.Errorf("assistant tool-call message = %+v", asst)
	}
	toolMsg := msgs[3]
	if toolMsg.Role != "tool" || toolMsg.ToolCallID != "call_1" || toolMsg.Content != "pong" {
		t.Errorf("tool result message = %+v, want role=tool id=call_1 content=pong", toolMsg)
	}
	// The request must offer the registered tool to the model.
	if len(fm.requests[1].Tools) != 1 || fm.requests[1].Tools[0].Name != "echo" {
		t.Errorf("request tools = %+v, want [echo]", fm.requests[1].Tools)
	}
}

func TestRunMultiStepLoopTerminates(t *testing.T) {
	tool := &fakeTool{name: "echo", result: "ok"}
	fm := &fakeModel{responses: []fakeResponse{
		{toolCalls: []model.ToolCall{toolCall("c1", "echo", `{"step":1}`)}},
		{toolCalls: []model.ToolCall{toolCall("c2", "echo", `{"step":2}`)}},
		{chunks: []string{"all done"}},
	}}
	ag := newTestAgent(fm, tool)

	got, err := ag.Run(context.Background(), "go", nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got != "all done" {
		t.Errorf("Run = %q, want %q", got, "all done")
	}
	if fm.streamCalls != 3 {
		t.Errorf("model streamed %d turns, want 3 (call, call, answer)", fm.streamCalls)
	}
	if tool.calls != 2 {
		t.Errorf("tool dispatched %d times, want 2", tool.calls)
	}
	// The last request must show both prior tool results in history.
	toolResults := 0
	for _, m := range fm.requests[2].Messages {
		if m.Role == "tool" {
			toolResults++
		}
	}
	if toolResults != 2 {
		t.Errorf("last request carries %d tool results, want 2", toolResults)
	}
}

func TestRunExceedsMaxIters(t *testing.T) {
	tool := &fakeTool{name: "echo", result: "ok"}
	fm := &fakeModel{responses: []fakeResponse{
		{toolCalls: []model.ToolCall{toolCall("c1", "echo", `{}`)}},
		{toolCalls: []model.ToolCall{toolCall("c2", "echo", `{}`)}},
	}}
	ag := newTestAgent(fm, tool)
	ag.MaxIters = 2 // lowered so the test stays fast

	_, err := ag.Run(context.Background(), "loop forever", nil)
	if err == nil {
		t.Fatal("Run with a tool-calling model and MaxIters=2 succeeded, want iteration-limit error")
	}
	if !strings.Contains(err.Error(), "iteration limit") {
		t.Errorf("error = %v, want it to mention the iteration limit", err)
	}
	if fm.streamCalls != 2 {
		t.Errorf("model streamed %d turns, want exactly MaxIters=2", fm.streamCalls)
	}
}

func TestRunDefaultMaxItersApplied(t *testing.T) {
	tool := &fakeTool{name: "echo", result: "ok"}
	fm := &fakeModel{responses: make([]fakeResponse, DefaultMaxIters+1)}
	for i := range fm.responses {
		fm.responses[i] = fakeResponse{toolCalls: []model.ToolCall{toolCall("c", "echo", `{}`)}}
	}
	ag := newTestAgent(fm, tool) // MaxIters zero -> default

	_, err := ag.Run(context.Background(), "loop", nil)
	if err == nil || !strings.Contains(err.Error(), "iteration limit") {
		t.Fatalf("Run error = %v, want iteration-limit error", err)
	}
	if fm.streamCalls != DefaultMaxIters {
		t.Errorf("model streamed %d turns, want DefaultMaxIters=%d", fm.streamCalls, DefaultMaxIters)
	}
}

func TestRunUnknownToolFedBackAsToolResult(t *testing.T) {
	tool := &fakeTool{name: "echo", result: "pong"}
	fm := &fakeModel{responses: []fakeResponse{
		{toolCalls: []model.ToolCall{toolCall("call_x", "no_such_tool", `{}`)}},
		{chunks: []string{"recovered"}},
	}}
	ag := newTestAgent(fm, tool)

	got, err := ag.Run(context.Background(), "call a missing tool", nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got != "recovered" {
		t.Errorf("Run = %q, want %q", got, "recovered")
	}
	if tool.calls != 0 {
		t.Errorf("registered tool dispatched %d times, want 0", tool.calls)
	}
	msgs := fm.requests[1].Messages
	if len(msgs) < 4 {
		t.Fatalf("second request has %d messages, want >= 4", len(msgs))
	}
	toolMsg := msgs[3]
	want := "unknown tool no_such_tool"
	if toolMsg.Role != "tool" || toolMsg.ToolCallID != "call_x" || toolMsg.Content != want {
		t.Errorf("tool result = %+v, want role=tool id=call_x content=%q", toolMsg, want)
	}
}

func TestRunToolErrorFedBackAsToolResult(t *testing.T) {
	boom := errors.New("disk on fire")
	tool := &fakeTool{name: "echo", err: boom}
	fm := &fakeModel{responses: []fakeResponse{
		{toolCalls: []model.ToolCall{toolCall("call_e", "echo", `{}`)}},
		{chunks: []string{"handled"}},
	}}
	ag := newTestAgent(fm, tool)

	got, err := ag.Run(context.Background(), "break something", nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got != "handled" {
		t.Errorf("Run = %q, want %q", got, "handled")
	}
	msgs := fm.requests[1].Messages
	if len(msgs) < 4 {
		t.Fatalf("second request has %d messages, want >= 4", len(msgs))
	}
	toolMsg := msgs[3]
	if toolMsg.Role != "tool" || toolMsg.ToolCallID != "call_e" {
		t.Fatalf("tool result message = %+v", toolMsg)
	}
	if !strings.Contains(toolMsg.Content, boom.Error()) {
		t.Errorf("tool result = %q, want it to contain %q", toolMsg.Content, boom.Error())
	}
}

func TestRunOnDeltaReceivesContentDeltasInOrder(t *testing.T) {
	tool := &fakeTool{name: "echo", result: "ok"}
	fm := &fakeModel{responses: []fakeResponse{
		{chunks: []string{"Let me check."}, toolCalls: []model.ToolCall{toolCall("c1", "echo", `{}`)}},
		{chunks: []string{"It is", " fine", "."}},
	}}
	ag := newTestAgent(fm, tool)

	var deltas []model.Delta
	got, err := ag.Run(context.Background(), "how are we doing?", func(d model.Delta) error {
		deltas = append(deltas, d)
		return nil
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got != "It is fine." {
		t.Errorf("Run = %q, want %q", got, "It is fine.")
	}

	var contents []string
	for _, d := range deltas {
		if d.Content != "" {
			contents = append(contents, d.Content)
		}
	}
	want := []string{"Let me check.", "It is", " fine", "."}
	if len(contents) != len(want) {
		t.Fatalf("content deltas = %v, want %v", contents, want)
	}
	for i := range want {
		if contents[i] != want[i] {
			t.Errorf("content delta %d = %q, want %q", i, contents[i], want[i])
		}
	}
}

func TestRunOnDeltaErrorPropagates(t *testing.T) {
	sentinel := errors.New("subscriber gone")
	fm := &fakeModel{responses: []fakeResponse{
		{chunks: []string{"a", "b", "c"}},
	}}
	ag := newTestAgent(fm)

	_, err := ag.Run(context.Background(), "hi", func(d model.Delta) error {
		if d.Content == "b" {
			return sentinel
		}
		return nil
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("Run error = %v, want it to wrap %v", err, sentinel)
	}
}

func TestRunEmptyModelNameFailsWithoutCallingModel(t *testing.T) {
	fm := &fakeModel{responses: []fakeResponse{
		{chunks: []string{"must never be reached"}},
	}}
	ag := newTestAgent(fm)
	ag.ModelName = ""

	_, err := ag.Run(context.Background(), "hi", nil)
	if err == nil {
		t.Fatal("Run with empty ModelName succeeded, want an error")
	}
	if !strings.Contains(err.Error(), "ModelName") {
		t.Errorf("error = %v, want it to mention ModelName", err)
	}
	if fm.streamCalls != 0 {
		t.Errorf("model streamed %d turns, want 0 when ModelName is empty", fm.streamCalls)
	}
}

func TestRunSnapshotErrorPropagates(t *testing.T) {
	sentinel := errors.New("snapshot unavailable")
	fm := &fakeModel{}
	ag := newTestAgent(fm)
	ag.Snapshot = func() (string, error) { return "", sentinel }

	_, err := ag.Run(context.Background(), "hi", nil)
	if !errors.Is(err, sentinel) {
		t.Fatalf("Run error = %v, want it to wrap %v", err, sentinel)
	}
	if fm.streamCalls != 0 {
		t.Errorf("model streamed %d turns, want 0 after snapshot failure", fm.streamCalls)
	}
}

func TestRunHistoryPersistsAndSnapshotRebuiltPerRun(t *testing.T) {
	fm := &fakeModel{responses: []fakeResponse{
		{chunks: []string{"first reply"}},
		{chunks: []string{"second reply"}},
	}}
	ag := newTestAgent(fm)
	snapshotCalls := 0
	ag.Snapshot = func() (string, error) {
		snapshotCalls++
		return fmt.Sprintf("snap%d", snapshotCalls), nil // snap1, snap2
	}

	got1, err := ag.Run(context.Background(), "hi", nil)
	if err != nil || got1 != "first reply" {
		t.Fatalf("first Run = (%q, %v)", got1, err)
	}
	got2, err := ag.Run(context.Background(), "next", nil)
	if err != nil || got2 != "second reply" {
		t.Fatalf("second Run = (%q, %v)", got2, err)
	}
	if snapshotCalls != 2 {
		t.Errorf("Snapshot called %d times, want once per Run (2)", snapshotCalls)
	}

	msgs := fm.requests[1].Messages
	if msgs[0].Role != "system" || !strings.Contains(msgs[0].Content, "snap2") {
		t.Errorf("second request system prompt = %q, want it to contain the fresh snapshot snap2", msgs[0].Content)
	}
	if strings.Contains(msgs[0].Content, "snap1") {
		t.Errorf("second request system prompt %q still contains the stale snap1", msgs[0].Content)
	}
	// The first exchange must still be in the session history.
	var sawUserHi, sawFirstReply bool
	for _, m := range msgs[1:] {
		if m.Role == "user" && m.Content == "hi" {
			sawUserHi = true
		}
		if m.Role == "assistant" && m.Content == "first reply" {
			sawFirstReply = true
		}
	}
	if !sawUserHi || !sawFirstReply {
		t.Errorf("history lost across Runs: userHi=%v firstReply=%v (%+v)", sawUserHi, sawFirstReply, msgs)
	}
}

package tui

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"diana/internal/agent"
	"diana/internal/model"

	tea "charm.land/bubbletea/v2"
)

// fakeModel in tui_test.go streams content only; the tool-use tests
// need a model that also emits tool calls, so they use the scripted
// model below (distinct helper names per the task 015 spec).

// scriptedTurn is one scripted model turn: content chunks streamed in
// order, then the completed tool calls emitted as one Delta at stream
// end (the pattern internal/model's stream and the agent/cli tests use).
type scriptedTurn struct {
	chunks    []string
	toolCalls []model.ToolCall
}

// toolCallModel is a scripted agent.Model: it serves turns in order,
// one per Stream call, and fails on an unexpected extra call.
type toolCallModel struct {
	turns []scriptedTurn
}

func (m *toolCallModel) Stream(_ context.Context, _ model.ChatRequest, onDelta func(model.Delta) error) error {
	if len(m.turns) == 0 {
		return errors.New("toolCallModel: unexpected extra Stream call")
	}
	turn := m.turns[0]
	m.turns = m.turns[1:]
	for _, chunk := range turn.chunks {
		if err := onDelta(model.Delta{Content: chunk}); err != nil {
			return err
		}
	}
	if len(turn.toolCalls) > 0 {
		if err := onDelta(model.Delta{ToolCalls: turn.toolCalls}); err != nil {
			return err
		}
	}
	return nil
}

// stubTool is a scripted agent.Tool returning a canned result, standing
// in for the memory tools in the interleave tests.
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

// TestToolUseInterleavesChronologically: the end-to-end interleave —
// the model streams "checking ", calls memory_add, then streams
// "done". The transcript is exactly [you, diana "checking ", memory
// info line, diana "done"]; the info line renders once in View with
// the "memory" label; the state is idle at done.
func TestToolUseInterleavesChronologically(t *testing.T) {
	mem := &stubTool{name: "memory_add", result: "ok: appended to profile.md"}
	fm := &toolCallModel{turns: []scriptedTurn{
		{chunks: []string{"checking "}, toolCalls: []model.ToolCall{
			{ID: "c1", Function: model.ToolCallFunction{Name: "memory_add", Arguments: `{}`}},
		}},
		{chunks: []string{"done"}},
	}}
	reg := agent.NewRegistry()
	reg.Register(mem)
	rec := &recorder{}
	ag := &agent.Agent{Model: fm, ModelName: "test-model", Registry: reg}
	// Mirror the production wiring: the hook delivers the event to the
	// program (here: the recorder), in dispatch order.
	ag.OnToolUse = func(ev agent.ToolUseEvent) { rec.send(toolUseMsg{ev: ev}) }
	m := newModel(ag, NewConfirmer(), rec.send)

	typeString(m, "hi")
	cmd := pressEnter(m)
	if cmd == nil {
		t.Fatal("submit returned no command")
	}
	cmd() // run the turn synchronously: delta, toolUse, delta, done
	drain(m, rec)

	want := []line{
		{role: roleYou, text: "hi"},
		{role: roleDiana, text: "checking "},
		{role: roleMemory, text: "memory_add → ok: appended to profile.md"},
		{role: roleDiana, text: "done"},
	}
	if !slices.Equal(m.transcript, want) {
		t.Fatalf("transcript = %#v,\nwant %#v", m.transcript, want)
	}
	// The info line renders exactly once in View with the "memory"
	// label; assert the pieces that survive lipgloss styling.
	plain := stripANSI(m.View().Content)
	if n := strings.Count(plain, "memory_add"); n != 1 {
		t.Errorf("view renders %q %d times, want exactly 1:\n%s", "memory_add", n, plain)
	}
	if !strings.Contains(plain, "memory: memory_add → ok: appended to profile.md") {
		t.Errorf("view = %q, want the styled memory info line", plain)
	}
	if m.state != stateIdle {
		t.Errorf("state = %d, want stateIdle at done", m.state)
	}
}

// TestToolUseEmptyStreamAndConsecutive: no content streamed, then two
// consecutive memory calls, then "done": no empty diana entry (the
// empty-stream finalize is skipped), and exactly two memory lines in
// call order.
func TestToolUseEmptyStreamAndConsecutive(t *testing.T) {
	add := &stubTool{name: "memory_add", result: "ok: appended to profile.md"}
	patch := &stubTool{name: "memory_patch", result: "ok: patched profile.md"}
	fm := &toolCallModel{turns: []scriptedTurn{
		{toolCalls: []model.ToolCall{
			{ID: "c1", Function: model.ToolCallFunction{Name: "memory_add", Arguments: `{}`}},
			{ID: "c2", Function: model.ToolCallFunction{Name: "memory_patch", Arguments: `{}`}},
		}},
		{chunks: []string{"done"}},
	}}
	reg := agent.NewRegistry()
	reg.Register(add)
	reg.Register(patch)
	rec := &recorder{}
	ag := &agent.Agent{Model: fm, ModelName: "test-model", Registry: reg}
	ag.OnToolUse = func(ev agent.ToolUseEvent) { rec.send(toolUseMsg{ev: ev}) }
	m := newModel(ag, NewConfirmer(), rec.send)

	typeString(m, "hi")
	pressEnter(m)()
	drain(m, rec)

	want := []line{
		{role: roleYou, text: "hi"},
		{role: roleMemory, text: "memory_add → ok: appended to profile.md"},
		{role: roleMemory, text: "memory_patch → ok: patched profile.md"},
		{role: roleDiana, text: "done"},
	}
	if !slices.Equal(m.transcript, want) {
		t.Fatalf("transcript = %#v,\nwant %#v", m.transcript, want)
	}
	for _, l := range m.transcript {
		if l.role == roleDiana && l.text == "" {
			t.Error("transcript contains an empty diana entry; never finalize an empty stream")
		}
	}
}

// TestToolUseIgnoresNonMemoryNames: a toolUseMsg for file_read and
// shell adds no transcript entry, does not split the stream, and does
// not change the state (negative AC).
func TestToolUseIgnoresNonMemoryNames(t *testing.T) {
	m, _ := newTestModel(&fakeModel{})
	typeString(m, "go")
	pressEnter(m)
	if m.state != stateAwaitingAgent {
		t.Fatalf("state = %d, want stateAwaitingAgent", m.state)
	}
	m.Update(agentDeltaMsg{content: "partial "})
	transcriptLen := len(m.transcript)
	stateBefore := m.state

	for _, name := range []string{"file_read", "shell"} {
		m.Update(toolUseMsg{ev: agent.ToolUseEvent{Name: name, Result: "some result"}})
		if len(m.transcript) != transcriptLen {
			t.Errorf("after %q event: transcript = %#v, want unchanged (%d entries)", name, m.transcript, transcriptLen)
		}
		if got := m.stream.String(); got != "partial " {
			t.Errorf("after %q event: stream = %q, want it unsplit (%q)", name, got, "partial ")
		}
		if m.state != stateBefore {
			t.Errorf("after %q event: state = %d, want %d (unchanged)", name, m.state, stateBefore)
		}
	}
}

// TestToolUseWhileDetachedDoesNotYank: with a detached viewport, the
// info insertion and the turn-end finalization must not move the
// visible pane; the scroll offset grows by exactly the info line's
// wrapped-line count (the appendLine offset-bump contract).
func TestToolUseWhileDetachedDoesNotYank(t *testing.T) {
	m, _ := newTestModel(&fakeModel{})
	seedEntries(m, 100)
	pressScroll(m, tea.KeyPgUp) // detach: offset 22, viewport mid-transcript

	typeString(m, "go")
	pressEnter(m)
	if m.state != stateAwaitingAgent {
		t.Fatalf("state = %d, want stateAwaitingAgent", m.state)
	}
	before := paneLines(m)
	offsetBefore := m.scrollOffset
	if offsetBefore == 0 {
		t.Fatal("scrollOffset = 0 after PageUp, want the view detached")
	}

	// Deltas stream below the viewport; the offset grows with them.
	m.Update(agentDeltaMsg{content: "checking "})
	offsetAfterDelta := m.scrollOffset
	if offsetAfterDelta <= offsetBefore {
		t.Fatalf("scrollOffset after delta = %d, want it to grow past %d", offsetAfterDelta, offsetBefore)
	}

	// The memory info line: stream finalization (pushWrapped, no bump)
	// plus the info line (appendLine, bump). The pane must not move
	// and the offset must grow by exactly the info line's wrapped lines.
	ev := agent.ToolUseEvent{Name: "memory_add", Result: "ok: appended to profile.md"}
	infoLines := len(wrapEntry(line{role: roleMemory, text: formatToolUseInfo(ev)}, m.paneWidth()))
	m.Update(toolUseMsg{ev: ev})
	if atInsert := paneLines(m); !slices.Equal(before, atInsert) {
		t.Errorf("view yanked at the info insertion:\nbefore = %q\nafter  = %q", before, atInsert)
	}
	if m.scrollOffset != offsetAfterDelta+infoLines {
		t.Errorf("scrollOffset after the info line = %d, want %d (offsetAfterDelta + %d info wrapped lines)",
			m.scrollOffset, offsetAfterDelta+infoLines, infoLines)
	}

	// More deltas and the turn end: the pane stays identical and the
	// finalization does not move the offset (pushWrapped).
	m.Update(agentDeltaMsg{content: "done"})
	offsetAfterDoneDelta := m.scrollOffset
	m.Update(agentDoneMsg{})
	if atEnd := paneLines(m); !slices.Equal(before, atEnd) {
		t.Errorf("view yanked at turn end:\nbefore = %q\nafter  = %q", before, atEnd)
	}
	if m.scrollOffset != offsetAfterDoneDelta {
		t.Errorf("scrollOffset at turn end = %d, want %d (finalization appends nothing below the viewport)",
			m.scrollOffset, offsetAfterDoneDelta)
	}
	if m.state != stateIdle {
		t.Errorf("state = %d, want stateIdle at done", m.state)
	}
}

// TestToolUseCapWhileDetached: with the transcript at the cap and the
// view detached, the memory info line crosses maxTranscriptLines: the
// trim fires, the visible pane stays identical, and the offset stays
// within [0, maxScrollOffset] (mirrors TestTranscriptCapWhileDetached).
func TestToolUseCapWhileDetached(t *testing.T) {
	m, _ := newTestModel(&fakeModel{})
	// 1990 entries; the submit adds the "you" line (1991) and 9 note
	// appends fill the transcript to exactly the cap (2000).
	seedEntries(m, 1990)
	pressScroll(m, tea.KeyPgUp) // detach
	typeString(m, "go")
	pressEnter(m)
	if m.state != stateAwaitingAgent {
		t.Fatalf("state = %d, want stateAwaitingAgent", m.state)
	}
	for i := 0; i < 9; i++ {
		m.appendLine(line{role: roleNote, text: "overflow " + strings.Repeat("x", 4)})
	}
	if len(m.transcript) != maxTranscriptLines {
		t.Fatalf("transcript = %d entries, want the %d-line cap before the event", len(m.transcript), maxTranscriptLines)
	}
	before := paneLines(m)

	// The memory info line is appended past the cap: the trim fires.
	m.Update(toolUseMsg{ev: agent.ToolUseEvent{Name: "memory_add", Result: "ok: appended to profile.md"}})
	if len(m.transcript) != maxTranscriptLines {
		t.Fatalf("transcript = %d entries, want the %d-line cap (trim must fire)", len(m.transcript), maxTranscriptLines)
	}
	if m.transcript[0].text != "entry 01" {
		t.Errorf("oldest entry = %q, want %q (the trim dropped exactly one entry)", m.transcript[0].text, "entry 01")
	}
	if after := paneLines(m); !slices.Equal(before, after) {
		t.Errorf("visible pane moved across the cap trim:\nbefore = %q\nafter  = %q", before, after)
	}
	if m.scrollOffset < 0 || m.scrollOffset > m.maxScrollOffset() {
		t.Errorf("scrollOffset = %d, want within [0, %d]", m.scrollOffset, m.maxScrollOffset())
	}
}

// TestToolUseBridge: the unbound bridge is a silent no-op (no panic);
// the bound bridge delivers toolUseMsg carrying the event fields, safe
// from concurrent goroutines (race-green under -race).
func TestToolUseBridge(t *testing.T) {
	// Unbound: silent no-op, must not panic.
	unbound := NewToolUseBridge()
	unbound.Handle(agent.ToolUseEvent{Name: "memory_add", Result: "ok"})

	// Bound: Handle sends toolUseMsg carrying the event fields. The
	// fakeProgram channel buffers 4: two events from a goroutine and
	// two from the test goroutine fill it exactly.
	prog := newFakeProgram()
	b := NewToolUseBridge()
	b.bind(prog)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		b.Handle(agent.ToolUseEvent{Name: "memory_add", Result: "ok: appended to profile.md"})
		b.Handle(agent.ToolUseEvent{
			Name:   "memory_patch",
			Result: "tool memory_patch failed: disk on fire",
			Err:    errors.New("disk on fire"),
		})
	}()
	b.Handle(agent.ToolUseEvent{Name: "memory_remove", Result: "ok: removed from memory.md"})
	b.Handle(agent.ToolUseEvent{Name: "memory_search", Result: "no matches"})
	wg.Wait()

	names := map[string]int{}
	for i := 0; i < 4; i++ {
		msg := <-prog.msgs
		tum, ok := msg.(toolUseMsg)
		if !ok {
			t.Fatalf("program received %T, want toolUseMsg", msg)
		}
		if !isMemoryToolName(tum.ev.Name) {
			t.Errorf("toolUseMsg carries non-memory name %q", tum.ev.Name)
		}
		names[tum.ev.Name]++
		// Field fidelity spot-checks on the error event.
		if tum.ev.Name == "memory_patch" {
			if tum.ev.Result != "tool memory_patch failed: disk on fire" {
				t.Errorf("memory_patch Result = %q, want the failure string verbatim", tum.ev.Result)
			}
			if tum.ev.Err == nil {
				t.Error("memory_patch Err = nil, want the dispatch error")
			}
		}
		if tum.ev.Name == "memory_add" && tum.ev.Err != nil {
			t.Errorf("memory_add Err = %v, want nil on success", tum.ev.Err)
		}
	}
	for _, name := range []string{"memory_add", "memory_patch", "memory_remove", "memory_search"} {
		if names[name] != 1 {
			t.Errorf("bridge delivered %d %q events, want 1 (names: %v)", names[name], name, names)
		}
	}
}

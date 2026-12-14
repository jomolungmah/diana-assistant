package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"diana/internal/agent"
	"diana/internal/model"
	"diana/internal/shell"
	"diana/internal/tools"
)

// fakeResponse is one scripted model turn: content deltas streamed in
// order, then (like internal/model's SSE stream) the completed tool
// calls emitted as one Delta at stream end.
type fakeResponse struct {
	chunks    []string
	toolCalls []model.ToolCall
	err       error
}

// fakeModel is a scripted agent.Model: it serves responses in order,
// one per Stream call, and records every request it receives. It is
// fully in-memory: no network, no TTY.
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

// newTestAgent wires an Agent over the given tools with a fixed persona.
func newTestAgent(m agent.Model, toolList ...agent.Tool) *agent.Agent {
	reg := agent.NewRegistry()
	for _, tl := range toolList {
		reg.Register(tl)
	}
	return &agent.Agent{Model: m, Registry: reg, Persona: "You are Diana, a personal assistant.", ModelName: "test-model"}
}

// shellToolCall is one scripted shell tool call with JSON arguments.
func shellToolCall(args string) model.ToolCall {
	return model.ToolCall{ID: "call_1", Function: model.ToolCallFunction{Name: "shell", Arguments: args}}
}

// lastToolMessage returns the content of the last "tool" message in
// req, i.e. the tool result the model sees on its next turn.
func lastToolMessage(req model.ChatRequest) string {
	last := ""
	for _, m := range req.Messages {
		if m.Role == "tool" {
			last = m.Content
		}
	}
	return last
}

// TestQuitAndExit: /quit and /exit each end the session cleanly
// without reaching the agent (AC a).
func TestQuitAndExit(t *testing.T) {
	for _, cmd := range []string{"/quit", "/exit"} {
		t.Run(cmd, func(t *testing.T) {
			fake := &fakeModel{} // no scripted responses: any agent call fails
			var out bytes.Buffer
			repl := NewREPL(NewLines(strings.NewReader(cmd+"\n")), &out, newTestAgent(fake))
			if err := repl.Run(context.Background()); err != nil {
				t.Fatalf("Run(%s) = %v, want nil", cmd, err)
			}
			if fake.streamCalls != 0 {
				t.Errorf("%s reached the agent (%d stream calls), want 0", cmd, fake.streamCalls)
			}
			if out.Len() != 0 {
				t.Errorf("%s wrote %q, want no output", cmd, out.String())
			}
		})
	}
}

// TestHelpListsCommands: /help lists /quit, /exit and /help (AC b).
func TestHelpListsCommands(t *testing.T) {
	var out bytes.Buffer
	repl := NewREPL(NewLines(strings.NewReader("/help\n/quit\n")), &out, newTestAgent(&fakeModel{}))
	if err := repl.Run(context.Background()); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	for _, want := range []string{"/quit", "/exit", "/help"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("/help output missing %q:\n%s", want, out.String())
		}
	}
}

// TestUserMessageStreamsToOutput: a user line is routed to the agent
// and the streamed deltas appear in the output (AC c).
func TestUserMessageStreamsToOutput(t *testing.T) {
	fake := &fakeModel{responses: []fakeResponse{
		{chunks: []string{"Hello", ", ", "Diana!"}},
	}}
	var out bytes.Buffer
	repl := NewREPL(NewLines(strings.NewReader("hi diana\n")), &out, newTestAgent(fake))
	if err := repl.Run(context.Background()); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if got := out.String(); got != "Hello, Diana!\n" {
		t.Errorf("output = %q, want %q", got, "Hello, Diana!\n")
	}
	// The user line was routed to the agent as a user message.
	if len(fake.requests) != 1 {
		t.Fatalf("model got %d requests, want 1", len(fake.requests))
	}
	var user string
	for _, m := range fake.requests[0].Messages {
		if m.Role == "user" {
			user = m.Content
		}
	}
	if user != "hi diana" {
		t.Errorf("user message routed to agent = %q, want %q", user, "hi diana")
	}
}

// TestEmptyLinesIgnored: blank and whitespace-only lines never reach
// the agent.
func TestEmptyLinesIgnored(t *testing.T) {
	fake := &fakeModel{responses: []fakeResponse{{chunks: []string{"ok"}}}}
	var out bytes.Buffer
	repl := NewREPL(NewLines(strings.NewReader("\n   \nhello\n")), &out, newTestAgent(fake))
	if err := repl.Run(context.Background()); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if fake.streamCalls != 1 {
		t.Fatalf("model got %d stream calls, want 1 (empty lines must be ignored)", fake.streamCalls)
	}
	if got := out.String(); got != "ok\n" {
		t.Errorf("output = %q, want %q", got, "ok\n")
	}
}

// TestConfirmFlow wires a REAL shell.Runner, a REAL ConfirmPrompt and
// the REAL tools shell tool into a fake-model agent (AC d). The test
// command is confirm-tier (chmod -R), so the runner asks the prompt
// before executing anything.
func TestConfirmFlow(t *testing.T) {
	// The test command is confirm-tier (chmod -R), never deny-tier.
	const cmd = "chmod -R 777 note.txt"

	t.Run("yes runs the command", func(t *testing.T) {
		ws := t.TempDir()
		target := filepath.Join(ws, "note.txt")
		if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
			t.Fatalf("writing note.txt: %v", err)
		}

		fake := &fakeModel{responses: []fakeResponse{
			{toolCalls: []model.ToolCall{shellToolCall(`{"command":"` + cmd + `"}`)}},
			{chunks: []string{"done"}},
		}}
		var out bytes.Buffer
		// One shared line source: the user line, then the "y" answer,
		// both read in order by the REPL loop and the confirm prompt.
		lines := NewLines(strings.NewReader("chmod it please\ny\n"))
		prompt := NewConfirmPrompt(lines, &out)
		runner := &shell.Runner{WorkDir: ws}
		sh := tools.NewShellTool(runner, prompt)
		repl := NewREPL(lines, &out, newTestAgent(fake, sh))

		if err := repl.Run(context.Background()); err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if !strings.Contains(out.String(), "run? [y/N] ") {
			t.Errorf("confirm question missing from output:\n%s", out.String())
		}
		if !strings.Contains(out.String(), "done") {
			t.Errorf("final answer missing from output:\n%s", out.String())
		}
		// The approved command actually ran: note.txt is now 0777.
		info, err := os.Stat(target)
		if err != nil {
			t.Fatalf("stat note.txt: %v", err)
		}
		if mode := info.Mode().Perm(); mode != 0o777 {
			t.Errorf("note.txt mode = %o, want 777 (approved command did not run)", mode)
		}
		// The denial text never reached the model.
		if len(fake.requests) < 2 {
			t.Fatalf("model got %d requests, want 2", len(fake.requests))
		}
		if got := lastToolMessage(fake.requests[1]); strings.Contains(got, "did not approve") {
			t.Errorf("denial reached the model on an approved run: %q", got)
		}
	})

	t.Run("no denies and the REPL keeps going", func(t *testing.T) {
		ws := t.TempDir()
		target := filepath.Join(ws, "note.txt")
		if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
			t.Fatalf("writing note.txt: %v", err)
		}

		fake := &fakeModel{responses: []fakeResponse{
			{toolCalls: []model.ToolCall{shellToolCall(`{"command":"` + cmd + `"}`)}},
			{chunks: []string{"I could not run it."}},
			{chunks: []string{"continuing."}},
		}}
		var out bytes.Buffer
		lines := NewLines(strings.NewReader("chmod it please\nn\nnext message\n"))
		prompt := NewConfirmPrompt(lines, &out)
		runner := &shell.Runner{WorkDir: ws}
		sh := tools.NewShellTool(runner, prompt)
		repl := NewREPL(lines, &out, newTestAgent(fake, sh))

		if err := repl.Run(context.Background()); err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		got := out.String()
		for _, want := range []string{"I could not run it.", "continuing."} {
			if !strings.Contains(got, want) {
				t.Errorf("output missing %q (REPL did not continue after denial):\n%s", want, got)
			}
		}
		// The denial was fed back to the model as the tool result.
		if len(fake.requests) < 2 {
			t.Fatalf("model got %d requests, want 2", len(fake.requests))
		}
		if msg := lastToolMessage(fake.requests[1]); !strings.Contains(msg, "did not approve") {
			t.Errorf("tool result fed back to the model lacks the denial: %q", msg)
		}
		// The denied command never ran: note.txt is still 0600.
		info, err := os.Stat(target)
		if err != nil {
			t.Fatalf("stat note.txt: %v", err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Errorf("note.txt mode = %o, want 600 (denied command ran!)", mode)
		}
	})
}

// TestEOFExitsCleanly: end of stdin is treated as /quit (AC e).
func TestEOFExitsCleanly(t *testing.T) {
	t.Run("empty stdin", func(t *testing.T) {
		var out bytes.Buffer
		repl := NewREPL(NewLines(strings.NewReader("")), &out, newTestAgent(&fakeModel{}))
		if err := repl.Run(context.Background()); err != nil {
			t.Fatalf("Run on empty stdin = %v, want nil", err)
		}
	})

	t.Run("stdin ends mid-session", func(t *testing.T) {
		fake := &fakeModel{responses: []fakeResponse{{chunks: []string{"bye"}}}}
		var out bytes.Buffer
		repl := NewREPL(NewLines(strings.NewReader("hello\n")), &out, newTestAgent(fake))
		if err := repl.Run(context.Background()); err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if got := out.String(); got != "bye\n" {
			t.Errorf("output = %q, want %q", got, "bye\n")
		}
	})
}

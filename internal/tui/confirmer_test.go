package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"diana/internal/agent"

	tea "charm.land/bubbletea/v2"
)

// fakeProgram records the messages sent to it, standing in for the
// *tea.Program the Confirmer binds to.
type fakeProgram struct {
	msgs chan tea.Msg
}

func newFakeProgram() *fakeProgram {
	return &fakeProgram{msgs: make(chan tea.Msg, 4)}
}

func (f *fakeProgram) Send(msg tea.Msg) { f.msgs <- msg }

// nextConfirmMsg waits for the next confirmMsg from the program.
func nextConfirmMsg(t *testing.T, prog *fakeProgram) confirmMsg {
	t.Helper()
	select {
	case msg := <-prog.msgs:
		cmsg, ok := msg.(confirmMsg)
		if !ok {
			t.Fatalf("program received %T, want confirmMsg", msg)
		}
		return cmsg
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for confirmMsg")
		return confirmMsg{}
	}
}

func TestConfirmerConfirmBeforeBind(t *testing.T) {
	c := NewConfirmer()
	ok, err := c.Confirm(context.Background(), "rm foo")
	if ok {
		t.Error("unbound Confirm approved, want denial")
	}
	if err == nil {
		t.Fatal("unbound Confirm must return an error")
	}
}

func TestConfirmerApproveAndDeny(t *testing.T) {
	c := NewConfirmer()
	prog := newFakeProgram()
	c.bind(prog)

	m := newModel(&agent.Agent{ModelName: "test-model", Registry: agent.NewRegistry()}, c, func(tea.Msg) {})

	type result struct {
		ok  bool
		err error
	}
	res := make(chan result, 1)
	ctx := context.Background()

	// Approval: "y" resolves the confirmation as approved.
	go func() {
		ok, err := c.Confirm(ctx, "rm -rf build")
		res <- result{ok, err}
	}()
	cmsg := nextConfirmMsg(t, prog)
	if cmsg.line != "rm -rf build" {
		t.Errorf("confirmMsg line = %q, want %q", cmsg.line, "rm -rf build")
	}

	// The model shows the command while awaiting confirmation.
	m.Update(cmsg)
	if m.state != stateAwaitingConfirm {
		t.Fatalf("state = %d, want stateAwaitingConfirm", m.state)
	}
	view := m.View().Content
	if !strings.Contains(view, "rm -rf build") {
		t.Errorf("view = %q, want it to show the command", view)
	}
	if !strings.Contains(view, "[y/N]") {
		t.Errorf("view = %q, want it to show the [y/N] prompt", view)
	}

	pressKey(m, 'y')
	r := <-res
	if !r.ok {
		t.Errorf("Confirm with y = %v, want true", r.ok)
	}
	if r.err != nil {
		t.Errorf("Confirm with y error = %v, want nil", r.err)
	}
	// Answering a confirmation does NOT return to idle: the agent turn
	// that asked is still running, so the model goes back to
	// stateAwaitingAgent (only agentDoneMsg ends the turn).
	if m.state != stateAwaitingAgent {
		t.Fatalf("state after answer = %d, want stateAwaitingAgent (turn still active)", m.state)
	}

	// Denial: any non-y key denies.
	go func() {
		ok, err := c.Confirm(ctx, "drop table x")
		res <- result{ok, err}
	}()
	cmsg = nextConfirmMsg(t, prog)
	m.Update(cmsg)
	pressKey(m, 'n')
	r = <-res
	if r.ok {
		t.Error("Confirm with n = true, want denial")
	}
	if r.err != nil {
		t.Errorf("Confirm with n error = %v, want nil", r.err)
	}

	// "Y" (shifted) also approves.
	go func() {
		ok, err := c.Confirm(ctx, "wipe cache")
		res <- result{ok, err}
	}()
	cmsg = nextConfirmMsg(t, prog)
	m.Update(cmsg)
	pressKey(m, 'Y')
	r = <-res
	if !r.ok || r.err != nil {
		t.Errorf("Confirm with Y = (%v, %v), want (true, nil)", r.ok, r.err)
	}
}

func TestConfirmerContextCancel(t *testing.T) {
	c := NewConfirmer()
	prog := newFakeProgram()
	c.bind(prog)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res := make(chan error, 1)
	go func() {
		_, err := c.Confirm(ctx, "rm x")
		res <- err
	}()

	<-prog.msgs // Confirm has asked the question; it is now blocked.
	cancel()
	select {
	case err := <-res:
		if err == nil {
			t.Fatal("cancelled Confirm must return an error")
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v, want it to wrap context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Confirm did not return after context cancellation")
	}

	// A key press after cancellation must not panic or deliver to
	// anyone: the pending request is gone.
	m := newModel(&agent.Agent{ModelName: "test-model", Registry: agent.NewRegistry()}, c, func(tea.Msg) {})
	pressKey(m, 'y') // state is idle; the key is plain input.
	if m.input != "y" {
		t.Errorf("input = %q, want %q", m.input, "y")
	}
}

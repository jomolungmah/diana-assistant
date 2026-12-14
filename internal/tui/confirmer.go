package tui

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"diana/internal/shell"

	tea "charm.land/bubbletea/v2"
)

// Confirmer implements shell.Confirmer by bridging the shell tool's
// confirmation question to the TUI's key handling. The shell Runner
// consults the confirmer from the agent goroutine, so every method is
// safe to call from a non-UI goroutine.
//
// Confirm sends a confirmMsg to the bound program and blocks until the
// model's key handler resolves it ("y"/"Y" approves, anything else
// denies). Exactly one confirmation may be pending at a time: the
// agent dispatches tools serially and the UI blocks new submissions
// while a turn runs.
type Confirmer struct {
	mu      sync.Mutex
	prog    program
	pending *confirmPending
}

// program is the subset of *tea.Program the package needs to inject
// messages. *tea.Program satisfies it.
type program interface {
	Send(msg tea.Msg)
}

// confirmPending is one in-flight confirmation request.
type confirmPending struct {
	line   string
	answer chan bool
}

// Confirmer must satisfy shell.Confirmer (compile-time check).
var _ shell.Confirmer = (*Confirmer)(nil)

// NewConfirmer returns an unbound Confirmer. Bind it (via Run) before
// the shell tool can ask it anything.
func NewConfirmer() *Confirmer {
	return &Confirmer{}
}

// bind sets the program reference. Run calls it once, before the
// program starts.
func (c *Confirmer) bind(prog program) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prog = prog
}

// Confirm implements shell.Confirmer: it asks the TUI user whether the
// command may run and blocks until they answer. If the context is
// cancelled while waiting, it returns an error and the command does
// not run. Asking before binding is an error.
func (c *Confirmer) Confirm(ctx context.Context, line string) (bool, error) {
	c.mu.Lock()
	if c.prog == nil {
		c.mu.Unlock()
		return false, errors.New("tui: confirmer is not bound to a program")
	}
	req := &confirmPending{line: line, answer: make(chan bool, 1)}
	c.pending = req
	prog := c.prog
	c.mu.Unlock()

	prog.Send(confirmMsg{line: line, resp: req.answer})

	select {
	case approved := <-req.answer:
		return approved, nil
	case <-ctx.Done():
		c.mu.Lock()
		if c.pending == req {
			c.pending = nil
		}
		c.mu.Unlock()
		return false, fmt.Errorf("tui: confirmation cancelled: %w", ctx.Err())
	}
}

// resolve delivers the user's decision to the pending confirmation, if
// any. It is called from the model's key handler and never blocks (the
// answer channel is buffered).
func (c *Confirmer) resolve(approve bool) {
	c.mu.Lock()
	req := c.pending
	c.pending = nil
	c.mu.Unlock()
	if req == nil {
		return
	}
	req.answer <- approve
}

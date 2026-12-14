package web

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"diana/internal/shell"
)

// Confirmer implements shell.Confirmer by bridging the shell tool's
// confirmation question to the web UI: Confirm blocks while the
// question is pending, a confirm frame goes out over the hub (the
// client renders it as a card), and the answer endpoint (POST
// /confirm) resolves it. The shell Runner consults the confirmer from
// the agent goroutine, so every method is safe to call from a
// non-handler goroutine.
//
// Exactly one confirmation may be pending at a time: the agent
// dispatches tools serially and turns are serialized by the server's
// turn lock — the same structural justification as the TUI confirmer
// (internal/tui/confirmer.go).
//
// Recorded known limitations (016 LAN-note style): an UNANSWERED
// confirm holds the turn lock, so POST /chat 409s until it is
// answered; a page reload loses the card (no transcript replay);
// recovery is SIGTERM+restart (process exit kills the blocked
// goroutine — Serve's Shutdown does not wait for turn goroutines).
// The confirm frame broadcasts once: with zero subscribers it goes
// nowhere (hub drop semantics, events.go).
type Confirmer struct {
	mu      sync.Mutex
	hub     *hub
	pending *confirmPending
}

// confirmPending is one in-flight confirmation request. The answer
// channel is buffered (cap 1) so resolve never blocks; the send is
// non-blocking by construction once the check-and-clear has run.
type confirmPending struct {
	line   string
	answer chan bool
}

// Confirmer must satisfy shell.Confirmer (compile-time check).
var _ shell.Confirmer = (*Confirmer)(nil)

// NewConfirmer returns an unbound Confirmer. Bind it (via
// Server.BindConfirmer) before the shell tool can ask it anything.
func NewConfirmer() *Confirmer {
	return &Confirmer{}
}

// bind sets the hub reference. Server.BindConfirmer calls it once,
// before the server starts listening.
func (c *Confirmer) bind(h *hub) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hub = h
}

// Confirm implements shell.Confirmer: it asks the web user whether
// the command may run and blocks until they answer. If the context is
// cancelled while waiting, it returns an error and the command does
// not run. Asking before binding is an error.
//
// A second Confirm REPLACES the pending request (single slot): the
// replacement can only happen after the first Confirm returned, so no
// answer is ever lost.
//
// Rule/reason for the card are re-derived from the guard rather than
// passed in: the shell.Confirmer interface carries only the command
// line, and the guard is deterministic. The re-decision fails closed
// on an error — unreachable in production (Runner.Run parses the line
// before asking), honest in tests: a security-adjacent component must
// not ask with missing policy metadata.
func (c *Confirmer) Confirm(ctx context.Context, line string) (bool, error) {
	c.mu.Lock()
	if c.hub == nil {
		c.mu.Unlock()
		return false, errors.New("web: confirmer is not bound to a server")
	}
	h := c.hub
	c.mu.Unlock()

	decision, err := shell.Guard{}.Decide(line)
	if err != nil {
		return false, fmt.Errorf("web: confirmer: guard: %w", err)
	}

	c.mu.Lock()
	req := &confirmPending{line: line, answer: make(chan bool, 1)}
	c.pending = req
	c.mu.Unlock()

	h.broadcast(confirmFrame(line, decision.Rule, decision.Reason))

	select {
	case approved := <-req.answer:
		return approved, nil
	case <-ctx.Done():
		// Clear the pending slot only if it is still this request:
		// a concurrent resolve may have replaced it already.
		c.mu.Lock()
		if c.pending == req {
			c.pending = nil
		}
		c.mu.Unlock()
		return false, fmt.Errorf("web: confirmation cancelled: %w", ctx.Err())
	}
}

// resolve delivers the user's decision to the pending confirmation,
// if any, and reports whether one was pending. It is called from the
// /confirm handler and never blocks. The check-and-clear is ONE lock
// acquisition, so a double-click race resolves to exactly one
// delivered answer plus one false: the HTTP handler answers the
// client with 409 "no confirmation is pending" for the loser.
func (c *Confirmer) resolve(approve bool) bool {
	c.mu.Lock()
	req := c.pending
	c.pending = nil
	c.mu.Unlock()
	if req == nil {
		return false
	}
	req.answer <- approve
	return true
}

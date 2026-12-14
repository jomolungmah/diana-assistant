package web

import (
	"context"
	"strings"
	"testing"
	"time"
)

// confirmOutcome is what one Confirm call returned.
type confirmOutcome struct {
	approved bool
	err      error
}

// startConfirm runs c.Confirm in a goroutine and returns its result
// channel (buffered, so the test reads it at its own pace). The
// shell Runner consults Confirm from the agent goroutine; the tests
// mirror that shape.
func startConfirm(t *testing.T, c *Confirmer, ctx context.Context, line string) <-chan confirmOutcome {
	t.Helper()
	res := make(chan confirmOutcome, 1)
	go func() {
		approved, err := c.Confirm(ctx, line)
		res <- confirmOutcome{approved: approved, err: err}
	}()
	return res
}

// waitPending polls until the confirmer holds a pending request that
// is not exclude, and returns it. The Confirm goroutines race the
// test, so the pending slot gets an explicit wait before the next
// step; exclude makes the wait observe a REPLACEMENT (Confirm#2's
// request), not the request already sitting in the slot.
func waitPending(t *testing.T, c *Confirmer, exclude *confirmPending) *confirmPending {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		p := c.pending
		c.mu.Unlock()
		if p != nil && p != exclude {
			return p
		}
		if time.Now().After(deadline) {
			t.Fatal("confirmer pending slot never changed")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// readOutcome waits for one Confirm result and returns it.
func readOutcome(t *testing.T, res <-chan confirmOutcome, what string) confirmOutcome {
	t.Helper()
	select {
	case r := <-res:
		return r
	case <-time.After(2 * time.Second):
		t.Fatalf("%s did not return within 2s", what)
		return confirmOutcome{}
	}
}

// TestConfirmerUnbound pins the unbound contract: Confirm before
// binding is an error with the exact pinned string, and the command
// does not run.
func TestConfirmerUnbound(t *testing.T) {
	c := NewConfirmer()
	approved, err := c.Confirm(context.Background(), "sudo ls")
	if approved {
		t.Error("unbound Confirm approved, want false")
	}
	if err == nil {
		t.Fatal("unbound Confirm returned a nil error, want the unbound error")
	}
	if want := "web: confirmer is not bound to a server"; err.Error() != want {
		t.Errorf("unbound Confirm error = %q, want exactly %q", err.Error(), want)
	}
}

// TestConfirmerBoundResolves pins the bound bridge: Confirm (bound to
// a REAL hub) BLOCKS, resolve(true) makes it return (true, nil), and
// a second scenario resolve(false) returns (false, nil).
func TestConfirmerBoundResolves(t *testing.T) {
	c := NewConfirmer()
	c.bind(newHub())

	// Scenario A: approve.
	res := startConfirm(t, c, context.Background(), "sudo ls")
	waitPending(t, c, nil)
	// It BLOCKS: nothing has resolved it yet.
	select {
	case r := <-res:
		t.Fatalf("Confirm returned %v before any resolve, want it blocked", r)
	default:
	}
	if !c.resolve(true) {
		t.Fatal("resolve(true) = false, want true (a confirmation is pending)")
	}
	r := readOutcome(t, res, "Confirm (approve scenario)")
	if !r.approved || r.err != nil {
		t.Errorf("Confirm = (%v, %v), want (true, nil)", r.approved, r.err)
	}

	// Scenario B: deny.
	res = startConfirm(t, c, context.Background(), "sudo ls")
	waitPending(t, c, nil)
	if !c.resolve(false) {
		t.Fatal("resolve(false) = false, want true (a confirmation is pending)")
	}
	r = readOutcome(t, res, "Confirm (deny scenario)")
	if r.approved || r.err != nil {
		t.Errorf("Confirm = (%v, %v), want (false, nil)", r.approved, r.err)
	}
}

// TestConfirmerCancel pins the cancellation path: cancelling the ctx
// while pending returns (false, err) with the pinned error string,
// and the cleared pending means a subsequent resolve returns false.
// (In production the turn ctx is context.Background() — 016 pin: an
// SSE disconnect never cancels — so this path is test-only.)
func TestConfirmerCancel(t *testing.T) {
	c := NewConfirmer()
	c.bind(newHub())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	res := startConfirm(t, c, ctx, "sudo ls")
	waitPending(t, c, nil)

	cancel()
	r := readOutcome(t, res, "Confirm (cancelled)")
	if r.approved {
		t.Error("cancelled Confirm approved, want false")
	}
	if r.err == nil || !strings.Contains(r.err.Error(), "web: confirmation cancelled") {
		t.Errorf("cancelled Confirm error = %v, want it to contain %q", r.err, "web: confirmation cancelled")
	}

	// The cleared pending slot: a subsequent resolve returns false.
	if c.resolve(true) {
		t.Error("resolve after cancellation = true, want false (the slot was cleared)")
	}
}

// TestConfirmerSingleSlot pins the pending-replacement semantics
// (the tui confirmer's single slot, tui/confirmer.go:70): a second
// Confirm REPLACES the pending request; the replaced confirm stays
// blocked; a later cancellation of the REPLACED confirm's ctx must
// NOT clear the request that holds the slot (the check-and-clear is
// if-still-mine) — so the slot holder stays answerable, and a
// further resolve reports false.
func TestConfirmerSingleSlot(t *testing.T) {
	c := NewConfirmer()
	c.bind(newHub())

	// Confirm#1 with a cancellable ctx: it goes pending.
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	res1 := startConfirm(t, c, ctx1, "first line")
	p1 := waitPending(t, c, nil)

	// Confirm#2 REPLACES it.
	res2 := startConfirm(t, c, context.Background(), "second line")
	p2 := waitPending(t, c, p1)
	if p2 == p1 {
		t.Fatal("Confirm#2 did not replace the pending request")
	}

	// Confirm#1 is still blocked: the replacement did not answer it.
	select {
	case r := <-res1:
		t.Fatalf("Confirm#1 returned %v after replacement, want it still blocked", r)
	default:
	}

	// Confirm#1's ctx cancellation NOW — while Confirm#2 holds the
	// slot: it returns the cancellation error, and the
	// check-if-still-mine must NOT clear Confirm#2's request.
	cancel1()
	r := readOutcome(t, res1, "Confirm#1 (cancelled after replacement)")
	if r.approved {
		t.Error("cancelled Confirm#1 approved, want false")
	}
	if r.err == nil || !strings.Contains(r.err.Error(), "web: confirmation cancelled") {
		t.Errorf("Confirm#1 error = %v, want it to contain %q", r.err, "web: confirmation cancelled")
	}
	c.mu.Lock()
	stillP2 := c.pending == p2
	c.mu.Unlock()
	if !stillP2 {
		t.Fatal("Confirm#1's cancellation cleared Confirm#2's pending request")
	}

	// Confirm#2 remains answerable: resolve(true) answers it.
	if !c.resolve(true) {
		t.Fatal("resolve(true) = false, want true (Confirm#2 holds the slot)")
	}
	r = readOutcome(t, res2, "Confirm#2")
	if !r.approved || r.err != nil {
		t.Errorf("Confirm#2 = (%v, %v), want (true, nil)", r.approved, r.err)
	}

	// A further resolve: nothing pending → false.
	if c.resolve(false) {
		t.Error("second resolve = true, want false (nothing pending)")
	}
}

// TestConfirmerGuardFailClosed pins the fail-closed re-decision: a
// line the guard cannot parse (unbalanced quotes) never reaches a
// prompt — Confirm returns the wrapped guard error. Unreachable in
// production (Runner.Run parses the line before asking); honest in
// tests: a security-adjacent component must not ask with missing
// policy metadata.
func TestConfirmerGuardFailClosed(t *testing.T) {
	c := NewConfirmer()
	c.bind(newHub())
	approved, err := c.Confirm(context.Background(), `echo "unbalanced`)
	if approved {
		t.Error("Confirm approved an unparseable line, want false")
	}
	if err == nil || !strings.Contains(err.Error(), "web: confirmer: guard") {
		t.Errorf("Confirm error = %v, want it to contain %q", err, "web: confirmer: guard")
	}
	// Fail-closed means no prompt: the slot stays empty.
	c.mu.Lock()
	pending := c.pending
	c.mu.Unlock()
	if pending != nil {
		t.Error("Confirm set a pending request for an unparseable line, want none")
	}
}

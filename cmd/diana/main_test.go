package main

import (
	"os"
	"testing"
)

// TestUseTUINonTTYStdinSelectsREPL covers the load-bearing fallback:
// when stdin is not a terminal (a pipe, as in the verbatim smoke ACs),
// the line-REPL path must be selected. A real TTY cannot be allocated
// in tests, so only the negative branch is exercised here.
func TestUseTUINonTTYStdinSelectsREPL(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	// Pipe stdin with a pipe stdout: not terminals, so REPL.
	if useTUI(r, w) {
		t.Error("useTUI(pipe, pipe) = true, want false (line-REPL path)")
	}
	// Pipe stdin with the process stdout (whatever it is): stdin alone
	// decides the negative branch.
	if useTUI(r, os.Stdout) {
		t.Error("useTUI(pipe, os.Stdout) = true, want false (line-REPL path)")
	}
}

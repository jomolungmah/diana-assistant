package main

import (
	"context"
	"testing"
)

// TestServeRequested pins the `diana serve` argv semantics: an EXACT
// match of the second argument only. "diana serve extra", "diana
// Serve" and "diana --serve" are all NOT serve mode and fall through
// to today's TTY/REPL selection unchanged.
func TestServeRequested(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{name: "serve subcommand", args: []string{"diana", "serve"}, want: true},
		{name: "no arguments", args: []string{"diana"}, want: false},
		{name: "wrong case", args: []string{"diana", "Serve"}, want: false},
		{name: "extra arguments", args: []string{"diana", "serve", "extra"}, want: false},
		{name: "flag-style", args: []string{"diana", "--serve"}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := serveRequested(tt.args); got != tt.want {
				t.Errorf("serveRequested(%q) = %v, want %v", tt.args, got, tt.want)
			}
		})
	}
}

// TestDenyConfirmer pins the web-mode shell confirmer: every
// confirm-tier command is refused with the exact error string the
// model relays ("tool shell failed: shell: confirm: <message>"), and
// never approved.
func TestDenyConfirmer(t *testing.T) {
	approved, err := denyConfirmer{}.Confirm(context.Background(), "rm -rf /")
	if approved {
		t.Error("denyConfirmer approved a command, want refusal")
	}
	if err == nil {
		t.Fatal("denyConfirmer returned a nil error, want the refusal error")
	}
	if want := "web UI cannot confirm shell commands yet"; err.Error() != want {
		t.Errorf("denyConfirmer error = %q, want exactly %q", err.Error(), want)
	}
}

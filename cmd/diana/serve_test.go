package main

import (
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

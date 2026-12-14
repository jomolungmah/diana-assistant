// Package cli implements diana's v1 channel: the interactive chat REPL.
//
// The REPL is driven by injected stdin/stdout, so it is testable
// without a TTY. User lines are routed to an *agent.Agent and the
// streamed reply is written to the output as it arrives. Commands:
// /quit and /exit end the session cleanly, /help lists the commands,
// and an empty line is ignored; anything else is sent to the agent.
// EOF on stdin is treated as /quit.
//
// ConfirmPrompt implements shell.Confirmer: it prints the command,
// asks "run? [y/N] ", and reads the answer from the same line source
// as the REPL loop. Both share a single bufio.Scanner (Lines), so an
// interleaved stdin sequence like "msg\ny\nnext\n" is consumed
// deterministically: the read loop and the confirm prompt take turns
// pulling lines from one buffer.
//
// Safety (AGENTS.md, verbatim): "Never read, modify, or commit .env
// files, credentials, or secrets." This package never sees the API
// key: it only carries user text and model output.
package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"diana/internal/agent"
	"diana/internal/model"
	"diana/internal/shell"
)

// helpText is printed by /help. It lists every command the REPL
// understands.
const helpText = `Commands:
  /quit  leave the REPL
  /exit  leave the REPL
  /help  show this help
`

// ConfirmPrompt must satisfy shell.Confirmer (compile-time check).
var _ shell.Confirmer = (*ConfirmPrompt)(nil)

// Lines is the single line source for a REPL session: one
// bufio.Scanner over stdin (or a test's in-memory reader), shared by
// the read loop and ConfirmPrompt so interleaved input is consumed in
// order. Do not create a second Scanner over the same reader; the two
// scanners would buffer independently and drop lines.
type Lines struct {
	sc *bufio.Scanner
}

// NewLines returns a Lines reading from r.
func NewLines(r io.Reader) *Lines {
	return &Lines{sc: bufio.NewScanner(r)}
}

// Read returns the next line without its trailing newline. At the end
// of the input it returns "", io.EOF.
func (l *Lines) Read() (string, error) {
	if !l.sc.Scan() {
		if err := l.sc.Err(); err != nil {
			return "", err
		}
		return "", io.EOF
	}
	return l.sc.Text(), nil
}

// ConfirmPrompt implements shell.Confirmer over a Lines source: it
// prints the command, asks "run? [y/N] ", and accepts "y" or "yes"
// (case-insensitive, whitespace-trimmed) as approval. Any other
// answer — including an empty one — denies the command. If the answer
// cannot be read (EOF or a read error) it returns an error, and the
// command does not run.
type ConfirmPrompt struct {
	lines *Lines
	out   io.Writer
}

// NewConfirmPrompt returns a ConfirmPrompt reading answers from lines
// and writing its question to out.
func NewConfirmPrompt(lines *Lines, out io.Writer) *ConfirmPrompt {
	return &ConfirmPrompt{lines: lines, out: out}
}

// Confirm implements shell.Confirmer.
func (p *ConfirmPrompt) Confirm(_ context.Context, line string) (bool, error) {
	fmt.Fprintf(p.out, "diana wants to run: %s\nrun? [y/N] ", line)
	answer, err := p.lines.Read()
	if err != nil {
		return false, fmt.Errorf("cli: reading confirmation answer: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}

// REPL is the interactive chat loop: it reads user lines, routes them
// to the agent, and streams the reply to its writer. An agent error is
// reported to the writer (as "error: ...") and the loop continues, so
// one failed turn cannot end the session; only /quit, /exit and stdin
// EOF end it.
type REPL struct {
	lines *Lines
	out   io.Writer
	agent *agent.Agent
	// midLine reports whether the output currently ends mid-line (the
	// last write did not end with a newline). The memory-tool info
	// line uses it to decide whether a leading newline is needed.
	midLine bool
}

// NewREPL returns a REPL reading lines from lines, writing to out, and
// running user messages on ag.
func NewREPL(lines *Lines, out io.Writer, ag *agent.Agent) *REPL {
	return &REPL{lines: lines, out: out, agent: ag}
}

// Run reads and processes lines until /quit, /exit or the end of the
// input (treated as /quit). It returns nil on a clean exit; a non-nil
// error means the line source itself failed.
func (r *REPL) Run(ctx context.Context) error {
	for {
		line, err := r.lines.Read()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil // stdin EOF is treated as /quit.
			}
			return fmt.Errorf("cli: reading input: %w", err)
		}
		line = strings.TrimSpace(line)
		switch line {
		case "":
			continue // empty line: ignored.
		case "/quit", "/exit":
			return nil
		case "/help":
			fmt.Fprint(r.out, helpText)
			continue
		default:
			r.chat(ctx, line)
		}
	}
}

// chat runs one user message through the agent, writing each streamed
// delta's content to the output as it arrives. The streamed reply is
// not newline-terminated, so a newline closes the line before anything
// else is written; an agent error is reported on its own line and the
// REPL keeps going. midLine tracks whether the output ends mid-line so
// an interleaved memory-tool info line (ToolUse) can close it first.
func (r *REPL) chat(ctx context.Context, line string) {
	_, err := r.agent.Run(ctx, line, func(d model.Delta) error {
		if d.Content == "" {
			return nil
		}
		if _, err := io.WriteString(r.out, d.Content); err != nil {
			return err
		}
		r.midLine = true
		return nil
	})
	fmt.Fprintln(r.out)
	r.midLine = false // the closing newline ends the line; the error line ends with \n too.
	if err != nil {
		fmt.Fprintf(r.out, "error: %v\n", err)
	}
}

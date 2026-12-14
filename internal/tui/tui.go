// Package tui implements diana's TUI channel: a Bubble Tea v2 chat
// interface built on the Elm architecture. It is active only when both
// stdin and stdout are terminals; cmd/diana selects it, and the line
// REPL in internal/cli is the unchanged non-TTY fallback.
//
// The model keeps a transcript of chat lines, the current streaming
// assistant buffer, the input line, and the UI state (idle, awaiting
// agent, awaiting confirm). Agent turns run as tea.Cmd goroutines:
// each streamed model.Delta content is sent to the program as a
// message and appended to the streaming buffer; the end of the turn
// finalizes the entry. An agent error renders as an "error: ..."
// transcript line and the session continues, mirroring internal/cli's
// REPL.
//
// The transcript is capped at maxTranscriptLines; the view is a plain
// joined string (no viewport component driven per delta), relying on
// bubbletea's render throttling.
//
// Confirmer implements shell.Confirmer by bridging the shell tool's
// confirmation question to the TUI's key handling; it is safe to call
// from the agent goroutine.
//
// Safety (AGENTS.md, verbatim): "Never read, modify, or commit .env
// files, credentials, or secrets." This package never sees the API key:
// it only carries user text and model output.
package tui

import (
	"context"
	"strings"

	"diana/internal/agent"
	"diana/internal/model"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// maxTranscriptLines caps the transcript: when more lines are appended,
// the oldest ones are dropped so memory and render cost stay bounded.
const maxTranscriptLines = 2000

// helpText is shown by /help. The command set is the same as the line
// REPL's.
const helpText = `Commands:
  /quit  leave diana
  /exit  leave diana
  /help  show this help`

// Transcript line roles.
const (
	roleYou   = "you"
	roleDiana = "diana"
	roleError = "error"
	roleNote  = "note"
)

// Minimal lipgloss styling: role labels and the prompt. The bubbletea
// renderer degrades these to the terminal's color profile, so colorless
// terminals render plain text and cannot crash or garble.
var (
	youLabelStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12"))
	dianaLabelStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("10"))
	errorLabelStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("9"))
	promptStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("12"))
)

// state is the UI state of the model.
type state int

const (
	stateIdle state = iota
	stateAwaitingAgent
	stateAwaitingConfirm
)

// line is one transcript entry.
type line struct {
	role string
	text string
}

// chatModel is the Elm model: transcript + streaming buffer + input +
// state. It is driven by tea.Msg values; tests construct it directly
// (no TTY needed) via newModel.
type chatModel struct {
	agent *agent.Agent
	conf  *Confirmer
	// ctx is the session context handed to every agent turn; nil means
	// context.Background (tests construct the model directly).
	ctx context.Context
	// send delivers messages produced by goroutines (agent turns) to
	// the program. Set by Run; tests inject a recorder.
	send func(tea.Msg)

	transcript     []line
	stream         strings.Builder
	input          string
	state          state
	pendingConfirm string
}

// chatModel satisfies the tea.Model interface (compile-time check).
var _ tea.Model = (*chatModel)(nil)

// newModel returns a model running ag, with conf as its shell
// confirmer and send as its message sender.
func newModel(ag *agent.Agent, conf *Confirmer, send func(tea.Msg)) *chatModel {
	return &chatModel{agent: ag, conf: conf, send: send}
}

// Run constructs and runs the TUI program. It blocks until the session
// ends (/quit, /exit, program error, or ctx cancellation) and returns
// the program's error; a clean exit returns nil.
func Run(ctx context.Context, ag *agent.Agent, conf *Confirmer) error {
	var p *tea.Program
	m := newModel(ag, conf, func(msg tea.Msg) { p.Send(msg) })
	m.ctx = ctx
	p = tea.NewProgram(m, tea.WithContext(ctx))
	conf.bind(p)
	_, err := p.Run()
	return err
}

// Init implements tea.Model.
func (m *chatModel) Init() tea.Cmd { return nil }

// Update implements tea.Model.
func (m *chatModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return m.onKey(msg.Key())
	case agentDeltaMsg:
		if m.state == stateAwaitingAgent {
			m.stream.WriteString(msg.content)
		}
		return m, nil
	case agentDoneMsg:
		return m.finishTurn(msg.err)
	case confirmMsg:
		m.state = stateAwaitingConfirm
		m.pendingConfirm = msg.line
		return m, nil
	}
	return m, nil
}

// onKey handles a key press. Ctrl+C quits in every state: the terminal
// runs in raw mode, so ^C never becomes SIGINT — ultraviolet decodes
// ETX (0x03) as a key press with Code 'c' and the ModCtrl modifier set
// (and empty Text), and bubbletea v2 delivers it here. Without this
// branch the user could not quit during a long agent turn or a
// confirmation prompt.
//
// While awaiting confirmation every other key is consumed: "y"/"Y"
// approves, anything else denies (the TUI mirrors cli.ConfirmPrompt
// semantics — only an explicit yes approves). Answering does NOT
// return to idle: the agent turn is still running (the tool call
// continues inside agent.Run), so the model goes back to
// stateAwaitingAgent and only agentDoneMsg ends it. While the agent
// runs, keys are ignored so a second turn cannot be started on the
// busy agent.
func (m *chatModel) onKey(key tea.Key) (tea.Model, tea.Cmd) {
	if key.Code == 'c' && key.Mod&tea.ModCtrl != 0 {
		return m, tea.Quit
	}
	switch m.state {
	case stateAwaitingConfirm:
		approve := key.Text == "y" || key.Text == "Y"
		m.conf.resolve(approve)
		m.state = stateAwaitingAgent // the agent turn is still active.
		m.pendingConfirm = ""
		return m, nil
	case stateAwaitingAgent:
		return m, nil
	}
	switch {
	case key.Code == tea.KeyEnter:
		return m.submit()
	case key.Code == tea.KeyBackspace:
		runes := []rune(m.input)
		if len(runes) > 0 {
			m.input = string(runes[:len(runes)-1])
		}
		return m, nil
	case key.Text != "":
		m.input += key.Text
		return m, nil
	}
	return m, nil
}

// submit handles the Enter key: commands run locally, anything else is
// routed to the agent as a tea.Cmd. An empty submit is ignored.
func (m *chatModel) submit() (tea.Model, tea.Cmd) {
	text := strings.TrimSpace(m.input)
	m.input = ""
	switch {
	case text == "":
		return m, nil // empty submit: ignored.
	case text == "/quit", text == "/exit":
		return m, tea.Quit
	case text == "/help":
		m.appendLine(line{role: roleNote, text: helpText})
		return m, nil
	}
	m.appendLine(line{role: roleYou, text: text})
	m.stream.Reset()
	m.state = stateAwaitingAgent
	return m, m.runAgent(text)
}

// runAgent returns the tea.Cmd that runs one agent turn: streamed
// delta contents are sent to the program as agentDeltaMsg, and the end
// of the turn is sent as agentDoneMsg.
func (m *chatModel) runAgent(text string) tea.Cmd {
	ag := m.agent
	send := m.send
	ctx := m.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return func() tea.Msg {
		_, err := ag.Run(ctx, text, func(d model.Delta) error {
			if d.Content == "" {
				return nil
			}
			send(agentDeltaMsg{content: d.Content})
			return nil
		})
		send(agentDoneMsg{err: err})
		return nil
	}
}

// finishTurn finalizes the streaming buffer as a transcript entry and
// reports any agent error as an "error: ..." line; the session then
// continues.
func (m *chatModel) finishTurn(err error) (tea.Model, tea.Cmd) {
	if content := m.stream.String(); content != "" {
		m.appendLine(line{role: roleDiana, text: content})
	}
	m.stream.Reset()
	if err != nil {
		m.appendLine(line{role: roleError, text: err.Error()})
	}
	m.state = stateIdle
	return m, nil
}

// appendLine appends a transcript line, dropping the oldest lines so
// the transcript never exceeds maxTranscriptLines.
func (m *chatModel) appendLine(l line) {
	m.transcript = append(m.transcript, l)
	if n := len(m.transcript); n > maxTranscriptLines {
		trimmed := make([]line, maxTranscriptLines)
		copy(trimmed, m.transcript[n-maxTranscriptLines:])
		m.transcript = trimmed
	}
}

// View implements tea.Model: the transcript, the streaming buffer (if
// any), and the input prompt, joined as a plain string.
func (m *chatModel) View() tea.View {
	var b strings.Builder
	for _, l := range m.transcript {
		b.WriteString(renderLine(l))
		b.WriteByte('\n')
	}
	if m.state == stateAwaitingAgent && m.stream.Len() > 0 {
		b.WriteString(renderLine(line{role: roleDiana, text: m.stream.String()}))
		b.WriteByte('\n')
	}
	if m.state == stateAwaitingConfirm {
		b.WriteString("diana wants to run: " + m.pendingConfirm + "\n")
		b.WriteString("press y to approve, any other key to deny [y/N] ")
		return tea.NewView(b.String())
	}
	b.WriteString(promptStyle.Render("> ") + m.input)
	return tea.NewView(b.String())
}

// renderLine renders one transcript line with its styled role label.
func renderLine(l line) string {
	switch l.role {
	case roleYou:
		return youLabelStyle.Render(roleYou) + ": " + l.text
	case roleDiana:
		return dianaLabelStyle.Render(roleDiana) + ": " + l.text
	case roleError:
		return errorLabelStyle.Render(roleError) + ": " + l.text
	default: // roleNote and anything else: plain text.
		return l.text
	}
}

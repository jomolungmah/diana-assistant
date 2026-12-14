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
// The transcript is capped at maxTranscriptLines. The view is a
// fullscreen layout in bubbletea's alternate screen buffer: a one-line
// status pinned at the top, a message pane of word-wrapped screen
// lines with PageUp/PageDown/Home/End scrolling and follow-by-default
// (the newest lines), and the input prompt (or the confirmation
// prompt) pinned at the bottom. Only the visible window of the
// wrapped transcript is rendered.
//
// Confirmer implements shell.Confirmer by bridging the shell tool's
// confirmation question to the TUI's key handling; it is safe to call
// from the agent goroutine. ToolUseBridge plays the same bridging role
// for agent tool dispatch events: memory-tool calls render one info
// line each in the transcript; file/shell tools stay silent.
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

// Default terminal size until the first tea.WindowSizeMsg arrives; it
// mirrors bubbletea's own fallback defaults.
const (
	defaultWidth  = 80
	defaultHeight = 24
)

// helpText is shown by /help. The command set is the same as the line
// REPL's.
const helpText = `Commands:
  /quit  leave diana
  /exit  leave diana
  /help  show this help`

// Transcript line roles.
const (
	roleYou    = "you"
	roleDiana  = "diana"
	roleError  = "error"
	roleNote   = "note"
	roleMemory = "memory"
)

// Minimal lipgloss styling: role labels and the prompt. The bubbletea
// renderer degrades these to the terminal's color profile, so colorless
// terminals render plain text and cannot crash or garble.
var (
	youLabelStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12"))
	dianaLabelStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("10"))
	errorLabelStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("9"))
	memoryLabelStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("14"))
	promptStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("12"))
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
// state + terminal size + scroll offset. It is driven by tea.Msg
// values; tests construct it directly (no TTY needed) via newModel.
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

	// Terminal size in cells; defaults to 80x24 until the first
	// tea.WindowSizeMsg arrives.
	width  int
	height int
	// wrapped is the flattened wrapped transcript: the screen lines
	// of every transcript entry after word-wrapping at the current
	// pane width. It is kept in lockstep with transcript:
	// entryWrapped[i] records how many wrapped lines transcript[i]
	// contributed, so trimming the transcript can drop exactly the
	// matching wrapped lines.
	wrapped      []string
	entryWrapped []int
	// scrollOffset is the number of wrapped screen lines BELOW the
	// message-pane viewport bottom — the slack between the viewport
	// and the newest content. scrollOffset == 0 is follow mode
	// (viewport pinned to the newest lines); a larger offset moves
	// the viewport toward older lines.
	scrollOffset int
}

// chatModel satisfies the tea.Model interface (compile-time check).
var _ tea.Model = (*chatModel)(nil)

// newModel returns a model running ag, with conf as its shell
// confirmer and send as its message sender. The terminal size starts
// at the defaults until the first tea.WindowSizeMsg arrives.
func newModel(ag *agent.Agent, conf *Confirmer, send func(tea.Msg)) *chatModel {
	return &chatModel{
		agent:  ag,
		conf:   conf,
		send:   send,
		width:  defaultWidth,
		height: defaultHeight,
	}
}

// Run constructs and runs the TUI program. It blocks until the session
// ends (/quit, /exit, program error, or ctx cancellation) and returns
// the program's error; a clean exit returns nil. The toolUse bridge is
// bound next to the confirmer: agent tool dispatch events arrive on
// the program as toolUseMsg.
func Run(ctx context.Context, ag *agent.Agent, conf *Confirmer, toolUse *ToolUseBridge) error {
	var p *tea.Program
	m := newModel(ag, conf, func(msg tea.Msg) { p.Send(msg) })
	m.ctx = ctx
	p = tea.NewProgram(m, tea.WithContext(ctx))
	conf.bind(p)
	toolUse.bind(p)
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
	case tea.WindowSizeMsg:
		return m.onWindowSize(msg)
	case agentDeltaMsg:
		if m.state == stateAwaitingAgent {
			if m.scrollOffset > 0 {
				// The view is detached: the streaming entry grows
				// below the viewport, so grow the offset by the
				// same line count to keep the viewport on the
				// same lines.
				before := m.streamLines()
				m.stream.WriteString(msg.content)
				m.scrollOffset += m.streamLines() - before
			} else {
				m.stream.WriteString(msg.content)
			}
		}
		return m, nil
	case agentDoneMsg:
		return m.finishTurn(msg.err)
	case toolUseMsg:
		return m.onToolUse(msg)
	case confirmMsg:
		m.state = stateAwaitingConfirm
		m.pendingConfirm = msg.line
		return m, nil
	}
	return m, nil
}

// onWindowSize handles a terminal size report (sent once at startup
// and on every resize): non-positive dimensions are ignored and the
// current size kept; a valid message updates the size, re-wraps the
// flattened transcript at the new pane width, and clamps the scroll
// offset back into range.
func (m *chatModel) onWindowSize(msg tea.WindowSizeMsg) (tea.Model, tea.Cmd) {
	if msg.Width <= 0 || msg.Height <= 0 {
		return m, nil
	}
	m.width = msg.Width
	m.height = msg.Height
	m.rewrap()
	m.clampScroll()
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
//
// In stateIdle the scroll keys (PageUp/PageDown/Home/End) move the
// message-pane viewport; they are handled only there, matching the
// 012 discipline of ignoring keys while a turn runs.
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
	case key.Code == tea.KeyPgUp:
		m.pageUp()
		return m, nil
	case key.Code == tea.KeyPgDown:
		m.pageDown()
		return m, nil
	case key.Code == tea.KeyHome:
		m.scrollOffset = m.maxScrollOffset()
		return m, nil
	case key.Code == tea.KeyEnd:
		m.scrollOffset = 0 // newest: follow resumes.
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
		// The streaming entry at the bottom of the pane becomes a
		// finalized transcript entry with identical wrapped lines:
		// nothing new is appended below the viewport, so finalize
		// without the detached-append offset bump (pushWrapped) —
		// the view must not move.
		l := line{role: roleDiana, text: content}
		m.pushWrapped(l, wrapEntry(l, m.paneWidth()))
	}
	m.stream.Reset()
	if err != nil {
		m.appendLine(line{role: roleError, text: err.Error()})
	}
	m.state = stateIdle
	return m, nil
}

// onToolUse handles one agent tool dispatch event: memory tools render
// one info line per call; file/shell tools stay silent. Events are
// processed only while awaiting the agent (the same discipline as
// agentDeltaMsg); events in any other state are ignored.
//
// A non-empty stream is finalized as a diana entry via pushWrapped
// BEFORE the info line — never finalize an empty stream — and
// pushWrapped (no offset bump) is correct because the finalized entry
// replaces stream content the view already showed. The info line is
// NEW content below a possibly-detached viewport, so it goes through
// appendLine (offset bump when detached). Deltas after the event
// accumulate into the fresh (reset) stream; agentDoneMsg finalizes the
// last stream exactly as before.
func (m *chatModel) onToolUse(msg toolUseMsg) (tea.Model, tea.Cmd) {
	if m.state != stateAwaitingAgent {
		return m, nil
	}
	if !isMemoryToolName(msg.ev.Name) {
		return m, nil
	}
	if m.stream.Len() > 0 {
		l := line{role: roleDiana, text: m.stream.String()}
		m.pushWrapped(l, wrapEntry(l, m.paneWidth()))
		m.stream.Reset()
	}
	m.appendLine(line{role: roleMemory, text: formatToolUseInfo(msg.ev)})
	return m, nil
}

// appendLine appends a transcript line: the rendered line is wrapped
// at the current pane width and its screen lines appended to the
// flattened transcript. While the view is detached (scrollOffset >
// 0), the offset grows by the appended line count so the viewport
// stays on the same lines.
func (m *chatModel) appendLine(l line) {
	wl := wrapEntry(l, m.paneWidth())
	m.pushWrapped(l, wl)
	if m.scrollOffset > 0 {
		m.scrollOffset += len(wl)
	}
}

// pushWrapped appends the entry and its wrapped lines to the flattened
// transcript, dropping the oldest entries so the transcript never
// exceeds maxTranscriptLines. Unlike appendLine it does not touch the
// scroll offset: callers that append content BELOW a detached
// viewport use appendLine; callers replacing content the view already
// showed (the streaming finalization in finishTurn) use this directly.
func (m *chatModel) pushWrapped(l line, wl []string) {
	m.transcript = append(m.transcript, l)
	m.wrapped = append(m.wrapped, wl...)
	m.entryWrapped = append(m.entryWrapped, len(wl))
	if n := len(m.transcript); n > maxTranscriptLines {
		m.trimTranscript(n - maxTranscriptLines)
	}
}

// trimTranscript drops the oldest transcript entries together with
// their wrapped lines, so the transcript fits maxTranscriptLines again.
func (m *chatModel) trimTranscript(drop int) {
	dropped := 0
	for _, n := range m.entryWrapped[:drop] {
		dropped += n
	}
	m.transcript = append([]line(nil), m.transcript[drop:]...)
	m.wrapped = append([]string(nil), m.wrapped[dropped:]...)
	m.entryWrapped = append([]int(nil), m.entryWrapped[drop:]...)
}

// rewrap re-wraps the whole flattened transcript at the current pane
// width; used after a resize (rare).
func (m *chatModel) rewrap() {
	m.wrapped = nil
	m.entryWrapped = m.entryWrapped[:0]
	for _, l := range m.transcript {
		wl := wrapEntry(l, m.paneWidth())
		m.wrapped = append(m.wrapped, wl...)
		m.entryWrapped = append(m.entryWrapped, len(wl))
	}
}

// clampScroll keeps the scroll offset within [0, maxScrollOffset].
func (m *chatModel) clampScroll() {
	m.scrollOffset = max(0, min(m.scrollOffset, m.maxScrollOffset()))
}

// maxScrollOffset is the largest scroll offset: the viewport pinned
// to the oldest lines.
func (m *chatModel) maxScrollOffset() int {
	return max(0, len(m.wrapped)-m.paneHeight())
}

// pageUp detaches follow mode and scrolls one page toward the
// oldest lines.
func (m *chatModel) pageUp() {
	m.scrollOffset = min(m.scrollOffset+m.paneHeight(), m.maxScrollOffset())
}

// pageDown scrolls one page toward the newest lines; reaching the
// bottom (offset 0) resumes follow mode.
func (m *chatModel) pageDown() {
	m.scrollOffset = max(0, m.scrollOffset-m.paneHeight())
}

// View implements tea.Model: the fullscreen layout — a one-line
// status pinned at the top, the visible message pane (the scroll
// window over the wrapped transcript plus the in-progress streaming
// entry, if any), and the bottom line: the input prompt, or the two
// confirmation lines while awaiting confirm. The View sets AltScreen
// so bubbletea takes over the alternate screen buffer; the renderer
// exits it automatically when the program quits.
func (m *chatModel) View() tea.View {
	var b strings.Builder
	b.WriteString(m.statusLine())
	b.WriteByte('\n')
	b.WriteString(strings.Join(m.visiblePane(), "\n"))
	b.WriteByte('\n')
	if m.state == stateAwaitingConfirm {
		b.WriteString("diana wants to run: " + m.pendingConfirm + "\n")
		b.WriteString("press y to approve, any other key to deny [y/N] ")
	} else {
		b.WriteString(promptStyle.Render("> ") + m.input)
	}
	v := tea.NewView(b.String())
	v.AltScreen = true
	return v
}

// statusLine is the one-line status pinned at the top of the view.
func (m *chatModel) statusLine() string {
	switch m.state {
	case stateAwaitingAgent:
		return "diana: thinking..."
	case stateAwaitingConfirm:
		return "diana: confirm"
	default: // stateIdle
		return "diana: idle"
	}
}

// paneWidth is the message-pane width: the full terminal width (no
// borders or padding).
func (m *chatModel) paneWidth() int { return m.width }

// paneHeight is the message-pane height: the terminal height minus
// the status line and the bottom lines (1 normally, 2 while the
// confirmation prompt is up), at least 1.
func (m *chatModel) paneHeight() int {
	bottomLines := 1
	if m.state == stateAwaitingConfirm {
		bottomLines = 2
	}
	return max(1, m.height-1-bottomLines)
}

// wrapEntry word-wraps one rendered transcript line at the given
// width and splits the result into screen lines. lipgloss.Wrap
// preserves ANSI styles and embedded newlines, and hard-wraps words
// longer than the width.
func wrapEntry(l line, width int) []string {
	return strings.Split(lipgloss.Wrap(renderLine(l), width, ""), "\n")
}

// streamLines is the number of wrapped screen lines the in-progress
// streaming entry occupies in the view (0 when the buffer is empty).
func (m *chatModel) streamLines() int {
	if m.stream.Len() == 0 {
		return 0
	}
	return len(wrapEntry(line{role: roleDiana, text: m.stream.String()}, m.paneWidth()))
}

// visiblePane returns the wrapped screen lines of the message pane:
// the scroll window over the flattened transcript, plus the
// in-progress streaming entry (when the model awaits the agent and
// the buffer is non-empty) as one more wrapped entry computed here.
// The cost is O(paneHeight + stream size), not O(transcript).
func (m *chatModel) visiblePane() []string {
	var stream []string
	if m.state == stateAwaitingAgent && m.stream.Len() > 0 {
		stream = wrapEntry(line{role: roleDiana, text: m.stream.String()}, m.paneWidth())
	}
	total := len(m.wrapped) + len(stream)
	paneHeight := m.paneHeight()
	start := total - paneHeight - m.scrollOffset
	if start < 0 {
		start = 0
	}
	end := start + paneHeight
	if end > total {
		end = total
	}
	if start >= end {
		return nil
	}
	pane := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		if i < len(m.wrapped) {
			pane = append(pane, m.wrapped[i])
		} else {
			pane = append(pane, stream[i-len(m.wrapped)])
		}
	}
	return pane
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
	case roleMemory:
		return memoryLabelStyle.Render(roleMemory) + ": " + l.text
	default: // roleNote and anything else: plain text.
		return l.text
	}
}

package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"diana/internal/agent"
	"diana/internal/model"

	tea "charm.land/bubbletea/v2"
)

// fakeModel is an agent.Model that streams canned deltas and returns a
// canned error. The error is consumed by the first Stream call, so a
// test can fail one turn and let the next succeed. The hook, when set,
// runs between deltas (after each one but the last) so a test can
// interrupt a mid-stream agent turn.
type fakeModel struct {
	deltas  []string
	err     error
	hook    func()
	gotUser []string // user messages seen by the model, in order
}

func (f *fakeModel) Stream(ctx context.Context, req model.ChatRequest, onDelta func(model.Delta) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Record the newest user message of the request (the request
	// carries the whole history, so scan backwards for the first user
	// message).
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			f.gotUser = append(f.gotUser, req.Messages[i].Content)
			break
		}
	}
	err := f.err
	f.err = nil
	for i, d := range f.deltas {
		if derr := onDelta(model.Delta{Content: d}); derr != nil {
			return derr
		}
		if f.hook != nil && i < len(f.deltas)-1 {
			f.hook()
		}
	}
	return err
}

// recorder collects the messages that goroutines under test send to
// the program. Tests run the tea.Cmd they test synchronously, so no
// locking is needed.
type recorder struct {
	msgs []tea.Msg
}

func (r *recorder) send(msg tea.Msg) { r.msgs = append(r.msgs, msg) }

// syncRecorder is a message recorder safe for concurrent use: the
// goroutine under test sends while the test goroutine snapshots.
type syncRecorder struct {
	mu   sync.Mutex
	msgs []tea.Msg
}

func (r *syncRecorder) send(msg tea.Msg) {
	r.mu.Lock()
	r.msgs = append(r.msgs, msg)
	r.mu.Unlock()
}

// snapshot returns the messages recorded so far, in order.
func (r *syncRecorder) snapshot() []tea.Msg {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]tea.Msg, len(r.msgs))
	copy(out, r.msgs)
	return out
}

// drain feeds every recorded message into the model.
func drain(m *chatModel, r *recorder) {
	for _, msg := range r.msgs {
		m.Update(msg)
	}
	r.msgs = nil
}

// typeString feeds each rune of s to the model as a key press.
func typeString(m *chatModel, s string) {
	for _, r := range s {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

// pressEnter feeds the Enter key and returns the resulting command.
func pressEnter(m *chatModel) tea.Cmd {
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	return cmd
}

// pressKey feeds one printable key and returns the resulting command.
func pressKey(m *chatModel, r rune) tea.Cmd {
	_, cmd := m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	return cmd
}

// newTestModel returns a model wired to fm with a message recorder.
func newTestModel(fm *fakeModel) (*chatModel, *recorder) {
	rec := &recorder{}
	ag := &agent.Agent{Model: fm, ModelName: "test-model", Registry: agent.NewRegistry()}
	return newModel(ag, NewConfirmer(), rec.send), rec
}

func TestSubmitRoutesMessageToAgent(t *testing.T) {
	fm := &fakeModel{deltas: []string{"ok"}}
	m, rec := newTestModel(fm)

	typeString(m, "hello")
	cmd := pressEnter(m)

	if m.state != stateAwaitingAgent {
		t.Fatalf("state after submit = %d, want stateAwaitingAgent", m.state)
	}
	if len(m.transcript) != 1 || m.transcript[0].role != roleYou || m.transcript[0].text != "hello" {
		t.Fatalf("transcript after submit = %#v, want one %q line", m.transcript, "you: hello")
	}
	if m.input != "" {
		t.Errorf("input after submit = %q, want empty", m.input)
	}
	if cmd == nil {
		t.Fatal("submit returned no command; the agent turn must run as a tea.Cmd")
	}

	cmd() // run the agent turn synchronously; its messages land in rec
	drain(m, rec)

	if len(fm.gotUser) != 1 || fm.gotUser[0] != "hello" {
		t.Fatalf("fake agent saw user messages %v, want [hello]", fm.gotUser)
	}
	if m.state != stateIdle {
		t.Fatalf("state after turn = %d, want stateIdle", m.state)
	}
	last := m.transcript[len(m.transcript)-1]
	if last.role != roleDiana || last.text != "ok" {
		t.Fatalf("last transcript line = %#v, want %q", last, "diana: ok")
	}
}

func TestStreamedDeltasAccumulateIntoTranscript(t *testing.T) {
	fm := &fakeModel{deltas: []string{"Hel", "lo ", "there"}}
	m, rec := newTestModel(fm)

	typeString(m, "hi")
	cmd := pressEnter(m)
	if cmd == nil {
		t.Fatal("submit returned no command")
	}
	if len(rec.msgs) != 0 {
		t.Fatalf("messages recorded before running the command: %d", len(rec.msgs))
	}
	cmd()                   // run the turn synchronously; deltas + done land in rec
	if len(rec.msgs) != 4 { // three deltas + done
		t.Fatalf("recorded %d messages, want 4 (3 deltas + done)", len(rec.msgs))
	}

	// After the first delta only, the view shows the partial buffer.
	m.Update(rec.msgs[0])
	if view := m.View().Content; !strings.Contains(view, "Hel") {
		t.Errorf("view during streaming = %q, want it to contain the partial buffer %q", view, "Hel")
	}
	// Feed the remaining messages (the first delta is already in).
	for _, msg := range rec.msgs[1:] {
		m.Update(msg)
	}
	rec.msgs = nil

	last := m.transcript[len(m.transcript)-1]
	if last.role != roleDiana || last.text != "Hello there" {
		t.Fatalf("final transcript line = %#v, want %q", last, "diana: Hello there")
	}
	// The finalized buffer must not linger as a streaming line.
	if view := m.View().Content; strings.Count(view, "Hello there") != 1 {
		t.Errorf("view after turn = %q, want the reply exactly once", view)
	}
}

func TestAgentErrorRendersLineAndSessionContinues(t *testing.T) {
	fm := &fakeModel{err: errors.New("boom")}
	m, rec := newTestModel(fm)

	typeString(m, "first")
	cmd := pressEnter(m)
	cmd()
	drain(m, rec)

	if len(m.transcript) != 2 {
		t.Fatalf("transcript after failed turn = %#v, want you + error lines", m.transcript)
	}
	errLine := m.transcript[1]
	if errLine.role != roleError || !strings.Contains(errLine.text, "boom") {
		t.Fatalf("error line = %#v, want an %q line mentioning the agent error", errLine, "error")
	}
	view := m.View().Content
	// The label is lipgloss-styled, so ANSI codes sit between "error"
	// and the colon: check the pieces that survive styling.
	if !strings.Contains(view, "error") || !strings.Contains(view, "agent: model stream: boom") {
		t.Errorf("view = %q, want it to render the error line", view)
	}
	if m.state != stateIdle {
		t.Fatalf("state after failed turn = %d, want stateIdle (session continues)", m.state)
	}

	// The session continues: a second submit succeeds.
	fm.deltas = []string{"second reply"}
	typeString(m, "second")
	cmd2 := pressEnter(m)
	cmd2()
	drain(m, rec)

	if len(fm.gotUser) != 2 || fm.gotUser[1] != "second" {
		t.Fatalf("fake agent saw user messages %v, want [first second]", fm.gotUser)
	}
	last := m.transcript[len(m.transcript)-1]
	if last.role != roleDiana || last.text != "second reply" {
		t.Fatalf("last transcript line = %#v, want %q", last, "diana: second reply")
	}
}

func TestQuitAndExitEndSession(t *testing.T) {
	for _, text := range []string{"/quit", "/exit"} {
		t.Run(text, func(t *testing.T) {
			m, _ := newTestModel(&fakeModel{})
			typeString(m, text)
			cmd := pressEnter(m)
			if cmd == nil {
				t.Fatalf("%s returned no command, want tea.Quit", text)
			}
			msg := cmd()
			if _, ok := msg.(tea.QuitMsg); !ok {
				t.Fatalf("%s command returned %T, want tea.QuitMsg", text, msg)
			}
		})
	}
}

func TestHelpShowsCommands(t *testing.T) {
	m, _ := newTestModel(&fakeModel{})
	typeString(m, "/help")
	cmd := pressEnter(m)
	if cmd != nil {
		t.Errorf("/help returned command %v, want nil", cmd)
	}
	view := m.View().Content
	for _, want := range []string{"Commands", "/quit", "/exit", "/help"} {
		if !strings.Contains(view, want) {
			t.Errorf("view = %q, want it to contain %q", view, want)
		}
	}
}

func TestEmptySubmitIgnored(t *testing.T) {
	m, _ := newTestModel(&fakeModel{})

	if cmd := pressEnter(m); cmd != nil {
		t.Errorf("empty submit returned command %v, want nil", cmd)
	}
	if m.state != stateIdle || len(m.transcript) != 0 {
		t.Fatalf("state = %d, transcript = %#v; empty submit must be ignored", m.state, m.transcript)
	}

	// Whitespace-only input trims to empty and is ignored too.
	typeString(m, "   ")
	if cmd := pressEnter(m); cmd != nil {
		t.Errorf("whitespace submit returned command %v, want nil", cmd)
	}
	if len(m.transcript) != 0 {
		t.Fatalf("transcript = %#v, want empty", m.transcript)
	}
}

func TestTranscriptCap(t *testing.T) {
	if maxTranscriptLines != 2000 {
		t.Fatalf("maxTranscriptLines = %d, want 2000", maxTranscriptLines)
	}
	m, _ := newTestModel(&fakeModel{})
	for i := 0; i < 2500; i++ {
		m.appendLine(line{role: roleYou, text: fmt.Sprintf("line %d", i)})
	}
	if len(m.transcript) != maxTranscriptLines {
		t.Fatalf("transcript length = %d, want %d", len(m.transcript), maxTranscriptLines)
	}
	if got := m.transcript[0].text; got != "line 500" {
		t.Errorf("oldest kept line = %q, want %q (older lines must be dropped)", got, "line 500")
	}
	if got := m.transcript[len(m.transcript)-1].text; got != "line 2499" {
		t.Errorf("newest line = %q, want %q", got, "line 2499")
	}
}

func TestInputEditing(t *testing.T) {
	m, _ := newTestModel(&fakeModel{})
	typeString(m, "abc")
	if m.input != "abc" {
		t.Fatalf("input = %q, want %q", m.input, "abc")
	}
	pressKey(m, tea.KeyBackspace)
	if m.input != "ab" {
		t.Fatalf("input after backspace = %q, want %q", m.input, "ab")
	}
	if view := m.View().Content; !strings.Contains(view, "ab") {
		t.Errorf("view = %q, want it to contain the input %q", view, "ab")
	}
}

// pressCtrlC feeds the key press ultraviolet decodes from ETX (0x03):
// Code 'c' with the ModCtrl modifier set and empty Text (bubbletea v2
// delivers ^C as a keystroke in raw mode; there is no SIGINT).
func pressCtrlC(m *chatModel) tea.Cmd {
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	return cmd
}

// assertQuitCmd asserts the command is tea.Quit.
func assertQuitCmd(t *testing.T, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		t.Fatal("ctrl+c returned no command, want tea.Quit")
	}
	msg := cmd()
	if _, ok := msg.(tea.QuitMsg); !ok {
		t.Fatalf("ctrl+c command returned %T, want tea.QuitMsg", msg)
	}
}

func TestCtrlCQuitsInEveryState(t *testing.T) {
	// Idle.
	m, _ := newTestModel(&fakeModel{})
	assertQuitCmd(t, pressCtrlC(m))

	// Awaiting agent: a turn is in flight — ctrl+c must still quit.
	m2, _ := newTestModel(&fakeModel{})
	typeString(m2, "hi")
	pressEnter(m2)
	if m2.state != stateAwaitingAgent {
		t.Fatalf("state = %d, want stateAwaitingAgent", m2.state)
	}
	assertQuitCmd(t, pressCtrlC(m2))

	// Awaiting confirm.
	m3 := newModel(&agent.Agent{ModelName: "test-model", Registry: agent.NewRegistry()}, NewConfirmer(), func(tea.Msg) {})
	m3.Update(confirmMsg{line: "rm -rf x", resp: make(chan bool, 1)})
	if m3.state != stateAwaitingConfirm {
		t.Fatalf("state = %d, want stateAwaitingConfirm", m3.state)
	}
	assertQuitCmd(t, pressCtrlC(m3))

	// Sanity: a plain 'c' is ordinary input and must NOT quit.
	m4, _ := newTestModel(&fakeModel{})
	typeString(m4, "c")
	if m4.input != "c" {
		t.Fatalf("input = %q, want %q (plain c must append)", m4.input, "c")
	}
	if cmd := pressEnter(m4); cmd == nil {
		t.Fatal("submitting 'c' returned no command, want the agent turn command")
	}
}

// TestConfirmMidTurnKeepsReplyAndBlocksSecondSubmit is the end-to-end
// confirm flow: submit → the agent streams part of its reply → the
// shell tool asks for confirmation → the user answers y → the rest of
// the reply streams → the turn ends. The full reply must appear as
// exactly ONE finalized transcript entry, and a second submit while
// the turn runs must be ignored (no concurrent agent.Run).
func TestConfirmMidTurnKeepsReplyAndBlocksSecondSubmit(t *testing.T) {
	prog := newFakeProgram()
	conf := NewConfirmer()
	conf.bind(prog)

	fm := &fakeModel{deltas: []string{"before ", "after "}}
	var (
		approved   bool
		confirmErr error
	)
	fm.hook = func() {
		approved, confirmErr = conf.Confirm(context.Background(), "rm -rf x")
	}

	rec := &syncRecorder{}
	ag := &agent.Agent{Model: fm, ModelName: "test-model", Registry: agent.NewRegistry()}
	m := newModel(ag, conf, rec.send)

	typeString(m, "go")
	cmd := pressEnter(m)
	if cmd == nil {
		t.Fatal("submit returned no command")
	}
	cmdDone := make(chan struct{})
	go func() {
		cmd()
		close(cmdDone)
	}()

	// The turn reaches Confirm after streaming "before ".
	cmsg := nextConfirmMsg(t, prog)

	// Feed the pre-confirm delta while the model awaits the agent.
	for _, msg := range rec.snapshot() {
		m.Update(msg)
	}
	if got := m.stream.String(); got != "before " {
		t.Fatalf("stream buffer = %q, want %q", got, "before ")
	}

	// A second submit while the turn is running must be ignored.
	typeString(m, "next")
	if cmd2 := pressEnter(m); cmd2 != nil {
		t.Error("second submit during a running turn returned a command, want it ignored")
	}
	if len(fm.gotUser) != 1 {
		t.Errorf("fake agent saw %d user messages, want 1 (no concurrent agent.Run)", len(fm.gotUser))
	}

	// The confirm prompt appears; answer y.
	m.Update(cmsg)
	if m.state != stateAwaitingConfirm {
		t.Fatalf("state = %d, want stateAwaitingConfirm", m.state)
	}
	if view := m.View().Content; !strings.Contains(view, "rm -rf x") {
		t.Errorf("view = %q, want it to show the command", view)
	}
	pressKey(m, 'y')
	if m.state != stateAwaitingAgent {
		t.Fatalf("state after y = %d, want stateAwaitingAgent (turn still active)", m.state)
	}

	// The turn finishes: the post-confirm delta and the done message.
	<-cmdDone
	if !approved || confirmErr != nil {
		t.Fatalf("Confirm resolved with (%v, %v), want (true, nil)", approved, confirmErr)
	}
	msgs := rec.snapshot()
	if len(msgs) != 3 { // "before " delta, "after " delta, done
		t.Fatalf("recorded %d messages, want 3", len(msgs))
	}
	for _, msg := range msgs[1:] {
		m.Update(msg)
	}

	// Exactly ONE finalized entry containing the FULL reply.
	dianaLines := 0
	full := ""
	for _, l := range m.transcript {
		if l.role == roleDiana {
			dianaLines++
			full = l.text
		}
	}
	if dianaLines != 1 {
		t.Fatalf("finalized %d diana entries, want exactly 1 (transcript: %#v)", dianaLines, m.transcript)
	}
	if full != "before after " {
		t.Fatalf("finalized reply = %q, want %q", full, "before after ")
	}
	if m.state != stateIdle {
		t.Fatalf("state = %d, want stateIdle", m.state)
	}
	if len(fm.gotUser) != 1 {
		t.Errorf("fake agent saw %d user messages over the whole test, want 1", len(fm.gotUser))
	}
}

// TestRunAgentUsesSessionContext proves the session ctx reaches
// agent.Run: with a cancelled session ctx the turn fails fast with the
// context error rendered as an "error: ..." line.
func TestRunAgentUsesSessionContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	fm := &fakeModel{deltas: []string{"never streamed"}}
	m, rec := newTestModel(fm)
	m.ctx = ctx

	typeString(m, "hi")
	cmd := pressEnter(m)
	cmd()
	drain(m, rec)

	if len(m.transcript) != 2 {
		t.Fatalf("transcript = %#v, want you + error lines", m.transcript)
	}
	errLine := m.transcript[1]
	if errLine.role != roleError || !strings.Contains(errLine.text, "context canceled") {
		t.Fatalf("error line = %#v, want it to mention the context cancellation", errLine)
	}
	if m.state != stateIdle {
		t.Fatalf("state = %d, want stateIdle", m.state)
	}
}

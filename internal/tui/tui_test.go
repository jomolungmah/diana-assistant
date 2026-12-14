package tui

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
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

// ---------------------------------------------------------------------------
// Fullscreen layout (task 013): window size, wrap, visible window,
// scrolling, alt-screen, pinned status/bottom lines.
// ---------------------------------------------------------------------------

// pressScroll feeds a special scroll key the way ultraviolet decodes
// the matching escape sequence (e.g. \x1b[5~ for PageUp): Code set,
// Text and Mod empty.
func pressScroll(m *chatModel, code rune) {
	m.Update(tea.KeyPressMsg{Code: code})
}

// ansiSeqRe matches CSI escape sequences (style codes) so tests can
// measure printable width without importing x/ansi directly.
var ansiSeqRe = regexp.MustCompile("\x1b\\[[0-9;]*[a-zA-Z]")

// stripANSI removes ANSI escape sequences from s.
func stripANSI(s string) string { return ansiSeqRe.ReplaceAllString(s, "") }

// seedEntries appends n plain transcript entries "entry 00".."entry NN"
// (one wrapped screen line each at the default width).
func seedEntries(m *chatModel, n int) {
	for i := 0; i < n; i++ {
		m.appendLine(line{role: roleNote, text: fmt.Sprintf("entry %02d", i)})
	}
}

// TestDefaultWindowSize: the model starts at 80x24 (bubbletea's own
// fallback defaults) until the first WindowSizeMsg arrives.
func TestDefaultWindowSize(t *testing.T) {
	m, _ := newTestModel(&fakeModel{})
	if m.width != 80 || m.height != 24 {
		t.Fatalf("default size = %dx%d, want 80x24", m.width, m.height)
	}
	if got := m.paneHeight(); got != 22 { // 24 - 1 status - 1 bottom
		t.Errorf("paneHeight = %d, want 22 at the default size", got)
	}
}

// TestWindowSizeMsg: a WindowSizeMsg updates width/height and
// re-wraps the flattened transcript at the new pane width; non-positive
// dimensions are ignored; the scroll offset is clamped into range.
func TestWindowSizeMsg(t *testing.T) {
	m, _ := newTestModel(&fakeModel{})
	m.appendLine(line{role: roleNote, text: strings.Repeat("word ", 60)}) // 300 chars
	atDefault := len(m.wrapped)
	if atDefault < 2 {
		t.Fatalf("wrapped lines at width 80 = %d, want the entry split", atDefault)
	}

	// Widen: the entry must re-wrap into fewer lines at the new width.
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 30})
	if m.width != 200 || m.height != 30 {
		t.Fatalf("size after msg = %dx%d, want 200x30", m.width, m.height)
	}
	if n := len(m.wrapped); n >= atDefault {
		t.Errorf("wrapped lines after widening = %d, want fewer than %d (re-wrap at the new width)", n, atDefault)
	}
	for i, wl := range m.wrapped {
		if w := len(stripANSI(wl)); w > 200 {
			t.Errorf("wrapped line %d width = %d, want <= 200", i, w)
		}
	}

	// Narrow: every wrapped line must fit the new pane width.
	m.Update(tea.WindowSizeMsg{Width: 20, Height: 10})
	if n := len(m.wrapped); n <= atDefault {
		t.Errorf("wrapped lines after narrowing = %d, want more than %d", n, atDefault)
	}
	for i, wl := range m.wrapped {
		if w := len(stripANSI(wl)); w > 20 {
			t.Errorf("wrapped line %d width = %d, want <= 20", i, w)
		}
	}

	// Non-positive dimensions are ignored: the current size is kept.
	m.Update(tea.WindowSizeMsg{Width: 0, Height: 24})
	m.Update(tea.WindowSizeMsg{Width: -5, Height: -5})
	if m.width != 20 || m.height != 10 {
		t.Fatalf("size after non-positive msgs = %dx%d, want 20x10 (kept)", m.width, m.height)
	}

	// A resize clamps the scroll offset into [0, max(0, total-paneHeight)].
	m.scrollOffset = 100
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24}) // back to 4 wrapped lines, paneHeight 22
	if m.scrollOffset != 0 {
		t.Errorf("scrollOffset after resize = %d, want 0 (clamped; content fits the pane)", m.scrollOffset)
	}
}

// TestLongEntryWrapsAtPaneWidth: long transcript entries are word-wrapped
// at the pane width (and hard-wrapped when a single word is longer); no
// rendered line exceeds the pane width.
func TestLongEntryWrapsAtPaneWidth(t *testing.T) {
	m, _ := newTestModel(&fakeModel{})
	m.appendLine(line{role: roleYou, text: strings.Repeat("word ", 60)}) // styled label + 300 chars
	m.appendLine(line{role: roleNote, text: strings.Repeat("x", 200)})   // one long word: hard wrap
	if n := len(m.wrapped); n < 4 {
		t.Fatalf("wrapped lines = %d, want the long entries split over several lines", n)
	}
	for i, wl := range m.wrapped {
		if w := len(stripANSI(wl)); w > m.paneWidth() {
			t.Errorf("wrapped line %d width = %d, want <= %d", i, w, m.paneWidth())
		}
	}
	// The same holds for every line of the rendered view.
	for i, viewLine := range strings.Split(m.View().Content, "\n") {
		if w := len(stripANSI(viewLine)); w > m.paneWidth() {
			t.Errorf("view line %d width = %d, want <= %d: %q", i, w, m.paneWidth(), viewLine)
		}
	}
}

// TestOnlyVisibleWindowRenders: with content exceeding the pane, only
// the visible window renders — follow-by-default shows the newest
// paneHeight lines and an old line is ABSENT from View().Content.
func TestOnlyVisibleWindowRenders(t *testing.T) {
	m, _ := newTestModel(&fakeModel{})
	seedEntries(m, 30) // paneHeight = 22 at the default 80x24

	view := m.View().Content
	if !strings.Contains(view, "entry 29") {
		t.Errorf("view = %q, want the newest line visible (follow-by-default)", view)
	}
	for _, old := range []string{"entry 00", "entry 07"} {
		if strings.Contains(view, old) {
			t.Errorf("view = %q, want the old line %q absent (only the visible window renders)", view, old)
		}
	}
	// status (1) + pane (22) + bottom prompt (1) = exactly the terminal height.
	if n := len(strings.Split(view, "\n")); n != 24 {
		t.Errorf("view lines = %d, want 24 (1 status + 22 pane + 1 prompt)", n)
	}
}

// TestScrollPageUpDownFollow pins the scroll semantics: follow by
// default; PageUp detaches (an older line appears, the newest scrolls
// off); PageDown re-attaches (offset back to 0, newest visible); both
// clamp at the ends.
func TestScrollPageUpDownFollow(t *testing.T) {
	m, _ := newTestModel(&fakeModel{})
	seedEntries(m, 30)

	// Follow by default.
	if m.scrollOffset != 0 {
		t.Fatalf("scrollOffset = %d, want 0 (follow-by-default)", m.scrollOffset)
	}

	// PageUp detaches: offset grows by a page, clamped to the oldest
	// position (max(0, total-paneHeight) = 8).
	pressScroll(m, tea.KeyPgUp)
	if m.scrollOffset != 8 {
		t.Fatalf("scrollOffset after PageUp = %d, want 8", m.scrollOffset)
	}
	view := m.View().Content
	if !strings.Contains(view, "entry 00") {
		t.Errorf("view after PageUp = %q, want an older line to appear", view)
	}
	if strings.Contains(view, "entry 29") {
		t.Errorf("view after PageUp = %q, want the newest line to scroll off", view)
	}

	// A second PageUp clamps at the oldest position.
	pressScroll(m, tea.KeyPgUp)
	if m.scrollOffset != 8 {
		t.Fatalf("scrollOffset after two PageUps = %d, want 8 (clamped)", m.scrollOffset)
	}

	// PageDown re-attaches: one page reaches 0 and follow resumes.
	pressScroll(m, tea.KeyPgDown)
	if m.scrollOffset != 0 {
		t.Fatalf("scrollOffset after PageDown = %d, want 0 (follow resumes)", m.scrollOffset)
	}
	view = m.View().Content
	if !strings.Contains(view, "entry 29") || strings.Contains(view, "entry 00") {
		t.Errorf("view after PageDown = %q, want the follow view (newest visible, oldest absent)", view)
	}

	// PageDown past the bottom clamps at 0.
	pressScroll(m, tea.KeyPgUp) // detach again (offset 8)
	pressScroll(m, tea.KeyPgDown)
	pressScroll(m, tea.KeyPgDown)
	if m.scrollOffset != 0 {
		t.Fatalf("scrollOffset after extra PageDowns = %d, want 0", m.scrollOffset)
	}
}

// paneLines returns the message-pane lines of the view: everything
// between the pinned status line and the pinned bottom line.
func paneLines(m *chatModel) []string {
	lines := strings.Split(m.View().Content, "\n")
	return lines[1 : len(lines)-1]
}

// TestDeltasWhileDetachedDoNotYank: content appended while the view is
// detached does not yank it — scrollOffset grows by the appended line
// count and the visible lines are unchanged. The turn-end finalization
// (the streaming entry becoming a finalized transcript entry with
// identical wrapped lines) must not move the view either.
func TestDeltasWhileDetachedDoNotYank(t *testing.T) {
	m, _ := newTestModel(&fakeModel{})
	seedEntries(m, 100)
	pressScroll(m, tea.KeyPgUp) // detach: offset 22, viewport = entry 56..77

	// Submit starts a turn: the "you" line appends below; the offset
	// grows so the viewport stays on the same lines.
	typeString(m, "go")
	pressEnter(m)
	if m.state != stateAwaitingAgent {
		t.Fatalf("state = %d, want stateAwaitingAgent", m.state)
	}
	before := paneLines(m)
	offsetBefore := m.scrollOffset
	if offsetBefore == 0 {
		t.Fatal("scrollOffset = 0 after PageUp, want the view detached")
	}

	// Streamed deltas grow the streaming entry below the viewport.
	m.Update(agentDeltaMsg{content: strings.Repeat("delta ", 60)}) // several wrapped lines
	m.Update(agentDeltaMsg{content: " tail"})
	if m.scrollOffset <= offsetBefore {
		t.Errorf("scrollOffset after deltas = %d, want it to grow past %d", m.scrollOffset, offsetBefore)
	}
	afterDeltas := paneLines(m)
	if !slices.Equal(before, afterDeltas) {
		t.Errorf("view yanked while detached:\nbefore = %q\nafter  = %q", before, afterDeltas)
	}

	// The turn ends: the finalized entry replaces the stream entry
	// at the same place — the view and the offset must not move.
	offsetAfterDeltas := m.scrollOffset
	m.Update(agentDoneMsg{})
	if m.scrollOffset != offsetAfterDeltas {
		t.Errorf("scrollOffset at turn end = %d, want %d (finalization appends nothing below the viewport)", m.scrollOffset, offsetAfterDeltas)
	}
	if atEnd := paneLines(m); !slices.Equal(afterDeltas, atEnd) {
		t.Errorf("view yanked at turn end:\nbefore = %q\nafter  = %q", afterDeltas, atEnd)
	}
	if m.state != stateIdle {
		t.Errorf("state = %d, want stateIdle after the turn", m.state)
	}
}

// TestHomeEndJump: Home jumps to the oldest lines, End jumps to the
// newest (follow resumes).
func TestHomeEndJump(t *testing.T) {
	m, _ := newTestModel(&fakeModel{})
	seedEntries(m, 30)

	pressScroll(m, tea.KeyHome)
	if m.scrollOffset != m.maxScrollOffset() || m.scrollOffset != 8 {
		t.Fatalf("scrollOffset after Home = %d, want %d (oldest)", m.scrollOffset, 8)
	}
	view := m.View().Content
	if !strings.Contains(view, "entry 00") || strings.Contains(view, "entry 29") {
		t.Errorf("view after Home = %q, want the oldest visible and the newest absent", view)
	}

	pressScroll(m, tea.KeyEnd)
	if m.scrollOffset != 0 {
		t.Fatalf("scrollOffset after End = %d, want 0 (newest, follow resumes)", m.scrollOffset)
	}
	view = m.View().Content
	if !strings.Contains(view, "entry 29") || strings.Contains(view, "entry 00") {
		t.Errorf("view after End = %q, want the newest visible and the oldest absent", view)
	}
}

// TestInputEditingNeverMovesScroll: typing and editing the input line
// never changes the scroll offset.
func TestInputEditingNeverMovesScroll(t *testing.T) {
	m, _ := newTestModel(&fakeModel{})
	seedEntries(m, 30)
	pressScroll(m, tea.KeyPgUp) // detach
	offset := m.scrollOffset
	if offset == 0 {
		t.Fatal("scrollOffset = 0 after PageUp, want it detached")
	}

	typeString(m, "abc")
	pressKey(m, tea.KeyBackspace)
	if m.input != "ab" {
		t.Fatalf("input = %q, want %q", m.input, "ab")
	}
	if m.scrollOffset != offset {
		t.Errorf("scrollOffset after input editing = %d, want %d (input never moves the scroll)", m.scrollOffset, offset)
	}
}

// TestScrollKeysIdleOnly pins the key availability: scroll keys are
// handled in stateIdle only. While awaitingAgent keys are ignored;
// while awaitingConfirm every key except y/Y is consumed as a deny.
func TestScrollKeysIdleOnly(t *testing.T) {
	// While awaiting the agent, scroll keys do nothing.
	m, _ := newTestModel(&fakeModel{})
	typeString(m, "hi")
	pressEnter(m)
	if m.state != stateAwaitingAgent {
		t.Fatalf("state = %d, want stateAwaitingAgent", m.state)
	}
	pressScroll(m, tea.KeyPgUp)
	pressScroll(m, tea.KeyPgDown)
	pressScroll(m, tea.KeyHome)
	pressScroll(m, tea.KeyEnd)
	if m.scrollOffset != 0 {
		t.Errorf("scrollOffset after scroll keys while awaitingAgent = %d, want 0 (ignored)", m.scrollOffset)
	}
	if m.input != "" {
		t.Errorf("input = %q, want empty (scroll keys must not type)", m.input)
	}

	// While awaiting confirm, PageUp is "any other key": it denies and
	// returns to awaitingAgent without scrolling.
	m2 := newModel(&agent.Agent{ModelName: "test-model", Registry: agent.NewRegistry()}, NewConfirmer(), func(tea.Msg) {})
	m2.Update(confirmMsg{line: "rm -rf x", resp: make(chan bool, 1)})
	if m2.state != stateAwaitingConfirm {
		t.Fatalf("state = %d, want stateAwaitingConfirm", m2.state)
	}
	pressScroll(m2, tea.KeyPgUp)
	if m2.state != stateAwaitingAgent {
		t.Errorf("state after PageUp during confirm = %d, want stateAwaitingAgent (the key denies)", m2.state)
	}
	if m2.scrollOffset != 0 {
		t.Errorf("scrollOffset = %d, want 0 (scroll keys never scroll during confirm)", m2.scrollOffset)
	}
}

// TestAltScreen: View().AltScreen is true — the program takes over the
// alternate screen buffer (bubbletea exits it automatically on quit).
func TestAltScreen(t *testing.T) {
	m, _ := newTestModel(&fakeModel{})
	if !m.View().AltScreen {
		t.Error("View().AltScreen = false in stateIdle, want true")
	}
	typeString(m, "hi")
	pressEnter(m)
	if !m.View().AltScreen {
		t.Error("View().AltScreen = false in stateAwaitingAgent, want true")
	}
	m2 := newModel(&agent.Agent{ModelName: "test-model", Registry: agent.NewRegistry()}, NewConfirmer(), func(tea.Msg) {})
	m2.Update(confirmMsg{line: "ls", resp: make(chan bool, 1)})
	if !m2.View().AltScreen {
		t.Error("View().AltScreen = false in stateAwaitingConfirm, want true")
	}
}

// TestStatusLineAndPinnedBottom pins the layout strings: the status
// line at the top (exact text per state) and the bottom lines (input
// prompt normally, the 012 confirmation text while awaiting confirm).
func TestStatusLineAndPinnedBottom(t *testing.T) {
	m, _ := newTestModel(&fakeModel{})
	if v := m.View().Content; !strings.HasPrefix(v, "diana: idle\n") {
		t.Errorf("view = %q, want it to start with the idle status line", v)
	}

	typeString(m, "hi")
	pressEnter(m)
	if v := m.View().Content; !strings.HasPrefix(v, "diana: thinking...\n") {
		t.Errorf("view = %q, want it to start with the awaiting-agent status line", v)
	}

	m2 := newModel(&agent.Agent{ModelName: "test-model", Registry: agent.NewRegistry()}, NewConfirmer(), func(tea.Msg) {})
	m2.Update(confirmMsg{line: "ls", resp: make(chan bool, 1)})
	v := m2.View().Content
	if !strings.HasPrefix(v, "diana: confirm\n") {
		t.Errorf("view = %q, want it to start with the confirm status line", v)
	}
	wantBottom := "diana wants to run: ls\npress y to approve, any other key to deny [y/N] "
	if !strings.HasSuffix(v, wantBottom) {
		t.Errorf("view = %q, want it to end with the confirmation bottom lines %q", v, wantBottom)
	}
}

// TestTranscriptCapWhileDetached: trimming at the transcript cap must
// not move a detached viewport. appendLine's post-push offset bump
// (+len(wrapped lines added)) cancels the total growth minus the
// dropped wrapped lines, so the visible pane stays IDENTICAL across a
// trimming append and the offset stays within [0, maxScrollOffset].
func TestTranscriptCapWhileDetached(t *testing.T) {
	m, _ := newTestModel(&fakeModel{})
	// 1990 entries, one below the cap: the next appends cross 2000
	// and trigger trims. paneHeight is 22 at the default 80x24.
	seedEntries(m, 1990)
	pressScroll(m, tea.KeyPgUp) // detach mid-transcript
	if m.scrollOffset <= 0 {
		t.Fatalf("scrollOffset = %d after PageUp, want the view detached", m.scrollOffset)
	}
	before := paneLines(m)
	if len(before) != m.paneHeight() {
		t.Fatalf("pane lines = %d, want %d", len(before), m.paneHeight())
	}
	if !strings.Contains(before[0], "entry 1946") {
		t.Fatalf("first pane line = %q, want the detached viewport mid-transcript (entry 1946)", before[0])
	}

	// 11 appends: the first 10 fill the cap without trimming, the
	// 11th pushes past it and drops the oldest entry.
	for i := 0; i < 11; i++ {
		m.appendLine(line{role: roleNote, text: fmt.Sprintf("overflow %02d", i)})
	}
	if len(m.transcript) != maxTranscriptLines {
		t.Fatalf("transcript = %d entries, want the %d-line cap", len(m.transcript), maxTranscriptLines)
	}
	if m.transcript[0].text != "entry 01" {
		t.Errorf("oldest entry = %q, want %q (the trim dropped exactly one entry)", m.transcript[0].text, "entry 01")
	}

	after := paneLines(m)
	if !slices.Equal(before, after) {
		t.Errorf("visible pane moved across the cap trim:\nbefore = %q\nafter  = %q", before, after)
	}
	if m.scrollOffset < 0 || m.scrollOffset > m.maxScrollOffset() {
		t.Errorf("scrollOffset = %d, want within [0, %d]", m.scrollOffset, m.maxScrollOffset())
	}
}

package web

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"diana/internal/agent"
	"diana/internal/memory"
	"diana/internal/model"
	"diana/internal/shell"
	"diana/internal/store"
	"diana/internal/tools"
)

// stubModel is the test double for agent.Model — the seam the Agent
// depends on. It streams canned chunks per request, optionally blocks
// until released, optionally fails, and records every request.
type stubModel struct {
	mu sync.Mutex
	// requests records every ChatRequest received, in order.
	requests []model.ChatRequest
	// responses are consumed one per Stream call, in order; when
	// exhausted, Stream succeeds without deltas.
	responses []stubResponse
}

// stubResponse is one canned Stream behavior.
type stubResponse struct {
	// chunks are streamed as content deltas, in order.
	chunks []string
	// block, when non-nil, is waited on before streaming: Stream does
	// not return until the test releases it.
	block <-chan struct{}
	// err, when non-nil, is returned after the chunks (if any) have
	// been streamed: the stream fails.
	err error
}

// Stream implements agent.Model.
func (m *stubModel) Stream(ctx context.Context, req model.ChatRequest, onDelta func(model.Delta) error) error {
	m.mu.Lock()
	var resp stubResponse
	if len(m.responses) > 0 {
		resp = m.responses[0]
		m.responses = m.responses[1:]
	}
	m.requests = append(m.requests, req)
	m.mu.Unlock()

	if resp.block != nil {
		<-resp.block
	}
	if resp.err != nil {
		return resp.err
	}
	for _, c := range resp.chunks {
		if err := onDelta(model.Delta{Content: c}); err != nil {
			return err
		}
	}
	return nil
}

// recordedRequests returns the requests received so far, in order.
func (m *stubModel) recordedRequests() []model.ChatRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]model.ChatRequest(nil), m.requests...)
}

// newTestAgent wires an Agent over the given model, following the
// existing test-agent pattern (agent.NewRegistry, fixed persona and
// model name).
func newTestAgent(m agent.Model) *agent.Agent {
	return &agent.Agent{
		Model:     m,
		Registry:  agent.NewRegistry(),
		Persona:   "You are Diana, a personal assistant.",
		ModelName: "test-model",
	}
}

// newTestServer builds a Server over the stub model and starts it on a
// real httptest listener. The caller does not close it: t.Cleanup does.
func newTestServer(t *testing.T, stub *stubModel) *httptest.Server {
	t.Helper()
	srv := New(newTestAgent(stub), 0, "")
	ts := httptest.NewServer(srv.handler())
	t.Cleanup(ts.Close)
	return ts
}

// readEvent reads one SSE frame from the stream and returns its event
// name and data payload. Non-event lines (the retry hint, blank lines
// between blocks) are skipped; a frame ends at the blank line after
// its data line.
func readEvent(t *testing.T, br *bufio.Reader) (name, data string) {
	t.Helper()
	var eventName, dataLine string
	sawEvent := false
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("reading SSE stream: %v", err)
		}
		line = strings.TrimRight(line, "\n")
		if line == "" {
			if sawEvent {
				return eventName, dataLine
			}
			continue
		}
		switch {
		case strings.HasPrefix(line, "event: "):
			eventName = strings.TrimPrefix(line, "event: ")
			sawEvent = true
		case strings.HasPrefix(line, "data: "):
			dataLine = strings.TrimPrefix(line, "data: ")
		}
	}
}

// assertEvent checks one SSE frame's name and data payload.
func assertEvent(t *testing.T, gotName, gotData, wantName, wantData string) {
	t.Helper()
	if gotName != wantName || gotData != wantData {
		t.Errorf("SSE frame = %q/%q, want %q/%q", gotName, gotData, wantName, wantData)
	}
}

// sseStream opens GET /events and consumes the connect handshake (the
// retry hint and the connected frame), returning a reader positioned
// at the first turn frame.
func sseStream(t *testing.T, tsURL string) *bufio.Reader {
	t.Helper()
	resp, err := http.Get(tsURL + "/events")
	if err != nil {
		t.Fatalf("GET /events: %v", err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /events = %d, want 200", resp.StatusCode)
	}
	br := bufio.NewReader(resp.Body)
	name, data := readEvent(t, br) // skips the retry hint
	if name != eventConnected || data != "{}" {
		t.Fatalf("SSE handshake = %q/%q, want %q/%q", name, data, eventConnected, "{}")
	}
	return br
}

// postChat posts one message and returns the response.
func postChat(t *testing.T, tsURL, message string) *http.Response {
	t.Helper()
	resp, err := http.PostForm(tsURL+"/chat", url.Values{"message": {message}})
	if err != nil {
		t.Fatalf("POST /chat %q: %v", message, err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

// waitForRequests polls until the stub has seen at least want
// requests, so a test can know a (possibly blocked) turn is in flight.
func waitForRequests(t *testing.T, stub *stubModel, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(stub.recordedRequests()) >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("stub saw %d requests, want at least %d", len(stub.recordedRequests()), want)
}

// toolStubModel is the tool-call test double for agent.Model — the
// confirm-chain fakes need a model that REQUESTS a tool call, which
// the content-only stubModel above cannot do. The first Stream emits
// ONE Delta.ToolCalls (exactly one completed tool call, per
// model/types.go); every later Stream streams the canned content
// chunks and then succeeds. Every request is recorded.
type toolStubModel struct {
	mu       sync.Mutex
	requests []model.ChatRequest
	// callCount counts Stream invocations: the tool-call delta goes
	// out on the first one.
	callCount int
	// toolCall is the completed tool call the first Stream emits.
	toolCall model.ToolCall
	// content are the chunks every Stream after the first streams.
	content []string
}

// Stream implements agent.Model.
func (m *toolStubModel) Stream(ctx context.Context, req model.ChatRequest, onDelta func(model.Delta) error) error {
	m.mu.Lock()
	m.requests = append(m.requests, req)
	m.callCount++
	first := m.callCount == 1
	toolCall := m.toolCall
	content := m.content
	m.mu.Unlock()

	if first {
		return onDelta(model.Delta{ToolCalls: []model.ToolCall{toolCall}})
	}
	for _, c := range content {
		if err := onDelta(model.Delta{Content: c}); err != nil {
			return err
		}
	}
	return nil
}

// recordedRequests returns the requests received so far, in order.
func (m *toolStubModel) recordedRequests() []model.ChatRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]model.ChatRequest(nil), m.requests...)
}

// newConfirmTestServer builds the REAL confirm chain: an agent whose
// registry holds the actual shell tool (tools.NewShellTool over a
// shell.Runner with WorkDir = a fresh t.TempDir()) and a web
// Confirmer bound via BindConfirmer, wired to the tool-activity feed
// exactly as runServe wires it (ag.OnToolUse = srv.ToolUse). It
// returns the started test server and the runner's WorkDir. The
// caller does not close the server: t.Cleanup does.
func newConfirmTestServer(t *testing.T, stub *toolStubModel) (*httptest.Server, string) {
	t.Helper()
	workDir := t.TempDir()
	conf := NewConfirmer()
	runner := &shell.Runner{WorkDir: workDir}
	ag := newTestAgent(stub)
	ag.Registry.Register(tools.NewShellTool(runner, conf))
	srv := New(ag, 0, "")
	srv.BindConfirmer(conf)
	ag.OnToolUse = srv.ToolUse
	ts := httptest.NewServer(srv.handler())
	t.Cleanup(ts.Close)
	return ts, workDir
}

// postConfirm posts one decision to /confirm and returns the response.
func postConfirm(t *testing.T, tsURL, decision string) *http.Response {
	t.Helper()
	resp, err := http.PostForm(tsURL+"/confirm", url.Values{"decision": {decision}})
	if err != nil {
		t.Fatalf("POST /confirm %q: %v", decision, err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

// TestIndexEndpoint: GET / serves the page — 200, the pinned
// content type, and every pinned DOM id / asset reference.
func TestIndexEndpoint(t *testing.T) {
	ts := newTestServer(t, &stubModel{})

	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q, want %q", ct, "text/html; charset=utf-8")
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	for _, want := range []string{
		"<title>diana</title>",
		`id="transcript"`,
		`id="chat-form"`,
		`id="chat-input"`,
		`id="status"`,
		"/static/htmx.min.js",
		"/static/app.js",
		"/static/style.css",
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("index page does not contain %q", want)
		}
	}
}

// TestStaticAssets: every vendored asset is served.
func TestStaticAssets(t *testing.T) {
	ts := newTestServer(t, &stubModel{})

	for _, path := range []string{
		"/static/htmx.min.js",
		"/static/app.js",
		"/static/style.css",
		"/static/LICENSE-htmx.txt",
	} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", path, resp.StatusCode)
		}
	}
}

// TestEventsEndpoint: the SSE contract — exact content type, no-store
// caching, the retry hint first, then ONE connected frame.
func TestEventsEndpoint(t *testing.T) {
	ts := newTestServer(t, &stubModel{})

	resp, err := http.Get(ts.URL + "/events")
	if err != nil {
		t.Fatalf("GET /events: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /events = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type = %q, want %q", ct, "text/event-stream")
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want %q", cc, "no-store")
	}

	br := bufio.NewReader(resp.Body)
	// First on connect: the retry hint, terminated by a blank line.
	retryLine, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("reading retry hint: %v", err)
	}
	if strings.TrimRight(retryLine, "\n") != "retry: 2000" {
		t.Errorf("first SSE line = %q, want %q", retryLine, "retry: 2000")
	}
	blank, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("reading retry terminator: %v", err)
	}
	if blank != "\n" {
		t.Errorf("retry block not terminated by a blank line: %q", blank)
	}
	// Then ONE connected frame (data {}).
	name, data := readEvent(t, br)
	if name != eventConnected || data != "{}" {
		t.Errorf("first frame = %q/%q, want %q/%q", name, data, eventConnected, "{}")
	}
}

// TestChatValidation: empty → 400 "message is empty"; whitespace-only
// → 400 (trimmed to empty); GET /chat → 405.
func TestChatValidation(t *testing.T) {
	ts := newTestServer(t, &stubModel{})

	// Empty message.
	resp := postChat(t, ts.URL, "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("POST /chat (empty) = %d, want 400", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("400 Content-Type = %q, want %q", ct, "text/plain; charset=utf-8")
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	if string(body) != "message is empty" {
		t.Errorf("POST /chat (empty) body = %q, want %q", body, "message is empty")
	}

	// Whitespace-only message: trimmed to empty.
	resp = postChat(t, ts.URL, "   ")
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("POST /chat (whitespace) = %d, want 400", resp.StatusCode)
	}
	body, err = io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	if string(body) != "message is empty" {
		t.Errorf("POST /chat (whitespace) body = %q, want %q", body, "message is empty")
	}

	// Wrong method.
	resp2, err := http.Get(ts.URL + "/chat")
	if err != nil {
		t.Fatalf("GET /chat: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET /chat = %d, want 405", resp2.StatusCode)
	}

	// Accepted: 202 with an EMPTY body — the turn's output flows via
	// /events only, never the POST response.
	resp3 := postChat(t, ts.URL, "hello")
	if resp3.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /chat = %d, want 202", resp3.StatusCode)
	}
	body, err = io.ReadAll(resp3.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	if len(body) != 0 {
		t.Errorf("202 body = %q, want empty", body)
	}
}

// TestTurnEndToEnd: a full turn streams delta/delta/done in order, and
// the history persists across turns through the ONE Agent — the
// stub's second request carries [system, user, assistant, user].
func TestTurnEndToEnd(t *testing.T) {
	stub := &stubModel{responses: []stubResponse{
		{chunks: []string{"Hello", " world"}},
		{chunks: []string{"ok"}},
	}}
	ts := newTestServer(t, stub)
	br := sseStream(t, ts.URL)

	// First turn.
	resp := postChat(t, ts.URL, "hi")
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /chat = %d, want 202", resp.StatusCode)
	}
	name, data := readEvent(t, br)
	assertEvent(t, name, data, eventDelta, `{"text":"Hello"}`)
	name, data = readEvent(t, br)
	assertEvent(t, name, data, eventDelta, `{"text":" world"}`)
	name, data = readEvent(t, br)
	assertEvent(t, name, data, eventDone, "{}")

	// Second turn: history persists.
	resp = postChat(t, ts.URL, "again")
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("second POST /chat = %d, want 202", resp.StatusCode)
	}
	name, data = readEvent(t, br)
	assertEvent(t, name, data, eventDelta, `{"text":"ok"}`)
	name, data = readEvent(t, br)
	assertEvent(t, name, data, eventDone, "{}")

	reqs := stub.recordedRequests()
	if len(reqs) != 2 {
		t.Fatalf("stub saw %d requests, want 2", len(reqs))
	}
	msgs := reqs[1].Messages
	if len(msgs) != 4 {
		t.Fatalf("second request has %d messages, want 4: %+v", len(msgs), msgs)
	}
	if msgs[0].Role != "system" {
		t.Errorf("message 0 role = %q, want %q", msgs[0].Role, "system")
	}
	if msgs[1].Role != "user" || msgs[1].Content != "hi" {
		t.Errorf("message 1 = %+v, want user \"hi\"", msgs[1])
	}
	if msgs[2].Role != "assistant" || msgs[2].Content != "Hello world" {
		t.Errorf("message 2 = %+v, want assistant \"Hello world\"", msgs[2])
	}
	if msgs[3].Role != "user" || msgs[3].Content != "again" {
		t.Errorf("message 3 = %+v, want user \"again\"", msgs[3])
	}
}

// TestTurnErrorPath: a failing Run broadcasts an error frame whose
// data.message equals the Run error verbatim; the lock releases, so a
// subsequent POST succeeds (state cleanup).
func TestTurnErrorPath(t *testing.T) {
	failure := errors.New("boom")

	// Compute the expected error string verbatim: the same failing
	// stub through a bare Agent.
	bareStub := &stubModel{responses: []stubResponse{{err: failure}}}
	_, runErr := newTestAgent(bareStub).Run(context.Background(), "x", nil)
	if runErr == nil {
		t.Fatal("bare Run with a failing stub succeeded, want error")
	}
	wantMessage := runErr.Error()

	stub := &stubModel{responses: []stubResponse{
		{err: failure},
		{chunks: []string{"recovered"}},
	}}
	ts := newTestServer(t, stub)
	br := sseStream(t, ts.URL)

	// Turn 1 fails.
	resp := postChat(t, ts.URL, "fail")
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /chat = %d, want 202", resp.StatusCode)
	}
	name, data := readEvent(t, br)
	if name != eventError {
		t.Fatalf("first frame = %q, want %q", name, eventError)
	}
	var payload struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(data), &payload); err != nil {
		t.Fatalf("parsing error frame data %q: %v", data, err)
	}
	if payload.Message != wantMessage {
		t.Errorf("error frame message = %q,\n want the Run error %q verbatim", payload.Message, wantMessage)
	}

	// Turn 2 succeeds: the lock released, state cleaned up.
	resp = postChat(t, ts.URL, "retry")
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("second POST /chat = %d, want 202", resp.StatusCode)
	}
	name, data = readEvent(t, br)
	assertEvent(t, name, data, eventDelta, `{"text":"recovered"}`)
	name, data = readEvent(t, br)
	assertEvent(t, name, data, eventDone, "{}")
}

// TestTurnSerialization: a blocked turn makes a second POST fail with
// 409 "a turn is already running" (never queued); releasing the turn
// completes it; the next POST is accepted again.
func TestTurnSerialization(t *testing.T) {
	release := make(chan struct{})
	stub := &stubModel{responses: []stubResponse{
		{block: release},            // turn 1 blocks until released
		{chunks: []string{"third"}}, // turn 3 streams normally
	}}
	ts := newTestServer(t, stub)
	br := sseStream(t, ts.URL)

	// Turn 1: 202, then the stub blocks mid-stream.
	resp := postChat(t, ts.URL, "one")
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /chat = %d, want 202", resp.StatusCode)
	}
	waitForRequests(t, stub, 1)

	// Second POST while the turn runs: 409, not queued.
	resp = postChat(t, ts.URL, "two")
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("second POST /chat = %d, want 409", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	if string(body) != "a turn is already running" {
		t.Errorf("409 body = %q, want %q", body, "a turn is already running")
	}

	// Release: turn 1 completes.
	close(release)
	name, data := readEvent(t, br)
	assertEvent(t, name, data, eventDone, "{}")

	// Third POST: accepted again (the lock released).
	resp = postChat(t, ts.URL, "three")
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("third POST /chat = %d, want 202", resp.StatusCode)
	}
	name, data = readEvent(t, br)
	assertEvent(t, name, data, eventDelta, `{"text":"third"}`)
	name, data = readEvent(t, br)
	assertEvent(t, name, data, eventDone, "{}")
}

// TestConcurrentPOSTsSingleFlight: 5 concurrent POSTs against a
// blocking stub produce exactly ONE 202 and four 409 — race-green.
func TestConcurrentPOSTsSingleFlight(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	stub := &stubModel{responses: []stubResponse{{block: release}}}
	ts := newTestServer(t, stub)

	const n = 5
	var wg sync.WaitGroup
	codes := make(chan int, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.PostForm(ts.URL+"/chat", url.Values{"message": {"race"}})
			if err != nil {
				t.Errorf("POST /chat: %v", err)
				codes <- 0
				return
			}
			resp.Body.Close()
			codes <- resp.StatusCode
		}()
	}
	wg.Wait()
	close(codes)

	var accepted, conflict int
	for code := range codes {
		switch code {
		case http.StatusAccepted:
			accepted++
		case http.StatusConflict:
			conflict++
		}
	}
	if accepted != 1 || conflict != n-1 {
		t.Errorf("%d concurrent POSTs: %d accepted, %d conflicted, want exactly 1 and %d",
			n, accepted, conflict, n-1)
	}
	// The winner's turn really started (and is blocked in Stream).
	waitForRequests(t, stub, 1)
}

// TestGracefulShutdown: with an open /events connection, cancelling
// the context makes serve return nil within 2s. This proves the
// hub-close-before-Shutdown ordering: without hub.close() first,
// Shutdown would block on the open SSE connection for its full 5s
// timeout.
func TestGracefulShutdown(t *testing.T) {
	srv := New(newTestAgent(&stubModel{}), 0, "")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve(ctx, ln) }()

	// Open an /events connection and read the connected frame.
	resp, err := http.Get("http://" + ln.Addr().String() + "/events")
	if err != nil {
		t.Fatalf("GET /events: %v", err)
	}
	defer resp.Body.Close()
	br := bufio.NewReader(resp.Body)
	name, data := readEvent(t, br)
	if name != eventConnected || data != "{}" {
		t.Fatalf("SSE handshake = %q/%q, want %q/%q", name, data, eventConnected, "{}")
	}

	// Cancel: serve must return nil within 2s.
	cancel()
	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("serve = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("serve did not return within 2s of ctx cancel — shutdown ordering wrong?")
	}
}

// TestAddr: default resolution — (0, "") listens on
// 127.0.0.1:8787; an explicit port/bind wins.
func TestAddr(t *testing.T) {
	if got := Addr(0, ""); got != "127.0.0.1:8787" {
		t.Errorf("Addr(0, %q) = %q, want %q", "", got, "127.0.0.1:8787")
	}
	if got := Addr(9000, "0.0.0.0"); got != "0.0.0.0:9000" {
		t.Errorf("Addr(9000, %q) = %q, want %q", "0.0.0.0", got, "0.0.0.0:9000")
	}
}

// TestConfirmFlowApprove pins the APPROVE path end to end over the
// REAL chain: POST /chat → the shell tool asks the bound web
// Confirmer → a confirm frame reaches the subscriber with the exact
// command/rule/reason → POST /confirm decision=approve → 200 EMPTY →
// the command executes and the turn completes: tool frame, final
// delta, done — IN THAT ORDER. The file "probe" existing in WorkDir
// proves the command ran AFTER approval (non-vacuous), and the fake's
// second request carries [system, user, assistant, tool] — 4
// messages, roles asserted (TestTurnEndToEnd style).
func TestConfirmFlowApprove(t *testing.T) {
	const line = "dd if=/dev/zero of=probe bs=1 count=1"
	stub := &toolStubModel{
		toolCall: model.ToolCall{
			ID:       "call_1",
			Function: model.ToolCallFunction{Name: "shell", Arguments: `{"command":"` + line + `"}`},
		},
		content: []string{"probe written"},
	}
	ts, workDir := newConfirmTestServer(t, stub)
	br := sseStream(t, ts.URL)

	resp := postChat(t, ts.URL, "write a probe file")
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /chat = %d, want 202", resp.StatusCode)
	}

	// The confirm frame: the exact command line the fake requested
	// plus the guard's re-decision of it. of=probe is RELATIVE, so
	// the rule is "dd" — the device-target DENY rule only fires on
	// /dev/ targets.
	name, data := readEvent(t, br)
	assertEvent(t, name, data, eventConfirm,
		`{"command":"`+line+`","rule":"dd","reason":"dd writes raw data"}`)

	// Approve: 200 with an EMPTY body.
	resp = postConfirm(t, ts.URL, "approve")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /confirm (approve) = %d, want 200", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	if len(body) != 0 {
		t.Errorf("200 body = %q, want empty", body)
	}

	// The turn proceeds IN ORDER: tool frame, delta, done. The tool
	// line is the 015 format core's rendering: the REGISTERED tool
	// name ("shell") + the command's combined output collapsed to
	// its first line (dd writes its transfer stats to stderr).
	name, data = readEvent(t, br)
	if name != eventTool {
		t.Fatalf("frame after approval = %q, want %q", name, eventTool)
	}
	var tool struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(data), &tool); err != nil {
		t.Fatalf("parsing tool frame data %q: %v", data, err)
	}
	if !strings.HasPrefix(tool.Text, "shell → ") {
		t.Errorf("tool frame text = %q, want prefix %q", tool.Text, "shell → ")
	}
	name, data = readEvent(t, br)
	assertEvent(t, name, data, eventDelta, `{"text":"probe written"}`)
	name, data = readEvent(t, br)
	assertEvent(t, name, data, eventDone, "{}")

	// The command really ran AFTER approval: the file exists in
	// WorkDir (the runner's cmd.Dir).
	if _, err := os.Stat(filepath.Join(workDir, "probe")); err != nil {
		t.Errorf("stat probe in WorkDir after approval: %v", err)
	}

	// The fake's second request: [system, user, assistant, tool].
	reqs := stub.recordedRequests()
	if len(reqs) != 2 {
		t.Fatalf("stub saw %d requests, want 2", len(reqs))
	}
	msgs := reqs[1].Messages
	if len(msgs) != 4 {
		t.Fatalf("second request has %d messages, want 4: %+v", len(msgs), msgs)
	}
	if msgs[0].Role != "system" {
		t.Errorf("message 0 role = %q, want %q", msgs[0].Role, "system")
	}
	if msgs[1].Role != "user" || msgs[1].Content != "write a probe file" {
		t.Errorf("message 1 = %+v, want user %q", msgs[1], "write a probe file")
	}
	if msgs[2].Role != "assistant" || len(msgs[2].ToolCalls) != 1 {
		t.Errorf("message 2 = %+v, want assistant with 1 tool call", msgs[2])
	}
	if msgs[3].Role != "tool" || msgs[3].ToolCallID != "call_1" {
		t.Errorf("message 3 = %+v, want tool with ToolCallID %q", msgs[3], "call_1")
	}
}

// TestConfirmFlowDeny pins the DENY path over the real chain: "sudo
// ls" asks with the guard's sudo rule/reason; decision=deny → 200;
// the tool frame carries the stable relay chain VERBATIM ("shell →
// tool shell failed: shell: user did not approve the command" —
// tools/shell.go's ErrUserDenied conversion + agent.go's dispatchTool
// wrap + the 015 format core), then done. A further approve is 409
// (the pending slot cleared) and WorkDir stays empty (the denied
// command never ran — "sudo ls" creates nothing; the
// execution-side-effect proof lives in the approve test).
func TestConfirmFlowDeny(t *testing.T) {
	stub := &toolStubModel{
		toolCall: model.ToolCall{
			ID:       "call_1",
			Function: model.ToolCallFunction{Name: "shell", Arguments: `{"command":"sudo ls"}`},
		},
		// No content: the turn ends right after the denied dispatch
		// (tool frame, then done — the pinned deny frame order).
	}
	ts, workDir := newConfirmTestServer(t, stub)
	br := sseStream(t, ts.URL)

	resp := postChat(t, ts.URL, "list the files")
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /chat = %d, want 202", resp.StatusCode)
	}

	name, data := readEvent(t, br)
	assertEvent(t, name, data, eventConfirm,
		`{"command":"sudo ls","rule":"sudo","reason":"sudo requires root privileges"}`)

	resp = postConfirm(t, ts.URL, "deny")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /confirm (deny) = %d, want 200", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	if len(body) != 0 {
		t.Errorf("200 body = %q, want empty", body)
	}

	// The tool frame: the stable relay chain verbatim.
	name, data = readEvent(t, br)
	if name != eventTool {
		t.Fatalf("frame after denial = %q, want %q", name, eventTool)
	}
	var tool struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(data), &tool); err != nil {
		t.Fatalf("parsing tool frame data %q: %v", data, err)
	}
	if want := "shell → tool shell failed: shell: user did not approve the command"; tool.Text != want {
		t.Errorf("tool frame text = %q,\n want exactly %q", tool.Text, want)
	}

	name, data = readEvent(t, br)
	assertEvent(t, name, data, eventDone, "{}")

	// The pending slot is cleared: a further approve is 409.
	resp = postConfirm(t, ts.URL, "approve")
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("second POST /confirm (approve) = %d, want 409", resp.StatusCode)
	}
	body, err = io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	if string(body) != "no confirmation is pending" {
		t.Errorf("409 body = %q, want %q", body, "no confirmation is pending")
	}

	// The denied command never ran: WorkDir stays empty.
	entries, err := os.ReadDir(workDir)
	if err != nil {
		t.Fatalf("reading WorkDir: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("WorkDir is not empty after denial: %v", entries)
	}
}

// TestConfirmValidation pins the /confirm contract surface: an
// invalid decision is 400 with the exact body and content type
// (empty decision, unknown decision, non-form body — all decay to ""
// via r.FormValue, exactly like /chat); GET /confirm is 405 (the
// method-pattern precedent from /chat); an approve with nothing
// pending is 409 with the exact body.
func TestConfirmValidation(t *testing.T) {
	stub := &toolStubModel{}
	ts, _ := newConfirmTestServer(t, stub)

	// Empty decision.
	resp := postConfirm(t, ts.URL, "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("POST /confirm (empty) = %d, want 400", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("400 Content-Type = %q, want %q", ct, "text/plain; charset=utf-8")
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	if string(body) != "decision must be approve or deny" {
		t.Errorf("POST /confirm (empty) body = %q, want %q", body, "decision must be approve or deny")
	}

	// Unknown decision.
	resp = postConfirm(t, ts.URL, "maybe")
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("POST /confirm (maybe) = %d, want 400", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("400 Content-Type = %q, want %q", ct, "text/plain; charset=utf-8")
	}
	body, err = io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	if string(body) != "decision must be approve or deny" {
		t.Errorf("POST /confirm (maybe) body = %q, want %q", body, "decision must be approve or deny")
	}

	// Non-form body: r.FormValue decays to "" exactly like /chat.
	resp2, err := http.Post(ts.URL+"/confirm", "application/json", strings.NewReader(`{"decision":"approve"}`))
	if err != nil {
		t.Fatalf("POST /confirm (non-form): %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusBadRequest {
		t.Errorf("POST /confirm (non-form) = %d, want 400", resp2.StatusCode)
	}
	body, err = io.ReadAll(resp2.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	if string(body) != "decision must be approve or deny" {
		t.Errorf("POST /confirm (non-form) body = %q, want %q", body, "decision must be approve or deny")
	}

	// Wrong method: 405 via the method pattern.
	resp3, err := http.Get(ts.URL + "/confirm")
	if err != nil {
		t.Fatalf("GET /confirm: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET /confirm = %d, want 405", resp3.StatusCode)
	}

	// Approve with nothing pending: 409.
	resp = postConfirm(t, ts.URL, "approve")
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("POST /confirm (approve, nothing pending) = %d, want 409", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("409 Content-Type = %q, want %q", ct, "text/plain; charset=utf-8")
	}
	body, err = io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	if string(body) != "no confirmation is pending" {
		t.Errorf("409 body = %q, want %q", body, "no confirmation is pending")
	}
}

// TestConfirmTurnLock pins the interaction between the turn lock and
// the confirm slot: while a confirm is pending (the test observes the
// confirm frame, which proves Confirm is blocking), POST /chat is 409
// "a turn is already running" — never queued. After the answer the
// turn completes and a FRESH POST /chat is accepted again (the lock
// released).
func TestConfirmTurnLock(t *testing.T) {
	stub := &toolStubModel{
		toolCall: model.ToolCall{
			ID:       "call_1",
			Function: model.ToolCallFunction{Name: "shell", Arguments: `{"command":"sudo ls"}`},
		},
	}
	ts, _ := newConfirmTestServer(t, stub)
	br := sseStream(t, ts.URL)

	resp := postChat(t, ts.URL, "run sudo ls")
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /chat = %d, want 202", resp.StatusCode)
	}

	// The confirm frame proves the turn is blocked on Confirm.
	name, data := readEvent(t, br)
	assertEvent(t, name, data, eventConfirm,
		`{"command":"sudo ls","rule":"sudo","reason":"sudo requires root privileges"}`)

	// While pending: POST /chat → 409, never queued.
	resp = postChat(t, ts.URL, "something else")
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("POST /chat while confirm pending = %d, want 409", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	if string(body) != "a turn is already running" {
		t.Errorf("409 body = %q, want %q", body, "a turn is already running")
	}

	// Answer: the turn completes (tool frame, then done).
	resp = postConfirm(t, ts.URL, "deny")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /confirm (deny) = %d, want 200", resp.StatusCode)
	}
	name, data = readEvent(t, br)
	if name != eventTool {
		t.Fatalf("frame after denial = %q, want %q", name, eventTool)
	}
	name, data = readEvent(t, br)
	assertEvent(t, name, data, eventDone, "{}")

	// The lock released: a fresh POST /chat is accepted.
	resp = postChat(t, ts.URL, "again")
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("fresh POST /chat after answering = %d, want 202", resp.StatusCode)
	}
}

// markdownStubModel is the markdown test double for agent.Model — the
// 017 "stubModel stays content-only" precedent: instead of changing
// the content-only stubModel, a NEW fake streams the pinned markdown
// document as TWO deltas ("## Hi\n" + "**bold**") in ONE iteration,
// no tool calls — the exact input of TestRenderFrameAfterMarkdownTurn.
type markdownStubModel struct{}

// Stream implements agent.Model: the two pinned markdown deltas, one
// iteration, then success.
func (m *markdownStubModel) Stream(ctx context.Context, req model.ChatRequest, onDelta func(model.Delta) error) error {
	for _, c := range []string{"## Hi\n", "**bold**"} {
		if err := onDelta(model.Delta{Content: c}); err != nil {
			return err
		}
	}
	return nil
}

// newMemoryTestServer builds a Server with the tier-1 memory store
// bound over a fresh t.TempDir() (the BindMemory additive pattern —
// New's signature is unchanged) AND the tier-2 store opened beside
// it (BindTier2, 020 — both-bound is the browser's rule), and starts
// it on a real httptest listener, returning the server, the
// tier-1 store's directory (tests can seed files, or leave the dir
// empty) and the tier-2 store (tests can seed records). The caller
// does not close it: t.Cleanup does.
func newMemoryTestServer(t *testing.T, stub agent.Model) (*httptest.Server, string, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	srv := New(newTestAgent(stub), 0, "")
	srv.BindMemory(memory.New(dir))
	tier2, err := store.Open(filepath.Join(dir, "memory.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	srv.BindTier2(tier2)
	t.Cleanup(func() {
		if err := tier2.Close(); err != nil {
			t.Errorf("tier2.Close: %v", err)
		}
	})
	ts := httptest.NewServer(srv.handler())
	t.Cleanup(ts.Close)
	return ts, dir, tier2
}

// TestRenderFrameAfterMarkdownTurn pins the 018 render e2e ordering:
// the subscriber receives the two RAW deltas ("## Hi\n" then
// "**bold**"), then the render frame with the EXACT parsed document
// bytes, then done — render STRICTLY before done, done terminal. The
// render payload parses the content ACCUMULATED across the deltas
// (runTurn's strings.Builder), not any single delta.
func TestRenderFrameAfterMarkdownTurn(t *testing.T) {
	// newTestServer is frozen on *stubModel, so the markdown turn's
	// server is built the same way (New → handler → httptest).
	srv := New(newTestAgent(&markdownStubModel{}), 0, "")
	ts := httptest.NewServer(srv.handler())
	t.Cleanup(ts.Close)
	br := sseStream(t, ts.URL)

	resp := postChat(t, ts.URL, "hi")
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /chat = %d, want 202", resp.StatusCode)
	}
	name, data := readEvent(t, br)
	assertEvent(t, name, data, eventDelta, `{"text":"## Hi\n"}`)
	name, data = readEvent(t, br)
	assertEvent(t, name, data, eventDelta, `{"text":"**bold**"}`)
	name, data = readEvent(t, br)
	assertEvent(t, name, data, eventRender,
		`{"blocks":[{"type":"heading","level":2,"spans":[{"type":"text","text":"Hi"}]},{"type":"paragraph","spans":[{"type":"bold","text":"bold"}]}]}`)
	name, data = readEvent(t, br)
	assertEvent(t, name, data, eventDone, "{}")
}

// TestRenderSkipPlain pins the skip rule's wire effect: a plain
// single-paragraph reply ("ok") broadcasts delta then done
// IMMEDIATELY — no render frame in between. A stray render would
// surface at the second read (render strictly precedes done), so
// this is mechanically sound.
func TestRenderSkipPlain(t *testing.T) {
	ts := newTestServer(t, &stubModel{responses: []stubResponse{
		{chunks: []string{"ok"}},
	}})
	br := sseStream(t, ts.URL)

	resp := postChat(t, ts.URL, "hi")
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /chat = %d, want 202", resp.StatusCode)
	}
	name, data := readEvent(t, br)
	assertEvent(t, name, data, eventDelta, `{"text":"ok"}`)
	name, data = readEvent(t, br)
	assertEvent(t, name, data, eventDone, "{}")
}

// TestMemoryEndpointOK: seeded tier-1 files are served verbatim — 200
// with "application/json; charset=utf-8" and the body exactly
// `{"profile":"alpha","notes":"beta","records":[]}` (field order:
// profile, notes, records — 020 appends the records section; an empty
// tier-2 store marshals as `[]`, never `null`).
func TestMemoryEndpointOK(t *testing.T) {
	ts, dir, _ := newMemoryTestServer(t, &stubModel{})
	if err := os.WriteFile(filepath.Join(dir, "profile.md"), []byte("alpha"), 0o644); err != nil {
		t.Fatalf("seeding profile.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "memory.md"), []byte("beta"), 0o644); err != nil {
		t.Fatalf("seeding memory.md: %v", err)
	}

	resp, err := http.Get(ts.URL + "/memory")
	if err != nil {
		t.Fatalf("GET /memory: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /memory = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q, want %q", ct, "application/json; charset=utf-8")
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	if string(body) != `{"profile":"alpha","notes":"beta","records":[]}` {
		t.Errorf("body = %q, want %q", body, `{"profile":"alpha","notes":"beta","records":[]}`)
	}
}

// TestMemoryEndpointMissing: an empty store dir is NOT an error — a
// missing file contributes an empty string (memory.Load contract), so
// the body is exactly `{"profile":"","notes":"","records":[]}`.
func TestMemoryEndpointMissing(t *testing.T) {
	ts, _, _ := newMemoryTestServer(t, &stubModel{})

	resp, err := http.Get(ts.URL + "/memory")
	if err != nil {
		t.Fatalf("GET /memory: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /memory = %d, want 200", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	if string(body) != `{"profile":"","notes":"","records":[]}` {
		t.Errorf("body = %q, want %q", body, `{"profile":"","notes":"","records":[]}`)
	}
}

// TestMemoryEndpointMethod: POST /memory → 405 — the /chat 405
// precedent (the method pattern rejects it; the browser is read-only
// by construction). DEVIATION (reported with evidence): the spec's
// "empty body" claim is wrong for this toolchain — Go 1.26.4's
// ServeMux writes "Method Not Allowed\n" as the 405 body for
// method-pattern mismatches (probed: POST /chat and /confirm reach
// their handlers because POST matches; GET /chat's 405 — which
// TestChatValidation asserts as STATUS ONLY — carries the same body).
// The route shape is pinned (method pattern, spec item 5), so the
// body is the mux's, not the handler's; this test pins the actual
// bytes.
func TestMemoryEndpointMethod(t *testing.T) {
	ts, _, _ := newMemoryTestServer(t, &stubModel{})

	resp, err := http.Post(ts.URL+"/memory", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST /memory: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /memory = %d, want 405", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	if string(body) != "Method Not Allowed\n" {
		t.Errorf("405 body = %q, want %q", body, "Method Not Allowed\n")
	}
}

// TestMemoryEndpointUnbound: a server WITHOUT BindMemory (test-only —
// runServe binds before Listen) answers 503 with the fixed string —
// the confirmer's nil-case reasoning mirrored.
func TestMemoryEndpointUnbound(t *testing.T) {
	ts := newTestServer(t, &stubModel{})

	resp, err := http.Get(ts.URL + "/memory")
	if err != nil {
		t.Fatalf("GET /memory: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("GET /memory (unbound) = %d, want 503", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type = %q, want %q", ct, "text/plain; charset=utf-8")
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	if string(body) != "memory browser is unavailable" {
		t.Errorf("body = %q, want %q", body, "memory browser is unavailable")
	}
}

// TestMemoryEndpointLoadError: the store is rooted at a REGULAR FILE
// instead of a directory, so the Join'd profile.md read fails ENOTDIR
// — a mechanically induced real I/O failure (no flakiness), answering
// 500 with the fixed string. (Missing files are empty, not errors;
// only a genuine read failure reaches this path.)
func TestMemoryEndpointLoadError(t *testing.T) {
	notADir := filepath.Join(t.TempDir(), "regular-file")
	if err := os.WriteFile(notADir, []byte("x"), 0o644); err != nil {
		t.Fatalf("seeding regular file: %v", err)
	}
	srv := New(newTestAgent(&stubModel{}), 0, "")
	srv.BindMemory(memory.New(notADir))
	// BindTier2 as well (020): the both-bound nil check must pass so
	// the tier-1 ENOTDIR load error — not a 503 — is what fires.
	tier2, err := store.Open(filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	srv.BindTier2(tier2)
	t.Cleanup(func() {
		if err := tier2.Close(); err != nil {
			t.Errorf("tier2.Close: %v", err)
		}
	})
	ts := httptest.NewServer(srv.handler())
	t.Cleanup(ts.Close)

	resp, err := http.Get(ts.URL + "/memory")
	if err != nil {
		t.Fatalf("GET /memory: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("GET /memory (load error) = %d, want 500", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type = %q, want %q", ct, "text/plain; charset=utf-8")
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	if string(body) != "memory browser failed to load" {
		t.Errorf("body = %q, want %q", body, "memory browser failed to load")
	}
}

// TestMemoryEndpointTier1OnlyBound: a server with BindMemory but NO
// BindTier2 (half-bound — a wiring bug runServe cannot produce)
// answers 503 with the fixed string: the browser serves BOTH tiers,
// so one honest rule covers it (020).
func TestMemoryEndpointTier1OnlyBound(t *testing.T) {
	srv := New(newTestAgent(&stubModel{}), 0, "")
	srv.BindMemory(memory.New(t.TempDir()))
	ts := httptest.NewServer(srv.handler())
	t.Cleanup(ts.Close)

	resp, err := http.Get(ts.URL + "/memory")
	if err != nil {
		t.Fatalf("GET /memory: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("GET /memory (tier-1 only) = %d, want 503", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type = %q, want %q", ct, "text/plain; charset=utf-8")
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	if string(body) != "memory browser is unavailable" {
		t.Errorf("body = %q, want %q", body, "memory browser is unavailable")
	}
}

// TestMemoryEndpointRecords: written tier-2 records ride along in
// the records section — newest-first, whitespace flattened, the
// 120-rune cap marked with an ellipsis (the 020 wire contract). The
// expected truncated excerpt is built with strings.Repeat, not a
// 120-char literal.
func TestMemoryEndpointRecords(t *testing.T) {
	ts, _, tier2 := newMemoryTestServer(t, &stubModel{})
	if _, err := tier2.Write("fact", "Alpha fact", "alpha body"); err != nil {
		t.Fatalf("Write fact: %v", err)
	}
	if _, err := tier2.Write("contact", "Beta contact", "beta\nbody  here"); err != nil {
		t.Fatalf("Write contact: %v", err)
	}
	if _, err := tier2.Write("note", "Gamma note", strings.Repeat("x", 125)); err != nil {
		t.Fatalf("Write note: %v", err)
	}

	resp, err := http.Get(ts.URL + "/memory")
	if err != nil {
		t.Fatalf("GET /memory: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /memory = %d, want 200", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	want := `{"profile":"","notes":"","records":[` +
		`{"id":3,"kind":"note","title":"Gamma note","excerpt":"` + strings.Repeat("x", 120) + `…"},` +
		`{"id":2,"kind":"contact","title":"Beta contact","excerpt":"beta body here"},` +
		`{"id":1,"kind":"fact","title":"Alpha fact","excerpt":"alpha body"}]}`
	if string(body) != want {
		t.Errorf("body = %q, want %q", body, want)
	}
}

// TestMemoryEndpointRecordsCap: 51 writes yield exactly 50 records
// — memoryRecordsLimit — newest-first: ids 51 down to 2, the oldest
// (id 1) cut by the cap. Pins the cap + id-DESC ordering end to end.
func TestMemoryEndpointRecordsCap(t *testing.T) {
	ts, _, tier2 := newMemoryTestServer(t, &stubModel{})
	for i := range 51 {
		if _, err := tier2.Write("note", "Capped record", "Repeated body."); err != nil {
			t.Fatalf("Write %d: %v", i, err)
		}
	}

	resp, err := http.Get(ts.URL + "/memory")
	if err != nil {
		t.Fatalf("GET /memory: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /memory = %d, want 200", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	var parsed struct {
		Records []memoryRecord `json:"records"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("decoding body: %v", err)
	}
	if len(parsed.Records) != 50 {
		t.Fatalf("records = %d, want 50", len(parsed.Records))
	}
	if parsed.Records[0].ID != 51 {
		t.Errorf("records[0].ID = %d, want 51", parsed.Records[0].ID)
	}
	if parsed.Records[49].ID != 2 {
		t.Errorf("records[49].ID = %d, want 2", parsed.Records[49].ID)
	}
	for _, r := range parsed.Records {
		if r.ID == 1 {
			t.Errorf("records contain id 1, want the oldest record cut by the cap")
			break
		}
	}
}

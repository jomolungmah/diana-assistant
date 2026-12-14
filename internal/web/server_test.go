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
	"strings"
	"sync"
	"testing"
	"time"

	"diana/internal/agent"
	"diana/internal/model"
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
	go func() { serveDone <- srv.serve(ctx, ln) }()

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

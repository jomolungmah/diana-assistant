package web

import (
	"encoding/json"
	"sync"
)

// The SSE event vocabulary, pinned now so 017 (confirm prompts + tool
// feed) and 018 (memory browser) can extend it without breaking
// existing clients: NEW event names only; the frame shapes below are
// frozen. 016 emits connected/delta/done/error; "tool" and "confirm"
// are RESERVED for 017 and no frames with those names are emitted yet.
const (
	// eventConnected is the connect handshake frame; data is {}.
	eventConnected = "connected"
	// eventDelta is one streamed reply chunk; data is {"text": "..."}.
	eventDelta = "delta"
	// eventDone closes a successful turn; data is {}.
	eventDone = "done"
	// eventError reports a failed turn; data is {"message": "..."}
	// carrying the Run error string verbatim.
	eventError = "error"
)

// deltaPayload is the data of a delta frame. Text is JSON-escaped by
// encodeFrame, so control characters in a streamed chunk (newlines
// included) never produce a raw newline in the SSE data line.
type deltaPayload struct {
	Text string `json:"text"`
}

// errorPayload is the data of an error frame.
type errorPayload struct {
	Message string `json:"message"`
}

// encodeFrame renders one SSE frame in the pinned wire format:
//
//	event: <name>\ndata: <json>\n\n
//
// The data is JSON because delta chunks may contain newlines or other
// control characters: encoding/json escapes them (and <>& too —
// defense in depth against a future innerHTML client), so the data
// line always stays a single line. The pinned payloads carry string
// fields only, so json.Marshal cannot fail; an error here would be a
// programming error in this package.
func encodeFrame(name string, payload any) []byte {
	b, err := json.Marshal(payload)
	if err != nil {
		// Unreachable for the string-only payloads above; degrade to a
		// JSON null data line rather than dropping the event.
		b = []byte("null")
	}
	return []byte("event: " + name + "\ndata: " + string(b) + "\n\n")
}

// connectedFrame is the connect handshake frame: data {}.
func connectedFrame() []byte {
	return encodeFrame(eventConnected, struct{}{})
}

// deltaFrame is one streamed reply chunk: data {"text": "..."}.
func deltaFrame(text string) []byte {
	return encodeFrame(eventDelta, deltaPayload{Text: text})
}

// doneFrame closes a successful turn: data {}.
func doneFrame() []byte {
	return encodeFrame(eventDone, struct{}{})
}

// errorFrame reports a failed turn: data {"message": "..."} with the
// error string verbatim.
func errorFrame(message string) []byte {
	return encodeFrame(eventError, errorPayload{Message: message})
}

// subChanCap is the per-subscriber frame buffer. Single-user
// localhost: a full buffer means the client is not keeping up, and
// dropping frames beats blocking the turn (see hub.broadcast).
const subChanCap = 64

// sub is one SSE subscriber: a buffered channel of encoded frames.
type sub struct {
	ch chan []byte
}

// hub fans encoded frames out to every connected SSE subscriber.
// All methods are safe for concurrent use.
type hub struct {
	mu     sync.Mutex
	subs   map[*sub]struct{}
	closed bool
}

// newHub returns an empty hub with no subscribers.
func newHub() *hub {
	return &hub{subs: make(map[*sub]struct{})}
}

// subscribe registers a new subscriber. A subscription created after
// close is already closed, so the SSE handler returns immediately.
func (h *hub) subscribe() *sub {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := &sub{ch: make(chan []byte, subChanCap)}
	if h.closed {
		close(s.ch)
		return s
	}
	h.subs[s] = struct{}{}
	return s
}

// unsubscribe removes s from the hub. It is a no-op for a subscription
// that close already removed, so handlers may always defer it.
func (h *hub) unsubscribe(s *sub) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subs, s)
}

// broadcast sends frame to every subscriber without ever blocking:
// the send to a full channel is dropped (single-user localhost:
// dropping beats blocking the turn loop).
func (h *hub) broadcast(frame []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		select {
		case s.ch <- frame:
		default:
			// Full channel: drop the frame for this subscriber.
		}
	}
}

// close closes every subscription AND marks the hub closed, so later
// subscribes get already-closed channels. The SSE handlers therefore
// return, which is what lets http.Server.Shutdown complete: close must
// run BEFORE Shutdown, or Shutdown blocks on the open SSE connections.
// close is idempotent.
func (h *hub) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for s := range h.subs {
		close(s.ch)
		delete(h.subs, s)
	}
}

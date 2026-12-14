package web

import (
	"fmt"
	"testing"
	"time"
)

// TestEncodeFrameDeltaExactBytes pins the frame format byte-for-byte:
// delta("a\nb") encodes to exactly `event: delta\ndata: {"text":"a\nb"}\n\n`
// where the \n inside the JSON string is the TWO-CHARACTER escape
// (backslash + n) — encoding/json escapes control characters, so the
// data line never carries a raw newline.
func TestEncodeFrameDeltaExactBytes(t *testing.T) {
	got := string(deltaFrame("a\nb"))
	want := "event: delta\ndata: {\"text\":\"a\\nb\"}\n\n"
	if got != want {
		t.Errorf("deltaFrame(%q) = %q,\n want %q", "a\nb", got, want)
	}
}

// TestEncodeFrameVocabulary pins the remaining 016 frame shapes: the
// event names and the exact data payloads ({} for the empty frames,
// {"message": "..."} for errors).
func TestEncodeFrameVocabulary(t *testing.T) {
	tests := []struct {
		name string
		got  string
		want string
	}{
		{
			name: "connected",
			got:  string(connectedFrame()),
			want: "event: connected\ndata: {}\n\n",
		},
		{
			name: "done",
			got:  string(doneFrame()),
			want: "event: done\ndata: {}\n\n",
		},
		{
			name: "error",
			got:  string(errorFrame("boom")),
			want: "event: error\ndata: {\"message\":\"boom\"}\n\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("frame = %q,\n want %q", tt.got, tt.want)
			}
		})
	}
}

// TestEncodeFrameConfirmExactBytes pins the 017 confirm frame shape
// byte-for-byte: confirmFrame("sudo ls", "sudo", "sudo requires root
// privileges") encodes to exactly
// `event: confirm\ndata: {"command":"sudo ls","rule":"sudo","reason":"sudo requires root privileges"}\n\n`
// — the payload fields marshal in DECLARATION order (Command, Rule,
// Reason).
func TestEncodeFrameConfirmExactBytes(t *testing.T) {
	got := string(confirmFrame("sudo ls", "sudo", "sudo requires root privileges"))
	want := "event: confirm\ndata: {\"command\":\"sudo ls\",\"rule\":\"sudo\",\"reason\":\"sudo requires root privileges\"}\n\n"
	if got != want {
		t.Errorf("confirmFrame(...) = %q,\n want %q", got, want)
	}
}

// TestEncodeFrameToolExactBytes pins the 017 tool frame shape
// byte-for-byte: toolFrame("memory_add → ok") encodes to exactly
// `event: tool\ndata: {"text":"memory_add → ok"}\n\n` — the "→"
// (U+2192) rides as RAW UTF-8 (encoding/json escapes control chars,
// <>& and U+2028/9 only).
func TestEncodeFrameToolExactBytes(t *testing.T) {
	got := string(toolFrame("memory_add → ok"))
	want := "event: tool\ndata: {\"text\":\"memory_add → ok\"}\n\n"
	if got != want {
		t.Errorf("toolFrame(...) = %q,\n want %q", got, want)
	}
}

// TestHubBroadcastReachesSubscribersInOrder: broadcast reaches two
// subscribers, and each sees the frames in broadcast order.
func TestHubBroadcastReachesSubscribersInOrder(t *testing.T) {
	h := newHub()
	s1 := h.subscribe()
	s2 := h.subscribe()

	h.broadcast([]byte("frame-1"))
	h.broadcast([]byte("frame-2"))

	for i, s := range []*sub{s1, s2} {
		var got []string
		for j := 0; j < 2; j++ {
			select {
			case f := <-s.ch:
				got = append(got, string(f))
			case <-time.After(2 * time.Second):
				t.Fatalf("subscriber %d: timed out waiting for frame %d", i+1, j+1)
			}
		}
		if got[0] != "frame-1" || got[1] != "frame-2" {
			t.Errorf("subscriber %d frames = %v, want [frame-1 frame-2]", i+1, got)
		}
	}
}

// TestHubCloseUnblocksWaitingSubscriber: close closes every
// subscription, so a subscriber waiting on an empty channel returns —
// this is what lets http.Server.Shutdown complete.
func TestHubCloseUnblocksWaitingSubscriber(t *testing.T) {
	h := newHub()
	s := h.subscribe()

	returned := make(chan struct{})
	go func() {
		defer close(returned)
		<-s.ch // blocks until the hub closes the subscription
	}()

	h.close()

	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("hub.close did not unblock the waiting subscriber")
	}
}

// TestHubSubscribeAfterClose: a subscription created after close is
// already closed, so the SSE handler returns immediately.
func TestHubSubscribeAfterClose(t *testing.T) {
	h := newHub()
	h.close()

	s := h.subscribe()
	if _, ok := <-s.ch; ok {
		t.Error("subscribe after close returned an open channel, want closed")
	}
}

// TestHubFullSubscriberDropsFrames: a full subscriber drops frames
// without blocking the broadcaster; the buffered frames arrive intact
// and in order, and the dropped frame never does.
func TestHubFullSubscriberDropsFrames(t *testing.T) {
	h := newHub()
	s := h.subscribe()

	for i := 0; i < subChanCap; i++ {
		h.broadcast([]byte(fmt.Sprintf("frame-%d", i)))
	}

	// The channel is full: another broadcast must not block, and the
	// frame must be dropped for this subscriber.
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.broadcast([]byte("dropped"))
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("broadcast blocked on a full subscriber")
	}

	// Drain: exactly subChanCap frames, in order.
	for i := 0; i < subChanCap; i++ {
		select {
		case f := <-s.ch:
			if want := fmt.Sprintf("frame-%d", i); string(f) != want {
				t.Fatalf("frame %d = %q, want %q", i, f, want)
			}
		default:
			t.Fatalf("subscriber channel drained early at frame %d", i)
		}
	}
	select {
	case f := <-s.ch:
		t.Errorf("dropped frame arrived anyway: %q", f)
	default:
		// Expected: the dropped frame never landed.
	}
}

// TestEncodeFrameRenderExactBytes pins the 018 render frame shape
// byte-for-byte: renderFrame of one paragraph carrying text span "hi"
// encodes to exactly
// `event: render\ndata: {"blocks":[{"type":"paragraph","spans":[{"type":"text","text":"hi"}]}]}\n\n`
// — the payload fields marshal in DECLARATION order (the
// confirmPayload precedent above).
func TestEncodeFrameRenderExactBytes(t *testing.T) {
	blocks := []any{paragraphPayload{
		Type:  blockParagraph,
		Spans: []any{spanPayload{Type: spanText, Text: "hi"}},
	}}
	got := string(renderFrame(blocks))
	want := "event: render\ndata: {\"blocks\":[{\"type\":\"paragraph\",\"spans\":[{\"type\":\"text\",\"text\":\"hi\"}]}]}\n\n"
	if got != want {
		t.Errorf("renderFrame(...) = %q,\n want %q", got, want)
	}
}

// TestEncodeFrameFieldOrder pins the payload field ORDER (Go marshals
// struct fields in declaration order, markdown.go): a heading carries
// level BEFORE spans, and a link span carries href AFTER text.
func TestEncodeFrameFieldOrder(t *testing.T) {
	blocks := []any{
		headingPayload{
			Type:  blockHeading,
			Level: 2,
			Spans: []any{spanPayload{Type: spanText, Text: "Hi"}},
		},
		paragraphPayload{
			Type:  blockParagraph,
			Spans: []any{linkPayload{Type: spanLink, Text: "x", Href: "https://ok"}},
		},
	}
	got := string(renderFrame(blocks))
	want := "event: render\ndata: {\"blocks\":[" +
		"{\"type\":\"heading\",\"level\":2,\"spans\":[{\"type\":\"text\",\"text\":\"Hi\"}]}," +
		"{\"type\":\"paragraph\",\"spans\":[{\"type\":\"link\",\"text\":\"x\",\"href\":\"https://ok\"}]}" +
		"]}\n\n"
	if got != want {
		t.Errorf("renderFrame(...) = %q,\n want %q", got, want)
	}
}

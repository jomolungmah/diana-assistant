package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// sseContentFixture is hand-written SSE text: a keep-alive comment, two
// content deltas, and the [DONE] sentinel.
const sseContentFixture = ": keep-alive\n\n" +
	`data: {"choices":[{"delta":{"content":"Hello"}}]}` + "\n\n" +
	`data: {"choices":[{"delta":{"content":" world"}}]}` + "\n\n" +
	"data: [DONE]\n\n"

// sseToolCallsFixture is hand-written SSE text: one content delta plus
// the first fragment of tool call 0, then two further argument fragments
// for tool call 0, then tool call 1 arriving in a single event, then
// [DONE]. The tool call is split across multiple SSE events by index.
const sseToolCallsFixture = "" +
	`data: {"choices":[{"delta":{"content":"Let me check.","tool_calls":[{"index":0,"id":"call_w","function":{"name":"get_weather","arguments":""}}]}}]}` + "\n\n" +
	`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"city\": \"Ber"}}]}}]}` + "\n\n" +
	`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"lin\"}"}}]}}]}` + "\n\n" +
	`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_t","function":{"name":"get_time","arguments":"{}"}}]}}]}` + "\n\n" +
	"data: [DONE]\n\n"

func TestStreamDeliversContentDeltasInOrder(t *testing.T) {
	var gotBody map[string]any
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, sseContentFixture)
	}))
	defer srv.Close()

	c := New(srv.URL, "stream-key", srv.Client())
	var deltas []Delta
	err := c.Stream(context.Background(), ChatRequest{Model: "m"}, func(d Delta) error {
		deltas = append(deltas, d)
		return nil
	})
	if err != nil {
		t.Fatalf("Stream: unexpected error: %v", err)
	}

	if len(deltas) != 2 {
		t.Fatalf("deltas: got %d, want 2", len(deltas))
	}
	if deltas[0].Content != "Hello" || deltas[1].Content != " world" {
		t.Errorf("content deltas: got %q, %q; want %q, %q",
			deltas[0].Content, deltas[1].Content, "Hello", " world")
	}
	for i, d := range deltas {
		if len(d.ToolCalls) != 0 {
			t.Errorf("delta %d: unexpected tool calls %+v", i, d.ToolCalls)
		}
	}

	// Request shape: streaming enabled, bearer auth.
	if got := gotBody["stream"]; got != true {
		t.Errorf("request stream: got %v, want true", got)
	}
	if gotAuth != "Bearer stream-key" {
		t.Errorf("authorization header: got %q, want bearer auth", gotAuth)
	}
}

func TestStreamAccumulatesToolCallByIndex(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, sseToolCallsFixture)
	}))
	defer srv.Close()

	c := New(srv.URL, "k", srv.Client())
	var deltas []Delta
	err := c.Stream(context.Background(), ChatRequest{Model: "m"}, func(d Delta) error {
		deltas = append(deltas, d)
		return nil
	})
	if err != nil {
		t.Fatalf("Stream: unexpected error: %v", err)
	}

	// Expect: content delta first, then one Delta per completed tool
	// call (in index order), each carrying the fully assembled call.
	if len(deltas) != 3 {
		t.Fatalf("deltas: got %d, want 3", len(deltas))
	}
	if deltas[0].Content != "Let me check." || len(deltas[0].ToolCalls) != 0 {
		t.Errorf("delta 0: got %+v, want content %q", deltas[0], "Let me check.")
	}
	if len(deltas[1].ToolCalls) != 1 {
		t.Fatalf("delta 1: got %d tool calls, want 1", len(deltas[1].ToolCalls))
	}
	tc := deltas[1].ToolCalls[0]
	if tc.ID != "call_w" || tc.Function.Name != "get_weather" {
		t.Errorf("delta 1 tool call: got %+v, want call_w/get_weather", tc)
	}
	if want := `{"city": "Berlin"}`; tc.Function.Arguments != want {
		t.Errorf("delta 1 arguments: got %q, want %q", tc.Function.Arguments, want)
	}
	if len(deltas[2].ToolCalls) != 1 {
		t.Fatalf("delta 2: got %d tool calls, want 1", len(deltas[2].ToolCalls))
	}
	tc = deltas[2].ToolCalls[0]
	if tc.ID != "call_t" || tc.Function.Name != "get_time" || tc.Function.Arguments != "{}" {
		t.Errorf("delta 2 tool call: got %+v, want call_t/get_time/{}", tc)
	}
}

func TestStreamStopsAtDone(t *testing.T) {
	// Hand-written SSE text: one content delta, [DONE], then a trailing
	// event that must never be delivered.
	fixture := `data: {"choices":[{"delta":{"content":"only"}}]}` + "\n\n" +
		"data: [DONE]\n\n" +
		`data: {"choices":[{"delta":{"content":"IGNORED"}}]}` + "\n\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, fixture)
	}))
	defer srv.Close()

	c := New(srv.URL, "k", srv.Client())
	var contents []string
	err := c.Stream(context.Background(), ChatRequest{Model: "m"}, func(d Delta) error {
		contents = append(contents, d.Content)
		return nil
	})
	if err != nil {
		t.Fatalf("Stream: unexpected error: %v", err)
	}
	if len(contents) != 1 || contents[0] != "only" {
		t.Errorf("contents: got %q, want [%q]", contents, "only")
	}
}

func TestStreamNon200Errors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "rate limited", http.StatusTooManyRequests)
	}))
	defer srv.Close()

	c := New(srv.URL, "k", srv.Client())
	err := c.Stream(context.Background(), ChatRequest{Model: "m"}, func(Delta) error {
		t.Error("onDelta must not be called on a non-200 response")
		return nil
	})
	if err == nil {
		t.Fatal("Stream on status 429: want error, got nil")
	}
	if !strings.Contains(err.Error(), "429") {
		t.Errorf("error %q does not contain status code 429", err)
	}
}

func TestStreamRespectsContextCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"first"}}]}`+"\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done() // block until the client goes away
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	c := New(srv.URL, "k", srv.Client())
	var contents []string
	err := c.Stream(ctx, ChatRequest{Model: "m"}, func(d Delta) error {
		contents = append(contents, d.Content)
		cancel() // cancel mid-stream: Stream must stop
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Stream err = %v, want context.Canceled", err)
	}
	if len(contents) != 1 || contents[0] != "first" {
		t.Errorf("contents: got %q, want [first]", contents)
	}
}

func TestStreamTruncatedWithoutDoneErrors(t *testing.T) {
	// Hand-written SSE text: a content delta, then a tool call whose
	// arguments are split across two events, then EOF with NO [DONE].
	fixture := `data: {"choices":[{"delta":{"content":"hello"}}]}` + "\n\n" +
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_x","function":{"name":"f","arguments":"{\"a\":"}}]}}]}` + "\n\n" +
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]}}]}` + "\n\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, fixture)
	}))
	defer srv.Close()

	c := New(srv.URL, "k", srv.Client())
	var deltas []Delta
	err := c.Stream(context.Background(), ChatRequest{Model: "m"}, func(d Delta) error {
		deltas = append(deltas, d)
		return nil
	})
	if err == nil {
		t.Fatal("Stream on truncated stream (EOF without [DONE]): want error, got nil")
	}
	if !strings.Contains(err.Error(), "[DONE]") {
		t.Errorf("error %q does not mention the missing [DONE] sentinel", err)
	}
	// The content delta is delivered; the partial tool call is NOT
	// emitted — a truncated stream must not look like success.
	if len(deltas) != 1 {
		t.Fatalf("deltas: got %d, want 1 (content only): %+v", len(deltas), deltas)
	}
	if deltas[0].Content != "hello" || len(deltas[0].ToolCalls) != 0 {
		t.Errorf("delta 0: got %+v, want content %q and no tool calls", deltas[0], "hello")
	}
}

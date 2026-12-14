package model

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// cannedCompletion is a hand-written, fixed chat completions response.
const cannedCompletion = `{
  "id": "chatcmpl-test",
  "object": "chat.completion",
  "model": "test-model",
  "choices": [
    {
      "index": 0,
      "message": {"role": "assistant", "content": "Hello from the canned model."},
      "finish_reason": "stop"
    }
  ]
}`

func TestCompleteParsesCannedCompletion(t *testing.T) {
	var gotMethod, gotPath, gotAuth string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, cannedCompletion)
	}))
	defer srv.Close()

	c := New(srv.URL, "test-key-123", srv.Client())
	resp, err := c.Complete(context.Background(), ChatRequest{
		Model:    "test-model",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Complete: unexpected error: %v", err)
	}

	if len(resp.Choices) != 1 {
		t.Fatalf("choices: got %d, want 1", len(resp.Choices))
	}
	if got := resp.Choices[0].Message.Content; got != "Hello from the canned model." {
		t.Errorf("content: got %q, want %q", got, "Hello from the canned model.")
	}
	if got := resp.Choices[0].FinishReason; got != "stop" {
		t.Errorf("finish_reason: got %q, want %q", got, "stop")
	}

	// Request shape: POST to <baseURL>/chat/completions, bearer auth,
	// streaming disabled.
	if gotMethod != http.MethodPost {
		t.Errorf("method: got %q, want %q", gotMethod, http.MethodPost)
	}
	if gotPath != "/chat/completions" {
		t.Errorf("path: got %q, want %q", gotPath, "/chat/completions")
	}
	if gotAuth != "Bearer test-key-123" {
		t.Errorf("authorization header: got %q, want bearer auth", gotAuth)
	}
	if got := gotBody["model"]; got != "test-model" {
		t.Errorf("request model: got %v, want %q", got, "test-model")
	}
	if got := gotBody["stream"]; got != false {
		t.Errorf("request stream: got %v, want false", got)
	}
}

func TestCompleteParsesToolCalls(t *testing.T) {
	const fixture = `{
      "choices": [
        {
          "index": 0,
          "message": {
            "role": "assistant",
            "content": "",
            "tool_calls": [
              {"id": "call_1", "function": {"name": "get_weather", "arguments": "{\"city\": \"Berlin\"}"}}
            ]
          },
          "finish_reason": "tool_calls"
        }
      ]
    }`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, fixture)
	}))
	defer srv.Close()

	c := New(srv.URL, "k", srv.Client())
	resp, err := c.Complete(context.Background(), ChatRequest{Model: "m"})
	if err != nil {
		t.Fatalf("Complete: unexpected error: %v", err)
	}
	if len(resp.Choices) != 1 {
		t.Fatalf("choices: got %d, want 1", len(resp.Choices))
	}
	calls := resp.Choices[0].Message.ToolCalls
	if len(calls) != 1 {
		t.Fatalf("tool_calls: got %d, want 1", len(calls))
	}
	if calls[0].ID != "call_1" || calls[0].Function.Name != "get_weather" {
		t.Errorf("tool call: got %+v, want call_1/get_weather", calls[0])
	}
	if want := `{"city": "Berlin"}`; calls[0].Function.Arguments != want {
		t.Errorf("arguments: got %q, want %q", calls[0].Function.Arguments, want)
	}
}

func TestCompleteNon200Errors(t *testing.T) {
	const apiKey = "sk-secret-must-not-appear"
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"unauthorized", http.StatusUnauthorized, `{"error":{"message":"Incorrect API key provided"}}`},
		{"server error", http.StatusInternalServerError, `internal boom`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, tc.body, tc.status)
			}))
			defer srv.Close()

			c := New(srv.URL, apiKey, srv.Client())
			_, err := c.Complete(context.Background(), ChatRequest{Model: "m"})
			if err == nil {
				t.Fatalf("Complete on status %d: want error, got nil", tc.status)
			}
			if !strings.Contains(err.Error(), fmt.Sprint(tc.status)) {
				t.Errorf("error %q does not contain status code %d", err, tc.status)
			}
			if !strings.Contains(err.Error(), tc.body) {
				t.Errorf("error %q does not contain response body %q", err, tc.body)
			}
			if strings.Contains(err.Error(), apiKey) {
				t.Error("error leaks the API key")
			}
		})
	}
}

func TestCompleteTruncatesErrorBody(t *testing.T) {
	long := strings.Repeat("A", 2*maxErrorBody)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		fmt.Fprint(w, long)
	}))
	defer srv.Close()

	c := New(srv.URL, "k", srv.Client())
	_, err := c.Complete(context.Background(), ChatRequest{Model: "m"})
	if err == nil {
		t.Fatal("Complete on status 502: want error, got nil")
	}
	msg := err.Error()
	if !strings.Contains(msg, long[:maxErrorBody]) {
		t.Error("error does not contain the first maxErrorBody bytes of the body")
	}
	if strings.Contains(msg, long) {
		t.Error("error contains the full untruncated body")
	}
}

func TestCompleteNormalizesTrailingSlash(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		fmt.Fprint(w, cannedCompletion)
	}))
	defer srv.Close()

	for _, base := range []string{srv.URL + "/v1", srv.URL + "/v1/"} {
		c := New(base, "k", srv.Client())
		if _, err := c.Complete(context.Background(), ChatRequest{Model: "m"}); err != nil {
			t.Fatalf("Complete with base %q: unexpected error: %v", base, err)
		}
	}
	if len(paths) != 2 {
		t.Fatalf("server saw %d requests, want 2", len(paths))
	}
	for _, p := range paths {
		if p != "/v1/chat/completions" {
			t.Errorf("request path: got %q, want %q", p, "/v1/chat/completions")
		}
	}
}

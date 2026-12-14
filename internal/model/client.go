// Package model implements a minimal OpenAI-compatible chat
// completions client (completion and SSE streaming) using only the Go
// standard library.
//
// Safety: the API key is transported exclusively in the
// Authorization: Bearer header. This package never logs, persists, or
// prints the key — including in error strings.
package model

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// maxErrorBody caps how much of a non-200 response body is kept in
// errors, so a huge error payload cannot blow up logs or memory.
const maxErrorBody = 512

// Client is a minimal OpenAI-compatible chat completions client.
//
// The API key is held for the lifetime of the client and is only ever
// sent in the Authorization: Bearer header; it never appears in logs or
// errors.
type Client struct {
	baseURL string // trailing slashes trimmed; see New
	apiKey  string
	hc      *http.Client
}

// New returns a Client that talks to the OpenAI-compatible API rooted
// at baseURL, authenticating with apiKey. A trailing slash on baseURL is
// normalized away, so both "https://x/v1" and "https://x/v1/" yield
// "<baseURL>/chat/completions" with exactly one slash. A nil hc selects
// http.DefaultClient.
func New(baseURL, apiKey string, hc *http.Client) *Client {
	if hc == nil {
		hc = http.DefaultClient
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		hc:      hc,
	}
}

// endpoint is the chat completions URL, joined with exactly one slash.
func (c *Client) endpoint() string {
	return c.baseURL + "/chat/completions"
}

// Complete sends a chat completion request (streaming disabled) and
// returns the parsed response. A non-200 response yields an error
// wrapping the HTTP status code and a truncated response body.
func (c *Client) Complete(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	req.Stream = false
	httpReq, err := c.newRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	resp, err := c.hc.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("model: chat completions request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, responseError(resp)
	}
	var out ChatResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("model: decoding completion: %w", err)
	}
	return &out, nil
}

// newRequest marshals req and builds the authenticated POST request for
// the chat completions endpoint.
func (c *Client) newRequest(ctx context.Context, req ChatRequest) (*http.Request, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("model: marshalling request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(), strings.NewReader(string(body)))
	if err != nil {
		return nil, fmt.Errorf("model: building request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	return httpReq, nil
}

// responseError builds the error for a non-200 response: it wraps the
// status code and a truncated body. The API key is never part of it.
func responseError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	return fmt.Errorf("model: chat completions: unexpected status %d: %s",
		resp.StatusCode, strings.TrimSpace(string(body)))
}

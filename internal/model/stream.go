package model

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// maxSSELine is the largest SSE data line readSSE accepts; chunks carry
// whole JSON documents, so the default 64 KiB scanner limit is too low.
const maxSSELine = 1 << 20 // 1 MiB

// Stream sends a chat completion request with streaming enabled and
// delivers incremental updates to onDelta as they arrive: content
// fragments in arrival order, and each completed tool call — assembled
// from its SSE fragments by index — as a single Delta. Reading stops at
// the SSE "data: [DONE]" sentinel.
//
// A non-200 response yields an error wrapping the HTTP status code. If
// onDelta returns an error, Stream stops and returns it wrapped.
// Context cancellation is honored: Stream returns ctx.Err().
func (c *Client) Stream(ctx context.Context, req ChatRequest, onDelta func(Delta) error) error {
	req.Stream = true
	httpReq, err := c.newRequest(ctx, req)
	if err != nil {
		return err
	}
	resp, err := c.hc.Do(httpReq)
	if err != nil {
		return fmt.Errorf("model: streaming request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return responseError(resp)
	}
	return readSSE(ctx, resp.Body, onDelta)
}

// readSSE consumes an SSE response body, parsing "data: <json>" lines
// until the "[DONE]" sentinel. Other SSE fields (comments, event types)
// are ignored. ctx cancellation is checked between events and on read
// errors. A stream that ends cleanly before "[DONE]" with tool-call
// fragments accumulated is truncated: it fails with an error instead of
// dropping the partial tool calls.
func readSSE(ctx context.Context, r io.Reader, onDelta func(Delta) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), maxSSELine)

	var pending []*pendingToolCall // tool-call fragments by index
	sawDone := false               // whether the [DONE] sentinel was seen
	for sc.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue // blank separator between events
		}
		if !strings.HasPrefix(line, "data:") {
			continue // comments and other SSE fields
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			sawDone = true
			break
		}

		var chunk sseChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return fmt.Errorf("model: decoding SSE chunk: %w", err)
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		delta := chunk.Choices[0].Delta
		if delta.Content != "" {
			if err := onDelta(Delta{Content: delta.Content}); err != nil {
				return fmt.Errorf("model: onDelta: %w", err)
			}
		}
		for _, tc := range delta.ToolCalls {
			if tc.Index < 0 {
				continue
			}
			for len(pending) <= tc.Index {
				pending = append(pending, nil)
			}
			if pending[tc.Index] == nil {
				pending[tc.Index] = &pendingToolCall{}
			}
			p := pending[tc.Index]
			if tc.ID != "" { // id appears once, on the first fragment
				p.id = tc.ID
			}
			if tc.Function.Name != "" {
				p.name = tc.Function.Name
			}
			p.arguments.WriteString(tc.Function.Arguments) // fragments concatenated
		}
	}
	if err := sc.Err(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("model: reading SSE stream: %w", err)
	}
	if !sawDone {
		// Clean EOF without the [DONE] sentinel: the stream was
		// truncated. Fail rather than drop accumulated tool-call
		// fragments silently.
		if len(pending) > 0 {
			return errors.New("model: SSE stream ended before [DONE]")
		}
		return nil
	}
	// Emit each completed tool call as one Delta.
	for _, p := range pending {
		if p == nil {
			continue
		}
		tc := ToolCall{
			ID:       p.id,
			Function: ToolCallFunction{Name: p.name, Arguments: p.arguments.String()},
		}
		if err := onDelta(Delta{ToolCalls: []ToolCall{tc}}); err != nil {
			return fmt.Errorf("model: onDelta: %w", err)
		}
	}
	return nil
}

// pendingToolCall assembles one tool call from its SSE fragments.
type pendingToolCall struct {
	id        string
	name      string
	arguments strings.Builder
}

// sseChunk is the slice of the streaming chat completions schema this
// client needs: choices[0].delta.
type sseChunk struct {
	Choices []sseChoice `json:"choices"`
}

type sseChoice struct {
	Delta sseDelta `json:"delta"`
}

type sseDelta struct {
	Content   string        `json:"content"`
	ToolCalls []sseToolCall `json:"tool_calls"`
}

// sseToolCall is one tool-call delta; Index ties fragments of the same
// call together across events.
type sseToolCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

---
id: 3
title: OpenAI-compatible model client (stdlib HTTP + SSE streaming)
status: backlog
deps: [1]
assignee:
created: 2026-12-14
updated: 2026-12-14
commit:
evidence:
---

## Spec
Implement `internal/model`: a minimal OpenAI-compatible chat-completions client using only Go stdlib (`net/http`, `encoding/json`, `bufio`). No vendor SDK. The API key is only transported in the `Authorization: Bearer` header; safety rule (AGENTS.md, quote verbatim): "Never read, modify, or commit .env files, credentials, or secrets." — the client never logs, persists, or prints the key.

- `types.go`: `ChatMessage{Role, Content, ToolCalls []ToolCall, ToolCallID}`, `ToolCall{ID, Function{Name, Arguments}}`, `ToolDef{Name, Description, Parameters json.RawMessage}`, `ChatRequest{Model, Messages, Tools, Stream}`, `ChatResponse`, `Delta{Content string, ToolCalls []ToolCall}`.
- `client.go`: `New(baseURL, apiKey string, hc *http.Client) *Client`; `Complete(ctx, ChatRequest) (*ChatResponse, error)` — POST to `<baseURL>/chat/completions` (single-slash join), non-200 → error wrapping status code and truncated body.
- `stream.go`: `Stream(ctx, ChatRequest, onDelta func(Delta) error) error` — same endpoint with `"stream": true`; read SSE via `bufio.Scanner`; handle `data: <json>` lines and terminate on `data: [DONE]`; per chunk parse `choices[0].delta`; emit content deltas to `onDelta` as they arrive; accumulate `tool_calls` deltas by index (id appears once, `arguments` fragments concatenated) and emit each completed tool call as one `Delta`; respect ctx cancellation (`ctx.Err()`); non-200 → error with status code.

Files: `internal/model/client.go`, `internal/model/stream.go`, `internal/model/types.go`, `internal/model/client_test.go`, `internal/model/stream_test.go`.

## Acceptance criteria
- [ ] `go test ./internal/model` passes.
- [ ] httptest-based tests prove: `Complete` parses a canned JSON completion; `Complete` on HTTP 401 and 500 returns errors containing the status code; `Stream` delivers content deltas in order; `Stream` accumulates a tool call whose deltas are split across multiple SSE events (by index); `Stream` stops at `data: [DONE]`; `Stream` on non-200 returns an error.
- [ ] SSE fixtures are hand-written SSE text served by `httptest` (no recorded traffic, no external network in tests).
- [ ] `go list -f '{{.Imports}}' ./internal/model` lists only Go stdlib paths (no external module paths).

## Log
- 2026-12-14: created by planner from v1 MVP decomposition (ARCHITECTURE.md: OpenAI-compatible chat completions, configurable base URL, streaming, stdlib first).
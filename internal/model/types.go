package model

import "encoding/json"

// ChatMessage is one message in a chat conversation. Role is one of
// "system", "user", "assistant", or "tool".
type ChatMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

// ToolCall is a function call requested by the model.
type ToolCall struct {
	ID       string           `json:"id"`
	Function ToolCallFunction `json:"function"`
}

// ToolCallFunction is the function a ToolCall invokes: its name and its
// JSON-encoded arguments.
type ToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolDef describes a function-calling tool offered to the model.
// Parameters holds a JSON Schema document as raw JSON.
type ToolDef struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

// MarshalJSON renders the tool in OpenAI's wire format:
//
//	{"type":"function","function":{"name":...,"description":...,"parameters":...}}
func (t ToolDef) MarshalJSON() ([]byte, error) {
	type fnJSON struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters,omitempty"`
	}
	return json.Marshal(struct {
		Type     string `json:"type"`
		Function fnJSON `json:"function"`
	}{
		Type: "function",
		Function: fnJSON{
			Name:        t.Name,
			Description: t.Description,
			Parameters:  t.Parameters,
		},
	})
}

// ChatRequest is a chat completions request. Stream selects streaming
// responses; Complete and Stream set it themselves.
type ChatRequest struct {
	Model    string        `json:"model"`
	Messages []ChatMessage `json:"messages"`
	Tools    []ToolDef     `json:"tools,omitempty"`
	Stream   bool          `json:"stream"`
}

// ChatResponse is a non-streaming chat completions response.
type ChatResponse struct {
	Choices []ChatChoice `json:"choices"`
}

// ChatChoice is one completion choice in a ChatResponse.
type ChatChoice struct {
	Index        int         `json:"index"`
	Message      ChatMessage `json:"message"`
	FinishReason string      `json:"finish_reason"`
}

// Delta is one incremental update from a streamed completion. It carries
// either a content fragment or exactly one completed tool call
// (assembled from its SSE fragments).
type Delta struct {
	Content   string
	ToolCalls []ToolCall
}

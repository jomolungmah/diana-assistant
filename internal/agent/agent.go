// Package agent implements diana's turn loop: it assembles the system
// prompt (persona + tier-1 memory snapshot + tool registry), streams
// model replies, dispatches tool calls, and feeds results back until
// the model returns a final answer.
//
// The Agent depends only on the Model interface below; *model.Client
// satisfies it structurally. Tier-1 memory is injected as a Snapshot
// function, so this package has no dependency on internal/memory.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"diana/internal/model"
)

// Model is the streaming chat interface the Agent depends on.
// *model.Client satisfies it structurally.
type Model interface {
	Stream(ctx context.Context, req model.ChatRequest, onDelta func(model.Delta) error) error
}

// DefaultMaxIters is the default cap on model turns per Run.
const DefaultMaxIters = 20

// ToolUseEvent is the observation payload for one tool dispatch.
type ToolUseEvent struct {
	// Name is the tool function name the model called.
	Name string
	// Result is the text fed back to the model: the tool's output on
	// success, or the failure text dispatchTool feeds back
	// ("unknown tool <name>" / "tool <name> failed: <err>").
	Result string
	// Err is non-nil when the dispatch did not succeed (unknown tool
	// name or tool error); nil on success.
	Err error
}

// Agent runs the turn loop for one session. Its message history lives
// in memory for the Agent's lifetime, so it persists across Run calls.
//
// The system prompt is rebuilt at the start of every Run from Persona,
// a fresh Snapshot call, and the registry's tools; only user, assistant,
// and tool messages are kept in the history.
//
// MaxIters caps the number of model turns per Run; zero (the zero
// value) means DefaultMaxIters. It is an exported field so tests (and
// callers) can lower it.
type Agent struct {
	// Model streams chat completions. Required.
	Model Model
	// ModelName is the model identifier sent as the request's model
	// field on every chat request. Required; Run fails on an empty value.
	ModelName string
	// Registry holds the tools offered to the model. Required.
	Registry *Registry
	// Persona is the agent's identity text, included in every system prompt.
	Persona string
	// Snapshot returns the tier-1 memory snapshot included in every system
	// prompt. It is called at the start of each Run. A nil Snapshot yields
	// an empty snapshot.
	Snapshot func() (string, error)
	// OnToolUse is called after every tool dispatch with that call's
	// event, in call order, on the goroutine calling Run. A nil
	// OnToolUse is a no-op; the hook must not panic or block
	// indefinitely.
	OnToolUse func(ToolUseEvent)
	// MaxIters caps model turns per Run; zero means DefaultMaxIters.
	MaxIters int

	history []model.ChatMessage
}

// Run appends userMessage to the session history and runs the turn loop:
// each turn streams one model reply; if the reply contains tool calls,
// each call is dispatched through the registry and its result is fed
// back as a tool message, and the loop continues. When a reply contains
// no tool calls, the assistant message is appended to the history and
// its content is returned. Exceeding MaxIters model turns is an error.
//
// Every delta streamed by the model is passed to onDelta (which may be
// nil); an onDelta error aborts Run and is returned.
//
// Each tool dispatch fires OnToolUse (when set) with a ToolUseEvent
// carrying the call's name and fed-back result, in call order, on the
// goroutine calling Run.
//
// An empty ModelName is an error: Run fails locally with a clear message
// before touching the model, so a wiring regression cannot surface as a
// server-side rejection of an empty model field.
func (a *Agent) Run(ctx context.Context, userMessage string, onDelta func(model.Delta) error) (string, error) {
	if a.ModelName == "" {
		return "", fmt.Errorf("agent: ModelName is required")
	}
	snapshot := ""
	if a.Snapshot != nil {
		s, err := a.Snapshot()
		if err != nil {
			return "", fmt.Errorf("agent: tier-1 snapshot: %w", err)
		}
		snapshot = s
	}
	systemPrompt := BuildSystemPrompt(a.Persona, snapshot, a.Registry.Tools())

	a.history = append(a.history, model.ChatMessage{Role: "user", Content: userMessage})

	maxIters := a.MaxIters
	if maxIters <= 0 {
		maxIters = DefaultMaxIters
	}

	for iter := 0; iter < maxIters; iter++ {
		req := model.ChatRequest{
			Model:    a.ModelName,
			Messages: a.requestMessages(systemPrompt),
			Tools:    a.toolDefs(),
		}
		var content strings.Builder
		var toolCalls []model.ToolCall
		err := a.Model.Stream(ctx, req, func(d model.Delta) error {
			if onDelta != nil {
				if err := onDelta(d); err != nil {
					return err
				}
			}
			content.WriteString(d.Content)
			toolCalls = append(toolCalls, d.ToolCalls...)
			return nil
		})
		if err != nil {
			return "", fmt.Errorf("agent: model stream: %w", err)
		}

		msg := model.ChatMessage{Role: "assistant", Content: content.String(), ToolCalls: toolCalls}
		a.history = append(a.history, msg)
		if len(toolCalls) == 0 {
			return msg.Content, nil
		}
		for _, call := range toolCalls {
			result, toolErr := a.dispatchTool(ctx, call)
			if a.OnToolUse != nil {
				a.OnToolUse(ToolUseEvent{Name: call.Function.Name, Result: result, Err: toolErr})
			}
			a.history = append(a.history, model.ChatMessage{
				Role:       "tool",
				Content:    result,
				ToolCallID: call.ID,
			})
		}
	}
	return "", fmt.Errorf("agent: exceeded iteration limit (%d turns)", maxIters)
}

// requestMessages returns the messages sent to the model: the freshly
// built system prompt followed by the session history.
func (a *Agent) requestMessages(systemPrompt string) []model.ChatMessage {
	msgs := make([]model.ChatMessage, 0, len(a.history)+1)
	msgs = append(msgs, model.ChatMessage{Role: "system", Content: systemPrompt})
	msgs = append(msgs, a.history...)
	return msgs
}

// toolDefs renders the registry as model.ToolDefs for the request's
// function-calling tools field.
func (a *Agent) toolDefs() []model.ToolDef {
	tools := a.Registry.Tools()
	if len(tools) == 0 {
		return nil
	}
	defs := make([]model.ToolDef, 0, len(tools))
	for _, t := range tools {
		defs = append(defs, model.ToolDef{
			Name:        t.Name(),
			Description: t.Description(),
			Parameters:  t.Schema(),
		})
	}
	return defs
}

// dispatchTool runs one tool call and returns the text fed back to the
// model plus the dispatch error (nil on success): an unknown tool name
// yields "unknown tool <name>" with the registry's lookup error; a tool
// error yields the error text with the tool's error. Neither fails Run
// itself; the Run loop reports each dispatch via OnToolUse.
func (a *Agent) dispatchTool(ctx context.Context, call model.ToolCall) (string, error) {
	tool, err := a.Registry.Get(call.Function.Name)
	if err != nil {
		return fmt.Sprintf("unknown tool %s", call.Function.Name), err
	}
	out, err := tool.Run(ctx, json.RawMessage(call.Function.Arguments))
	if err != nil {
		return fmt.Sprintf("tool %s failed: %v", call.Function.Name, err), err
	}
	return out, nil
}

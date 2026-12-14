package agent

import (
	"context"
	"encoding/json"
	"fmt"
)

// Tool is one function the agent can call. Schema returns a JSON Schema
// document (as raw JSON) describing the arguments Run accepts.
type Tool interface {
	// Name is the function name the model uses to call the tool.
	Name() string
	// Description is a short human-readable summary shown to the model.
	Description() string
	// Schema returns the JSON Schema for the tool's arguments.
	Schema() json.RawMessage
	// Run executes the tool with JSON-encoded arguments and returns a
	// textual result fed back to the model.
	Run(ctx context.Context, args json.RawMessage) (string, error)
}

// Registry is the set of tools offered to the model. Tools() lists them
// in registration order.
type Registry struct {
	tools map[string]Tool
	order []string
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry {
	return &Registry{tools: make(map[string]Tool)}
}

// Register adds t to the registry. Registering a second tool under an
// existing name replaces the previous one.
func (r *Registry) Register(t Tool) {
	if _, ok := r.tools[t.Name()]; !ok {
		r.order = append(r.order, t.Name())
	}
	r.tools[t.Name()] = t
}

// Tools returns the registered tools in registration order.
func (r *Registry) Tools() []Tool {
	out := make([]Tool, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.tools[name])
	}
	return out
}

// Get returns the tool registered under name, or an error if no such
// tool exists.
func (r *Registry) Get(name string) (Tool, error) {
	t, ok := r.tools[name]
	if !ok {
		return nil, fmt.Errorf("agent: unknown tool %q", name)
	}
	return t, nil
}

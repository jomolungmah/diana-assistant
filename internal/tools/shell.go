package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"diana/internal/agent"
	"diana/internal/shell"
)

// NewShellTool returns the shell tool: one guarded command per Run.
// The confirmer approves confirm-tier commands; it may be nil, in
// which case confirm-tier commands fail with a clear error instead of
// prompting.
func NewShellTool(runner *shell.Runner, c shell.Confirmer) agent.Tool {
	return shellTool{runner: runner, confirmer: c}
}

// shellTool implements the shell tool by delegating to a
// shell.Runner, which applies the three-tier policy.
type shellTool struct {
	runner    *shell.Runner
	confirmer shell.Confirmer
}

func (tool shellTool) Name() string { return "shell" }

func (tool shellTool) Description() string {
	return "Run a shell command in the workspace through diana's guarded policy. Denied commands never run; risky commands ask the user first. Returns the combined output."
}

func (tool shellTool) Schema() json.RawMessage {
	return schema(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command": map[string]any{
				"type":        "string",
				"description": "The shell command line to run.",
			},
		},
		"required": []string{"command"},
	})
}

type shellArgs struct {
	Command string `json:"command"`
}

func (tool shellTool) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var a shellArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("shell: invalid arguments: %w", err)
	}
	if a.Command == "" {
		return "", fmt.Errorf("shell: command must not be empty")
	}
	line := a.Command

	// Classify the command up front so deny outcomes map to a clear
	// error string. The guard is deterministic and the runner applies
	// the same rules before it spawns anything, so pre-checking deny
	// here cannot let anything through that the runner would not
	// deny anyway.
	decision, err := shell.Guard{}.Decide(line)
	if err != nil {
		return "", fmt.Errorf("shell: cannot parse command: %w", err)
	}
	if decision.Tier == shell.TierDeny {
		return "", fmt.Errorf("shell: command denied by policy (%s): %s", decision.Rule, decision.Reason)
	}

	out, err := tool.runner.Run(ctx, line, tool.confirmer)
	if err != nil {
		if errors.Is(err, shell.ErrUserDenied) {
			return "", fmt.Errorf("shell: user did not approve the command")
		}
		// Runner errors already carry clear "shell: ..." messages.
		return "", err
	}
	// Trailing newlines are presentation noise for the model.
	return strings.TrimRight(out, "\n"), nil
}

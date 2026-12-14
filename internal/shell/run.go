package shell

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
)

// ErrUserDenied is returned by Runner.Run when the policy requires
// confirmation and the Confirmer did not approve the command. The
// command is never executed in that case.
var ErrUserDenied = errors.New("user denied")

// Confirmer asks the user whether a command that the policy marked
// confirm may run. Returning (false, nil) means "do not run"; an
// error means the question could not be answered and the command must
// not run either.
type Confirmer interface {
	Confirm(ctx context.Context, line string) (bool, error)
}

// Runner executes shell lines through sh after the three-tier policy
// has been applied. Deny and un-confirmed commands never reach the
// executor.
type Runner struct {
	// WorkDir is the directory commands run in.
	WorkDir string
}

// Run applies the policy to line and executes it only if allowed:
//
//   - deny → error, nothing executed;
//   - confirm → ask c; not approved → ErrUserDenied, nothing executed;
//   - allow → run `sh -c line` with cmd.Dir = WorkDir.
//
// On success Run returns the command's combined stdout+stderr output.
func (r Runner) Run(ctx context.Context, line string, c Confirmer) (string, error) {
	decision, err := Guard{}.Decide(line)
	if err != nil {
		return "", fmt.Errorf("shell: parse: %w", err)
	}
	switch decision.Tier {
	case TierDeny:
		return "", fmt.Errorf("shell: denied by guard (%s): %s", decision.Rule, decision.Reason)
	case TierConfirm:
		if c == nil {
			return "", fmt.Errorf("shell: %s requires confirmation but no confirmer is set (%s)", decision.Rule, decision.Reason)
		}
		approved, err := c.Confirm(ctx, line)
		if err != nil {
			return "", fmt.Errorf("shell: confirm: %w", err)
		}
		if !approved {
			return "", fmt.Errorf("shell: %w (%s: %s)", ErrUserDenied, decision.Rule, decision.Reason)
		}
	}

	cmd := exec.CommandContext(ctx, "sh", "-c", line)
	cmd.Dir = r.WorkDir
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("shell: %w: %s", err, out.String())
	}
	return out.String(), nil
}

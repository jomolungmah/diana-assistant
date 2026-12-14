package tui

import "diana/internal/agent"

// agentDeltaMsg carries one streamed chunk of model output content to
// the program from the agent goroutine.
type agentDeltaMsg struct {
	content string
}

// agentDoneMsg signals the end of an agent turn; err is the agent's
// error, if any.
type agentDoneMsg struct {
	err error
}

// confirmMsg asks the user to confirm a shell command. resp receives
// the decision (true = approve) from the key handler; the Confirmer
// blocks on it.
type confirmMsg struct {
	line string
	resp chan bool
}

// toolUseMsg carries one agent tool dispatch event to the program from
// the agent goroutine (delivered by ToolUseBridge.Handle).
type toolUseMsg struct {
	ev agent.ToolUseEvent
}

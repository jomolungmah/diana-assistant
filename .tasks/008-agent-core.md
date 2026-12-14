---
id: 8
title: Agent core (tool registry, prompt assembly, turn loop)
status: done
deps: [3]
assignee:
created: 2026-12-14
updated: 2026-12-14
commit: 2a6f742
evidence: verifier PASSED: 12/12 tests incl. full AC matrix (prompt, single/multi tool turns, maxIters, unknown-tool + tool-error feedback, delta order), race clean, internal/model untouched, no deps added
---

## Spec

Implement `internal/agent`: the turn loop and tool registry from ARCHITECTURE.md ("system prompt = persona + tier-1 memory snapshot + tool schemas; turn loop with tool calls, streaming responses"). Depends on task 3 for request/delta types (`internal/model`); `internal/model` must never import `internal/agent`.

- `tool.go`: `Tool` interface `{ Name() string; Description() string; Schema() json.RawMessage; Run(ctx context.Context, args json.RawMessage) (string, error) }`; `Registry` with `Register(Tool)`, `Tools() []Tool`, `Get(name string) (Tool, error)`.
- `Model` interface: `Stream(ctx context.Context, req model.ChatRequest, onDelta func(model.Delta) error) error` — satisfied by `*model.Client` structurally; no adapter needed.
- `prompt.go`: `BuildSystemPrompt(persona, tier1Snapshot string, tools []Tool) string` — sections in order: persona, tier-1 snapshot, then an available-tools section listing every tool name.
- `agent.go`: `Agent` holds the `Model`, `*Registry`, persona, a `Snapshot func() (string, error)` (tier-1 injected at call time; the CLI/wiring supplies it — no dependency on task 4's package), `maxIters` (default 8), and in-memory session message history.
  - `Run(ctx, userMessage string, onDelta func(model.Delta) error) (string, error)`: append the user message; build system prompt via `BuildSystemPrompt`; loop up to `maxIters`: call `model.Stream` accumulating the assistant reply; if the reply contains tool calls, dispatch each (`Registry.Get`; unknown tool → error text `unknown tool <name>` fed back as the tool result; `Run` error → error text fed back), append assistant + tool-result messages, continue; when no tool calls remain, append the final assistant message and return its content. Exceeding `maxIters` → error mentioning the iteration limit.

Files: `internal/agent/tool.go`, `internal/agent/prompt.go`, `internal/agent/agent.go`, `internal/agent/agent_test.go`.

## Acceptance criteria

- [ ] `go test ./internal/agent` passes.
- [ ] Fake-model tests prove: `BuildSystemPrompt` output contains the persona text, the tier-1 snapshot text, and every registered tool name.
- [ ] Fake-model tests prove: a single tool-call turn dispatches the tool exactly once with the parsed args and returns the final answer; a multi-step loop (tool call → tool result → tool call → answer) terminates correctly; a fake model that always returns tool calls makes `Run` fail after `maxIters`; an unknown tool name produces an error tool result fed back to the model; a tool `Run` error is fed back as tool-result text.
- [ ] `onDelta` receives content deltas in order during a streamed turn.

## Log

- 2026-12-14: created by planner from v1 MVP decomposition (ARCHITECTURE.md: agent loop, tool schemas in system prompt, streaming).
- 2026-12-14: status backlog -> ready
- 2026-12-14: status ready -> in_progress
- 2026-12-14: dep 3 done; backlog -> ready -> in_progress; preparing builder dispatch
- 2026-12-14: builder reported DONE (tool.go/prompt.go/agent.go/agent_test.go; fake-model tests cover all ACs; 3 judgment calls: MaxIters exported field, Run populates request.Tools from registry, tool-error feedback wording 'tool <name> failed: <err>'); reviewer dispatched
- 2026-12-14: status in_progress -> review
- 2026-12-14: reviewer APPROVED (0 findings; structural Model-interface satisfaction confirmed, wire format vs types.go verified, judgment call 2 — request.Tools population — judged wire-correct and spec-consistent)
- 2026-12-14: status review -> verify
- 2026-12-14: verifier dispatched (reviewer had no shell; mechanical gates are on verifier)
- 2026-12-14: verifier PASSED: 12/12 tests, race clean, dep direction clean (model untouched), scope + stdlib-only confirmed, multi-call loop + wire shapes spot-checked
- 2026-12-14: status verify -> done
- 2026-12-14: committed 2a6f742; verify -> done

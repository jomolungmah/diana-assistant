---
id: 11
title: Wire configured model name into chat requests
status: done
deps: []
assignee:
created: 2026-12-14
updated: 2026-12-14
commit: 5f758b7
evidence: verifier PASSED: ModelName stamped on every ChatRequest (only construction site), empty-ModelName guard fails locally w/o model call, main wires cfg.Model, live smoke vs localhost:8080/Qwen4-35B-A3B returned a real reply
---

## Spec

Bug fix: the configured model name never reaches the wire. `config.Load` resolves and validates `cfg.Model` (non-empty), but `cmd/diana/main.go` passes only `cfg.BaseURL`/`cfg.APIKey` to `model.New`, and `agent.Run` builds `model.ChatRequest{Messages, Tools}` (agent.go:84-87) without setting the `Model` field. Every chat request is therefore sent with `"model": ""`, and OpenAI-compatible servers reject it — reproduced live: HTTP 404 `{"error": {"message": "The model '' does not exist", ...}}` from a local endpoint at `http://localhost:8080/v1` with a valid config (`model = "Qwen4-35B-A3B"`). Root cause: spec-level gap — task 3 defined `ChatRequest{Model, ...}` but no task assigned ownership of setting it; no test asserted the field.

Fix (design pinned by lead):
- `internal/agent/agent.go`: add exported field `ModelName string` to `Agent`, documented as the model identifier sent as `model` on every chat request. In `Run`, set `req.Model = a.ModelName` on every constructed `ChatRequest`. Add a guard at the top of `Run`: empty `ModelName` → return a clear error (message must mention `ModelName`) WITHOUT calling the model — this class of wiring regression must fail loudly and locally, not as a server-side 404.
- `cmd/diana/main.go`: set `ModelName: cfg.Model` in the `agent.Agent` struct literal (config already guarantees non-empty).
- `internal/agent/agent_test.go`: `newTestAgent` sets `ModelName`; at least one request-capturing test (the single-tool-turn test) asserts the captured `ChatRequest.Model` equals the agent's `ModelName`; new test: empty `ModelName` → `Run` errors mentioning `ModelName` and the fake model is never called.
- `internal/cli/repl_test.go`: the test helper at :62 constructs `agent.Agent` without `ModelName`, so the pinned guard breaks the CLI REPL tests and the repo-wide AC becomes unsatisfiable. LEAD-AUTHORIZED SCOPE EXTENSION (test-only): set `ModelName: "test-model"` in that helper. No production code in internal/cli is touched.
- NO signature changes to `internal/model` (task 3 stays frozen); `agent.Run` remains the only `ChatRequest` construction site.

## Acceptance criteria

- [ ] `go test ./internal/agent` passes; tests prove the captured request's `Model` field equals the agent's `ModelName`, and that an empty `ModelName` errors without the model being called.
- [ ] `cmd/diana/main.go` passes `cfg.Model` into the Agent; grep proves `agent.Run` is the only `ChatRequest` construction site and it sets `Model`.
- [ ] `go test ./...` passes repo-wide; `make lint` passes; `make build` exits 0.
- [ ] No changes to `internal/model` (git-clean); no new dependencies (`git diff -- go.mod go.sum` empty).

## Log

- 2026-12-14: status backlog -> ready
- 2026-12-14: status ready -> in_progress
- 2026-12-14: lead diagnosed: cfg.Model never reaches ChatRequest.Model (main.go:55 drops it; agent.go:84-87 never sets it) -> 404 'model empty'. User's local server at :8080 confirmed serving exactly 'Qwen4-35B-A3B' (loaded) via /v1/models — config is correct. Builder dispatched
- 2026-12-14: builder reported BLOCKED: pinned guard (empty ModelName -> error) breaks 4 internal/cli REPL tests because repl_test.go:62 helper builds Agent without ModelName, while scope pinned 'no files outside the 3' — repo-wide AC unsatisfiable. Lead decision: contradiction is the lead's own; AUTHORIZE builder's minimal test-only fix (ModelName: "test-model" in the cli test helper). Spec file updated to record the extension; builder resumed
- 2026-12-14: builder resumed per lead authorization: DONE — 4-file changeset (agent.go guard+ModelName, agent_test.go assertions+new guard test, main.go cfg.Model wiring, repl_test.go:62 test-only helper fix); all gates green incl. repo-wide suite, race, lint, build; internal/model + go.mod untouched; reviewer dispatched
- 2026-12-14: status in_progress -> review
- 2026-12-14: reviewer APPROVED (0 findings; guard ordering, wiring, test non-vacuity, completeness grep, scope all verified by reading)
- 2026-12-14: status review -> verify
- 2026-12-14: verifier dispatched (incl. live smoke against user's localhost:8080 endpoint)
- 2026-12-14: verifier PASSED: 13/13 agent tests, repo-wide green, race clean, scope frozen (internal/model + go.mod + repl.go untouched), LIVE SMOKE against user endpoint: assistant replied 'ok', exit 0, no 404
- 2026-12-14: status verify -> done
- 2026-12-14: committed 5f758b7; blocked episode (scope-vs-AC contradiction) resolved by lead authorization, recorded above; verify -> done

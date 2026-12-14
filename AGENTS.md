# Project instructions

This project runs on the lead / planner / builder / reviewer / verifier flow (see .opencode/agents/). These rules apply to every agent.

## Task tracker
- .tasks/ is the single source of truth for work. Conventions: .tasks/README.md.
- The lead agent is the single writer of task status. Other agents report state changes; they do not edit task files.
- Every stage transition gets a log entry in the task file.
- A `task` CLI exists for the tracker (built from the task-tracker repo per docs/tracker-spec.md: `go build -o bin/task ./cmd/task`). Verbs: list/show/new/status/log/ready plus `serve`. Lead uses `task status`/`task log`/`task new` instead of hand-editing frontmatter; agents maintain .tasks/ via the CLI once available.

## Context discipline (local model)
- One task = one fresh subagent session. Never carry context across tasks; the tracker is the memory.
- Locate code with grep/glob before reading files. Never dump whole large files into context.
- Keep diffs inside the task spec. No drive-by refactors.

## Git
- Work inside a git repository (snapshots and /undo depend on it).
- Commit after every verified task: `task-<id>: <title>`.
- Never commit a failing state. Never force push. Never rewrite history.

## Blocked work
- If blocked (ambiguous spec, missing access, failing environment): mark blocked with the specific question and stop. Do not improvise.

## Project commands
Fill in the real commands for this project; agents rely on them:

| Purpose | Command |
|---------|---------|
| Build   | `make build` |
| Test    | `make test`  |
| Lint    | `make lint`  |
| Run     | `make run`   |

## Safety
- Never read, modify, or commit .env files, credentials, or secrets.
- The shell deny-list (rm -rf, sudo, force push) is a seatbelt, not a cage: behave accordingly.

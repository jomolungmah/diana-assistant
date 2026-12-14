# Task tracker conventions

.tasks/ is the project's task tracker. It is plain markdown, git-tracked, and readable by humans without any UI. Agents maintain it through the `task` shell CLI (verbs: list, show, new, status, log, ready); humans watch progress on the read-only web dashboard (`task serve`). Build contract and decision record: docs/tracker-spec.md.

## Files
One file per task: `NNN-short-slug.md`, where NNN is zero-padded and sequential (001, 002, ...). Never reuse an ID.

## Format

```markdown
---
id: 42
title: Add dark mode toggle
status: ready            # backlog | ready | in_progress | review | verify | done | blocked
deps: [40]               # task IDs that must be done first
assignee: builder        # agent currently working it, if any
created: 2026-12-12
updated: 2026-12-12
commit:                  # commit hash that completed the task
evidence:                # one-line verification summary
---

## Spec
What to build and why. Grounded in the actual codebase (file paths, existing interfaces).

## Acceptance criteria
- [ ] Mechanically checkable: "POST /x returns 201 for valid input"
- [ ] "pytest tests/test_x.py passes"

## Log
- 2026-12-12: created by planner from requirement "..."
- 2026-12-12: status ready -> in_progress (lead)
```

## Rules
- The lead agent is the single writer of `status`. Other agents report; lead records.
- Legal flow: backlog -> ready -> in_progress -> review -> verify -> done. Any state -> blocked (reason in log). blocked -> back to in_progress when unblocked.
- `done` requires a commit hash and evidence in the frontmatter.
- Humans may edit specs and criteria freely; hand-made status changes get a log entry.

---
description: Show the task board from .tasks/
agent: lead
---
Produce a status board for this project's .tasks/ tracker.

Preferred path — render via the `task` CLI:
1. Locate the binary, in this order: use `$TASK_BIN` if set; else `command -v task`; else the dogfood default `/home/magnus/work/task-tracker/bin/task`.
2. Run `task list --json` against the board directory (e.g. `--dir .tasks`).
3. Group tasks by status: backlog, ready, in_progress, review, verify, done, blocked.
4. Per task show: id, title, deps, last log entry; for done tasks also commit and evidence.
5. Call out: which ready tasks can start next (deps satisfied), and anything blocked, with the reason.

Fallback (if the CLI is unavailable or errors): read all .tasks/*.md files manually and render the same board (group by status; per task id, title, deps, last log entry; done tasks also commit and evidence; call out startable and blocked tasks with reasons).

Do not modify any files.

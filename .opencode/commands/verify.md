---
description: Re-run verification for a task or the project
agent: lead
---
Verify task $1.
If a task ID was provided, verify against that task's acceptance criteria. Otherwise verify the current project state (tests + build).

Dispatch the verifier subagent. Report: verdict, evidence, and any failures with reproduction steps.

---
description: Decompose a requirement into task specs in .tasks/
agent: lead
---
Requirement: $ARGUMENTS

Delegate to the planner subagent: explore the codebase and write task spec files under .tasks/ following .tasks/README.md.

Rules:
- Every task must be independently implementable and verifiable, with explicit acceptance criteria and declared dependencies.
- Do not start implementation.

Report back: task IDs created, suggested execution order, and any ambiguity that needs a human decision.

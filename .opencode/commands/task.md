---
description: Run one task end-to-end (build -> review -> verify -> commit)
agent: lead
---
Run the task pipeline for task $1.
If no task ID was provided, pick the next ready task from .tasks/ (status ready, all deps done) and state which one you chose.

Follow the pipeline from your instructions: in_progress -> builder -> reviewer -> verifier -> commit -> done.

Report at the end: what was done, verification evidence, commit hash, and the board state after.

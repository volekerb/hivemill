---
name: spec-change
description: Change a running worker's spec, acceptance or scope safely through the task DB. Use when a running worker's spec, acceptance or scope must change.
---

# Changing a running worker's spec

Compatibility: this retained legacy role is not spawned by the native runner. Unsupported orchestration steps below are historical guidance, not current automation guarantees; use the named native commands only from an authorized session.

A running worker does not re-read its task, so a spec delta sent by message is ignored (T-0016 failed 3 attempts this way; M253/M255). Stop the worker, update the task in the DB, respawn.

1. Stop the worker:
   `hivemill run stop T` (names the task, where the old factory stopped a worker by name; no `--reason`; a lead session may not run `run`, so ask the director or planner)
2. Wait until `hivemill task show T` no longer shows it running (or the stop fallback ran). Do not edit the task while it is still running.
3. Rewrite the spec, then acceptance in a SEPARATE call (only one argument per call may be `-`; a lead session may not run `task update`, so the director or planner runs these):
   ```
   hivemill task update T --spec-file - <<'EOF'
   <full new spec>
   EOF
   hivemill task update T --acceptance-file - <<'EOF'
   <full new acceptance>
   EOF
   ```
4. Record what changed:
   `spec vN: <what changed>` (not supported in hivemill: tasks have no free-text notes; `hivemill task retry T --note TEXT` briefs the next session)
5. Respawn the worker:
   `hivemill task retry T --note "spec vN: <what changed>"` (the runner starts it again, as the old factory spawned the role)

Always write the full spec, not a delta. Check with `hivemill task show T` that both spec and acceptance read correctly before respawning.

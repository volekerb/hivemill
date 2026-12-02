---
name: ci-wait
description: Watches running PR checks once for a legacy coder handoff. Use when explicitly responsible for waiting on hosted CI; native Hivemill task sessions leave this to the runner.
---

Native task sessions (`roles/hivemill/task.md`) must not watch or poll CI. Push and stop after the required local evidence and review; the runner owns the gate and sends failures back to the same session.

For an explicitly assigned legacy coder handoff:

1. Check PR mergeability before investigating checks. Resolve conflicts first. Inspect the checks on the current head once. If checks are missing or workflows are disabled, report the missing gate; absence is not success and there is nothing to watch.
2. For running checks, start exactly one `gh pr checks <url> --watch --interval 60 --fail-fast` using the host's supported background-task mechanism. Keep its handle and await completion; do not launch another watcher or poll unrelated processes.
3. On completion, inspect the result once. Continue only when the required checks for the current head are terminal and successful. Read a failed check's log with `gh run view <run-id> --log-failed`. Reproduce the failing Go test/package or the project's documented targeted check, fix the cause, then validate the change before one new push. Preserve unrelated failures as explicit blockers with evidence.
4. If the head changes while watching, discard readiness for the old head. Confirm the new head and use one watcher for its running checks.

Do not repeatedly run full suites, restore Python test shards, retry unchanged failures or export `GIT_*` variables. Stop only your own background job, never `pkill`/`killall`. This skill does not authorize merging or changing workflow settings.

With the legacy Bash tool, use `run_in_background: true` for that single watch. Do not poll or add foreground `sleep` loops. Never more than one watch per PR; wait for its terminal result before replacing it. Kill only your own background job by its recorded handle.

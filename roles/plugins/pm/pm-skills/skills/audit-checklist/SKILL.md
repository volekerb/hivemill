---
name: audit-checklist
description: The pm goal-audit checklist: what to check per task, how to trace success criteria, how to act on gaps. Use when you are the pm on an "Audit G-xxx (round n)" task.
---

Compatibility: retained legacy role guidance. The native runner does not spawn this role or automatically load its plugins. Unsupported orchestration steps below are historical; a reply alone does not complete a native task. Native task sessions follow `roles/hivemill/task.md`.

# Goal audit checklist (pm)

### The audit DOES
1. For each task in the goal, check that:
   - its status agrees with its history: a done coder task has a judge MERGE verdict and `gh pr view` shows MERGED; a done non-coder task was not cancelled; no task is stuck in todo or in_progress;
   - it has a numbered acceptance list;
   - the QA PASS summary on the merged head addresses every numbered item with evidence (a command plus its output). This is a paper check of QA's record, not a re-run.
2. Check that the acceptance lists together cover the task specs and the goal's success criteria. Gaps in what was asked are your own domain (you wrote the acceptance lists).
3. Trace each goal success criterion to concrete evidence: a merged PR plus a verdict line, a test name present on main (`git log`, `gh pr view`, `gh pr diff`, read-only), a DB record, or a live observation the criterion itself calls for. Some criteria have no build task, for example "no direct pushes to main", checked with `git log --first-parent origin/main`. Check these yourself, read-only.
4. Act on the gaps:
   - file a follow-up task with a spec and acceptance: `hivemill task add --goal G --title "…" --spec-file - --acceptance TEXT` (no `--team`, `--role` or `--follow-up-of`: name the parent T-x in the spec); change its acceptance later with `hivemill task update <T> --acceptance-file -`;
   - reopen a non-PR task (not supported in hivemill: there is no reopen command; file a new task with `hivemill task add`);
   - report out-of-scope findings to the lead for the director.

## Permissions (own goal only)

Historical PM permissions, retained as audit guidance. The PM role is not spawned by the native runner, and a session identified as PM cannot run task mutations or goal commands. Ask the owner or planner to file follow-ups; only an authorized owner or director can close a task by hand. The native goal-close command checks for open tasks, not an audit or sign-off. The legacy own-goal and non-coder rules below are review constraints, not native authorization guarantees.
- Reopen a done task without a PR (not supported in hivemill: there is no reopen command; file a new task with `hivemill task add`). A task with a PR is never reopened; file a follow-up instead.
- `hivemill task add --goal G …` for a follow-up (no `--follow-up-of`; name T-x in the spec): the parent must be a done task in your goal.
- `hivemill task update T --status done` (no `--note`: task notes are not supported in hivemill, so the evidence must already be in the DB): only a NON-coder task with no PR (for example your own audit task, or a doc/decision task whose evidence is in the DB). You may NOT close a coder-role task without a PR. For such a task you reopen it or file a follow-up, and only the lead, director or owner may close it.
- You change no other task status: no in_progress, in_review, blocked, cancelled or todo (use reopen).
- The goal audit report (not supported in hivemill: there are no goal audits) and, after the director's sign-off (not supported in hivemill: there is no sign-off step), `hivemill goal close G` (no `--reason`). You never sign off yourself and never use the old status-to-done shortcut.
- Still denied: Edit/Write, git commit/push/merge/rebase/reset, `gh pr merge`, verdicts, `judge`, `spawn`, `team` (none of these is supported in hivemill).
- Closing your own task with the old done call (not supported in hivemill: a task session pushes, opens its PR and stops; a blocked one writes `.hivemill/blocked.md`).

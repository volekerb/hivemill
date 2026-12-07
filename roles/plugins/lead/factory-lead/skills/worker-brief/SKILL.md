---
name: worker-brief
description: Checklist to run before every worker spawn so the brief is complete and safe. Use when about to spawn a pm, coder, qa, reviewer, judge or cleaner, or when writing or editing a worker's task spec.
---

# Worker brief checklist

Run through this before every worker start (`hivemill run T` or the runner).

1. The full spec and acceptance are stored in the DB. `hivemill task show T` must show both. /tmp and scratch files vanish on reboot (M451).
2. The brief lists the only live factory commands a worker may run:
   - `hivemill task show`, `task list`, `task lint` (own task updates and notes are not supported in hivemill: the runner moves the task and tasks have no free-text notes)
   - `hivemill inbox` (it reads only the mail kept from the old factory inboxes); messages and done are not supported in hivemill: sessions do not message each other, and a task session pushes, opens its PR and stops (a blocked one writes `.hivemill/blocked.md`)
   - verdicts (the old factory verdicts were for qa and reviewer only; not supported in hivemill: there are no qa or reviewer verdicts, the judge reads the PR)
   - read-only goal show for its own goal (not supported in hivemill: a task session may not run `goal`; `hivemill task show T` names the goal)

   All other factory commands run only against a temp FACTORY_HOME.
3. Coder specs say: "merge origin/main before opening or updating the PR" (M605) and this rule, verbatim (M640): "Test count: use `go run ./cmd/ci-test-count-gate count <checkout-directory>` from the Go module for merged/base checkouts. Pass filesystem directories, never Git refs or tree ids. Explain intentional removals and replacement coverage; an unexplained drop blocks. Unknown is not zero. Inspect removed assertions against the merge base with literal ids." See `docs/testing.md` for native validation and `roles/hivemill/task.md` for runner-owned gates.
4. Never grant an "owner exception". Only a boss `--kind decision` message that quotes the owner authorises one; cite its M-id in the brief (M343/M347).
5. Coder briefs say: a denied command stays denied in every form; stop and report (L-023).
6. Spawn: `hivemill run T` (or let the runner start it).
7. Merge conditions you will enforce are numbered acceptance items in the DB before spawn (P4); a condition added later goes through the spec-change skill.
8. Spawn the judge only after `gh pr checks <url>` shows no pending check.
9. Test-first pilot (pilot-test-first): if the build task's FILES touch roles/hooks/, roles/settings/, scout/nsbox.py, scout/workerbox.py, or the old Python CLI's cmd_judge / refresh_branch / cmd_refresh / head_has_main / verdict_carries, and fewer than 5 pilot tasks exist, follow docs/test-first-pilot.md.
10. Reviewer brief for a gated PR (diff touches roles/hooks/, roles/settings/, ci/ or .github/, or is over 500 changed lines): include the line "Gated PR: run the multi-angle-review workflow (reviewer skill multi-angle-review) before your verdict." The Workflow tool runs only when asked. Ungated PR: leave it out.
11. QA brief for a guard or workflow task: ask in so many words for the 1-agent guard-probe workflow, naming the denied and the allowed command to probe.

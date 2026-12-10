# Backlog audit, part 2: goals G-018 to G-058

Verdicts for 40 open tasks of 12 goals, written for the post-v0.6.0 cleanup (G-085 SC1). This page only gives verdicts. The planner cancels or keeps the tasks after it merges. Checked against `origin/main` at `3758242f6`.

Verdicts: KEEP (still a real gap on main), OBSOLETE (superseded, or its Python path is gone), DONE-ELSEWHERE (already on main), OWNER (needs a product decision).

## What changed since these tasks were filed

- The Python factory is gone. Commit `96c2bd48e` retired `bin/`, `web/`, `scout/`, `retro/`, `skilleval/` and the Go tick, spawn and cli packages ([old-chain-deletion-map.md](../old-chain-deletion-map.md)). Any task that edits `bin/factory_cli.py`, the tick, `factory res`, `factory digest` or `factory retro` has no code path left.
- The current runner is one session per task, a gate, a judge and a mechanical merge ([option-b-runner.md](../option-b-runner.md)). It has no lead, qa or reviewer sessions. It refuses every Fable model (`CheckModel` in `go/internal/hm/config.go`).
- `.github/workflows/tests.yml` has six jobs: `ci-tier`, `docs-check`, `go`, `guard-unittest`, `guard-equiv-fanin` and `unittest`. The 20-job shard matrix is gone (`9b5f449b2`).

## Table

| Task | Goal | Title | Status | Verdict | Evidence | Next step |
|---|---|---|---|---|---|---|
| T-1504 | G-018 | SC6 re-measure 3 | blocked | OBSOLETE | The measure is `factory digest` and `factory goal audit`, both removed in `96c2bd48e`; `roles/director.md` now says `res: not supported in hivemill`. | Cancel. A new utilization measure would use `hivemill digest` (`go/internal/hm/digest.go`). |
| T-0824 | G-027 | qa: every Cursor role spawns and finishes under runtime cursor | blocked | OBSOLETE | The Cursor harness (`scout/cursor_harness.py`) was deleted in `96c2bd48e`. `roles/cursor/` holds only `coder.md`; there are no qa or evaluator Cursor roles to test. | Cancel. |
| T-1696 | G-036 | Daily recurrence check of adopted fixes | todo | OBSOLETE | Targets `retro/report.py`, `retro/schedule.py` and the tick; all removed in `96c2bd48e`. `adopted_fixes` exists only in the schema golden `go/internal/testdata/golden/base.sql:127`; no Go code reads it. Lessons replaced the retro loop ([lessons.md](../lessons.md)). | Cancel. |
| T-1697 | G-036 | Backfill adopted fixes T-1262, T-1338, T-1694 | todo | OBSOLETE | Needs `factory retro adopt`, which was removed with the old CLI (`96c2bd48e`). | Cancel. |
| T-1352 | G-040 | Tick evaluates conditions; digest shows met and unmet | blocked | OBSOLETE | Python tick glue; the tick is gone (`96c2bd48e`). `go/internal/blockcond` and `go/cmd/block-eval` still exist, but only `block-eval` calls `blockcond`. | Cancel. |
| T-1353 | G-040 | Web panel shows conditions; Needs you lists unmet owner conditions | blocked | OBSOLETE | Python web files removed (`96c2bd48e`); the console is now Go (`go/internal/hm/obs_needs.go`). | Cancel. |
| T-1354 | G-040 | Live case: tick unblocks an already-merged PR condition | todo | OBSOLETE | Depends on T-1352; there is no tick to prove. | Cancel. |
| T-1355 | G-040 | Measure that no all-met block stays blocked over 24 hours | todo | OBSOLETE | Measures a flag (`block_conditions`) that no Go code on main reads; it survives only as a seeded config row in `base.sql`. | Cancel. |
| T-1732 | G-041 | Before/after measurement, v0.4.0 vs origin/main | todo | OBSOLETE | The port shipped as v0.5.0 and v0.6.0 (tags exist); the Python hot path to compare against is gone from main, so only a v0.4.0-vs-nothing run is possible. | Cancel. |
| T-1604 | G-044 | OWNER/Mac: ios-release dry-run and real upload | blocked | OWNER | The skill is on main at `plugins/hivemill/skills/ios-testflight-release` ([ADR 0004](../adr/0004-node-esm-hivemill-ios-release.md)). The step needs the owner's Mac and signing account. | Question: will the owner run the dry-run and one real TestFlight upload on the Mac, and when? |
| T-1573 | G-049 | M6b spawn wiring for macbox | in_review | OBSOLETE | No commit on main carries T-1573. The spawn and `sandbox_roles` path it wires is gone; [option-b-runner.md, section Sandbox](../option-b-runner.md) says "There is no test sandbox". `go/internal/macbox` exists (preflight, launch, shim) but `go/internal/hm` does not call it. | Cancel. No open PR was found for branch `factory/t-1573` (the audit looked). |
| T-1576 | G-049 | M2/M3 proof: launchd up/tick/serve, 10 ticks, reboot | blocked | OBSOLETE | The `serve`, `herdr-server`, `tick` and `up` launchd jobs were deleted (old-chain-deletion-map). The runner installs launchd agents itself (`docs/SETUP.md:103`) and `hivemill launchd` is kept. | Cancel. |
| T-1577 | G-049 | M7 SC4: owner runs the macbox setup script as root, then S1-S16 | blocked | OWNER | `go/cmd/macbox-setup` exists. The task is a root change on the owner's machine. | Question: does the owner want the macOS sandbox accounts at all, given the runner has no test sandbox? |
| T-1578 | G-049 | M8b: SETUP.md macOS section and fresh-install test | blocked | DONE-ELSEWHERE | `docs/SETUP.md:15` lists macOS arm64; `c2ea6dc63` (#1185) added the macOS deployment guide, `2710dc948` (#1236) removed the Python need from the installer, `go/cmd/ci-freshbox-darwin` runs the fresh-install test. | Cancel. |
| T-1579 | G-049 | M9 Mac mini rollout, owner OK per run | blocked | OWNER | `docs/mac-mini-deploy.md` (T-2054) is the written deployment. The canary run needs the owner's OK on a shared machine. | Question: which window may the first reviewer canary run on the Mac mini? |
| T-1550 | G-053 | Director role: free a slot, one writer per hot file | blocked | OBSOLETE | Role text for the old slot model; `roles/director.md` now says `res: not supported in hivemill`. Writers per file are enforced by task `FILES:` scope (`docs/option-b-runner.md`, FILES scope). | Cancel. |
| T-1551 | G-053 | Tick alert for a queued worker behind a done lead | blocked | OBSOLETE | Edits `bin/factory_cli.py` (removed, `96c2bd48e`); there are no leads. | Cancel. |
| T-1556 | G-054 | Go wake replaces nudge; merge decision in Go | blocked | DONE-ELSEWHERE | The merge decision is the pure `Decide` in `go/internal/hm/merge.go`; runner sessions are woken by the pass, not nudged ([option-b-runner.md](../option-b-runner.md)). | Cancel. |
| T-1567 | G-055 | Director owns every open PR and issue | blocked | OBSOLETE | Open PRs are owned by the PR flow controller (`8e787ae1f`, #1132, [pr-flow.md](../pr-flow.md)): one state per PR, a budget, and a held-for-owner alert. | Cancel. |
| T-1587 | G-057 | `factory res` per-machine view | blocked | DONE-ELSEWHERE | `factory res` is gone. Machines, load, swap and session cap show on the console rail (`eae3b8f80`, #1337; `go/internal/hm/obs_machines.go`). | Cancel. |
| T-1588 | G-057 | stop/reap/clean for remote workers | todo | DONE-ELSEWHERE | `5580eb4d7` (#1155) made `hivemill clean` cover the old cleaners; remote boundaries are in `go/internal/hm/clean_remote_boundary_test.go` and [clean-remote-branch.md](../clean-remote-branch.md). | Cancel. |
| T-1589 | G-057 | OWNER: review the G-057 PRs, install on the second machine, one trial | blocked | OBSOLETE | The six Python PRs it reviews were never built on this path. Placing sessions on other machines is `e4c174cf8` (#913) with [machines.md](../machines.md) and `go/internal/hm/placement.go`. | Cancel. |
| T-1555 | G-058 | Mech-merge tries the next candidate when the oldest is blocked | blocked | DONE-ELSEWHERE | Each run is decided on its own every pass by `Decide` (`Decide` in `go/internal/hm/merge.go`); one blocked PR does not stop the others. The "judge live over 20 minutes" rule is the idle watch ([option-b-runner.md](../option-b-runner.md), stop-hook gate section). | Cancel. |
| T-1593 | G-058 | F3 tests.yml 1-minute preflight job | blocked | OBSOLETE | Written for 21 to 27 jobs and `tests/test_docs_index.py`. Both are gone; the docs check is its own cheap job, `docs-check` (`tests.yml:65`). | Cancel. |
| T-1594 | G-058 | F4 stuck-PR program: refresh try, then coder wake | blocked | DONE-ELSEWHERE | PR flow controller `8e787ae1f` (#1132): the `refresh` state and the stale budget; `go/internal/hm/prflow.go:23` (`FlowRefresh`) and `:221`. | Cancel. |
| T-1595 | G-058 | F5 alert for any PR open over 4 h with no live agent | todo | DONE-ELSEWHERE | The same controller emits `pr.stale` after `stale_pr_min` (90) and `pr.held_alert` ([pr-flow.md](../pr-flow.md)). | Cancel. |
| T-1606 | G-058 | F12 OWNER: install the self-hosted CI runner | blocked | OWNER | [ADR 0005](../adr/0005-self-hosted-ci-runners.md) (`5ce79c277`) is still "Proposed" and no workflow routes to a self-hosted runner (`git grep self-hosted -- .github` finds none). | Question: does the owner approve ADR 0005 for the public repo, yes or no? |
| T-1607 | G-058 | F13 PR skip set by job class behind a switch | todo | OBSOLETE | `ci-tier` already picks docs, affected or full mode on every PR (`a8161b01d`, `9b5f449b2`, `tests.yml:25`). The jobs it would switch are gone. | Cancel. |
| T-1608 | G-058 | F14 OWNER: switch the PR skip set on, drop the duplicate main run | blocked | OBSOLETE | Waits on T-1606 and T-1607; the skip set exists already (see T-1607). | Cancel. If the owner approves ADR 0005, file a new task. |
| T-1612 | G-058 | F18 after 3 failed rounds the next coder is a Fable coder | todo | OBSOLETE | The runner refuses every Fable model (`CheckModel` in `go/internal/hm/config.go`, `docs/option-b-runner.md`, "every Fable model"); rounds are `judge_rounds_max` (2). | Cancel. |
| T-1613 | G-058 | F19 host cap counts by runtime | todo | DONE-ELSEWHERE | `00ff36279` (#315) counts Cursor processes in the spawn gate; `go/internal/gate/gate.go:28` declares `MaxTotalClaude` and `:183` a per-runtime field; `go/internal/hm/placement.go` calls it. | Cancel. |
| T-1622 | G-058 | P0 idle-progress watchdog | in_review | DONE-ELSEWHERE | Merged as `c96ff8c6b` (#741); the runner's idle watch replaced the tick unit ([option-b-runner.md](../option-b-runner.md), stop-hook gate section). | Mark done. |
| T-1630 | G-058 | docs-tier PRs skip heavy jobs at job level | blocked | OBSOLETE | It targets the shard matrix, now removed. The remaining `go` job skips by step (`tests.yml:99`) and `docs-check` carries docs PRs. | Cancel. |
| T-1635 | G-058 | P0 local gate step 5: light smoke job | blocked | OBSOLETE | The smoke job runs `py_compile bin/factory`, which is gone. The local gate is on main ([local-gate.md](../local-gate.md), `go/internal/hm/localjob.go`). | Cancel. |
| T-1641 | G-058 | Spawn gate holds on a stale or dipping weekly reading | in_review | DONE-ELSEWHERE | Merged as `1a9954bd2` (#751) into the tick that was retired in `96c2bd48e`. The runner's usage hold is `max_day_pct` ([daily-usage-cap.md](../daily-usage-cap.md), `go/internal/hm/daily_usage.go`). | Mark done (it merged); do not cancel it. |
| T-1704 | G-058 | R5 go job runs plain go test on PRs; -race on dispatch only | blocked | DONE-ELSEWHERE | `2e31d10b3` (#823); `tests.yml:128` adds `-race` only for `workflow_dispatch`. | Cancel. |
| T-1795 | G-058 | G-056 P1: open-to-merge baseline by size class | blocked | OBSOLETE | A 7-day baseline from 2026-11-17 is stale. The size-class selector shipped (`2640f2a79`, #838, [size-classes.md](../size-classes.md)) and `hivemill`'s `pr-flow` reports open-to-merge time ([pr-flow.md](../pr-flow.md)). | Cancel. |
| T-1831 | G-058 | Fix 1: verdict classes, only code_defect blocks | blocked | KEEP | `go/internal/hm/judge.go:19` `Verdict` has no class field, so a REJECT with no code defect still costs a round (`judge_rounds_max` 2, `config.go:35`). | Re-spec for the judge: add a class to `Verdict`, block only on `code_defect`; drop the QA and `factory verdict` parts. |
| T-1832 | G-058 | Fix 3: finish before start; reserved slots | todo | OBSOLETE | Targets the spawn gate and `factory res`; the runner has no reviewer or QA slots. | Cancel. |
| T-1833 | G-058 | Fix 4: tick merge queue (refresh, local gate, mech_merge) | todo | DONE-ELSEWHERE | `Decide` returns `refresh` when the head lacks main (`Decide` in `go/internal/hm/merge.go`); a refresh is followed by the gate and the mechanical merge ([option-b-runner.md](../option-b-runner.md) step 7). | Cancel. |

## Summary

Counts (40 tasks):

- KEEP: 1
- OBSOLETE: 23
- DONE-ELSEWHERE: 12
- OWNER: 4 (T-1604, T-1577, T-1579, T-1606)

KEEP ids in run order: T-1831.

The OBSOLETE rows are the cancel list for the planner. For DONE-ELSEWHERE rows, "Cancel" means close the task as already delivered; where the task system has a done status, use it instead. T-1622 and T-1641 merged by PR and need only a status change. Next step cells are recommendations for the planner, not actions this audit took.

## Goals

Close a goal once its obsolete and done tasks are cancelled, unless a task is left:

| Goal | Close? | Why |
|---|---|---|
| G-018 | Close | Its only task is obsolete; the director KPIs are not measured by anything on main. |
| G-027 | Close | Its only task is obsolete. |
| G-036 | Close | Both tasks are obsolete; lessons replaced the retro loop. |
| G-040 | Close | All four tasks are obsolete; `blockcond` stays as an unused package. |
| G-041 | Close | The port shipped as v0.5.0 and v0.6.0; its one task is obsolete. |
| G-044 | Keep open | T-1604 waits for the owner. |
| G-049 | Keep open | T-1577 and T-1579 wait for the owner; close it when both are answered. |
| G-053 | Close | Proposed; both tasks are obsolete. |
| G-054 | Close | Proposed; its task is done on main. |
| G-055 | Close | Proposed; its task is obsolete. |
| G-057 | Close | All three tasks are done or obsolete. |
| G-058 | Keep open | T-1831 is the KEEP; T-1606 waits for the owner. Close it when both are settled. |

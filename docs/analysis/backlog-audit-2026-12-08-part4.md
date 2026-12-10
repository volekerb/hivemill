# Backlog audit 2026-12-08, part 4: goals G-063 to G-073 and three drafts

Verdicts only. Task and goal statuses are a snapshot read on 2026-12-09, not tied to the commit. Every file and line cited below is valid at origin/main 285a3a3a9 only; on a later main the line numbers may have moved, so check them with `git show 285a3a3a9:<path>`. Nothing was cancelled or changed by this audit; the planner cancels or keeps tasks after it merges. All evidence was read from `origin/main` (head 285a3a3a9) and from `hivemill task show`, `hivemill goal show` and `gh pr view`.

Verdicts: KEEP (still a real gap on main), OBSOLETE (superseded, or the Python path it targets is gone), DONE-ELSEWHERE (already on main), OWNER (needs a decision).

## Facts used by many rows

- No `.py` file is tracked on main (`git ls-tree -r origin/main --name-only | grep -c '\.py$'` is 0). `ci/shard.py`, `ci/quarantine.json` and `tests/` Python shards do not exist, so any task that edits them targets a removed path.
- The old chain (Python CLI, tick, chat-agent roles) is deleted: `docs/old-chain-deletion-map.md` ("Status: done"). The runner is `go/internal/hm`; the `roles/*.md` chat-agent files were kept by owner decision but no runner step reads them. A task that edits tick hooks, director, lead, reviewer or qa text targets that old chain.
- T-1760 is outside this part; T-1763 is blocked on it, so cancel T-1763 together with T-1760 if the planner finds it open.
- Goal states: G-063 blocked, G-064 blocked, G-066 blocked, G-070 blocked, G-073 done, G-048 done, G-081 blocked.

## G-063 flaky-test policy and quarantine

| Id | Goal | Title | Status | Verdict | Evidence | Next step |
|---|---|---|---|---|---|---|
| T-1742 | G-063 | ci/quarantine.json + Python exclusion in ci/shard.py | in_review | OBSOLETE | PR 809 CLOSED unmerged; no `ci/shard.py` or `ci/quarantine.json` on main (`git ls-tree origin/main ci/`) | Cancel. T-1745 carries the idea in Go |
| T-1745 | G-063 | go/cmd/ci-quarantine + go test -skip list | todo | KEEP | No `quarantine` in `go/` on origin/main (`git grep -i quarantine origin/main -- go ci` finds only macOS docs); `go/cmd` has no `ci-quarantine` | Drop the dependency on T-1742; file the JSON list plus `ci-quarantine check` only, no tick alert |
| T-1748 | G-063 | tick hook quarantine_alert | todo | OBSOLETE | Tick deleted (`docs/old-chain-deletion-map.md`); no `quarantine_alert` on main | Cancel; an alert, if wanted, is a runner alert in `go/internal/hm/alert.go` |
| T-1750 | G-063 | flaky-test policy lines in roles/coder.md, qa.md, reviewer.md | todo | OBSOLETE | The task session reads `go/internal/hm/assets/task.json.in` and the kickoff, not `roles/coder.md`; qa and reviewer roles are not run by the Option-B runner (`docs/option-b-runner.md`) | Cancel; if the policy is wanted, one line in the kickoff text |
| T-1754 | G-063 | go/cmd/ci-flaky-lint + observe step | todo | KEEP | No `ci-flaky-lint` in `go/cmd` on origin/main | Low priority, runs after T-1745; smallest step is the lint command alone, no workflow change |
| T-1757 | G-063 | prcheck flaky-lint row | todo | OBSOLETE | Depends on T-1748 (obsolete) and stores into the old prcheck event | Cancel |
| T-1763 | G-063 | Red-main baseline | blocked | OBSOLETE | Measures red main before a quarantine that does not exist; blocked on T-1760; main CI changed completely since the question was set | Cancel |
| T-1764 | G-063 | Evidence review of T-1763 | todo | OBSOLETE | Reviews T-1763 | Cancel with T-1763 |
| T-1765 | G-063 | flaky-lint false-positive review | todo | OBSOLETE | Needs 7 days of observe data from the T-1754 observe step | Cancel; re-file after T-1754 if it ships |
| T-1766 | G-063 | Evidence review of T-1765 | todo | OBSOLETE | Reviews T-1765 | Cancel |
| T-1767 | G-063 | Red-main after measurement | todo | OBSOLETE | Compares with the T-1763 baseline | Cancel |
| T-1768 | G-063 | Evidence review of T-1767 | todo | OBSOLETE | Reviews T-1767 | Cancel |
| T-2126 | G-063 | ship PR 809 | todo | OBSOLETE | PR 809 CLOSED; it edits Python files that are gone | Cancel |

## G-064 cut token spend

| Id | Goal | Title | Status | Verdict | Evidence | Next step |
|---|---|---|---|---|---|---|
| T-1778 | G-064 | reviewer on Sonnet, Opus only for T3 | blocked | OBSOLETE | No reviewer session in the runner; the model is chosen by risk routing, commit 258b0d032 (#905) | Cancel |
| T-1779 | G-064 | tick wakes only for requests, batched digest | todo | OBSOLETE | Tick deleted; wakes are runner and planner wakes in Go | Cancel |
| T-1780 | G-064 | tick refreshes clean stale PRs | todo | OBSOLETE | Tick deleted; `refresh_branch` is already the spawn pre-check (`docs/staleness.md:59`) | Cancel |
| T-1781 | G-064 | daily spend line in the director digest | todo | DONE-ELSEWHERE | Spend page has `$ per merged PR` (`go/internal/hm/obs_spend_tokens.go`, `spendTaskKey`; column asserted at `obs_spend_tokens_test.go:213`); no director digest exists | Cancel |
| T-1782 | G-064 | hm-spend before/after metrics | done | DONE-ELSEWHERE | PR 877 MERGED, commit 0ccb8e6d5 | None |
| T-1783 | G-064 | Go test renders real role settings and asserts limits | todo | KEEP | `git grep CacheTtl origin/main -- 'go/**/*_test.go'` finds no test that asserts limits in `go/internal/hm/assets/*.json.in` | One Go test in `go/internal/hm` that renders each template and asserts the cache TTL and context caps |
| T-1784 | G-064 | research: cache TTL for short-lived workers | blocked | DONE-ELSEWHERE | `docs/option-b-runner.md:154`: `promptCacheTtl` and `subagentPromptCacheTtl` are `5m`; set in `go/internal/hm/assets/task.json.in` | Cancel |
| T-1785 | G-064 | role text: one CI watch, no acks | todo | OBSOLETE | Targets reviewer, qa and director role text, which the runner does not run; the runner watches CI itself | Cancel |
| T-1786 | G-064 | apply 5-minute TTL to worker roles | todo | DONE-ELSEWHERE | Same as T-1784 (`task.json.in`) | Cancel |
| T-1787 | G-064 | before/after spend report | todo | OBSOLETE | The run window (2026-11-23/24) is past and the spend page and waste detector (commit 1997ecb50, #1287) replaced it | Cancel |
| T-1823 | G-064 | max_day_pct daily cap | blocked | DONE-ELSEWHERE | Commit 99419e717 (#1366); `go/internal/hm/config.go:47`; `docs/daily-usage-cap.md` | Cancel |
| T-2125 | G-064 | ship PR 854 | todo | DONE-ELSEWHERE | PR 854 CLOSED; superseded by #1366 above | Cancel |

## G-066 and G-070

| Id | Goal | Title | Status | Verdict | Evidence | Next step |
|---|---|---|---|---|---|---|
| T-1863 | G-066 | hivemill-www reduced-motion gate | todo | OWNER | Repo hivemill-www, outside this repo; depends on T-1870, which edits a workflow the push token cannot push | Owner: should the site gates (Lighthouse, motion) still be built, and who pushes workflow files? |
| T-1870 | G-066 | hivemill-www Lighthouse gate job | todo | OWNER | Workflow-only change | Same owner question as T-1863 |
| T-1827 | G-070 | fast lane implementation | blocked | OWNER | PR 858 CLOSED; no fast-lane workflow exists on main (`git grep -iE 'fast[ -]lane' origin/main -- roles` finds nothing; the only `fastlane` hits are the unrelated Apple release tool); it was written for the old CLI | Same owner question as T-2124; cancel both if the answer is no |
| T-2124 | G-070 | ship PR 858 | todo | OWNER | Same gap as T-1827 on main; Go port of an off-by-default lane | Owner: is a fast lane for docs and quick changes still wanted under the Option-B runner? If not, cancel and close G-070 |

## G-073 stall-proof runner (goal is done)

| Id | Goal | Title | Status | Verdict | Evidence | Next step |
|---|---|---|---|---|---|---|
| T-1886 | G-073 | gate marks spec defects | todo | DONE-ELSEWHERE | PR 1135 MERGED, commit 3de77d4a9; `go/internal/hm/assets/planner.md:60` | Cancel |
| T-2062 | G-073 | clone machines 2/4 carry-over | blocked | DONE-ELSEWHERE | PR 1032 MERGED 2026-11-26; commit 458374605 (#1003) | Cancel |
| T-2063 | G-073 | planner work queue 1/4 | blocked | DONE-ELSEWHERE | PR 1034 CLOSED; superseded by commit 8eb412810 (T-2180, #1122) | Cancel |
| T-2078 | G-073 | judge merges plausibly fine unasked changes | blocked | DONE-ELSEWHERE | PR 1062 CLOSED; superseded by commit 9e80a3ab3 (T-2106, #1074) | Cancel |
| T-2090 | G-073 | resolve PR 1025 conflicts | blocked | DONE-ELSEWHERE | PR 1025 CLOSED; landed as commit 5dc9c39a3 (T-2012, #999) and 7277297eb (#1145) | Cancel |
| T-2093 | G-073 | role settings deny rules use Edit | blocked | DONE-ELSEWHERE | PR 1066 CLOSED; superseded by commit d33bf55e1 (T-2168, #1125); no `Write(<path>)` or `Advisor` deny left in `roles/settings` | Cancel |
| T-2111 | G-073 | ship PR 1025 as a fresh PR | blocked | DONE-ELSEWHERE | PR 1083 CLOSED; same commits as T-2090 | Cancel |
| T-2191 | G-073 | clone machines 3/4 re-gate | blocked | DONE-ELSEWHERE | PR 1143 CLOSED; landed as commit 959c0558d (T-2216, #1153) | Cancel |
| T-2206 | G-073 | answered held runs act on the answer | draft | DONE-ELSEWHERE | PR 1123 CLOSED; `go/internal/hm/held_answer.go:12` (`answerHeld`) and commit 7c98aba61 (#1515) | Cancel |
| T-2208 | G-073 | planner work queue 2/4 | blocked | DONE-ELSEWHERE | PR 1144 CLOSED; superseded by T-2215 below | Cancel |
| T-2213 | G-073 | re-files continue the branch and PR | todo | DONE-ELSEWHERE | PR 1158 MERGED 2026-12-02 (T-2213, #1158) | Cancel |
| T-2215 | G-073 | land planner work redelivery | blocked | DONE-ELSEWHERE | PR 1152 MERGED, commit d8d709370 | Cancel |

## Drafts

### T-1865 and T-1866 (G-048) and evalJudge

`git grep evalJudge origin/main -- go` returns only the definition at `go/internal/hm/eval.go:188` (comment at line 187); there is no call site. The owner note in `docs/releases/v0.6.0-readiness.md:13` is still true.

- T-1866 (judge-only eval on red CI or conflict): **KEEP**. Wire the function, do not delete it. The judge-only path ends at `go/internal/hm/run.go:789` (`cannot reach the task session`) because the resume needs a session; the smallest step is to call `r.evalJudge(run)` from that gate path when `run.EvalMode == EvalJudgeOnly`, and add one test where CI is red. The `docs/option-b-runner.md:443-447` text already promises this behaviour.
- T-1865 (owner confirms a manual criterion): **OWNER**. No confirm command exists in `go/` (`git grep -i confirm` finds no task-confirm path). Question: should manual criteria be confirmable by a CLI command, or is the PR note enough?

### T-2377 (G-081, hivemill-www): catalog drift check

**KEEP (counted as KEEP above; it cannot start until the owner answers).** v0.6.0 is released, so the check is no longer deferred by the release. The job edits `.github/workflows/site.yml`, which the factory push token cannot push. The owner must either grant workflow-file push access (or push the one job by hand), or accept a non-workflow check. No hivemill release-check step covers it: `go/cmd/ci-release-check` checks this repo's release, not the site catalog. Question for the owner: grant workflow push access for hivemill-www, or run the hivemill-www script `python3 tools/catalog.py check --src <path to main>` from a hivemill release step?

## Summary

Counts (44 ids audited: 13 + 12 + 2 + 2 + 12 + 3 drafts):

| Verdict | Count |
|---|---|
| KEEP | 4 (T-1745, T-1754, T-1783, T-1866) plus T-2377 (blocked on owner) = 5 |
| OBSOLETE | 16 |
| DONE-ELSEWHERE | 18 |
| OWNER | 5 (T-1863, T-1870, T-1827, T-2124, T-1865) |

KEEP ids in the order they should run: T-1866, T-1783, T-1745, T-1754, then T-2377 once the owner decides.

Goals:

- G-063: close after the obsolete tasks are cancelled. T-1745 and T-1754 (KEEP) move to a new goal first if the owner wants quarantine; if not, cancel them too.
- G-064: close. Its useful parts are on main (T-1782, #1366, 5-minute TTL); the one open item (T-1783) can move to a new goal.
- G-066: keep open until the owner answers the workflow-access question.
- G-070: close if the owner says no to the fast lane; otherwise keep it with T-2124 as the only task.
- G-073: already done; cancel its leftover tasks and nothing more.
- G-048 (done) and G-081 (blocked): T-1866 stays KEEP and is re-homed under a new goal, because G-048 is done; T-1865 waits for the owner answer; T-2377 stays under G-081 until the owner decides.

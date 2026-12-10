# G-091 investigator 1: retries and gates, last 14 days

Research only: nothing in the factory was changed. Dollar figures are **model-priced estimates from recorded sessions,
not a billing statement**. Counts are those observed at the snapshot below.

## Method

- Snapshot: 2026-12-09, about 21:25 (UTC+1). Window: 14 days before it, 2026-11-25 21:25 to 2026-12-09 21:25.
- Commands read (all read-only): `hivemill report --json`, `hivemill waste --since 336h --json` (the `14d` form is
  refused, so 336h), `hivemill digest --date D --json` for every date from 2026-11-26 to 2026-12-09 (11-28 to 11-30 and
  12-03 to 12-05 had no failed list), `hivemill spend polling --since 336h --json`, `hivemill goal show G-091`, and `git log origin/main`
  (to date merged tasks by their `T-nnnn:` commit subject).
- **Cohort.** `report` has no timestamps, so the window is approximated as tasks T-1885 and up (T-1896 merged 2026-11-26
  01:01, the first merge in the window). That is 457 tasks: 197 merged, 260 not. Estimated spend $1,881.90. Older tasks
  still active in the window are not counted. `waste` is exact by time and says $2,151.41 over the window (all roles).
- **What the units are.** Gate retry = a blocked stop (`gate_blocks` in `report`). CI red round = `ci_rounds`. Judge round
  past the first = rounds minus one. Task retry or requeue = task sessions minus one. All four are per task, from
  `report`.
- **How cause is assigned.** `report` records a cause only in the final outcome text of a task that did not merge. So a
  task's retries are attributed to the cause of its failure. Tasks that merged, were cancelled, were closed by the
  owner or are still open have no recorded cause and fall in "other". Rules used on the outcome text: `budget:` or
  `timed out` = budget or time stop; `stalled`, `guard block`, `blocked by policy`, PR-body and `findings.json` gate
  messages = worker error or policy block; "spec defect" or "spec conflict" in the text, or a `criterion N (cmd)` proof
  that the factory re-ran and failed = spec defect (this may also be a worker not meeting a valid proof; the data
  cannot tell); `affected: ci/affected.py exited 1` on a test outside the task = gate infrastructure failure;
  `fresh: merging origin/main` = PR conflict; `judge REJECT x2` = judge.
- **Could not see.** Gate logs under the runner state runs directory and the factory DB or events file: not read (the
  task rules forbid the DB and events file, and no runs directory was reachable from this session). `gh pr view` PR
  comments, `task show`, `run status` and the obs console were not read: the counts came from `report` and `digest`
  and the budget for this task was small. Gate timeouts and gate infrastructure holds are not separate fields in any
  output, so the "gate timeout" row is n/a: no outcome text names one, so it could not be counted. The 313 judge-head
  refreshes in `report` are not counted as retries. The planner's 487 redeliveries and 357 idle wakes (`waste`) are
  not task retries and are left out of the tables. Digest failed lists on adjacent days overlap (28 tasks appear on
  two or more days), so they are not summed per day.

## Retries by cause

Cohort T-1885 and up, 457 tasks. Columns count units, not tasks: gate blocks, CI red rounds, judge rounds past the
first, and task retries (extra task sessions). The Tasks column is the number of tasks whose final outcome carries that
cause. Judge rounds past the first (65) are counted in the judge row for all tasks, since a judge round is its own
cause; the other judge-row cells (tasks, gate blocks, CI rounds, retries, $) cover only the 5 tasks that failed on
`judge REJECT x2`, not the 65 rounds. T-2142 is counted under budget (its outcome text), although the top-tasks table
also labels it cancelled.

| Cause | Tasks | Gate blocks | CI red rounds | Judge rounds past first | Task retries | Est. $ of those tasks |
|---|---:|---:|---:|---:|---:|---:|
| Gate timeout (not observable; no outcome text names one) | n/a | n/a | n/a | n/a | n/a | n/a |
| Gate infrastructure failure | 3 | 33 | 0 | 0 | 0 | 6.15 |
| Red main | n/a | n/a | n/a | n/a | n/a | n/a |
| PR conflict | 1 | 6 | 3 | 0 | 1 | 15.30 |
| Judge HOLD or REJECT (65 rounds are all tasks; other cells cover 5 tasks) | 5 | 6 | 1 | 65 | 2 | 16.46 |
| Worker error or policy block | 77 | 88 | 11 | 0 | 8 | 154.12 |
| Spec defect | 41 | 153 | 4 | 0 | 4 | 134.39 |
| Budget or time stop | 40 | 48 | 4 | 0 | 7 | 437.48 |
| Other (merged, cancelled, owner-closed, open: no cause recorded) | 290 | 225 | 56 | 0 | 57 | 1,118.00 |
| **Total** | **457** | **559** | **79** | **65** | **79** | **1,881.90** |

Notes:

- 782 retry units in all (559 + 79 + 65 + 79). 66 of the 197 merged tasks had at least one gate block (127 blocks
  in total). The factory re-ran a proof and found it failing 219 times (`rerun_failures`).
- Judge rounds in the cohort: 146 MERGE, 118 HOLD, 37 REJECT (301 rounds).
- Red main is not attributed per task. `waste` finds 5 episodes, all on 2026-12-08: 23h36m ($133.07 spent in it),
  1h14m ($28.79), 45m ($23.66), 36m ($7.40) and 5m ($2.60); the spend is all spend during the red time, not waste.
- Owner-closed held PRs: 18 tasks failed this way ($88.76) and 13 more were held for the owner ($81.03); they sit in
  "other" because the data gives no reason for the owner's action.

## Retries by day

Two views, because `report` carries no dates. First, the 152 of 197 merged tasks that could be dated from a `T-nnnn:`
commit on `origin/main`, by merge day. Second, the `waste` churn findings by the day they began. These counts cover the 152 dated tasks only, so they do not sum to the cohort totals (for example 93 gate blocks here, 127 for all merged tasks). No merged task was
dated on 11-28 to 11-30, 12-03 to 12-05 or 12-09.

| Day | Merged (dated) | Gate blocks | CI red rounds | Judge past first | Task retries | Est. $ |
|---|---:|---:|---:|---:|---:|---:|
| 2026-11-26 | 69 | 22 | 2 | 9 | 0 | 149.92 |
| 2026-11-27 | 21 | 12 | 1 | 7 | 0 | 54.06 |
| 2026-12-01 | 6 | 11 | 0 | 0 | 2 | 8.83 |
| 2026-12-02 | 9 | 13 | 2 | 2 | 2 | 20.30 |
| 2026-12-06 | 3 | 0 | 0 | 1 | 0 | 20.19 |
| 2026-12-07 | 20 | 5 | 6 | 2 | 5 | 92.76 |
| 2026-12-08 | 24 | 30 | 7 | 4 | 8 | 96.78 |

Churn findings from `waste` by start day (count of repeated rounds in each finding; main red is episodes; held waiting
is the number of times a held run woke the planner while waiting for the owner). Days are as each source labels
them (git commit dates in the committer's offset, `waste` in UTC+1), so a merge near midnight can sit in a different
day in different tables. The merged-task table above lists only days with at least one dated merge; 11-28 to 11-30
and the other missing days have none dated, and 45 merged tasks could not be dated, so they may fall there. This
churn table lists every day with a finding, including 12-09.

| Day | Gate churn | CI churn | Review churn | Main red | Held waiting |
|---|---:|---:|---:|---:|---:|
| 2026-11-26 | 158 | 2 | 0 | 0 | 0 |
| 2026-11-27 | 22 | 3 | 2 | 0 | 0 |
| 2026-12-01 | 41 | 6 | 3 | 0 | 0 |
| 2026-12-02 | 5 | 0 | 0 | 0 | 0 |
| 2026-12-06 | 3 | 0 | 0 | 0 | 0 |
| 2026-12-07 | 17 | 0 | 0 | 0 | 0 |
| 2026-12-08 | 23 | 0 | 0 | 5 | 7 |
| 2026-12-09 | 7 | 0 | 0 | 0 | 0 |

Failed tasks per digest day (first listing, may overlap): 2026-11-26: 106, 11-27: 54, 12-01: 25, 12-02: 5, 12-06: 2,
12-07: 35, 12-08: 19, 12-09: 8. The digest dispatched 222 runs on 11-26 and 53 on 11-27, and $614.71 and $170.62 were
priced those days.

## Top tasks

The 15 tasks with the most retry units in the cohort (score = gate blocks + CI red rounds + judge rounds past the first
+ extra task sessions). "Rounds" shows gate blocks / CI red rounds / judge rounds / task sessions as totals; the score uses judge rounds minus 1 and sessions minus 1.

| Task | Score | Rounds (gate/CI/judge/sessions) | Cause (from outcome text) | Est. $ | Merged |
|---|---:|---|---|---:|---|
| T-2136 | 17 | 17 / 0 / 0 / 1 | spec defect: criterion 3 proof re-run failed (4 re-run failures) | 3.42 | no (failed) |
| T-2204 | 15 | 9 / 4 / 0 / 3 | other: cancelled after CI churn | 11.70 | no (cancelled) |
| T-2016 | 12 | 8 / 0 / 3 / 3 | worker error: gate could not read the PR; 3 judge rounds (MERGE, MERGE, HOLD) | 10.08 | no (failed) |
| T-2227 | 12 | 10 / 0 / 0 / 3 | other: merged after 2 proof re-run failures | 3.35 | yes |
| T-2187 | 11 | 7 / 2 / 0 / 3 | spec defect: criterion 3 proof failed in round 3 (3 re-run failures) | 26.22 | no (failed) |
| T-2242 | 11 | 9 / 0 / 0 / 3 | other: cancelled (3 re-run failures) | 2.65 | no (cancelled) |
| T-1965 | 11 | 11 / 0 / 0 / 1 | gate infrastructure: `ci/affected.py` failed on an outside test | 2.64 | no (failed) |
| T-2073 | 11 | 11 / 0 / 0 / 1 | gate infrastructure: `ci/affected.py` failed on an outside test | 1.86 | no (failed) |
| T-1972 | 11 | 11 / 0 / 0 / 1 | gate infrastructure: `ci/affected.py` failed on an outside test | 1.65 | no (failed) |
| T-2160 | 10 | 6 / 3 / 0 / 2 | PR conflict: `fresh: merging origin/main` blocked in round 4 | 15.30 | no (failed) |
| T-2339 | 10 | 8 / 1 / 1 (HOLD) / 2 | other: merged after gate and CI rounds and a judge HOLD | 13.18 | yes |
| T-2104 | 10 | 10 / 0 / 0 / 1 | budget stop at $12.54 over a $12 cap (3 proof re-run failures) | 12.54 | no (failed) |
| T-2117 | 10 | 8 / 1 / 0 / 2 | worker error: PR closed under the gate (3 re-run failures) | 4.87 | no (failed) |
| T-2142 | 9 | 6 / 0 / 0 / 4 | budget: $19.20 over a $12 cap (digest 11-27), then cancelled | 23.99 | no (cancelled) |
| T-2222 | 9 | 7 / 0 / 0 / 3 | other: cancelled | 10.77 | no (cancelled) |

Of the 15, 2 merged. The 15 together cost $144.22 (sum of the column).

## Findings

- **Failed proofs and spec defects are the largest named gate cause.** 41 tasks ended on a spec defect or a proof the
  factory re-ran and failed (153 gate blocks; the row mixes both). Across the whole cohort there were 219 proof
  re-run failures. T-2136 alone blocked 17 times and T-2104 blocked 10 times before a
  budget stop (T-2104 is counted in the budget row, not in the 41). Whether the proof or the worker was at fault is not in the data.
- **Spec defects are named outright in policy stops.** T-2346 (a criterion that exits 1 under `pipefail` in the passing
  case), T-2293 and T-2294 (spec conflict, 12-07 flow cohort) and T-2357 (gate blocked 3 times in round 3) stopped for
  a defect in the spec, not in the work.
- **Gate infrastructure fails tasks that did nothing wrong.** T-1965, T-1972 and T-2073 each blocked 11 times on
  `ci/affected.py` failing a test outside their change, then failed; $1.65 to $2.64 each.
- **Idle sessions are the biggest named failure inside the 77-task worker error row.** 53 of those tasks failed as "stalled: idle without a passing gate after a
  nudge" ($78.98), mostly on 11-26 and 11-27 (T-1910, T-1907, T-1908, T-1915 on 11-26; T-2068, T-2138 on 11-27).
- **Budget and time stops hold the most spend of any recorded cause** (the unattributed "other" row holds more). 40 tasks, $437.48. Many stop just over a cap: T-1956 and T-1963 at
  $5.08 on a $5.00 cap, T-2113 at $12.20 on $12.00. The 12-07 flow study also saw $18 caps hit by T-2282, T-2284 and
  T-2291. A cluster of time-outs after 254 to 372 minutes came on 11-27 (T-2077, T-2145, T-2146, T-2159).
- **PR-body and review-file rules cost blocks.** "`## Test evidence` has no command in backticks" ended T-1888,
  T-1929 and T-1936 (7 tasks in all, $9.15); a stale `findings.json` head ended T-1966 (5 tasks, $14.56). These are
  gate messages the worker did not satisfy in 3 tries.
- **Judge rounds past the first: 65, with 118 HOLD and 37 REJECT.** Two REJECTs in a row ended T-2208 and T-2191;
  `waste` flags T-2215 and T-2208 for the same head rejected more than once.
- **Main red on 12-08 coincides with the day's highest gate retries.** 5 red episodes (longest 23h36m) while 12-08 shows
  30 gate blocks and 8 task retries among merged tasks (the highest of any dated day). The data does not
  link single tasks to a red episode; T-2364 and T-2339, both on 12-08 churn lists, are the nearest examples.
- **The gate_churn pattern is front-loaded.** 158 of the 276 gate-churn rounds began on 11-26; the later days show
  3 to 41 per day. CI red churn on the same head is rare (11 rounds): T-2187 and T-2214.
- **Owner-closed or held PRs take money with no retry label.** 18 failed this way ($88.76; T-1988, T-2130) and 13 more
  are held ($81.03); their cause is not in the data.

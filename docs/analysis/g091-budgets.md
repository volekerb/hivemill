# G-091 investigator 2: budget and spend, last 14 days

Research only. Nothing in the factory code or config was changed. All dollar figures are model-priced estimates from session transcripts, not billing (same caveat as [flow-2026-12-07](flow-2026-12-07.md)).

## Method

- **Window:** 14 days before this session started, 2026-11-25 21:25 to 2026-12-09 21:25 (+01:00). Tasks were selected by id (T-1888 and later, 457 tasks, $1875.08 in `hivemill report`); the id cut is within an hour of the time cut.
- **Commands read (read-only):** `hivemill report --json`, `waste --since 14d`, `spend polling --since 336h`, `digest --date` for 11-26, 11-27, 12-01, 12-02, 12-06, 12-07, 12-08 and 12-09, `task show` for 74 tasks (all 53 in the cohort and 21 merged tasks sampled as a comparison), and `git log origin/main`. `hivemill task budget` is blocked for task sessions, so the cap in force came from `task show` budget lines and from the failure text ("sessions cost $X over task_budget_usd $Y").
- **Cohort:** a task is "over budget" if its failure text names `task_budget_usd`, it timed out on working time, its total spend is above $14, or it ended over its cap (the $18 cap leaves a stop at about $18). That gives 53 tasks and $667.50, which is 36% of the $1875.08 task total. The $2151.31 used in the waste and polling figures below is the `waste` window total, which also includes planner, wake and other non-task spend.
- **Caps in force:** $5 until about 11-26, then $8, $12, and $18 from about 12-01. T-2282 ran with a $30 cap and T-2391 with a $24 cap after an owner request. `task show` prints only the current cap, so older rows use the failure text. In the table, rows with no cap in their failure text show $18, the current cap, so that column is unreliable for older timeout rows (11-27 timeouts ran under an earlier cap).
- **Not seen:** session transcripts (so no content, only tool-call counts); budget-raise asks from before today (the digest lists only the open ask); the exact cap for tasks that timed out; session start and end times; the split of "rounds" versus "retries" beyond the `task show` previous-attempt lines; polling or waiting cost per task (only a factory-wide polling total exists). Digest dates cover 8 of 14 days.
- **Counting:** Sessions and judge costs come from the report. Rounds are the report round count. Retries are previous-attempt lines in `task show`. "Commit on main" means a commit subject on main names the task id, which catches work finished through a re-file or sibling PR.

## Over-budget tasks

53 tasks, $667.50. Stopped on budget: 35 ($501.89). Stopped on working time only: 8 ($22.56). No stop reason in the failure text: 10 (9 spent over $14; T-1891 spent $5.42 at a $5 cap). T-2223 is in both the budget and time groups. Only 7 merged. 456.92 of the 554.86 spent on tasks that did not merge went to tasks with no commit on main either.

| Task | Goal | Cap $ | Stopped for | Spent $ | Sessions | Rounds | Retries | Merged | Commit on main |
|---|---|---:|---|---:|---:|---:|---:|---|---|
| T-1891 | G-048 | 5 | over cap, no stop reason | 5.42 | 1 | 1 | 0 | no | no |
| T-1924 | G-048 | 8 | budget | 8.22 | 1 | 1 | 0 | no | no |
| T-1928 | G-048 | 5 | budget | 5.40 | 1 | 1 | 0 | no | no |
| T-1938 | G-048 | 5 | budget | 5.14 | 1 | 1 | 0 | no | no |
| T-1956 | G-048 | 5 | budget | 5.08 | 1 | 1 | 0 | no | no |
| T-1963 | G-048 | 5 | budget | 5.08 | 1 | 1 | 0 | no | yes |
| T-1986 | G-073 | 5 | budget | 5.05 | 2 | 2 | 0 | no | no |
| T-1989 | G-073 | 5 | budget | 5.17 | 1 | 1 | 0 | no | no |
| T-2002 | G-073 | 18 | time 282m | 2.69 | 2 | 2 | 0 | no | no |
| T-2019 | G-073 | 5 | budget | 5.24 | 1 | 1 | 0 | no | no |
| T-2024 | G-075 | 5 | budget | 5.03 | 1 | 1 | 0 | no | no |
| T-2032 | G-073 | 18 | time 259m | 3.53 | 2 | 2 | 0 | no | no |
| T-2078 | G-073 | 8 | budget | 8.09 | 2 | 2 | 0 | no | no |
| T-2079 | G-073 | 8 | budget | 8.07 | 1 | 1 | 0 | no | no |
| T-2087 | G-075 | 8 | budget | 8.05 | 1 | 1 | 0 | no | no |
| T-2104 | G-075 | 12 | budget | 12.54 | 1 | 4 | 0 | no | no |
| T-2108 | G-073 | 12 | budget | 12.17 | 1 | 1 | 0 | no | no |
| T-2109 | G-048 | 12 | budget | 12.59 | 1 | 1 | 0 | no | no |
| T-2112 | G-048 | 12 | budget | 12.35 | 1 | 1 | 0 | no | no |
| T-2113 | G-048 | 12 | budget | 12.20 | 1 | 1 | 0 | no | no |
| T-2132 | G-048 | 12 | budget | 12.33 | 1 | 2 | 0 | no | no |
| T-2142 | G-073 | 12 | budget | 23.99 | 4 | 1 | 0 | no | no |
| T-2144 | G-048 | 18 | time 304m | 2.71 | 1 | 1 | 0 | no | no |
| T-2145 | G-073 | 18 | time 289m | 2.25 | 1 | 1 | 0 | no | no |
| T-2146 | G-075 | 18 | time 372m | 1.72 | 1 | 1 | 0 | no | no |
| T-2147 | G-075 | 18 | time 308m | 1.47 | 1 | 1 | 0 | no | no |
| T-2148 | G-073 | 18 | time 802m | 7.08 | 2 | 4 | 0 | no | no |
| T-2159 | G-073 | 18 | time 254m | 1.11 | 1 | 1 | 0 | no | no |
| T-2160 | G-073 | 18 | over $14, no stop reason | 15.30 | 2 | 4 | 0 | no | no |
| T-2187 | G-075 | 12 | budget | 26.22 | 3 | 3 | 0 | no | yes |
| T-2196 | G-075 | 12 | budget | 12.22 | 1 | 1 | 0 | no | no |
| T-2223 | G-075 | 12/18 | budget, time 814m | 37.36 | 3 | 1 | 0 | no | no |
| T-2250 | G-048 | 18 | over $14, no stop reason | 16.73 | 3 | 3 | 1 | no | no |
| T-2252 | G-048 | 18 | budget | 18.18 | 1 | 3 | 0 | no | no |
| T-2266 | G-048 | 18 | budget | 18.27 | 1 | 1 | 0 | no | yes |
| T-2274 | G-048 | 18 | over $14, no stop reason | 14.61 | 2 | 3 | 0 | yes | yes |
| T-2282 | G-075 | 18/30 | budget, (budget at $30 override) | 30.01 | 4 | 1 | 2 | no | yes |
| T-2283 | G-075 | 18 | over $14, no stop reason | 16.53 | 3 | 1 | 1 | yes | yes |
| T-2284 | G-075 | 18 | budget | 18.20 | 1 | 1 | 0 | no | no |
| T-2291 | G-077 | 18 | budget | 18.63 | 2 | 1 | 1 | no | no |
| T-2307 | G-078 | 18 | budget | 18.15 | 1 | 1 | 0 | no | no |
| T-2308 | G-075 | 18 | over $14, no stop reason | 15.91 | 2 | 1 | 0 | yes | no |
| T-2310 | G-076 | 18 | over $14, no stop reason | 15.02 | 3 | 4 | 1 | yes | no |
| T-2321 | G-077 | 18 | budget | 18.05 | 3 | 3 | 0 | no | no |
| T-2322 | G-078 | 18 | budget | 18.02 | 1 | 1 | 0 | no | no |
| T-2334 | G-075 | 18 | budget | 18.07 | 1 | 1 | 0 | no | no |
| T-2335 | G-075 | 18 | over $14, no stop reason | 14.42 | 2 | 1 | 0 | yes | no |
| T-2336 | G-075 | 18 | budget | 18.18 | 1 | 1 | 0 | no | no |
| T-2340 | G-075 | 18 | budget | 21.41 | 2 | 1 | 1 | yes | yes |
| T-2341 | G-076 | 18 | over $14, no stop reason | 14.74 | 1 | 1 | 0 | yes | no |
| T-2364 | G-075 | 18 | budget | 18.36 | 3 | 1 | 1 | no | yes |
| T-2391 | G-085 | 24 (raised from 18) | budget, raise asked | 20.77 | 6 | 1 | 2 | no | no |
| T-2398 | G-085 | 18 | over $14, no stop reason | 14.37 | 3 | 2 | 0 | no | no |

## Where the money went

Split by session kind, from the report cost per session:

| Cohort | First worker session | Later worker sessions | Judge |
|---|---:|---:|---:|
| All 53 over-budget tasks | $460.84 (53 sessions) | $196.38 (19 sessions) | $10.26 (19 sessions) |
| 21 merged tasks sampled (total $58.55) | $50.31 | $1.90 | $6.33 |

- **First worker round:** 69% of cohort spend. 31 of 53 tasks had one session only. In 24 of the 35 budget-stopped tasks that session reached the cap alone, with no judge and no later round (the other 7 single-session tasks were 5 working-time stops, T-1891 and the merged T-2341) (for example T-2284, T-2336, T-2322, T-2334, T-2307, T-2196).
- **Later worker rounds and retries:** $196.38, most of it sits in a few tasks. Their total spend, first session included, was: T-2223 ($37.36), T-2282 ($30.01), T-2187 ($26.22), T-2142 ($23.99), T-2340 ($21.41), T-2391 ($20.77). The report cannot separate a later round from a retry.
- **Judge:** 1.5% of cohort spend. Judges are cheap; the cost is the worker.
- **Polling or waiting:** only a factory-wide figure exists: $516.33 of $2151.31 (24%) of window spend is priced as polling, over 430 runs and 787 sessions. Top tools by spend were `git` ($103.69), `grep` ($92.94), `sed` ($79.61), Read ($42.68), `cat` ($35.58), `go` ($21.32), `gh` ($13.18). Only the top sessions per tool are listed, and those that fall in the cohort add up to about $30. Examples: T-2321 `grep` 84 calls ($2.26), T-2266 `grep` 60 and `sed` 67 calls, T-2284 `sed` 69 calls ($2.29), T-2322 `sed` 72 calls, T-2274 `git` 92 calls ($2.25), T-2142 Read 28 calls ($1.31), T-2252 Read 32 calls, T-2336, T-2322 and T-2334 `go` 13 to 26 calls ($0.55 to $0.63 each).
- **Reading and searching:** the call counts above show read, grep, sed and git-heavy sessions in capped tasks. Rebuilding, full suite runs, CI waits and PR body rewrites cannot be told apart without transcripts; this report does not claim a split.
- **PR body and gate rewrites:** T-2321 hit gate blocks on a PR body of 303 words against a 300 limit, and on spec gate defects (a FILES list missing docs/README.md, a literal `$` in a criterion). T-2282, T-2283, T-2325, T-2333, T-2346 and T-2357 also show gate or CI churn in `waste`.
- **Wider picture (`waste --since 14d`):** $626.52 of $2151.31 (29.1%) is waste, of which no-outcome windows are $336.18 (66 windows) and main-red windows $132.97 (23h35m). Over-cap lines in the no-outcome list: T-2223 $37.36, T-2282 $30.01, T-2142 $21.60 (the waste window counts part of its $23.99), T-2391 $20.77. Planner idle wakes ($60.66, 357 wakes) and redelivery ($33.23) are outside task budgets.
- **Timing of the stop:** until the 2026-12-07 mid-run budget stop (T-2282, PR 1470), the cap was checked only between attempts. T-2223 spent $37.36 and timed out at 814 minutes; T-2187 spent $26.22 on a $12 cap; T-2142 spent $23.99 on a $12 cap.
- **Working-time timeouts** (254 to 372 minutes on 11-27; T-2148 at 802 and T-2223 at 814) cost little ($1 to $7 each) but held a slot for hours.

## Predictors

Part A: an overrun is a budget stop or spend of $18 or more, over all 457 window tasks (36 overruns). Part B: the 74 tasks read with `task show` (the 53-task cohort plus 21 merged comparison tasks). Its "overran" column counts the 36 overrunning tasks of the whole window that fall in each bucket of the sample, so it is a count, not a rate, and it is biased towards overruns. The 36 are not the 35 budget stops in the table: Part A counts by the budget-stop or $18 rule over all tasks, the table by the cohort rule above.

**A. All window tasks** (overrun / tasks):

| Measure | Bucket | Overruns |
|---|---|---:|
| Criteria count | 0-2 | 6/51 (11.8%) |
| | 3 | 7/65 (10.8%) |
| | 4 | 7/99 (7.1%) |
| | 5 | 7/95 (7.4%) |
| | 6+ | 9/147 (6.1%) |
| Judge rounds | 0 | 31/221 (14.0%) |
| | 1 | 3/187 (1.6%) |
| | 2+ | 2/49 (4.1%) |
| Sessions | 1 | 25/194 (12.9%) |
| | 2 | 4/177 (2.3%) |
| | 3+ | 7/86 (8.1%) |
| Gate blocks | 0 | 24/275 (8.7%) |
| | 1-2 | 4/83 (4.8%) |
| | 3+ | 8/99 (8.1%) |

**B. 74-task sample** (overrunning tasks / tasks in bucket):

| Measure | Bucket | Overran |
|---|---|---:|
| Spec words | under 200 | 5/12 |
| | 200-299 | 16/35 |
| | 300-399 | 9/20 |
| | 400+ | 6/7 |
| FILES count | no FILES line | 10/14 |
| | 1-3 | 6/16 |
| | 4-6 | 7/15 |
| | 7-11 | 6/14 |
| | 12+ | 7/15 |
| Packages touched (distinct FILES directories) | 0 | 10/14 |
| | 1-2 | 7/20 |
| | 3-4 | 6/18 |
| | 5+ | 13/22 |

Medians, overrunning tasks against sample as a whole: spec words 284 against 248; criteria 4 against 4; FILES 6 against 3; packages 3 against 2; rounds 1 against 1.

Reading: spec words, FILES count and package count lean positive, weakly, and the sampling design inflates them. Criteria count goes the other way (more criteria, fewer overruns). Round and judge-round counts do not predict an overrun: overrunning tasks are stopped before a judge sees them, so they show few rounds (survivorship).

## Findings

- **The cap was binding at every level.** Tasks stopped at $5, $8, $12 and $18 all ended 0.1% to 8% over their cap (T-1924 $8.22, T-2104 $12.54, T-2109 $12.59, T-2266 $18.27), and the cap was raised three times with the same shape of result. The runs that ended far past their cap (T-2223, T-2187, T-2142) are the exception, see the stop-timing finding below. Whether those tasks needed more is unknown.
- **One first session usually spent the whole cap.** 24 of the 35 budget-stopped tasks were a single worker session with no judge (T-2284, T-2336, T-2322, T-2334, T-2307, T-1956).
- **Capped work was paid for twice.** T-2291 was re-filed as T-2321 (PR 1500, $36.68 combined) and T-2307 as T-2322 (PR 1539, $36.17 combined); both re-files also hit the cap. T-2340 and T-2364 ran retries after a cap stop.
- **The cap was only checked between attempts until 12-07.** T-2223 ($37.36, 814 minutes), T-2187 ($26.22) and T-2142 ($23.99) ran well past a $12 cap; T-2282 ran to $30 after the mid-run stop existed, on an override.
- **Most dollars went to work that never reached main.** 457 of 555 not-merged cohort dollars (T-2104, T-2109, T-2112, T-2113, T-2336 and others) went to tasks with no commit on main under their id.
- **Spec and gate defects add rounds.** Unrunnable proofs and over-length PR bodies appear in T-2321, T-2282, T-2283, T-2325, T-2333, T-2346 and T-2357.
- **Wide FILES lists go with high spend.** T-2104 and T-2187 list 19 files; T-2146 and T-2147 list 18; T-2142 and T-2160 list 17. The relation is weak and the sample is biased.
- **Capped sessions are read, search and git heavy.** T-2321, T-2266, T-2284, T-2322 and T-2274 each made 60 to 92 `grep`, `sed` or `git` calls. This is a count of calls, not proof of where the dollars went.
- **Timeouts cost time, not dollars.** T-2144 to T-2148, T-2159, T-2002 and T-2032 timed out after 254 to 802 minutes at $1 to $7 each.
- **Held PRs keep spend with no merge.** T-2391 (raised to $24, spent $20.77, 6 sessions) and T-2398 ($14.37, held) show spend on tasks waiting on the owner.

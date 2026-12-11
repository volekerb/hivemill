# Flow study synthesis, 2026-12

Synthesis of the three daily flow studies for G-078: [day 1](flow-2026-12-07.md), [day 2](flow-2026-12-08.md) and
[day 3](flow-2026-12-09.md). Owner request, 2026-12-07: "identify the gaps and propose improvements to hivemill
factory". No new data was collected; the only extra reads are `git log` (to see which gaps merged fixes since day 3's
snapshot, 2026-12-09 08:39) and `hivemill goal tokens G-078` (study cost). All dollars are **model-priced estimates
from recorded sessions, not billing**.

How the ranking is built:

- **$ lost per week** is the first-seen whole-task cost of the runs a gap touched, summed over the days it appeared,
  divided by the 3 study days and times 7 (idle wakes: 2 days, see below). Whole-task cost overstates the fault alone, and gaps overlap, so the column
  does not add up to a total. Idle planner wakes use days 2 and 3 only (day 1's reading covers the same window as day 2), so that row divides by 2.
- **Hours lost per week** is the same scaling of the minutes a study recorded: wall time of merged runs (an upper bound),
  main-red time, or owner ask-hours (waits that run in parallel, not factory hours). `n/a` means no source records minutes.
  Most failed runs have no wall time, so hours are low for the capped and failed work.
- **Issue numbers** are the numbered items in each study's Issues section, as `D1` / `D2` / `D3` plus the number.
- Status "fixed" means a merged PR on main addresses the cause; none has been measured in a later study yet.

## Gaps

Ranked by $ lost per week. Fixed gaps stay in the table so day 4's data can check them.

| Rank | Gap | $ lost / week | Hours lost / week | Days seen | Evidence issues | Status |
|---:|---|---:|---:|---|---|---|
| 1 | Runs stop at the task cap with no PR ($230.15: $109.22, $72.68, $48.25) | 537 | n/a | 1, 2, 3 | D1 #1, #2; D2 #1; D3 #3 | Fixed in part: PR 1623 (warn before the cut, keep the PR), PR 1682 (kickoff names the cap, push before half), PR 1728 (one automatic extension), PR 1690 (spec gate caps FILES). Large work that outgrows two caps is G-091's |
| 2 | Specs and proofs that cannot pass: guard-pinned text, unrunnable or failing proofs, manual-only specs ($148.97) | 348 | 11.6 (298 min of merged wall time) | 1, 2, 3 | D1 #3, #4; D2 #2, #3, #4; D3 #4, #5 | Fixed: PR 1622 (oversized, manual-heavy specs refused), PR 1608 and PR 1706 (prose or unresolvable proofs refused), PR 1725 (unprovable manual criteria), PR 1733 (filing dry-runs proofs on base) |
| 3 | Idle planner wakes (45 to 116 a day; $22.03 and $9.08, two-day divisor) | 109 | n/a | 2, 3 | D2 #6; D3 #10 | Open: no merged change stops the wake itself (PR 1632 adds wakes) |
| 4 | One piece of work filed four times (T-2340 and its predecessors, $41.61) | 97 | 44.1 (T-2340, 1,135 min) | 1, 2, 3 | D1 #8; D2 #9; D3 #11 | Fixed: PR 1615 (stop rules and process reaping on session machines), PR 1637 (re-file starts on a fresh branch), PR 1609 (refuse re-file of a merged task) |
| 5 | Owner waits and closed held PRs (four closed, $40.91; asks open 129 to 262 min on day 2; three holds ended after 613 to 750 min) | 95 | 140 ask-hours, owner time, not factory hours (day 2: 1,571 ask-min; day 3: 2,023 min across three holds; day 1 n/a; summed, then x7/3) | 1, 2, 3 | D1 holds; D2 #5; D3 #9 | Fixed: PR 1726 (one "approve all"), PR 1729 (approval carries over refreshes), PR 1727 and PR 1724 (not-run criteria go back to the worker), PR 1624 (boss merges T3 holds), PR 1739 (boss decides by default) |
| 6 | PR body rules cost late gate rounds ($28.43 on day 2; $ n/a day 1) | 66 | n/a | 1, 2 | D1 #5; D2 #7 | Fixed: PR 1654 (`pr create` checks the body), PR 1660 (`pr body`) |
| 7 | Environment gaps in a non-Go project, project B (T-2373, $12.11, 3 failures) | 28 | n/a | 3 | D3 #6 | Fixed in part: PR 1616 (gate command dry-run on a fresh clone). Token scope and missing build libraries not covered |
| 8 | Main red and stalled gate (13h30m in five episodes; three runs held 638 to 645 min, $8.61) | 20 | 31.5 (red main); about 32 ask-hours (1,925 ask-min) overlap it and are already inside gap 5's 140 | 3 | D3 #1, #2 | Fixed: PR 1692 (red main: hold before refresh, retest), PR 1717 and PR 1618 (exit 75 retry; package fits the gate timeout), PR 1736 (one task per CI, gate or main incident) |
| 9 | Stale guard binary refused Bash and Read (T-2367, $3.97) | 9 | n/a | 3 | D3 #7 | Fixed: PR 1708 and PR 1707 (session machines and daemon take the new build), PR 1719 (update after a green main) |
| 10 | Judge returned no valid verdict (T-2391, judge $2.23) | 5 | n/a | 3 | D3 #8 | Fixed: PR 1693 (one fresh judge on the same head) |
| unpriced | Eight runs ($49.49 of spend) waited on one refresh at a time, since 08:37 at the snapshot | 0 priced | n/a | 3 | D3 #2 | Fixed: PR 1716 (merge beside a refresh when no file is shared), PR 1732 |
| unpriced | `report` and `run status` disagree; merged work reads failed ($22.33 new on day 3, $134.77 on day 2) | 0 direct; skews every failed-spend figure | n/a | 1, 2, 3 | D1 #7; D2 #8; D3 #11, #12 | Fixed for merged PRs by PR 1656; the `held: owner` disagreement is open |
| unpriced | `goal tokens G-078` printed "no tally yet" on days 2 and 3 and again now | 0 | n/a | 2, 3 | D2 and D3 "The study itself" | Open |
| unpriced | Run time not split into working, queued and held (10 of 21 merged runs over 60 min on day 3; 39 of 59 on day 2) | n/a | n/a | 1, 2, 3 | D1 Long runs; D3 Long runs | Fixed for measurement: PR 1715 (`report flow`: hours held by hold reason) |

Not counted as a loss: tiny-output tool requests ($203.75 on day 2, $43.27 on day 3, mostly `Bash git`, `sed`, `grep`).
The studies say a tiny output is not proof of a loop.

## Proposals

Only the open and partly fixed gaps. Each proof is a hivemill criterion for the task the planner files. Fixed gaps are
not proposed again; day 4's study should check them (proof: `hivemill report flow`, PR 1715).

1. **Skip a planner wake with nothing to do (gap 3).** Before a wake starts a planner session, check in code whether
   a productive event (a merge, a failure, a new ask or draft) happened since the last wake, and skip the session if not.
   Area: planner wake in the daemon. Goal: G-064 (spend; its no-LLM-polling work is still open). Expected saving:
   about $87 a week (80% of $109), minutes unchanged. Proof:
   `test: TestPlannerWakeSkippedWithoutProductiveEvent` (new, in `go/internal/hm`), and after a week
   `cmd: hivemill waste --since 168h --json` shows fewer than 20 idle wakes.
2. **Check a new project's environment before its first dispatch (gap 7).** Extend the gate dry-run of PR 1616 to
   probe the push token's workflow-file scope and the build tools the project's gate command needs, and refuse to
   dispatch with the missing item named. Area: project onboarding (`hivemill project`, freshbox). Goal: G-089 (boss
   authority) or the goal the planner assigns to project B. Expected saving: about $20 a week while projects are being
   added, none otherwise. Proof: `test: TestProjectPreflightNamesMissingTokenScope` and
   `test: TestProjectPreflightNamesMissingGateTool` (new, in `go/internal/hm`).
3. **One source for run state in `report` and `run status` (the "report and run status disagree" gap).** Make `report` read the run state
   `run status` reads, so a run that is merging never prints `held: owner` or FAIL. Area: reporting. Goal: G-078
   (flow study; it is its day-3 finding). Expected saving: no dollars; it stops failed-spend figures from being
   overstated by about $157 ($134.77 on day 2, $22.33 on day 3; day 1 unpriced) across the three days. Proof:
   `test: TestReportAndRunStatusAgreeOnHeldRuns` (new, in `go/internal/hm`).
4. **Give `goal tokens` a tally (the "goal tokens" gap).** Make `hivemill goal tokens G-078` sum the priced sessions of the
   goal's tasks, so a goal's cost limit can be checked. Area: goal accounting. Goal: G-064. Expected saving: none; it
   makes the limit in SC4 checkable. Proof:
   `cmd: hivemill goal tokens G-078 | grep -Eq '\$[0-9]'` (exit 0 once a dollar tally is printed).

## Study cost

`hivemill goal tokens G-078` printed "G-078: no tally yet", so the G-078 total is **not known** and SC4 (under 30
dollars) cannot be confirmed from that command. The per-task estimates in the studies are $1.88 (T-2303, day 1) and
$1.55 (T-2304, day 2); T-2305 (day 3) was $0.07 when day 3 was written and then took four rounds, so its final cost is
not in these sources. Together they are at least $3.50. SC4 is **unverified**: T-2305's final cost and T-2306's own are not in these sources. This
synthesis, T-2306, adds no figure here until the tally exists (proposal 4).

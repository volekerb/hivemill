# G-091 synthesis: why the factory retries so often and why tasks ask for more budget

Research only: no factory code, prompt or config was changed. Window: 14 days to 2026-12-09 21:25. Sources are the
three investigator reports, [g091-retries.md](g091-retries.md), [g091-budgets.md](g091-budgets.md) and
[g091-prompts.md](g091-prompts.md), plus the findings of G-064, G-078 and G-089. All dollars are model-priced estimates
from recorded sessions, not billing. Cohort: 457 tasks (T-1885 and up), $1,881.90 estimated; the reports disagree by a
few dollars on the cohort total ($1,875.08 in the budget report) and the factory-wide `waste` window is $2,151. I did not
re-pull data. Where the reports differ I quote a range: red main is 13h30m (flow study) to 23h36m (`waste`), and the cohort is $1,875.08 to $1,881.90. Cause rows overlap
(one task can sit in two), so the dollars do not add up to the cohort total.

## Summary

1. Tasks that run to their cap with no PR are the biggest cost: 40 tasks, $437.48 in the retries report; 53 over-budget tasks, $667.50 (36% of task spend) in the budget report, of which $457 went to tasks with no commit on main. The cap was raised 5, 8, 12, 18 and each level ended the same way, so the cause is task size and no early push, not the number.
2. Next are spec defects and unrunnable proofs (41 tasks, 153 gate blocks, $134.39), worker stalls (53 tasks, $78.98) and owner-held or owner-closed PRs (31 tasks, $169.79); red main cost 13h30m to 23h36m with $133 spent inside it, and time-outs held runner slots 254 to 814 minutes each.
3. Gate blocks on PR-body format are small in dollars ($8.41 for the three known tasks T-2305, T-2423, T-2424, 13 blocks) but two tasks failed by policy; T-2432 already fixed it and is not proposed again.
4. Top three fixes: (1) tell the session its cap and have it push a branch early, with a runner warning before the cap; (2) refuse oversized or contradictory specs at filing (files, package-wide proofs, non-command proofs, forbidden-path conflicts); (3) make the idle nudge and the judge reject text name the missing step and stay inside FILES.
5. Expected saving is an estimate of $150 to $300 per 14 days if fixes 1 and 2 halve the cap stops, plus most of the failed-task rounds; nothing here is measured after a change. Fixes touching budgets as config need the owner.

## Patterns

**Retries (782 units over 457 tasks: 559 gate blocks, 79 CI red rounds, 65 judge rounds past the first, 79 task retries).**
- The gate is the main retry engine. 66 of 197 merged tasks had a block, and the factory re-ran a proof and found it failing 219 times. Front-loaded: 158 of 276 gate-churn rounds began on 11-26 ([g091-retries.md](g091-retries.md)).
- One gate stop checks ten things at once (tests, merge, review, `findings.json` at the exact HEAD, `evidence.json`, public text, body headings, 300-word limit, Acceptance walk), so one miss is a full round, and the run fails at three blocks ([g091-prompts.md](g091-prompts.md), worker prompt 1 and 2).
- The same block repeats: waste flags about 100 tasks where the session did not act on the block text. T-2136 blocked 17 times on one proof; T-1965, T-1972 and T-2073 blocked 11 times each on a test outside their change.
- HEAD moving (CI red, judge reject, conflict) restarts review and evidence; this is an inference, not seen in the task records.
- The PR-body pattern: T-2305 (6 blocks, $3.89), T-2423 (3 blocks, $2.43) and T-2424 (4 blocks, $2.09) were blocked for a body missing `## Changes`, `## Risk / rollback` or the Acceptance walk. T-2305 and T-2424 then failed by policy because `hivemill pr create` could not rewrite an open PR body. Total $8.41 and 13 blocks, plus the re-run of two tasks. Other body rules: no command in `## Test evidence` (7 tasks, $9.15; T-1888, T-1929, T-1936), a 300-word limit (T-2321 at 303, T-2324 at 357), a stale `findings.json` head (5 tasks, $14.56; T-1966).

**Budget overruns.**
- The cap bound at every level: stops landed 0.1% to 8% over ($5.08, $8.22, $12.54, $18.27). 24 of 35 budget-stopped tasks were one worker session with no judge and no PR (T-2284, T-2336, T-2322, T-2334, T-2307). The first worker session is 69% of cohort spend; judges are 1.5%.
- Capped work is paid twice: T-2291 then T-2321 ($36.68 together) and T-2307 then T-2322 ($36.17), both re-files hit the cap again.
- Before the 12-07 mid-run stop the cap was checked only between attempts: T-2223 $37.36 (814 min), T-2187 $26.22 on a $12 cap, T-2142 $23.99.
- Predictors are weak and biased: wide FILES lists, 5+ packages and spec length lean toward overruns; criteria count does not.

**Prompts and specs.**
- Package-wide Go proofs (`go test ./internal/hm/...`, timeouts of 240 to 600s) in T-2282, T-2284, T-2336, T-2340, T-2364; one-round tasks name one test or a small package.
- Specs far over the planner's own line of about 5 files and 2 to 5 criteria: T-2204 (12 files), T-2340 (7 criteria), T-2334 (nine `hm` files plus a command directory); landing whole earlier PRs (T-2187, T-2204, T-2215, T-2142).
- Specs that cannot pass: proofs stored as prose (exit 127: T-2282, T-2364), a proof that contradicts a forbidden path (T-2266, T-2291), an owner-only step (T-2373).
- Role and spec disagree: the `evidence.json` example chains with `&&` while every spec forbids it; the planner sizes to $5 while the runner enforces $18; the role never states the cap or that criteria cannot be edited.

## Root causes ranked by cost

Dollars are whole-task cost of the tasks carrying the cause (overlapping); hours are what the sources record, `n/a` otherwise.

| # | Cause | Dollars | Hours | Evidence | Task ids |
|---|---|---:|---|---|---|
| 1 | Task is too large for one capped session and the session does not know its cap, so it is cut with nothing pushed; the re-file then repeats it | $437.48 (40 tasks); $667.50 for the wider 53 | n/a for dollars; slots held, see row 8 | 24 of 35 budget stops are one session with no PR; $457 of $555 not-merged spend has no commit on main | T-2284, T-2336, T-2322, T-2334, T-2307, T-2291/T-2321 |
| 2 | Owner-held or owner-closed PRs keep their spend with no merge | $169.79 (18 closed $88.76, 13 held $81.03) | 1,925 ask-minutes on day 3 and 1,263 on day 2 | cause of the owner action is not in the data | T-1988, T-2130, T-2391, T-2398 |
| 3 | Worker errors and stalls: idle after one nudge, policy blocks | $154.12 (77 tasks); idle stalls $78.98 (53 tasks) | n/a | the nudge is generic; 54 of 502 rows stalled | T-1910, T-1907, T-2068, T-2138, T-2373 |
| 4 | Spec defects: unrunnable, prose or contradictory proofs | $134.39 (41 tasks, 153 gate blocks) | n/a | 219 proof re-run failures cohort-wide; the data cannot separate a bad proof from a worker who missed a valid one | T-2136, T-2282, T-2364, T-2266, T-2291 |
| 5 | Red main and gate infrastructure failures | $133 spent during red main (spend, not waste); $6.15 on three infra-failed tasks; $8.61 on three held gate timeouts | 13h30m (flow study) to 23h36m (`waste`) of red; held runs 638 to 645 min | cause of red not established; `ci/affected.py` failed on tests outside the change | T-1965, T-1972, T-2073, T-2381, T-2385, T-2387 |
| 6 | PR-body and review-file format rules (fixed in part by T-2432) | about $33 (3 known tasks $8.41, test-evidence 7 tasks $9.15, stale findings 5 tasks $14.56) | n/a | 13 blocks in the three known tasks | T-2305, T-2423, T-2424, T-2321, T-2324, T-1966 |
| 7 | Judge HOLD and REJECT rounds the worker cannot act on | $16.46 (5 tasks failed on REJECT x2); 65 rounds past the first | HOLD costs an owner or boss round | reject asked for files outside FILES; judge verdict invalid when every criterion is a command | T-2215, T-2208, T-2191, T-2391 |
| 8 | Time-outs hold a runner slot for hours | $22.56 (8 tasks) | 254 to 814 min each | cheap in dollars, expensive in slots | T-2148, T-2223, T-2146, T-2159 |

Rows 1, 4 and 7 interact: a spec that is too wide or contradictory also feeds the stall and the reject rows, so fixing row 1 at filing shrinks rows 3, 4 and 7 as well.

## Proposed fixes

Ordered by value. Expected savings are estimates from the rows above, not measured.

1. **Session knows its cap and pushes early.** Add to the task role a line giving the cap and "push a branch by 50% of it"; add a runner warning to the session at about 80% of the cap. Prompt change plus a small mechanical check. Saving: about $100 to $200 per 14 days, by turning single-session cap stops into a branch the next round continues (the re-file pairs cost $36 each). Risk: warning text may make sessions stop work too early. Files: `roles/hivemill/task.md`, `go/internal/hm/assets/task.md`, `go/internal/hm/run.go`. Not owner-reserved (it reads the cap, it does not change it).
2. **Size gate at filing.** Refuse or flag a spec with more than about 5 files or 6 criteria, a `go test` proof over a whole package, a proof that is not a command, or a criterion that contradicts a forbidden path; fix the planner text that says "default $5" while $18 is enforced. Mechanical check plus a prompt change. Saving: $100 to $150 per 14 days on rows 1 and 4 (T-2204, T-2340, T-2334 were oversized). Risk: the planner splits tasks and finishes slower. Files: `roles/hivemill/planner.md`, `go/internal/hm/specsize.go`, `go/internal/hm/spec.go`, `go/internal/hm/config.go` for new limits. Not owner-reserved.
3. **Idle nudge and reject text name the next step.** The nudge names the incomplete gate item; a judge reject names the criterion and keeps reasons inside FILES; the judge accepts non-command wording for command-only criteria. Prompt change plus a small code change. Saving: part of the $78.98 stall row and the $16.46 judge row. Risk: low. Files: `go/internal/hm/run.go`, `roles/hivemill/task-judge.md`, `roles/hivemill/task.md`.
4. **Align the role with the specs.** Remove `&&` from the `evidence.json` example, say that criteria cannot be edited and that one read of a failed CI log is not polling, move the repeated "Rules:" block into the role. Prompt change. Saving: avoids the T-2282 and T-2364 retries (exit 127) and the repeated-spec cost. Risk: none. Files: `roles/hivemill/task.md`, `go/internal/hm/assets/task.md`, `roles/_common.md`.
5. **Proofs run against the base commit at filing.** A proof that already fails or exits 127/129 on the base for the wrong reason is refused. Mechanical. Saving: part of row 4 ($134.39). Risk: some proofs are meant to fail on the base. Files: `go/internal/hm/spec.go`. Partly done by T-2362; check what it covers before filing.
6. **Affected-tests gate ignores failures that also fail on main.** Stops the T-1965, T-1972, T-2073 pattern. Mechanical; the failing gate text names `ci/affected.py`, which is not in the tree, so the planner must first confirm the current home (likely `go/internal/citools/affected/affected.go`) and its tier in `tier_rules.json` before filing. Saving: small in dollars ($6.15), larger in failed tasks.
7. **Do not raise the cap again; keep the $18 cap and the mid-run stop.** Config decision: needs the owner (budgets as config). Saving: avoids a repeat of the 5, 8, 12, 18 steps, each of which ended the same way.
8. **Owner-held PR policy.** A held PR gets a decision within a stated time, or it is closed without further spend. Config or process: needs the owner (release and owner-reserved holds). Saving: not computable; the data gives no reason for the 31 holds.
9. **Check the working-time stop.** Runs of 802 and 814 minutes passed a 120-minute cap; confirm the mid-run stop from 12-07 fires, then close. No change unless it does not. Mechanical check, files `go/internal/hm/worktime.go`, `go/internal/hm/caps.go`.

## Overlap with G-064, G-078 and G-089

- **G-064 (spend):** cost profile tool and per-role split are done (T-1776, T-1782, T-1841); model routing keys exist (T-1777). Still open there: no LLM polling and batched digests (T-1779, T-1785), refresh without an LLM (T-1780), the daily usage cap (T-1823, T-2125). The polling figure here ($516.33 of $2,151.31, 24%) and planner idle wakes ($60.66, 357 wakes) belong to G-064; do not file them here. Fix 1 and 2 above are not in G-064.
- **G-078 (flow study):** three daily studies are done (T-2303, T-2304, T-2305; T-2305 failed once on the PR-body problem counted above and merged in round 4, [flow-2026-12-09](flow-2026-12-09.md)) and they found the same cap stops, failing proofs, main red and owner waits. Its synthesis T-2306 is still a draft; rank-and-propose work here covers retries and budgets, so T-2306 should reuse this table and file only what is not listed (merge queue behind one CI run, stale guard binary, report/run-status disagreement).
- **G-089 (boss authority):** T-2432 (done) makes `hivemill pr create` check the PR body before sending it and rewrite the open PR body; it is the fix for the PR-body pattern (T-2305, T-2423, T-2424) and is not proposed again. T-2436 (worker fixes its own PR body) is in review and T-2414 and T-2434 were cancelled (same area as T-2432). T-2407 (boss retries a held gate infrastructure failure once per head) is blocked and covers the held gate timeouts in row 5; T-2408 (small budget raise) was cancelled, which fits fix 7. T-2409 (digest lists boss decisions) is open.

## Owner decisions

1. Approve fix 1: session cap line, early-push rule and runner warning at about 80% of the cap.
2. Approve fix 2: size and proof gate at filing, plus the planner "$5 vs $18" text fix.
3. Approve fix 3: idle nudge and judge reject text name the next step.
4. Approve fix 4: role text aligned with specs (no `&&` example, criteria fixed, one failed-log read allowed).
5. Approve fix 5: proofs run on the base commit at filing, after checking what T-2362 already does.
6. Approve fix 6: affected-tests gate ignores failures that also fail on main (file and tier to be confirmed, see fix 6).
7. Decide fix 7 (owner-reserved): keep the $18 cap and make no further raise, or name a new cap.
8. Decide fix 8 (owner-reserved): a time limit for owner-held PRs and what happens at the limit.
9. Approve fix 9: one check that the working-time stop fires, no change unless it fails.

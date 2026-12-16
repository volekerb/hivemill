# Factory reliability and spend controls

Implementation plan for [volekerb/hivemill](https://github.com/volekerb/hivemill) · 16 December 2026
Reviewed against [main at c10b1b86](https://github.com/volekerb/hivemill/tree/c10b1b865d382db205806e0aa41706b386e5a949). The numbers below are proposed work items. They are local to this plan.

**Ship 01–04 first.** They can be reviewed independently against `main`. Together they reject unusable agents, prevent a lower quota reading from restoring allowance, fix a reproducible proof loop and prevent a second CI launch when the first reply goes missing. Start 05 as soon as 02 lands. Keep unattended operation off during this first release.

The ordering follows two separate observations. Eleven silent starts occupied worker capacity with no recorded model response. Repeated reviews did consume tokens. Of 92 review children after a task's first review, 53 started before any recorded gate or retry. Start measuring diff identity in 10 early. A second review can be necessary when the code changed.

## Merge order

| Order | One PR per line | Direct dependencies | Objective |
|---|---|---|---|
| 01 | Refuse an unauthenticated Claude worker before launch | — | Contain |
| 02 | Keep the quota high-water mark across conflicting samples | — | Contain |
| 03 | Distinguish skipped subtests from an omitted proof | — | Contain |
| 04 | Separate failed checkout from unknown CI launch | — | Contain |
| 05 | Stop automatic paid starts and wakes when quota is exhausted | 02 | Contain |
| 06 | Require a receipt before adopting a task or judge terminal | — | Recover |
| 07 | Quarantine silent task launches and stop repeated sends | 01, 06 | Recover |
| 08 | Give judges a deadline and reject late verdicts | 06 | Recover |
| 09 | Move a proven prelaunch checkout failure to a healthy executor | 04 | Recover |
| 10 | Record review requests before a child starts | — | Control cost |
| 11 | Block duplicate reviews and stop unbounded review rounds | 10 | Control cost |
| 12 | Recover a planner restored as a shell | 06 | Recover |
| 13 | Move remote CI preparation out of the scheduler pass | 09 | Isolate |
| 14 | Move agent readiness waits out of the scheduler pass | 07, 08 | Isolate |
| 15 | Separate a deferred upgrade from a failed build | — | Isolate |
| 16 | Make proof ownership and results authoritative | 03 | Control cost |
| 17 | Account for requests at response time across all roles | — | Account |
| 18 | Reserve cost across retries, refiles and budget exceptions | 17 | Account |
| 19 | Issue disjoint spending grants to coordinators | 18 | Account |
| 20 | Enforce the remaining grant at each paid boundary | 05, 11, 19 | Account |
| 21 | Rehearse crash recovery and laptop disconnection | 12, 13, 14, 15, 16, 20 | Release |

The order sets priority. Only the dependency column requires a prior merge. Start 10 early alongside 01–04 if a separate reviewer is available. Start 17 in observation mode while the recovery work lands. Open each change against current `main` once its prerequisites merge. Serialize overlapping edits to `run.go`, `session.go`, `store.go`, shared role templates and shared docs. Recheck the diff against [open PR #1712](https://github.com/volekerb/hivemill/pull/1712) before touching local CI. Its merge batching work changes queue behavior and should be evaluated separately.

~~~mermaid
flowchart TD
    A["01 Worker login"] --> G["07 Silent launches"]
    B["02 Quota window"] --> E["05 Paid starts and wakes"]
    C["03 Subtest counts"] --> P["16 Proof ownership"]
    D["04 CI launch state"] --> I["09 Safe relocation"] --> M["13 Async CI"]
    F["06 Terminal receipts"] --> G
    F --> H["08 Judge deadlines"]
    F --> L["12 Planner revival"]
    G --> N["14 Async readiness"]
    H --> N
    J["10 Review records"] --> K["11 Review limits"]
    Q["17 Request accounting"] --> R["18 Local reservations"] --> S["19 Fleet grants"]
    E --> T["20 Enforce grants"]
    K --> T
    S --> T
    O["15 Upgrade health"] --> U["21 Recovery rehearsal"]
    L --> U
    M --> U
    N --> U
    P --> U
    T --> U
~~~

## Engineering rules for these PRs

* Keep the Go runner in charge of state, checks, budget and external actions. Models propose changes and verdicts. Herdr stays available for inspection and human intervention. Nothing required for progress runs on the laptop.
* Preserve the current head, owner, withdrawal and T3 rules, including [#1755](https://github.com/volekerb/hivemill/pull/1755). A recovery hold has no approvable verdict. Persist it before closing a verified owned session. Preserve the branch, PR, worktree, evidence and spend. A lost reply never authorizes a second writer.
* Prefer additive, optional records on the existing run or job. Treat old records with missing proof as unknown. Keep the existing run-state vocabulary. A held run may resume only through the reason-specific recovery action. Check the PR sweep, retry, reaper, owner answers, gate hooks and status readers for each new hold reason.
* Emit one redacted transition with task, attempt, stage, machine, reason and next action. Use a generation and full head where relevant. Suppress identical alerts until the condition changes. Never include a full auth response, prompt, receipt secret or terminal screen.
* Timeouts are proposed starting values. Inject time in tests. A 120-second threshold means the first healthy reconciliation pass at or after 120 seconds. Measure the actual detection delay separately. The current pass can block. PRs 13 and 14 address that.
* Paths below are relative to `go/internal/hm/` unless written from the repository root. Files named as examples for new tests are proposals. Review ownership is [@volekerb](https://github.com/volekerb/hivemill/blob/c10b1b865d382db205806e0aa41706b386e5a949/.github/CODEOWNERS) throughout. Apply the actual [tier rules](https://github.com/volekerb/hivemill/blob/c10b1b865d382db205806e0aa41706b386e5a949/ci/tier_rules.json) to each diff. Changes to `store.go`, `gate.go`, `judge.go`, `cigate.go`, `config.go` or `merge.go` are sensitive even when small.

## First release · Stop avoidable launches and repeat work

### 01 · Refuse an unauthenticated Claude worker before launch

**Why first.** A healthy machine can still have a signed-out agent. The existing worker credential check validates repository access. Eleven silent placements occurred on one worker, with direct authentication evidence on six.

**Change.** Add a bounded, no-prompt Claude login probe in `session_credentials.go` using the target Herdr core and the same executable, home, working directory and environment as `StartSession`. Keep it independent of the GitHub credential opt-in. Run before `AgentLive` or `hc run`. Accept the configured billing route. Treat malformed output, timeout and a missing executable as unknown. Keep only the classification.

Persist failure by machine and provider, including the local core. Use the existing ten-minute placement cooldown as the first retry interval. In `placement.go` skip known failures. In `run.go` recheck eligibility on local fallback, clone fallback and a usage probe. When no eligible machine exists, leave the task waiting without spending a coding retry. Clear the condition on a successful probe. Keep the existing `requeueUnchecked` exclusions for local and evaluation sessions. Use it only for a proven unstarted remote task and preserve pending retry context. A login failure alone says nothing about CI capability.

**Acceptance.** Extend `session_credentials_test.go` and `placement_test.go`. With GitHub credentials valid and Claude signed out, assert zero launches, zero sends, one alert and a healthy fallback on the next placement. Repeat with no healthy fallback and after restart. A signed-in Herdr core succeeds even when the SSH shell is signed out. A clone-mode failure retains branch, attempt limits and unsent instructions.

### 02 · Keep the quota high-water mark across conflicting samples

**Change.** Extend `daily_usage.go` and `caps.go`. Collect valid readings before `newestUsage` discards older samples. Persist the observed peak and reset identifier for each enabled quota window under the existing accounting lock. Keep sample age separate from peak value. For the same reset, use the larger observed percentage for admission. Never infer a new weekly window from a falling percentage. Accept a new baseline only after the prior reset has passed and a fresh sample identifies the new window. Missing or contradictory reset data cannot release a prior hold. Carry forward a valid older daily record.

Preserve the documented `max_day_pct` comparison of strictly greater than the limit. The five-hour and seven-day caps still block at equality. A daily boundary and a provider reset are distinct. A confirmed weekly reset inside a local day must retain already consumed daily points. Reports remain read-only. Document changed behavior in `docs/daily-usage-cap.md`.

**Acceptance.** In `daily_usage_test.go` and `usage_reset_test.go` test a weekly limit of 25 with readings 27 → 17 in one window and daily control off. The weekly hold must persist. Separately test a daily allowance of 10 with 16 → 27 → 15. The existing code lowers the baseline on that last reading. The 11-point hold must survive the drop, staleness and restart. Keep 16 → 27 → 17 as an already-working daily control. Test equality, midnight, a 06:00 provider reset with an 08:00 local boundary, corrupted state and no cap configured. Preserve the existing single stale probe only when no exhausted or uncertain enforced window would be bypassed. A stale pre-reset sample cannot manufacture a fresh zero.

### 03 · Distinguish skipped subtests from an omitted proof

**Change.** In `notrun.go` fix the narrow count recognition in `admitsNotRun` and the handling of numeric result spans in `gateReran`. Use the exact same proof on the exact same head. Limit any exception to recognized result counts. Keep arbitrary quoted commands, other required checks and actual missing proofs subject to the existing guard. No review or judge policy change.

**Acceptance.** Add the following six cases to `notrun_test.go` through the parser and the real gate. Use one command criterion numbered 4. Prefix the first four reports with that command in backticks. “Clear” means only that the missing-proof check clears.

| Test report | Same-head proof | Expected |
|---|---|---|
| `exit 0, 125 passed, 4 skipped` | Passed | Clear |
| `exit 0, # pass 125, # fail 0, 4 skipped` | Passed | Clear |
| <code>exit 0, &#96;# pass 125&#96;, &#96;# fail 0&#96;, 4 skipped</code> | Passed | Clear |
| Same formatted counts followed by `as on main (main 124 tests, branch 129)` | Passed | Clear |
| `Criterion 4 was not run` | Missing | Block |
| `Criterion 4 was not run` | Passed by gate | Clear |

Cases three and four reproduced the unwanted flag in an isolated replay. Add negative controls for a different head, a failed proof and an unrelated unverified command. Verify a successful report causes no `not-run` resend and no extra coding round.

### 04 · Separate failed checkout from unknown CI launch

**Change.** In `localjob.go` give `startCIJob` typed outcomes for preparation failure, confirmed start and unknown launch. Preserve the existing pre-launch save of `Started`. Keep that intent on an ambiguous error instead of clearing it in the caller. A timeout during worktree creation or head verification occurs before that boundary. A missing reply after invoking the wrapper is ambiguous. Keep its artifacts and slot. In `scheduleCIJobs` explicitly skip an unresolved `StartLost` job in the launch loop and the gone-job restart path. The current exclusion from placement alone still permits a start. Treat old records with `StartLost=true` as ambiguous even when PID and start time are zero.

**Acceptance.** Extend `sharedci_test.go` and `localjob_test.go`. Inject failure before checkout, after checkout, after spawn but before PID return, and after receipt but before the final save. Three more passes and a daemon restart must produce at most one wrapper. Never remove an ambiguous checkout, mark it green, or send an infrastructure failure to a coder. Show “preparing” or “launch unknown” in `CIQueue` with a next action. Defer relocation to 09.

### 05 · Stop automatic paid starts and wakes when quota is exhausted

**Change.** Expose one quota-only decision from 02 to `StartSession`, automatic `resumeAs`, `startJudge`, `plannerWake` and `BossWake`. Cover automated `Prompt` calls, including budget warnings, idle nudges and time-limit prompts. Check before mutating a round, moving findings or sending text. Store a durable pending action with its identity and original deadline. Coalesce repeats and suppress obsolete nudges. Retain one owner-visible reason. Re-evaluate the head, authority, budget and current task before delivering a pending action once. Hold on uncertain delivery. Keep direct owner intervention, shutdown, recording a verdict, CI and collection of existing results available.

**Acceptance.** Exercise cold launch, warm resume, a lost session, a judge, planner and boss wakes after quota trips. There must be no new automatic prompt, model launch or retry while blocked. A blocked wake does not count as delivered. A genuine reset delivers only a still-valid action. A stop or withdrawal discards the pending action. Keep the red-main capacity exception subject to quota. This controls runner-initiated work. An already-running model turn can continue spending.

## Second release · Recover stranded work and limit review loops

### 06 · Require a receipt before adopting a task or judge terminal

**Change.** In `session.go` and `tools.go` record a launch ID, requested session ID, role, machine, attempt, round and kickoff digest before starting Herdr. Reuse an existing terminal only if the stored identity matches the owned terminal and expected Claude agent. Return the original session ID. Inspect before overwriting `AgentLive`. An unknown listing, a restored shell, an unreadable screen or reaching the readiness deadline without a positive match cannot acknowledge launch. Preserve trust-dialog refusal.

Persist a distinct “send attempted” marker before `hc send`. A crash or lost response at that point requires reconciliation with the session or transcript. Never resend merely because the “sent” write was lost. Keep the existing session-start hook for session identity changes. Send completion alone is insufficient evidence of a model response.

**Acceptance.** Extend `TestStepsAreIdempotent` in `resilience_test.go`. Call twice, then replay after crashes on both sides of send. Assert one launch, at most one kickoff and the same session ID. For a wrong role, foreign address, plain shell, missing listing and trust prompt, assert no typing and no close of an unrelated terminal. Cover resume and clone mode.

### 07 · Quarantine silent task launches and stop repeated sends

**Change.** In `run.go` and `resilience.go` check a pending launch before ordinary resumption, idle nudges, `budgetWarn` or `workingLimit`. Count only a fresh, non-synthetic parent response after this kickoff for this session. A resumed session needs a new response beyond the saved transcript position. A login rejection from a send immediately marks that worker unavailable using 01.

If no response is visible at 120 seconds, suppress further prompts, isolate the worker for task placement and create one durable recovery item. Keep “transcript unavailable” separate from “no response”. Do not replace a possibly live writer. When the original is confirmed gone, inspect the branch and PR before an explicit retry. Existing background-task and working-time rules still govern acknowledged tasks.

**Acceptance.** Use a fake clock and session files. A timely reply proceeds, while an old reply, a child-only reply or an empty file cannot clear the deadline. Restart at 119 seconds. After expiry, repeated passes send no budget warnings or time-limit messages. The incident replay should flag 11 silent starts and zero of 377 responders. Test a slow transcript sync with a live writer and no duplicate work.

### 08 · Give judges a deadline and reject late verdicts

**Change.** In `judge.go` bind the packet to launch ID, judge session, attempt, round and full head. In `resilience.go` and `prflow.go` handle missing progress and missing verdict separately. Propose two minutes to first progress and ten minutes to a verdict initially. Both start from the original kickoff. Existing clone-mode startup retry limits still apply. Use a non-approvable hold modeled on `judgeBudgetHold` for expiry. Start with owner-mediated recovery. A replacement needs the old session fenced, the same verified packet, remaining judge budget and a new generation.

**Acceptance.** Extend `judge_invalid_test.go` and `prflow_test.go`. Cover a live but silent judge, a packet without a session, a verdict at the deadline, a late verdict from the old session, a changed head and normal merge, reject and hold verdicts. Serialize the timeout and hook under the task lock. Only one can win. No owner answer may approve a head that lacks a valid required verdict.

### 09 · Move a proven prelaunch checkout failure to a healthy executor

**Change.** Reuse `ciJob.Float`, `Avoid` and `placeCIJob` in `localjob.go`. After 04 proves that the gate never launched, fence or finish cleanup of the checkout operation and retry once on a different eligible machine, using a distinct directory and the same head, command and timeout history. Keep pinned clone jobs pinned. If no safe target exists, hold and alert once. Reconcile an unknown launch by its original result file and process identity. Adopt a valid receipt once. Require explicit proof of termination before releasing a legacy unknown job.

**Acceptance.** Extend `TestCIJobSharedMachineFallbackAndRequeue`. Simulate a remote three-minute checkout timeout followed by a local pass. Expect one gate execution on the intended commit. A lost reply after spawn, a reused PID, an unavailable original machine or a changed head cannot trigger relocation. Preserve existing timeout and exit-75 retry budgets. Include status, owner retry and stale-PR tests in `cigate.go` and `prflow.go` where the job is consumed. Never infer safety from PID 0.

### 10 · Record review requests before a child starts

**Change.** The task-side `/code-review` is separate from the optional project command in `review.go`. Introduce an observation-only handler for the task role's `Skill` boundary. Keep `roles/hivemill/task.json.in` and `go/internal/hm/assets/task.json.in` in sync. Record invocation ID, attempt, current base SHA, committed tree, dirty-diff fingerprint, policy version and review ordinal. Correlate with `ReviewRan`, fork markers and completion. Record unavailable identity explicitly. A marker alone shows a start.

**Acceptance.** Replay one request, a duplicate event, two genuine requests and a failed invocation. Preserve unrelated skills and existing guards. Verify the supported CLI actually exposes the boundary for foreground, resumed and forked reviews on a disposable task. Compare requests to observed child starts. If any supported path bypasses the hook, leave enforcement off there and route review creation through a runner-controlled adapter before enabling 11. Do not rely on a prompt asking the agent to stop.

### 11 · Block duplicate reviews and stop unbounded review rounds

**Change.** At the verified boundary from 10, atomically claim a review for the task, base, diff and policy. A repeat while it runs joins or waits. A completed identical review may be reused only when the existing gate can verify its current evidence. Otherwise hold for repair. Allow one reconciled infrastructure retry. After two completed reviews on ordinary work, require an explicit reason and allowance for a third. A changed diff invalidates stale evidence. When required review cannot run within the allowance, hold the task. Preserve every T3 requirement.

**Acceptance.** Replay seven pre-gate requests for one diff. Only one child starts. Two different diffs each get a valid review. A body-only edit, stale review, changing base, dirty files, new policy, retry and concurrent calls after restart all have explicit outcomes. Run the real hook in accept and refuse cases and preserve `findings_head_test.go` and `rejudge_test.go`. A refusal must stop the loop with one actionable hold, including when a task is executing under `/goal`.

### 12 · Recover a planner restored as a shell

**Change.** Address [issue #1431](https://github.com/volekerb/hivemill/issues/1431) in `planner.go`. Use the positive agent identity from 06 in both `plannerKeep` and planner status. A confirmed owned, idle, restored shell may enter the existing bounded revival path after a startup grace period. Do not send prompts to the shell. A foreign or ambiguous terminal must be left alone with an actionable diagnostic.

**Acceptance.** Extend `TestPlannerPassRestartsADeadPlannerThenAlerts`. Test restart with no active goals, a legitimate busy planner, a restored shell, unknown Herdr state, a disabled planner and exhausted restart allowance. Assert one recovery, no duplicate prompt and matching CLI status.

## Third release · Keep the scheduler responsive

### 13 · Move remote CI preparation out of the scheduler pass

**Change.** Persist a short-lived claim in the existing local CI job file. Let a bounded helper perform checkout and head verification outside the pass lock. Only the coordinator may commit the result and authorize the wrapper. Match job key, generation, head and command on return. Persist “preparing” separately from “running”. Preserve priority, per-machine slots, main-job exclusion and review jobs. A restart can adopt a completed preparation or hold an uncertain one.

**Acceptance.** In `localjob_test.go` and `sharedci_test.go` block one fake remote checkout on a channel. Before releasing it, a healthy local task must advance, an unrelated slot must be schedulable and the pass must return. Crash before and after the helper writes its result. A superseded or cancelled job cannot start its wrapper. Check goroutine and process cleanup on shutdown.

### 14 · Move agent readiness waits out of the scheduler pass

**Change.** In `session.go` and `resilience.go` split terminal creation, readiness observation and kickoff delivery into bounded steps against the receipt from 06. Apply to runner-managed task and judge starts. Persist the deadline and reuse the receipt across passes. Limit both individual Herdr calls and aggregate work per tick. No sleep loop under a pass or task lock. Keep interactive owner paths separate.

**Acceptance.** Hold one fake Herdr core indefinitely. A ready task still advances, a stop takes effect and no stale kickoff is sent after cancellation. Verify 07 and 08 expire with the clock advancing across a daemon restart. Measure pass time and oldest pending launch. A watchdog notification must still depend on actual scheduler progress.

### 15 · Separate a deferred upgrade from a failed build

**Change.** In `selfupdate.go`, `selfrestart.go` and the daemon startup path record the requested build, whether restart was explicitly deferred, the actual started build and its first successful pass. Put a bounded alert deadline on deferral. Preserve recovery when activation was attempted but the service never came up. An old heartbeat cannot prove the candidate passed or failed. Avoid silently blacklisting a never-executed candidate as faulty.

**Acceptance.** Extend `selfupdate_rollback_test.go`. Reproduce an in-flight merge, delayed restart, stale old heartbeat, new process that never starts, failed first passes and successful activation. Verify the previous binary stays recoverable and a hung deployment remains visible. Keep existing rollback protection after genuine failed activation.

### 16 · Make proof ownership and results authoritative

**Change.** Extend the runner's existing `GateRecord` and `gate.proof_run` event with criterion ID, normalized command digest, executor, head, exit, expected result and evidence reference. In `notrun.go` reconcile worker prose against exact matching evidence. Keep gate-owned commands out of worker rerun requests. A mismatch or unknown record gets a diagnostic. Preserve conservative handling for legacy packets, missing coverage and manual criteria.

**Acceptance.** In `notrun_test.go` extend `TestGuardDeniedProofRunByGate` and its failing counterpart. Same-head successful runner proof resolves the worker's inability to execute it. A changed command, stale head, missing proof or forbidden skip still blocks. No new coding round should be created just to rewrite a true statement about executor ownership.

## Fourth release · Account for all paid work

### 17 · Account for requests at response time across all roles

**Change.** Add a read-only comparison report backed by a local, rebuildable usage journal. Reuse `spend.Request` in `go/internal/kit/spend/report.go` and the child discovery in `go/internal/kit/spend/sessions.go`. The existing first-seen filter can discard later usage for the same streamed response. Expose successive observations to the journal. Key by provider, account and hashed message/request pair. Store the response time, model, speed, token classes, price version, session, parent and role. Keep one final usage record per request and charge only the delta as counts grow. Flag conflicting records.

Attribute by response time even if a session started yesterday. Include reviews, other children, judges, planners and boss sessions. Roll up to the coordinator and task attempt where known. Show unattributed, unpriced, stale and incomplete records separately. Compare against `goal_tokens.go` and `caps.go` without changing admission. Read incrementally outside the pass lock. A lost cursor may cause a replay without double counting.

**Acceptance.** Extend `go/internal/kit/spend/spend_test.go`, `go/internal/kit/spend/sessions_complete_test.go` and `goal_tokens_test.go`. Include copied transcripts, a repeated block growing from 8 to 23 output tokens, a session spanning a reset, a missing child, a partial line, cleanup, a refile and a restart. Count 23 output tokens once. All roles plus unattributed must sum to the request total. Report API-equivalent estimates separately from observed subscription usage.

### 18 · Reserve cost across retries, refiles and budget exceptions

**Change.** Add one local SQLite reservation API in observation mode. Use `refileOrigins` and `refileChain` in `prcontinue.go` to resolve the original task. Keep role limits and add a single total for the whole chain. Give planner and boss work their own bounded pools. Use fixed-point amounts and a unique operation ID. In one transaction check the applicable limits and record the reservation before a possible send. A retry or refile never refreshes the total. Keep task ownership in `reserve.go` separate.

Exercise the API alongside `task_budget.go`, `budget_guard.go`, `budget_extend.go` and `retry.go`. Record authorized raises with actor, reason and delta. Raising a task limit cannot raise an account limit. Debit measured usage against the reservation. Release unused funds once after confirmed completion or definite non-start. Quarantine missing receipts. Expiry alone cannot free an uncertain commitment.

**Acceptance.** Race two $6 requests against $10 remaining. Only one would be admitted. Settle $4 once and verify $6 remains. Replay the operation, settlement, crash, late usage, owner raise and a refile under another ID. An overrun is always recorded and prevents further admission. A missing origin gets an explicit hold in the comparison report.

### 19 · Issue disjoint spending grants to coordinators

**Change.** Add a small server CLI to issue, export and import fixed grants for one account and budget window. One designated coordinator owns issuance. Start with explicit transfer over the existing authenticated server connection. Bind each grant to issuer, account, coordinator, unit, window, ID and expiry. Verify origin on import. Persist issuance before export and reject total allocations above the available envelope after owner and settlement reserves. No shared writable SQLite file or laptop service.

Use the local reservation API from 18. Importing the same grant twice adds nothing. Require a fresh issuer heartbeat with the current window, grant generation and quota status before a new reservation. Check heartbeat age locally. When it expires only already reserved work may continue. Do not redistribute an unreachable coordinator's balance. Require reconciliation of outstanding work across resets and restoration of old snapshots before issuing fresh funds. Keep provider percentages as an independent stop signal.

**Acceptance.** With two temporary homes and a $100 envelope after reserves, issue $60 and $40. Reject a further $1, duplicate credit, wrong recipient, stale window and altered grant. Race issuers against the same issuing ledger. Disconnect and restart both sides. A lost export reply must be recoverable by the original ID. Restoring a stale issuer must leave issuance disabled until reconciled.

### 20 · Enforce the remaining grant at each paid boundary

**Change.** Switch the decision already exercised in 05, 11 and 18 from observation to enforcement per coordinator. For every automated launch, resume, wake and child review, require valid quota, fresh accounting, an unexpired grant and a reservation for the next bounded action. Require `settled usage + remaining commitments + proposed reservation ≤ limit` at each applicable scope. Give ordinary subagents and workflows the same check or disable those paths for the canary. Reuse pending-action IDs during recovery.

Stop new paid actions on unknown usage or overrun. Request a safe stop only for an identified owned session. Leave room for in-flight usage and settlement. A sampled quota reading and an interactive model turn cannot guarantee a hard provider-side ceiling. Report the largest observed overshoot and elapsed time to stop. Require an adapter with enforceable per-call limits before promising a strict cap.

**Acceptance.** Replay all paid entry points under simultaneous starts, loss of grant, missing telemetry, expired quota and a charge larger than reserved. No new automatic action can cross a denied boundary. Exactly one grant debit survives restart. An inaccessible child boundary fails closed. Collection, owner inspection, withdrawal, shutdown and reconciliation remain available.

## Release qualification

### 21 · Rehearse crash recovery and laptop disconnection

**Change.** Add a deterministic Go fault-injection suite using fake Herdr, GitHub, usage and time. Add a recovery runbook covering pinned builds, isolated restore, outstanding actions and owner intervention. Record the chosen action and external operation ID before each effect. Replay recorded observations without a paid request. File a separate blocker for any newly discovered unsafe transition.

**Acceptance.** Inject at least 100 failures across intent persistence, launch, send, result, PR creation, merge, settlement and the gap before acknowledgment. Every replay adopts exactly one verified result or leaves one explicit hold. Require zero duplicate paid actions, PRs, merges or budget releases, and zero merges lacking required evidence. During a separate supervised exercise, disconnect the laptop for 24 hours, restart a server and validate an isolated restore within 30 minutes. Verify alerts, outstanding reservations and acknowledged effects from server records.

## How to ship the plan

### Evidence required in each PR

Open one issue for each change larger than a small fix, reusing existing issues. Use one task and branch per PR. Start with a failing regression, show the fix, then run the nearest entry point with both an allowed and a refused case. Use synthetic fixtures in the repository. Keep real transcripts, user paths, hostnames and job files private.

Operators can verify changes 01–04 from the repository root. The subshell keeps the next command in the same directory.

~~~sh
(cd go && go test -count=1 -v ./internal/hm -run '^Test(ClaudeAuthAdmission|QuotaWindowRegression|NotRunInlineCounts|CIStartUnknownNotRelaunched)$')
~~~

Look for exit code 0 and four top-level `--- PASS:` lines, one for each test below. A missing name, a skipped test or a run with no matching tests leaves the check incomplete.

* `TestClaudeAuthAdmission` checks that a failed or unreadable Claude login check prevents both launch and prompt delivery.
* `TestQuotaWindowRegression` checks that a lower reading in the same quota window cannot release a hold, even after a restart. The runner can only act on samples it has seen. A dispatch hold does not stop a turn already in progress.
* `TestNotRunInlineCounts` checks that inline Node test counts with skips do not send work back to the coder when the same command passed on the current head. Missing, stale or failed proof still blocks.
* `TestCIStartUnknownNotRelaunched` checks that a checkout or head verification timeout leaves the job in preparation. If the launcher may have started CI but its receipt is missing, later passes and restarts must not launch it again. An operator still has to reconcile the job.

The [worker guard](../worker-guard-go.md) rejects the literal `$` anchor in the test pattern. Leave this command to the operator and use the recorded output as evidence. Do not assign the command to a guarded worker.

The shared smoke suite below also starts at the repository root. Use the repository's Go toolchain and a current `origin/main`.

~~~sh
cd go
go test -count=1 -v ./internal/hm -run '^Test(StartSessionChecksCredentialsBeforeLaunch|PickMachineSkipsFailedCredentialCheck|DailyUsageCapNativeLifecycle|UsageAfterWeeklyReset|GateRerunMatchRules|CIJobSharedMachineFallbackAndRequeue|StepsAreIdempotent|LaterAnswerOverrulesApproval|ApprovalStaysInForce|ApprovalRecords)$'
go run ./cmd/ci-risk-tier --root .. --base origin/main
go test -count=1 ./...
~~~

Classify the committed diff. Run race tests on affected packages for concurrency changes. In a runner-managed task use the configured [local gate](https://github.com/volekerb/hivemill/blob/c10b1b865d382db205806e0aa41706b386e5a949/docs/local-gate.md) and attach the resulting proof. Avoid scheduling the same expensive check again when the gate already owns it. For contributor pushes follow [CONTRIBUTING.md](https://github.com/volekerb/hivemill/blob/c10b1b865d382db205806e0aa41706b386e5a949/CONTRIBUTING.md). Use the [PR template](https://github.com/volekerb/hivemill/blob/c10b1b865d382db205806e0aa41706b386e5a949/.github/pull_request_template.md) with actual main and branch test counts, no drop, command output, rollback and a final acceptance walk. Include role reinstallation and relaunch instructions when templates change.

### Promotion and rollback

| Milestone | What may run | Exit test |
|---|---|---|
| Before 01 | Read-only reconciliation and disposable fixtures | Verify backup and restore, current head, owner decisions, queued effects, worker login and exact installed build. Check the running service for #1755 before sensitive merges. A drain still permits existing work to advance. |
| 01–05 | Pinned build in an isolated home with fake agents and CI | All four incident regressions pass. Exercise daily and weekly controls enabled. A denied wake consumes no round. A lost CI receipt causes no second start. |
| 06–12 | One supervised low-risk task on one local worker, with a pre-agreed allowance | Verify one kickoff, one bounded review per unchanged diff, one valid verdict and one accounted result. Force expiry and ambiguous ownership in a disposable copy. Require one alert and a safe hold. Validate the hook with a disposable task before enabling review enforcement. |
| 13–16 | Supervised failure and recovery tests on each server in turn | During a stalled checkout and a stalled launch, an unrelated task advances. Measure p95 pass time and oldest pending operation. Require a verified first pass by the intended build. |
| 17–20 | Compare observed and proposed admissions, then enable one coordinator, then the second | Reconcile every priced request in a closed test window. Explain every discrepancy. No missing usage, stale grant, unbounded paid path or concurrent over-allocation. |
| 21 | Controlled unattended trial with alerting | Pass the fault suite, disconnect test and restore exercise. Require three stable operating days before raising concurrency. Track cost per accepted task chain, review count, queue age, manual interventions and reverts. |

Keep a known-good binary and a verified pre-upgrade snapshot. Any duplicate effect, unsafe approval, missing accounting or unexplained overspend stops promotion. Suspend new admissions and automatic sends, separately fence active work and merges, and preserve evidence. Revert the affected change only after verifying the older binary understands outstanding records. Otherwise keep the system paused and repair forward. Never overwrite the live ledger with a stale snapshot to roll back code.

### Deferred experiments

Keep Go and Herdr. After the launch and accounting controls are measurable, compare cache lifetime, model routing and an alternative worker adapter one variable at a time on frozen tasks with the same checks. Measure cost per accepted change, lost work and quality. Leave merge batching, a dashboard rewrite and a shared scheduler migration out of the incident fixes.

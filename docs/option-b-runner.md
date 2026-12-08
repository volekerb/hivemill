# Option B runner: one session per task, a gate, a judge, a mechanical merge

The runner replaced the old chain of roles (lead, coder, reviewer, QA, judge). Each task gets one interactive Claude Code session that implements it, reviews it with `/code-review`, fixes the findings and opens the PR. A Stop hook checks the work before the session may stop. A separate judge session decides whether the PR should merge, and the mechanical merger merges it. The old pipeline is paused and kept as the rollback ([Rollback](#rollback)). Decision record: [ADR 0009](adr/0009-option-b-runner.md).

Code: the Go binary `hivemill` (`go/cmd/hivemill`, package `go/internal/hm`). It reuses `gitx` (hardened git), `guard` (public-text and scrub scans), `citools/risktier` and `kit/spend`. Prompts: `roles/hivemill/task.md` and `roles/hivemill/task-judge.md`. Settings: `roles/hivemill/task.json.in` and `roles/hivemill/task-judge.json.in`. Tests: `go test ./internal/hm/`, with the merge cases in `go/internal/hm/testdata/merge_cases.json`. Build and install: `cd go && go build -o ~/.local/bin/hivemill ./cmd/hivemill`.

## Flow

```
hivemill run T-1234
  spec gate ── refuse: a criterion names no proof
  clone factory/t-1234, .hivemill/ excluded from git
  task session (hc terminal, interactive claude, Sonnet 5.5 medium; Opus 5.5 for a risk-tier task)
     implement → affected tests → /code-review → fix → findings.json + evidence.json → PR → push and stop
  Stop hook gate ── block with reasons (at most gate_max_blocks per round), then FAIL for the owner
  runner pass (hivemill run): PR conflicts → back to the session; CI red → back to the session; CI green → judge
  judge session (fresh, read-only, same model rule) → verdict JSON → MERGE, REJECT or HOLD
     HOLD → held for the owner (an unasked change that cannot be judged safe or unsafe)
     REJECT → reasons sent to the same task session (warm), at most judge_rounds_max rounds, then FAIL
     MERGE → merge decision: tier ≤ T2, judge MERGE on this head, green and complete PR checks, main push run green,
             public text, noreply, then gh pr merge --squash --match-head-commit
  stale at merge time → clean merge of origin/main, the verdict is carried to the new head, CI re-runs
  merged → terminals closed, session costs recorded, goal check when it was the goal's last task
  main red on that merge (auto_revert=on) → revert PR, named the red-main fix task, merged on green
```

1. **Spec gate.** Every acceptance criterion names its proof. `hivemill task lint T-1234` checks this, and `hivemill run` refuses a task that fails it. `task lint`, `add` and `update` also refuse a `cmd:` or `test:` proof that runs a whole Go module (`go test ./...`, with any flags): name the packages the task touches, CI runs the full suite. `./...` passes only below an `internal`, `cmd` or `pkg` directory (`cd`, `pushd`, `go -C`), so in another layout name the path from the module root (`./parser/...`). `hivemill task lint --all` lists the todo and draft tasks that fail; `run` does not apply this rule to tasks filed before it. They also refuse a `test:` proof the gate cannot run as the project test command: a bare Go test name (`test:TestXxx`, optionally `/sub`) in a repo without a Python `tests/` dir, parenthesised text, prose (words that are not a command, a path or a test id) or a shell syntax error (`bash -n`); lower-case prose without a comma reads as a command and is not caught. The refusal names the criterion and the `cmd:` form to write; for a Go test name it is `cmd: set -o pipefail; cd go && go test ./PKG/ -run NAME -count=1 -v 2>&1 | grep -F -- "--- PASS: NAME (" => exit 0`, with `PKG` for the author to fill in; the ` (` that `go test -v` prints before the time keeps a prefix-named test (`NAMEOther`) from matching. They also refuse a `cmd:` proof (or a `test:` shell command) with a literal dollar sign: inside single quotes (`-run '^NAME$'`), a `$` in double quotes that starts no expansion (`"^NAME$"`), an escaped `\$` or a bash `$'...'` quote. Such a proof did not reach the gate shell as written (T-2328), so the refusal names the criterion and, when the dollar sign is in a `go test -run` pattern, the `grep -F` form above (other proofs get a plain `grep -F` hint); expansions (`$HOME`, `"$1"`, `$(cmd)`, `$$`) still pass, and `run` does not apply this rule to tasks filed before it. At the gate, `cmd:` proofs run with Bash `pipefail`, so a successful output filter cannot hide an upstream failure. A `cmd:` proof that ran nothing (exit 126 or 127, or a nonzero exit with bash's own `bash: -c: <line> N:` (or `bash: eval:`) message about a command string it could not parse, in any language; a script whose nested `bash -c` fails that way fails too) fails even when its error text holds the expected text; only an explicit `=> exit 126` or `=> exit 127` accepts the first two, and nothing accepts the syntax error (not even `=> exit 2`). A real runner command (`test:pnpm test`) or a Python id with a `tests/` dir still passes, the gate re-run of a one-word proof it cannot run (no `tests/` dir) gives the same message, and `run` does not apply this rule to tasks filed before it (`task lint --all` lists them). A criterion is a numbered item (`1.`, `2)`, `AC3.`). A number at the start of a line always starts one; a number inside a line starts one only when it is the next in sequence, so prose such as `(exit 3) naming` stays in its criterion. Its proof is one of:
   - `test:<unittest id or tests/ file>`, for example `test:test_option_b_runner.CriteriaTests` or `test:tests/test_x.py`, runs Python unittest. A `test:` proof that contains a space is a shell command run in the clone that passes on exit 0, for example `test:pnpm --filter web test` (see Tests under [Standalone install](#standalone-install-no-old-factory-cli)).
   - `cmd:<command> => <expected>`, where the expectation is `exit N` (or `rc=N`) for the exit code, a bare number for the whole output (a count such as `grep -c`), `empty`, or text the output must contain.
   - `flow:<flow>`: reported to the judge, not re-run.
   - `manual:<why only the owner can check>`: allowed; the report flags the task "needs owner check".
2. **Dispatch.** `hivemill run T-1234` starts that task. A plain `hivemill run` advances every active run and, when `projects` names projects, starts ready tasks from them (same order as lead-less dispatch: goal priority, task priority, id) up to `max_concurrent` working runs (working, judging; the runner's proofs and `gate_cmd` run while a run is working). Waiting runs (gated for CI, judged, merging, held for the owner) take no such slot and count against `max_waiting`: when it is reached no new run starts, and one `dispatch.paused_waiting` event is written until the count has been below the cap again. A waiting run sent back to its session (red CI, a conflict, a judge reject) resumes at once, and a judge starts as soon as CI is green, so working runs can exceed `max_concurrent`; the cap holds new runs only. The task clone is a `--shared` clone of the project checkout under `worktrees/<goal>-<task>`, with origin set to the project's GitHub remote, the public-text pre-push hook installed and workspace trust pre-registered. Before reusing a local or clone-mode remote task clone, the runner requires its fetch and push origin URLs to equal the project's current origin exactly. Missing origins, multiple URLs, and push overrides are refused before fetch. The error omits URL values; restore the intended origin before retrying. The runner does not rewrite it or discard the clone's unpublished work. This comparison checks consistency with the project checkout, not independent authorization of that checkout's configured remote. The session is named `claude-coder-t-NNNN-a7`, because the unchanged worker guard derives the one branch a pane may push to from that name. It starts in an hc terminal pinned to the local core (`hc run --bg --on <core>`: an hc wrapper may otherwise place worker-named terminals on another machine, where the factory DB is not local), with an `env -i` spawn script and never `claude -p`, and with `--session-id <uuid>`; the id is written to the `agents` row (role `task`) and to `hm_sessions` before the first request. A SessionStart hook records any later id (`/clear`, resume), so every dollar of the session maps to the task.
3. **Task session.** `roles/task.md` is its whole system prompt (no `_common.md`: the lead, inbox and director rules do not apply). The worker guard runs with `--role coder`, with the coder's deny list. It opens its PR with `factory pr create`. It pushes and stops; it never waits for the checks, because the runner watches CI. It writes two files under `.hivemill/` in the clone, which git ignores through the clone's own `.git/info/exclude`:
   - `findings.json`: the `/code-review` findings mapped to [schemas/review-findings.schema.json](schemas/review-findings.schema.json), each with a resolution. The session is the adapter that maps `/code-review` output into this schema.
   - `evidence.json`: each criterion with its proof, the command run and its exit code.
4. **Stop-hook gate** (`hivemill gate hook`). While no PR exists yet, a stop is allowed without a block and is not counted: the session is mid-work, often waiting for a background `/code-review` that wakes it again. A session that then stays idle for 15 minutes with no passing gate is nudged once, and after a second idle spell the run is FAIL `stalled`. A session is not idle while a workflow or subagent wrote its transcript in the last 15 minutes, its own transcript was written in that time, or its latest task session shows a background task, background shell, background skill (such as `/code-review`) or monitor that has not completed and is younger than the project's `gate_timeout_s`. Terminal task notifications and successful `TaskOutput` results close background jobs. Transcript reads are capped at 8 MiB; failed or oversized observations defer stall detection for at most the project gate timeout, then hold the run for inspection. The 15 idle minutes start when the session stops being busy, so after its last transcript write the nudge comes about 30 minutes later. A session stopped on a worker-guard block is resumed with a remedy (see **Guard block** below); a session that writes `.hivemill/blocked.md` fails as `blocked by policy: <first line>`. Once a PR exists, the gate runs, except while no `findings.json` is written: that stop is mid-work too (a background `/code-review` records its run when it starts) (for example a takeover of an older branch whose PR already exists) and is deferred, not counted. It runs in the clone and checks:
   - the tree is committed and the PR is open, with its head equal to the local HEAD;
   - the prcheck checks: fresh against main, noreply identity, PR body per [pr-descriptions.md](pr-descriptions.md) including the test-count drop rule, public text and scrub terms, and the affected tests (skipped for a docs-only T0 diff);
   - `findings.json` is valid, every finding has a resolution, and its `head` is the current HEAD, or HEAD adds to it only merges of the base branch whose tree is git's own conflict-free merge (a conflict resolution, any other commit, a changed `.gitattributes`, or local merge rules need a new review);
   - a `/code-review` ran in this round. The signal is Claude Code's own record of a forked skill run, `<session>/subagents/agent-*.forked-skill.json` with `"skillName": "code-review"`, for one of the task's sessions and newer than the round start. An empty findings list is valid only with that record;
   - `evidence.json` covers every criterion.
   - neither the PR body (of the open PR at the gated head) nor the session's last message admits that a `cmd:`/`test:` criterion, a proof or a required check was not run ("not run", "could not run", "failed to run", "unable to run", "wasn't run", "hasn't been run", "haven't run", "never executed", "skipped", "accepted by construction" in the same clause as the criterion or check it names; `go/internal/hm/notrun.go`). Text in backticks or fenced blocks, a `manual:` criterion (the reviewer's), behaviour in the present or future tense ("does not run twice", "are skipped for docs-only PRs"), reported or conditional speech ("admits ... was not run", "if ..."), work still to do ("not run yet"), a numbered list outside the walk that names no `cmd:`/`test:`, a criterion number the task does not have, a not-run told as over ("previously failed to run", "skipped before, now runs") or as the bug the PR fixes ("fixes a bug where ... were skipped", "before this change"), zero skip counts and denials such as `0 tests skipped`, `skipped: 0`, "no required checks were skipped" or "was not skipped", a subtest count beside a pass ("12 passed, 1 skipped"), and a "skipped" in a `<details>` evidence clause followed by a pass (`PASS`, `exit 0`, not counting a criterion's own `=> 0`) are not admissions; a phrase followed by its reason ("is skipped: guard refusal") is one. An admission fails the gate whatever else it found: the run is not nudged, judged or failed but held at once through the gate hold path (`run.held`, one question for the planner or the boss) with the reason `required check not run: <check>: "<the admitting line>"`, so the planner can fix the environment (a guard refusal, a missing tool) or the spec and retry. The rescue of an open PR holds such a PR too, and a judge never starts on a gate record with this problem. An eval run is not held: the admission is one more gate problem.

   It then re-runs every `test:` and `cmd:` proof itself, from the criteria in the DB and never from the evidence file. On a failure it blocks the stop with the list of problems. A block counts toward the cap only when its problems repeat the last block's (fixing one problem and stopping again is progress); at most 3 x `gate_max_blocks` blocked stops per round are allowed in any case. After `gate_max_blocks` counted blocks in one round it allows the stop and marks the task FAIL: status `blocked`, `waits=owner`, a `run-fail` event and a `task.failed` line. A gate that cannot decide is not counted as a failure. `gate_wait_s` is a legacy setting from the retired Python runner; the current Go runner does not read it, so changing it has no effect. A crash of the hook itself is logged to `state/hivemill/hook-errors.log` and allows the stop, so the hook never loops.

   **Guard block.** Before it defers a stop (no PR yet, or no `findings.json`), the gate reads the last 256 KiB of the session transcript; the idle watch reads the same when the session goes idle. The session stopped on a block when the last tool result is a worker-guard error. The first block of a run resumes the session once with the block text and a fix for its class (`read-before`, `public-text`, `other`). A second distinct blocked tool call in the same run fails it at once with the reason `guard block: ` and that line (at most 300 characters), so the planner can re-file the task. Each distinct block is logged as `run.guard_block`; its identity and count are persisted separately from judge rounds. Re-reading a result never consumes another retry, and a failed remedy delivery consumes none. A denial followed by any later tool result defers as before. Without a readable transcript, the gate accepts either native or legacy guard denial markers in the last assistant message and deduplicates repeated fallback text.
   **A changed task.** The gate record keeps a digest of the spec and acceptance text. Legacy records without that digest require a fresh gate pass; the runner never assigns current task text to historical evidence. When either changes while the run is gated, judging, judged or merging, the record, the judges and any approval of a hold are dropped and the run goes back to its task session with the current text, so a new gate pass reruns every proof. A `cmd:` or `test:` criterion with no passing rerun record on the judged head (a head that only adds merges of the base counts as the gated one) is marked `UNPROVEN` in the judge packet, recorded as not proven whatever the judge says, and sends the run back instead of merging; a gated run whose PR head moves that far goes back before the judge starts. An approval dropped this way alerts the owner. A run rescued with an open PR reuses matching proof results from the gate; without them it returns to the worker for a gate pass before judging. Rescue never executes acceptance proofs inside the runner pass.

5. **Before the judge.** One gh read per run per pass. A conflicting PR or a red CI (a startup failure is red) goes back to the same session (at most `ci_rounds_max` red rounds); a session whose pane has closed is relaunched by its session id. The red message names each failed job and carries the last 80 lines of its failed log (`gh run view --log-failed`; at most 10 jobs' logs, bounded in size). A red CI whose run's machine is disconnected waits, and no round is counted. A pending CI waits for the next pass.

   **CI wait.** No session watches CI. While a run is gated the runner reads its PR checks at most every `ci_poll_s`. All checks green with the required ones present (without a required list, green must still hold one poll later) starts the judge. A red check resumes the task session with the failed jobs' log tails, as above. Checks still pending after `ci_timeout_s` alert the owner once; the run stays gated and is still polled.
6. **Judge** (`roles/task-judge.md`). A fresh session that is never the author. It runs with guard role `reviewer` (no push, read-only git), and Edit and Write are denied. Its model is Sonnet 5.5, or Opus 5.5 when the task is risk-tier. Its input is `.hivemill/judge-packet-rN.md`, assembled deterministically: spec, criteria with the factory's re-run results, findings and resolutions, gate checks, CI state, risk tier, test counts before and after, a mechanical scope check, diff stat and diff. It answers three questions: does the diff do what was asked, does it do anything that was not asked, and does each proof show its criterion. It ends with one JSON block per [schemas/judge-verdict.schema.json](schemas/judge-verdict.schema.json). Its Stop hook (`hivemill judge hook`) parses the block from the last message. A missing block is refused once; a second miss counts as REJECT. The hook writes a `verdicts` row (role `task-judge`, `pass` for MERGE and `fail` for REJECT or HOLD, on the judged head).
   - **Changes.** The verdict has a `changes` list: every behaviour change in the diff (failure paths, defaults, limits, timers, shared selectors and functions included), each with a word-for-word quote of the criterion or spec requirement that asks for it, or `null`. A plausibly fine unasked change is marked `unasked_ok` with a one-line `why`, and it merges. The runner turns a MERGE with any other `null` criterion into a REJECT naming those changes (the judge's own verdict is kept as `judge_verdict`). When the diff changes a risk-tier path (guard, hooks, role settings and prompts, merge or judge code, workflows, the tier rules' `sensitive_paths`), any marked change turns the MERGE into a HOLD, whatever its `file` names. After the merge the runner posts one PR comment "Unasked changes merged", emits one `judge.unasked_ok` event per change, and the daily digest lists them. A MERGE with an empty list, or with a criterion quote that is not in the task or that quotes only a proof command, is refused once like a missing block. `HOLD` is for an unasked change that cannot be judged safe or unsafe: the run is held for the owner, as for a T3 merge.
   - **Scope check.** Before the judge starts, the packet lists the scope the task declares and flags every changed file outside it. A task declares scope with a `FILES:` line in the spec (paths, globs, directories; a clause that starts with "No" lists files out of scope and is skipped), or with a scope criterion: a `cmd:` proof `git diff --name-only … | grep -v[xE] '<allowed>' => empty` (allow-list) or `… | grep -E '<forbidden>' => empty` (deny-list). A pattern that does not compile is reported as unreadable, never guessed. A stale base is never a reason to reject: the prompt says so, and the runner refreshes mechanically.
7. **Merge.** On MERGE the run moves to `merging` and each pass reads the PR, git and GitHub once and decides with `Decide`, a pure function. The checks are the old mechanical merger's: the PR is open and not a draft, the repo is not frozen, a task-judge MERGE exists on this exact head, there is no conflict, the head contains the base, the checks are green and the required ones present, the tier is at most T2, or T3 under the hard limits below (tier rules read from the main checkout, never the PR), main is not red unless this task is the named fix task, main's push run for its head finished green, every commit is authored and committed as the configured `noreply_email`, and the public-text guard finds nothing. After the merge commit lands, its author must be `noreply_email` and its committer that address or GitHub's web-flow `noreply@github.com`; a violation writes a `noreply-violation` event and opens an owner alert (`hivemill-noreply`). Then `gh pr merge --squash --delete-branch --match-head-commit <sha>` (never `--admin` or `--auto`) runs under a merge lock, so a later push cannot slip in. An unclassifiable diff is never merged mechanically, and neither is a T3 diff when `t3_auto_merge` is `off` or the task has a `manual:` criterion: the run is **held** for the owner (state `held`, a `run.held` event, the task waits on the owner). A held run is not a failure; it takes no `max_concurrent` slot but counts against `max_waiting`; each pass reads its PR once, and a merge by the owner finishes the run as merged (a closed PR fails it). When the head is behind the base and a merge is clean, the runner merges `origin/<base>` (a merge commit, never a force-push), pushes, and carries the MERGE verdict to the new head with a `carried from …` row. CI must be green again before the merge. A conflict goes back to the session. A head that moved after the verdict is judged again. The edge cases of the old merger's tests are kept as fixtures in `go/internal/hm/testdata/merge_cases.json`. A draft PR is never merged and never fails the task: when the factory opened it for this run (its head branch is the run branch `factory/<task>` and a session of the task opened it with `hivemill pr create` since the run was dispatched, or the runner opened it for a revert) and every other check passes, the runner marks it ready (`gh pr ready`, an event `run.pr_ready`) and decides again on the next pass. Any other draft (one the factory did not open, or a gate or judge that did not pass) holds the run with an owner question that names the PR and why, and an alert (`hivemill-draft-held`).
   - **T3 hard limits** (`go/internal/hm/merguard.go`). A T3 PR with a judge MERGE merges like a T1 or T2 one unless the diff or the PR hits a limit; then the run is held, one owner question lists the limits and `alert_cmd` runs once. The limits: (a) a line leaves a `deny` or `ask` list of a settings file or template, a hook is removed or edited there, its `defaultMode` changes, or `disableAllHooks` is set or changed; (b) a guard test file is deleted, test functions or cases leave the guard tests or `ci/guard_corpus.json`, or a Go guard test file gains `t.Skip`, `t.Skipf`, `t.SkipNow` or a new `//go:build` line; (c) a workflow loses a job or a required check name, or gains `if: false` or `continue-on-error: true`; (d) an allow for `gh pr merge --admin` or `--auto` appears, a line of `roles/hooks/worker-guard*` is added or removed, or anything but tests and test data changes under `go/internal/guard/` or `go/cmd/worker-guard/`; (e) CI is red or the PR conflicts; (f) `merguard.go`, `merge.go`, the tier classification (`tierrules.go`, `assets/tier_rules.json`, `ci/tier_rules.json`, `go/internal/citools/risktier/`) or the `t3_auto_merge` default in `config.go` changes. Limit (f) also holds a PR below T3, since those files are not sensitive paths. Pending CI and an undecided mergeability only wait, and so does a required check that has not reported, unless the diff hits limit (c). Every decision writes a `merge.guarded` event with the head and the limits (empty = none), and the digest lists these merges under "T3 merged without you". Only the owner may approve such a hold (an answer that starts with `approved` or `merge it`; a planner or boss answer opens the question again), and that holds after a judge pass too. The approval covers exactly the limits the question listed at the approved head. If the PR is behind the base, the runner refreshes it as above, with no coding session, and writes a `run.refreshed` event (`data.from`, `data.head`, `data.why` = `approved held run`). The gate runs again on the new head, and the approval carries over (`run.approved` with `data.approved_head`) only if the new head merged `origin/<base>` in, its own diff is byte for byte the same and the limits are the same. Then the runner merges it, and the digest does not list it as merged without you. If the refresh conflicts, the gate fails, the own diff or the limits change, or the carry-over does not apply, the run is held again: the old answer is superseded (`ask.superseded`), the owner gets a fresh question, and the runner logs why. The fresh question then says what held the run again, and whether approving the current head merges it or does not help until that is fixed. A failed push, a failed merge that is no conflict, or a carry-over check that could not run keeps the approval for one more pass; the same failure on the next pass holds the run again. If another hand pushes to the PR after the approval, the answer is superseded and the new head is judged again, unless the new head is only a main merge of the approved one (a refresh push that landed though it reported a failure). With `t3_auto_merge` off, the tier approval names its exact head, so a refreshed run is held for the tier again.
8. **After the merge.** The terminals are closed (agents rows `exited`), each session's cost is recorded in `session.ended`, and when the task was the last open task of its goal the goal's `cmd:` checks (from the goal's success criteria, same proof format) run on the merged main. A goal without one is recorded as `goal.checked: skipped`.
9. **Revert** (`auto_revert=on`). The red-main monitor (`red_main_check`, [red-main.md](red-main.md)) records a failed push run. If its head is the merge commit of a runner PR, and no later runner merge exists in that repo, the runner opens a revert PR (`git revert`, never a direct push) as a new task. It names that task the red-main fix task, so it may merge during the freeze, and merges it on green CI. Anything else is left to the bisect task the monitor files.

## The old pipeline leaves runner tasks alone

A task with an `agents` row of role `task` or `task-judge` is "runner-managed" (`runner_managed()`). For such a task:
- reviewer, QA and judge autospawn skip it (`autospawn_block_reason`);
- coder CI resume, lead-less dispatch and the red-PR owner mail skip it;
- the tick's mechanical merger skips it (`mech_candidates`); only `hivemill` merges it;
- the tick's reap loop, idle nudges, flagless check and Claude audit skip the `task` and `task-judge` rows, because the runner owns those terminals.

None of these guards changes a config key.

## Config keys

`hivemill config` lists them, `hivemill config KEY VALUE` sets one. They live in the `hm_config` table of the factory DB, apart from the old pipeline's keys: `max_live_agents`, `max_total_claude` and `dispatch_max_per_tick` are never read. The runner also reads the factory keys `noreply_email`, `scrub_terms_file`, `required_checks`, `frozen_repos`, `public_text_repos` and `red_main_freeze`. `hivemill config` lists the first five too and sets them with the checks `factory config` applies (a `noreply_email` must end in `@users.noreply.github.com`; `scrub_terms_file` must be an absolute path to a readable file; repo lists must be `OWNER/NAME`).

| key | default | meaning |
|---|---|---|
| `max_concurrent` | `2` | working runs at one time (working, judging) |
| `max_waiting` | `20` | waiting runs (gated, judged, merging, held); reached = no new run |
| `projects` | empty | project ids a plain `hivemill run` may pick from; empty = explicit task ids only |
| `project.<id>.channel` | `edge` | `stable`: the project is run by the promoted binary (see Release channels) |
| `model` | `claude-sonnet-5-5` | task session and judge model |
| `risk_model` | `claude-opus-5-5` | model when a file the task declares in scope (`FILES:` line or scope criterion) or, for the judge, a file the diff changes matches a `sensitive_paths` entry of `ci/tier_rules.json`, or the task is T3. Words in the task text never route a task |
| `effort` | `medium` | `--effort` of every session |
| `task_workflows` | `large` | which task sessions get the owner's request to use a dynamic workflow (the Workflow tool) in their first prompt: `off`, `large` (4 or more acceptance criteria, 6 or more scope paths, or T3) or `all`. Scope paths are the `FILES:` entries or the alternatives of the allow-list regexes, whichever are more. Eval and judge sessions never get it |
| `task_workflow_agents` | `6` | the agent limit the request names. It is an instruction to the session; the enforced limit is `task_budget_usd` |
| `task_goal` | `1` | `1`: the first prompt of a claude-code task session starts with `/goal` and a condition built from the acceptance criteria, so the session keeps working until an evaluator judges them met. A `manual:` criterion noted in `evidence.json`, a written `.hivemill/blocked.md` or a reported impossible spec also ends it. A prompt over the 4,000 characters `/goal` accepts goes to `.hivemill/kickoff.md` in the clone and the prompt points to it. `0`: no prefix. Eval review-only and judge sessions never get it. Gate and judge rounds are unchanged |
| `task_goal_turns` | `60` | the turn limit the goal condition names |
| `gate_hold_blocks` | 2 | repeated Stop-gate blocks in a round before holding for corrective input; 0 or a value at least `gate_max_blocks` disables the early hold; eval and spec-defect runs keep the failure cap |
| `gate_max_blocks` | `3` | gate blocks per round before FAIL |
| `gate_wait_s` | `900` | unused by the current Go runner; retained so existing configs still parse |
| `judge_rounds_max` | `2` | judge REJECT rounds before FAIL |
| `ci_rounds_max` | `3` | red-CI rounds before FAIL |
| `local_ci_jobs` | `1` | local gate jobs at once per machine: a number, or `auto` (sized from cpus and free memory) |
| `local_ci_job_cpus` | `2` | `auto`: cpus per job |
| `local_ci_job_mem_gb` | `4` | `auto`: free memory (GB) per job |
| `local_ci_jobs_max` | `6` | `auto`: most slots per machine |
| `ci_poll_s` | `60` | a gated run's PR checks are read at most this often (and once per pass) |
| `ci_timeout_s` | `2700` | checks still pending after this: one owner alert; the run stays gated and is still polled |
| `auto_revert` | `off` | `on` turns on the mechanical revert |
| `t3_auto_merge` | `on` | a T3 PR with a judge MERGE merges unless a hard limit holds it (step 7); `off` holds every T3 PR for the owner, and so does a config read that fails |
| `pass_interval_s` | `60` | daemon: seconds between passes |
| `ci_queue_max_min` | `40` | minutes a PR's checks may wait for a runner before `ci.queue_slow`; while any PR is over it, no other PR is refreshed (see [pr-flow.md](pr-flow.md)) |
| `merge_train` | `3` | merges that may go out while main's push run is pending, when no two change the same file |
| `merge_refresh_max` | `4` | successful base refreshes per run before holding for the owner; invalid or nonpositive values use 4 |
| `stale_pr_min` | `90` | minutes without a flow state change before one `pr.stale` event |
| `resume_max` | `3` | lost sessions resumed per run before FAIL `session lost` |
| `run_max_working_min` | `180` | minutes a run may stay in `working` in one round without a passing gate. Then one resume; 30 minutes later FAIL `timed out: N minutes in working`. `0` or `off`: no limit |
| `health_max_age_s` | `300` | `hivemill health` fails when the last good pass is older |
| `alert_every_s` | `3600` | at most one dead-man alert per this many seconds |
| `backup_interval` | `off` | recurring daemon snapshot schedule (`6h`, `30m`); startup snapshots still run when off |
| `backup_keep` | `7` | snapshots kept |
| `backup_dir` | empty | snapshot dir; empty = `state/hivemill/backups` |
| `backup_target` | empty | `file:///path`, `s3://…` or `sftp://…` (see Backup) |
| `standby_from` | empty | on a standby machine: where the primary's snapshots are, for the daemon's `standby check` ([standby.md](standby.md)); empty = no check |
| `standby_check_days` | `30` | days between those checks; `0` = off |
| `upstream` | empty | `TARGET:/FACTORY_HOME` of the factory runner, over ssh (see [Filing upstream](#filing-upstream)); empty = none |
| `upstream_goal` | empty | the factory runner's goal that `upstream add` files under |
| `max_five_hour_pct` | `92` | a fresh (under 3 h old) plan 5-hour usage reading at or over this holds new runs; same file and meaning as the old pipeline (`~/.claude/usage-limits.json`) |
| `max_seven_day_pct` | `95` | the same for the 7-day usage |
| `max_day_pct` | empty | owner-only daily increase in weekly quota percentage points; [daily usage cap](daily-usage-cap.md) |
| `day_start_hour` | `8` | owner-only local hour at which the daily quota baseline rolls over |
| `mem_floor_mb` | `1024` | MemAvailable below this holds new runs |
| `usage_max_age_s` | `600` | a usage reading older than this is unknown and holds new runs |
| `usage_require_5h` | `on` | an empty 5-hour field is unknown and holds new runs; `off` accepts a plan that reports no 5-hour window |
| `task_budget_usd` | `5` | a run whose sessions cost more at API prices is stopped and marked FAIL `budget: ...`; `off` = no cap |
| `project_daily_budget_usd` | `off` | per project, sessions started today; once reached, no new run in that project and one `budget.reached` event |
| `weekly_budget_usd` | `off` | all runs, sessions started in the last 7 days; once reached, no new run and one `budget.reached` event |
| `alert_cmd` | empty | owner alerts run `sh -c "$alert_cmd" hivemill-alert TITLE TEXT` (also `HIVEMILL_ALERT_TITLE`/`_TEXT`); empty = the alert log only, plus a notification on macOS (see Health and alerts) |
| `planner_queue_min`, `planner_model`, `planner_effort`, `planner_min_gap_s`, `idle_alert_h`, `ask_alert_h` | see [hivemill-planner.md](hivemill-planner.md) | the planner, its wakes and the owner alerts |
| `herdr_spaces` | `on` | every session's `hc run` carries the Herdr app labels; `off` adds none (see [hivemill-planner.md](hivemill-planner.md#herdr-app-spaces)) |
| `machine_label.<hc machine>` | empty | the name Herdr.app shows for that machine; empty = the hc name |
| `machine_name`, `obs_port`, `otel_endpoint` | see [hivemill-observability.md](hivemill-observability.md) | the `machine` of every event, the `hivemill obs` page, the OpenTelemetry export |
| `clean_every_min` | 60 | the daemon runs `hivemill clean` this often; `0` or `off` = never (see Disk cleanup) |
| `worktree_keep_h` | 24 | a done or cancelled task keeps its worktree this long |
| `spec_defect_grace` | 72 | hours a run that failed on a spec defect keeps its PR open for the planner's in-place retry; `0` or `off` = closed after 30 minutes like any failure |
| `disk_trim_pct` | 80 | above this disk use of the home, idle Go build caches are cleaned |
| `clean_attic_after_d` | 3 | an ended task's dirty or unmerged worktree is saved to the attic after this; `off` = never |
| `clean_tmp_pressure_pct` | 80 | a temp filesystem over this loses known build/test leftovers idle for 2 hours; `off` = never (see Disk cleanup) |
| `go_cache_max_gb` | 12 | a Go build cache over this is emptied while no CI job or gate runs; `off` = no cap |
| `transcript_keep_d` | 30 | transcripts of runs that ended longer ago are gzipped |
| `proc_reap_grace_s` | 10 | an ended run's leftover processes get SIGTERM, then SIGKILL after this many seconds, at most 120 (see Processes a run leaves behind) |

The usage, memory and budget caps only hold new runs: active runs finish, except a run over `task_budget_usd`, which is stopped. The usage gate fails closed: a missing reading, a reading older than `usage_max_age_s`, an empty 7-day field or an empty 5-hour field (with `usage_require_5h=on`) holds new runs and writes one `usage.unknown` event a day per reason. The reading is `~/.claude/usage-limits.json`, which the status line writes from Claude Code's `rate_limits`. Claude Code includes `rate_limits.five_hour` only while the API reports a 5-hour window, which is why that field can be empty. The reading is refreshed only while some Claude session renders its status line, so an idle box goes stale. To avoid that deadlock, a **probe** is allowed: when the reading is stale, no run is active and its last values were under the caps, exactly one run may start (the effective `max_concurrent` is 1 until a fresh reading arrives) and a `usage.probe` event is written. If the fresh reading is over a cap, the gate closes as usual. A missing reading, or a stale one whose last values were over a cap, stays closed and alerts the owner once (owner alert feed `hivemill-usage`). The report header shows `UNKNOWN: <why>; dispatch held` while dispatch is held. On a plan whose API reports no 5-hour window, set `usage_require_5h off`: the field only appears while the API reports such a window. `hivemill report` starts with one line that shows every cap's current state, for example `usage 5h 42% / 7d 61% (caps 92%/95%), today $3.10 (cap $20.00 per project), 7d $9.80, task cap $5, mem 2.1 GB free (floor 1.0 GB)`.

The settings files set the worker context caps from [token-discipline.md](token-discipline.md), `promptCacheTtl` and `subagentPromptCacheTtl` to `5m` (Claude Code 2.1.331 accepts `5m` or `1h`), and they disable the design, product-management, productivity, cowork and caveman plugins. They load no MCP servers. Fable is refused as a model.

## Waste detector

`hivemill waste [--since 24h] [--json] [--alert]` finds spend without an outcome from the event log, the run store and the priced transcripts. It costs no LLM tokens and wakes no one. The daemon runs it every `waste_every_min` for the last `waste_window_h` hours, writes `state/hivemill/waste.json`, logs `waste.detected` for each new finding and alerts the owner. The Spend page of `hivemill obs` shows a banner and the top findings from that file. All $ figures are estimates (a session's cost is spread over the time it ran; a planner wake is priced at its session's average), and a wake or a task's spend is counted by one finding only.

| signal | what it finds |
|---|---|
| `idle_wake` | a planner wake after which only `planner.work_done` was logged (no cancel, retry, dispatch, ask or goal event) |
| `redelivery` | a planner work row delivered in 3 or more wakes |
| `ci_churn` | 2 red CI rounds on one head, or `ci_rounds_max` rounds without a merge |
| `review_churn`, `gate_churn` | 2 judge REJECTs on one head, or the same gate block twice |
| `held_waiting` | a run held longer than `waste_held_h`, and the planner wakes that named it |
| `no_outcome` | a task over `task_budget_usd` with no merge; context line: windows of `waste_window_h` that spent over `waste_window_usd` with no merged PR or closed goal |
| `main_red` | context: the time main was red and the spend meanwhile |
| `unattributed` | context: the weekly meter's rise over the window against the transcript $ (`usd_per_pct`) |

Context findings do not count in the waste total. The `cache_rewrite` signal (cache writes after idle gaps) is not computed yet: the token rows have no per-request times.

The alert goes out when the window had no outcome and waste passes `waste_alert_usd` or `waste_alert_pct`, once per kind per `alert_every_s`. Config keys: `waste_every_min` (15, 0 = off), `waste_window_h` (2), `waste_held_h` (4), `waste_window_usd` (3), `waste_alert_usd` (5), `waste_alert_pct` (40), `usd_per_pct` (16.5). The skill `roles/hivemill/skills/waste-triage/SKILL.md` has a cheap session explain the report.

## Filing upstream

A standalone runner's database has no factory backlog. Until one runner serves all projects, its planner files factory tasks on the factory runner over ssh:

```
hivemill config upstream TARGET:/path/to/factory-home   # ssh target, then FACTORY_HOME there
hivemill config upstream_goal G-001                     # a goal of the factory runner
hivemill upstream add --title T (--spec TEXT|--spec-file F) (--acceptance TEXT|--acceptance-file F) [--priority N]
hivemill upstream status T-0042
```

- `add` runs the spec gate here, files with `hivemill task add` there and prints the new task id. `status` prints that task's state, PR and run.
- The planner and the owner may call them. The planner gives the text itself or on stdin, never as a file path, and its hook refuses what the shell would expand there (`$`, `~`, `*`, `?`, `[`, a leading `=`). The factory runner refuses a filing into a goal that is not active.
- Both runners write an `upstream.filed` event. Here the remote id is in `data.upstream_task` (it is not a local task id); `data.by` names who filed it. On the factory runner `data.from` names the filing machine, and the event adds no row to `report` or `obs`.
- ssh runs in batch mode, so the key and host key must already be set up. The factory runner needs a `hivemill` that has `upstream`.
- A filing receipt must name exactly one new task under the configured goal. Ambiguous replies or a different goal are not recorded as success. If `add` fails without a clear refusal, the task may exist: check the factory runner before filing again. There is no automatic retry or exactly-once guarantee after a lost SSH response.

### Limiting the key: `upstream serve`

On the factory runner, give the filing runner's key a forced command in `authorized_keys`:

```
command="hivemill upstream serve",restrict ssh-ed25519 KEY
```

- `upstream serve` reads `SSH_ORIGINAL_COMMAND` and runs it only when it is byte for byte what `upstream add` or `upstream status` sends: `task add` with those flags alone (the spec on stdin) or `task show T-NNNN`. No shell reads the command. Anything else, an interactive login included, exits non-zero with one line on stderr.
- The forced command limits what the key can call, not what a filed task can do: the factory runner runs the `cmd:` proofs and the spec of a filing. Give the key only to a runner you trust to run code there.
- The key can file into any active goal and show any task (`upstream_goal` is the filer's own setting), and `data.from` is what the filer says it is. The spec on stdin has no size limit.
- The FACTORY_HOME in the filer's `config upstream` must be spelled exactly as the serving one: `FACTORY_HOME` of the forced command, else `~/factory`. For another home, use `command="FACTORY_HOME=/path/to/factory-home hivemill upstream serve"`.
- sshd starts the forced command with a short `PATH`, often without `~/.local/bin`. If `upstream add` is refused with exit 127, give the binary's absolute path: `command="/path/to/hivemill upstream serve"`.
- The key must be on the machine that holds the factory database: a worker that forwards to a coordinator drops `SSH_ORIGINAL_COMMAND`, and every call is refused.
- The two runners must agree on the form of the command, so update both when it changes.

## Running it

```
hivemill task lint T-1234           # spec gate
hivemill run T-1234                 # start one task (or advance it when it already runs)
hivemill run                        # one pass: advance every run, revert check, start ready tasks (config projects)
hivemill run status                 # one line per run
hivemill run status --peers         # what other runners have open (below); --json for JSON
hivemill run stop T-1234            # close its terminals, back to todo
hivemill task retry T-1234          # start a failed or stopped run again, on its branch and PR
hivemill gate T-1234                # run the gate checks now, print them
hivemill judge packet T-1234        # print what the judge reads
hivemill merge T-1234 --dry-run     # print the merge input and decision
hivemill report [--json]            # scoreboard
hivemill daemon [--take-over]       # the pass loop (systemd/launchd run it)
hivemill standby check --from HOST  # restore HOST's newest snapshot into a temp home and read it (standby.md)
hivemill health [--alert]           # dead-man check, dashboard check
hivemill drain [--status] | resume  # stop / resume new dispatch
hivemill drain|resume --project ID  # the same for one project
hivemill run --project ID           # one pass of one project
hivemill release promote            # the running edge build becomes the stable one
hivemill backup | restore <snap> [--dry-run]
hivemill planner start|stop|status|wake  # the planner session: keeps ready queues full (hivemill-planner.md)
hivemill ask add|list|answer|withdraw   # the owner queue
hivemill digest [--date D] [--send]     # morning digest
```

An answer to an owner question given from inside a Claude Code session without `FACTORY_AGENT` is recorded as `director`, and only an `owner` answer (from a plain shell) approves a release or a held merge.

Agents other than the director, the boss and the planner may only run `task lint`, `task list`, `task show`, `report` and `health` (the planner: see [hivemill-planner.md](hivemill-planner.md)), and a task session `pr create|ready` for its own task; hooks identify their session by `FACTORY_AGENT`. Each pass makes at most one gh read per active run.

### Other runners

`hivemill run status --peers [--json]` shows what the runners listed in `obs_peers` have open, so the planner can check there before asking the owner. A peer that never answered is `Factory N`, the Nth `obs_peers` entry. For each peer it prints the label, reachable or the error, the run counts, the planner state with its pending wake reasons, and the open questions, held, failed and stuck rows with their text. It only reads the peer's `/api/obs/v1/summary` and changes nothing on either side.

It needs the other runner's obs page reachable from this machine, with `obs_peers` set to its URL. Opening an obs port between machines, or a tunnel, is an owner decision. With no peer configured or reachable the command just says so.

## Standalone install (no old factory CLI)

The runner needs neither the Python `factory` CLI nor a repo checkout:

```
hivemill init --home ~/hivemill [--noreply-email EMAIL] [--scrub-terms FILE] [--obs-listen ADDR] [--no-service]
export FACTORY_HOME=~/hivemill
hivemill project add www --repo OWNER/NAME --path ~/src/www [--gate 'make test']...
hivemill goal new --project www --title '...' [--criteria-file F]
hivemill task add --goal G-001 --title '...' --spec-file spec.md --acceptance-file acc.md [--draft]
hivemill config projects www         # only now does a plain pass dispatch from it
```

Numbers from the standalone pilot: [pilot-results.md](pilot-results.md).

- `init` creates `db/factory.db` with the tables the runner reads and writes (`projects`, `goals`, `tasks`, `config`, `agents`, `verdicts`, `events`, `owner_alert_feed`, with the factory schema's columns) and the `hm_*` tables, plus `state/hivemill/*`, `worktrees` and `logs`. Every statement is `CREATE ... IF NOT EXISTS`: on a factory home it changes nothing, and it never sets `user_version`. Run it again at any time.
- The role prompts, settings templates, the launchd plists and the obs unit are built into the binary (`go/internal/hm/assets`, a copy of `roles/hivemill/*`, `launchd/hivemill.*.plist.in` and `systemd/hivemill-obs.service`). A home that has its own `roles/hivemill/<file>` (a repo checkout) uses that file. After changing one of the repo files, run `cd go && go generate ./internal/hm`; `TestAssetsMatchTheRepo` fails until the copy matches.
- `task add` runs the spec gate and refuses criteria that fail it, printing why. `--draft` stores the task as status `draft` instead: it is never dispatched, and its criteria may still fail. `task update` re-runs the spec gate whenever it changes the criteria or the status of a task that can be dispatched, so promoting a draft (`--status todo`) needs passing criteria. `task cancel` and `task update --status` refuse a task with an active run (`hivemill run stop` first).
- `task retry` also restarts a run that `run stop` ended while the task is `todo`; that does not count against `retry_max`. A cancelled task, an eval run, a run that was held for the owner and a PR that was closed or merged stay refused.
- `project gate ID --gate CMD [--gate CMD]...` replaces the gate command of an existing project (joined with `&&`, as `project add` does) and logs `project.gate_changed` with the old and new value. It cannot remove a gate. It is owner-reserved: the owner runs it from a plain shell, a boss only with `--owner-words` that name the gate and the project. The next local CI uses the new command, also on a head that already has a result, except a head that local CI already holds (two timeouts, exit 75 or 76), which still needs recovery. It does not test main again: a recorded red main and its freeze stay, as `redmain fix` handles them. A `ci_gate none` project with its own `pr_gate_cmd` keeps running that on PR heads.
- `goal new` files the goal as `active` (the old CLI starts at `proposed`); `goal close` refuses a goal with open tasks unless `--force`.
- Sessions (`FACTORY_AGENT`) may only run `task lint|list|show`, `report` and `health`: a session never changes a task row, because the gate re-runs the proofs stored there. A task session also runs `hivemill pr create --title 'T-1234: ...' --body -` (body on stdin) and `hivemill pr ready`: like `factory pr`, the repo and base come from the task's project and the head from the session's own branch (`factory/<task>`), never from arguments, `GH_REPO` or `GH_HOST` (a re-filed task's head is the branch it continues, and `pr create` edits the PR already open there); in a `public_text_repos` repo the title, body and branch must pass the public-text check. Raw `gh pr create` stays denied.
- `init` also writes an empty `ci/scrub_allowlist.txt` (no hit allowlisted) when the home has none; the guard, the pre-push hook and the gate's public-text check read it from there. It sets `noreply_email` from `git config --global user.email` when that is a noreply address and nothing else set it. The gate and the merge check owner terms (and home paths, emails, private addresses and hosts) only for a repo in `public_text_repos` (case-insensitive `OWNER/NAME`); every other repo gets the secret checks (tokens, keys) alone, so list each public repo there. `scrub_terms_file` has no default: until `hivemill config scrub_terms_file /abs/path` names the owner terms, the public-text check of a `public_text_repos` repo fails (it never passes without terms). Nothing reads `~/.config/factory`.
- **Worker guard.** The settings run `sh <home>/roles/hooks/worker-guard --role R` on every tool call. A repo checkout has that shim and renders exactly as before. For a home without it, the hook is `hivemill guard --home <home> --role R` (wrapped so that any exit but 0 or 2, a missing binary included, blocks): the Go worker guard in-process (`guard.HookMain`, the same code as `go/cmd/worker-guard`), with the home added to the guard's live homes, so its `run/`, `roles/hooks`, `bin/`, `go/` and DB stay protected even when `~/.config/factory/live_home` names another home. No rule is relaxed. The two decisions the Go guard hands to the Python hook (an archive member list, a DB value the export lacks) block, since a standalone home has no Python hook.
- **Guard export.** The guard decides a coder's push pin, own goal, test sandbox and public-text config from `run/guard-export.json` and blocks when it is missing or older than 15 minutes. In every home, factory checkout or standalone, the daemon writes it at start and every minute, and every runner pass and session start writes it too. A run that continues an older task's branch has `FACTORY_PUSH_TASK=t-N` in its session environment, which only the runner sets: the push pin then allows `HEAD:factory/t-N` in place of the session's own branch. `hivemill guard export` (owner, director or boss) writes it on demand. If the daemon stops for 15 minutes, sessions are blocked until it runs again.
- **Workspace trust.** Sessions run in `<home>/worktrees/...` with `--add-dir <home>`; a folder Claude Code does not trust shows the "trust this folder?" prompt and the session would wait there. Claude Code has no documented command or flag that grants trust, so `init` only reads `~/.claude.json` and prints, for an untrusted home or worktree root, what the owner runs once: `cd <home> && claude`, accept, quit (and the same in `<home>/worktrees`). While a session starts, the runner reads its screen (`hc read`); at the trust prompt it closes the terminal and fails the start with that instruction instead of waiting 90 s. Nothing in hivemill answers the prompt.
- **Pre-push hook.** Each task clone gets `hivemill check public-text --home <home>`, the Go pre-push public-text check, the same as `ci-pre-push-public-text` (same arguments, stdin and exit codes).
- **Tests.** The gate's tests check runs the project's gate command (`project add --gate CMD`, with `gate_timeout_s`) in the clone when it has one; else, in a repo with `ci/affected.py`, `hivemill affected --base origin/<base> --quick --run` (the Go port of `ci/affected.py`); else it is n/a. A `test:` proof that contains a space is a shell command run in the clone and passes on exit 0, so a non-Python project names its own command: `test:pnpm --filter web test`, `test:go test ./internal/x`. Without a space it is Python unittest as before (`test:tests/test_x.py`, `test:tests.test_x.T.test_y`). `cmd:<command> => <expect>` works for any project (`=> exit 0`, `=> empty`, a count, or text the output contains).
- **Tier rules.** The gate's tier and the merge decision use, first found: the project's rules file (`hivemill project profile ID --tier-rules /abs/file`), the home's `ci/tier_rules.json`, the built-in copy of the repo's `ci/tier_rules.json`. `hivemill project profile ID --sensitive GLOB...` replaces `sensitive_paths` for that project (`--clear` drops both). A file that exists but does not load leaves the tier undecided (the owner merges), never a silent fallback. The session model (`Risk`) still reads the home's file only.
- `hivemill config model|risk_model` refuses anything but a `claude-*` id, and every Fable model.

## Release tasks

A task of kind `release` has no coding session: the runner itself cuts the build.

```
hivemill project profile ID --release-cmd '~/path/to/release.sh'
hivemill task add --kind release --project ID     # [--goal G] [--title T] [--priority N] [--depends T-1,G-002] [--draft]
```

- **Where it runs.** A pass (or `hivemill run T-1234`) starts a detached job: `git fetch origin`, a fresh detached worktree of `origin/<base>` at `<home>/worktrees/release-<task>` (removed afterwards), then `release_cmd` with `--dry-run`, then without it, 2 h each. It runs without a shell (`~/` and variables are expanded, no operators). One release per project at a time. It takes no session slot, and the run caps and usage floors do not hold it; drain mode does.
- **Worktree recovery.** An existing release-worktree path is preserved and blocks a new attempt. Cleanup removes only the directory identified after this attempt created it, through Git; a failed Git removal never falls back to recursive deletion. A dead job’s checkout remains available for inspection.
- **Contract of `release_cmd`.** It prints a one-line JSON summary with `ok` and `build` (an exact decimal integer or digit string; fractions and exponent notation are refused), and exits 0 with `ok` true only once App Store Connect has processed the build. The runner stores that summary, with `"state":"VALID"`, on the task (`hivemill task show`), and the task is `done`.
- **Filing and manual closure.** Creating the recurring release goal, task, and release record is transactional; a refused task leaves no empty goal. Manually marking a release done records `closed manually`, not a verified upload. Cancelling it records a terminal cancellation event.
- **Planning and retries.** Release tasks do not fill the coding queue target. The CLI-created `Releases` goal (intent `release builds`) is a recurring bucket while it contains only release tasks; it does not request coding work or goal closure after an upload. Mixed goals keep normal planning. `task retry` and `task requeue` refuse release tasks with recovery guidance: first check for an existing upload, then explicitly set the task to `todo` only when another attempt is safe.
- **Goal proofs.** When this release finishes the last open task, the goal’s `cmd:` checks run in a separate clean checkout of the fetched base. The release summary records `goal_check`, and `goal.checked` wakes the planner. A failed goal proof does not undo the uploaded build or repeat the release; it requires follow-up. The shared project checkout is unchanged.
- **Never an App Store submit.** A `release_cmd` that names submit does not run until the owner has answered one of the task's questions with `release build N` (an answer to any other question never counts); for real it needs the answer for the dry run's build number, and the real run gets `HIVEMILL_RELEASE_BUILD=N` so that it cuts no other build (a summary with another number fails the release). A release config (`--config`, else `.hivemill/ios-release.json`) with `submitExternal` other than false stops after the dry run until the same answer; a config that cannot be read, or a missing `--config` file, is refused. Inherited `HIVEMILL_RELEASE_BUILD` and `HIVEMILL_NO_SUBMIT` values are discarded. Every dry run and every real run without such an approval gets `HIVEMILL_NO_SUBMIT=1`, so `release.sh` skips external groups even when a wrapper script names a config the runner cannot see; a `release_cmd` that does not use `release.sh` has to honour it itself.
- **Failure.** The owner gets a question with the exit code and the last 40 log lines, the planner a `release.failed` work item, and the task is `blocked`. Nothing retries it: `hivemill task update T-1234 --status todo` runs it again. A job that died is failed the same way, once the processes its `release_cmd` started are gone; check for an uploaded build first. Age alone never expires the recorded process group. Unreadable identity metadata or a reused live process group keeps the task held for operator recovery.
- **Process lifetime.** On Linux and macOS, the job observes command exit without reaping its leader, stops the owned process group, then reaps the leader. This prevents a recycled leader PID from naming a different group during normal cleanup. Custom release commands must keep build/upload helpers in that group; independently detached sessions are not contained by this mechanism. Unknown or surviving groups remain held and produce one open recovery question, withdrawn when the group is known gone.
- **Stop.** `hivemill run stop T-1234` records a cancellation request. A queued job refuses execution; a live job cancels its own command process group. The task stays live until the outcome is recorded. Remaining process groups keep the project slot and worktree held; check for an uploaded build and resolve surviving processes before retrying. This request does not signal a PID loaded from an old record.
- **Log.** `<home>/state/hivemill/release/<task>/release.log`, with private keys, JWTs and the credential values (`HIVEMILL_REDACT_VALUES`, `ASC_*`) redacted. Complete output lines are redacted and written while the command runs. Each retained output tail is capped at 1 MiB. A line over 64 KiB stops the command without publishing the partial line; an unterminated final line is omitted from the log because it may contain a partial credential. JSON summaries are still parsed from the retained stdout tail. A log write failure stops the command and requires checking the upload outcome before retrying.

## Running unattended

The runner needs no open client. The owner's laptop can be closed, and the runner survives a reboot.

### Supervision

`hivemill daemon` runs the pass loop in-process: one pass every `pass_interval_s` (60), a heartbeat after each good pass, and a scheduled backup when one is due. Only one daemon runs per factory home (`state/hivemill/locks/daemon.lock` on one machine, the heartbeat file `state/hivemill/daemon.lock` across machines: [standby.md](standby.md#the-daemon-lock)), and each pass also takes `pass.lock`, so a manual `hivemill run` never overlaps it. On SIGTERM it finishes the current pass and exits.

- **Linux:** the user unit `systemd/hivemill.service` (`Type=notify`, `WatchdogSec=900`, `Restart=always`). The daemon sends `READY=1` at start and `WATCHDOG=1` after every pass, so a hung pass is restarted. Install it with `install -m 644 systemd/hivemill.service ~/.config/systemd/user/ && systemctl --user daemon-reload && systemctl --user enable --now hivemill.service`. User lingering must be on (`loginctl enable-linger`).
- **macOS:** the LaunchAgent `hivemill.daemon` (`RunAtLoad`, `KeepAlive`), from `launchd/hivemill.daemon.plist.in`, and the LaunchAgent `hivemill.health` (`hivemill health --alert` every 5 minutes, `StartInterval` 300, log `<home>/logs/hivemill.health.log`), from `launchd/hivemill.health.plist.in`: `hivemill launchd health --out ~/Library/LaunchAgents/hivemill.health.plist`, then `launchctl bootstrap` it the same way. `hivemill launchd daemon [--home DIR] [--out FILE]` renders it with `FACTORY_HOME`, a PATH that has `~/.local/bin` (claude, hc, hivemill), `/opt/homebrew/bin` (gh) and the system dirs, and the log at `<home>/logs/hivemill.daemon.log`. Install it with `hivemill launchd daemon --out ~/Library/LaunchAgents/hivemill.daemon.plist && launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/hivemill.daemon.plist`.
- **Dashboard.** `hivemill obs` runs next to the daemon by default: the user unit `hivemill-obs.service` (`After=hivemill.service`, `Restart=always`) on Linux, the LaunchAgent `hivemill.obs` (`RunAtLoad`, `KeepAlive`, log `<home>/logs/hivemill.obs.log`) on macOS, rendered by `hivemill launchd obs`. `hivemill-install` installs and starts it. `hivemill init` does too, when this user already has a daemon unit or LaunchAgent for the same home; it takes the daemon's `FACTORY_HOME` and `PATH`, never overwrites an existing obs unit, and leaves an existing one as it is unless `--obs-listen` asks for a restart (`--no-service` touches no service). It listens on loopback; `hivemill init --obs-listen ADDR` (or `hivemill-install --obs-listen ADDR`, or its question on a terminal) stores a LAN address in `obs_listen`, prints the warning and restarts obs.
- **Sessions** are hc terminals started with `--no-parent` and pinned to the local hc core, which keeps running after logout. Nothing in a session depends on the client that started it, whether an ssh session or the Herdr app.

### Reconcile and resume

Every pass compares each active run with what is really there, repairs it, and writes a `run.reconciled` event:
- **Lost session.** The task or judge terminal is gone (reboot, OOM, crash). It is relaunched in a new hc terminal with `claude --resume <session id>`, with the same settings and model, at most `resume_max` (3) times. After that the run is FAIL `session lost`.
- **Missing clone.** It is recreated from the pushed branch.
- **PR merged or closed by hand.** The run is finished or failed.

Every side effect checks before it acts, so a pass that crashed half way can safely run again:
- a session whose terminal already runs is adopted, not started twice;
- the PR is found by branch before one is opened;
- a refresh happens only when the head is behind;
- a merged PR is `done`, never merged again;
- the revert task is looked up by title before one is filed.

`TestStepsAreIdempotent` and `TestReconcileResumesALostSessionThenFails` run these steps twice.

**Working time limit.** A session that waits in a loop costs almost nothing, so the budget never stops it. Each round (dispatch, or a resume for red CI or a judge REJECT) may stay in `working` for `run_max_working_min` minutes. The runner writes `run.long_working` at 50% and 100% of the limit. At the limit it sends the session one message ("You have worked N minutes without a passing gate. Stop any wait loop, finish or report what blocks you."). A run still in `working` 30 minutes later is FAIL `timed out: N minutes in working`.

**Re-filed tasks keep their branch and PR.** A failed task is normally retried in place (`task retry`), which keeps its PR, or reopens one the runner closed. `--refile-of` is refused while the old task's PR is open, so a re-file continues after that PR was closed by `task cancel` or by the pass. A task added with `task add --refile-of T-x` (or with `(re-file of T-x` in its title) starts on the branch of T-x, pushes there and records its PR URL, so no second PR is opened; the runner updates the title to the new task id and description and notes the continuation in the PR body. Both changes pass the public-text check for configured public repositories. It takes a branch of its own when the old PR is merged or another run still works on the branch, and the start waits while GitHub cannot say; a task whose own branch a re-file's run is working on does not start. A PR somebody else closed stays closed. Automatic reopening requires a recorded GitHub close-event ID that is still the latest close/reopen transition. The runner records that ID only after observing exactly one new closure; intervening cycles or unreadable event data defer recovery. Old timestamp-only records do not authorize reopening. These observations are not an atomic GitHub mutation precondition.

**Dead PRs are closed.** `task cancel` closes the task's open PR at once, and the close counts as the runner's own. Every pass closes the open PR of a cancelled task, and of a run that failed 30 minutes ago with no re-file to take it over, with a comment naming the reason. A run that failed on a gate-classified spec defect keeps its PR for `spec_defect_grace` hours (default 72; `0` or `off` = the usual 30 minutes), so the planner can repair the proof and retry the task on the same PR; the planner wake lists those tasks as `spec_defect=T-1,...`. An open ask on a task (`hivemill ask list`) keeps its PR from the failed-run sweep (a re-file sharing that PR included), so a deliberate hold such as a draft PR stays open; once the task's asks are answered or withdrawn, the grace (30 minutes, or `spec_defect_grace`) counts from when the last one closed (or from the run's end, whichever is later), and the sweep logs `T-N: kept its PR: open ask #N on T-N holds it from the failed-run sweep` each pass it keeps one. When a re-file merges from another PR, the superseded one is closed with `superseded by #N`. The branch is always kept. A PR held for the owner (only their cancel closes it), one another run works on, a failed auto-revert's, a fork's PR, and another PR on the branch of a task whose recorded PR of that branch a person closed (any close the runner did not record counts as theirs) are left alone; a held run whose PR closes this way ends as cancelled; a pass makes gh calls for 10 PRs at most, and a failed one waits 30 minutes.

**Dead dependencies.** A todo task whose `depends_on` names a cancelled or failed task can never start. It is a planner level reason, `dead_dep:<task>=<dependency>(cancelled|failed)` (see [hivemill-planner.md](hivemill-planner.md)).

### Health and alerts

Under its first line, `hivemill health` prints one `local CI:` line for each [local CI](local-gate.md) job that is queued or running: task, machine, state, age and, for a queued job, why the last scheduling look did not start it (`slots full on <machine>: <n>/<limit> running (<task ids>)`, `machine down: <error>`, `main job busy for <project>` or `start failed: <error>`; `gate timed out, re-queued` or `not looked at yet` until a look has said more). A failed start is listed only while its record waits to be read: once the run or the main CI look has read the error, the job is gone and the error is in the run's hold or the owner alert. A job whose state could not be read holds its slot and shows as `unknown (counted as running)`. The lines come from the job records as of the last scheduling look, so `health` asks no other machine; they do not change its exit code.

`hivemill health` exits 0 when the last good pass is less than `health_max_age_s` (300) old and `hivemill obs` answers a TCP connect on `obs_listen`:`obs_port` (a wildcard address is dialled on loopback), and 1 otherwise. When obs does not answer, it prints `problem: hivemill obs does not answer on ...`, and `--alert` opens the feed row `hivemill-obs-down` and raises the owner alert, at most once per `alert_every_s`; the first check that gets an answer closes the row. It also prints the starvation and owner-queue checks, and `--alert` raises them ([hivemill-planner.md](hivemill-planner.md#alerts-hivemill-health---alert)). The timer `systemd/hivemill-health.timer` (with `hivemill-health.service`) on Linux, or the LaunchAgent `hivemill.health` on macOS, runs `hivemill health --alert` every 5 minutes. When the heartbeat check fails, it opens one row in the factory's owner alert feed (`factory alerts`; sent to the phone only when `owner_alert_send=1`) and raises one owner alert: a line in `<home>/logs/alerts.log`, then `alert_cmd` when it is set, else a macOS notification (`osascript`, the text passed as arguments) on macOS and nothing more elsewhere. Both happen at most once per `alert_every_s` (3600). Every other owner alert that opens a feed row (`hivemill-idle`, `hivemill-asks`, `hivemill-planner`, `hivemill-digest`, `hivemill-standby`, and `hivemill-blocked`, which each runner pass raises, not `health`) goes out the same way. To keep the old message to the planner session on a factory checkout: `hivemill config alert_cmd 'factory msg --kind alert claude-boss "$1" "$2"'`.

### Backup

- **Built in, no extra binary.** `hivemill backup` writes a consistent snapshot with SQLite `VACUUM INTO` to `backup_dir` (default `state/hivemill/backups`), keeping `backup_keep` (7). The daemon takes one before its first pass unless a valid snapshot from the last five minutes exists, even when `backup_interval` is off. A startup backup failure logs and alerts the owner but allows the daemon to start. Recurring snapshots run every `backup_interval` (a Go duration such as `6h`; default off). For offline recovery of a damaged saved run, see [run repair](run-repair.md).
- **Restore.** `hivemill restore <snapshot> --dry-run` runs `integrity_check` and counts the rows. Without `--dry-run`, it keeps the current DB as `<db>.pre-restore-<ts>` and refuses while a daemon runs. Stop the daemon and the factory tick first.
- **Off-machine copies (`backup_target`).**
  - `file:///path` (a mounted disk or NAS share) gets a copy of each snapshot, with the same retention.
  - `s3://…` (AWS, MinIO, B2, R2) and `sftp://…` use Litestream for continuous replication when it is on PATH. Fill in `systemd/litestream.yml.in` as `~/.config/hivemill/litestream.yml`, with credentials in the environment, never in the repo, and enable `systemd/hivemill-litestream.service`. Without Litestream, those targets get no upload: snapshots stay local, and `hivemill backup` says so.
  - Litestream is never required.
- **Warm standby.** A second machine that can take over from these snapshots: [standby.md](standby.md).
- **Hosted (Postgres).** Backups are the database's job (managed point-in-time recovery). Nothing is built for it.

### Disk cleanup

`hivemill clean` frees disk space without an agent. The daemon runs it every `clean_every_min` (60) beside the pass loop, and `hivemill clean --dry-run` lists what it would remove, what it keeps and why, and the MB. Every check fails closed.

- **Worktrees.** `<home>/worktrees/<goal>-<task>` is removed only when all of these hold: the task has been done or cancelled for `worktree_keep_h` (24); no run of it is active; no process on this machine, or on a session machine that shares the home, has its cwd inside; `git status --porcelain` is empty; and HEAD is merged, part of a closed PR, or on origin. A clone also stays when it holds a stash or another branch with commits that are neither in that PR nor on origin (origin is asked; old remote-tracking refs do not count). A clone is deleted; a linked worktree goes through `git worktree remove`. Then `git worktree prune` runs, and the local branch in the project repo is deleted when its PR is merged. A kept worktree writes `clean.kept` with the reason, once per new reason.
- **Attic.** When the run of a done, cancelled or failed task ended more than `clean_attic_after_d` (3) days ago, a dirty or unmerged worktree is saved and then removed; a process with its cwd inside still keeps it. `<home>/state/hivemill/attic/<task>.patch` holds `git diff HEAD` with the untracked files, and `<task>.bundle` the local commits not on `origin/<base>` (of a clone also its other branches and stashes). `<task>.staged.patch` holds the index when it has content that the files no longer have. Restore with `git fetch <task>.bundle <branch>` and `git apply <task>.patch`. A worktree with a changed submodule is kept. Ignored files are not saved. Entries older than 60 days are deleted.
- **Go build caches.** `go clean -cache` runs for each of this user's build caches that is over `go_cache_max_gb` (12) while no CI job, gate or proof rerun runs on that machine, and, while the disk of the home is above `disk_trim_pct` (80), for each one not used for 7 days. The module cache is never touched.
- **Temp leftovers.** This user's `wg-bin-*`, `ci-tool-test-*`, `docker-prune-bin-*`, `zz-test-factory-*`, `lg-*`, `go-build*`, and `hm-*` entries of the temp directories (`$TMPDIR`, `/tmp`, `/var/tmp`, and `/private/tmp` on macOS) with nothing written for 3 hours, and entries of `~/.cache/hivemill` and `~/.cache/factory-gate` with nothing written for 7 days. An entry stays while a process has its cwd, its executable or an open file inside.
- **Temp pressure.** When the filesystem of a temp directory is over `clean_tmp_pressure_pct` (80), only the known build/test filename patterns listed above become eligible after 2 idle hours. Git repositories and worktrees are preserved. Unrelated files remain, even under pressure; age and lack of an open process do not prove that work is disposable. Names that start with `claude-`, `factorytest-cache-`, `systemd-`, `tmux-`, `ssh-`, `.X`, `.ICE`, `keyring` or `pulse-` stay, as does whatever a process uses. If the process cwds cannot be read, nothing goes and the report says so. Only `/tmp` and `/var/tmp` (`/private/...` on macOS) themselves use this shorter threshold: any other `$TMPDIR`, also one below them, only loses the known leftovers.
- **macOS.** Xcode DerivedData whose `WorkspacePath` is in a task worktree that no longer exists; simulator devices whose name holds the id of an ended task whose worktree is gone (a booted one stays), then `xcrun simctl delete unavailable`. Entries of `~/.maestro/tests`, `screenshots` and `recordings` with nothing written for 7 days.
- **Transcripts.** The `.jsonl` transcripts of a run that ended more than `transcript_keep_d` (30) days ago are gzipped in place (`.jsonl.gz`, same mode and mtime). Reports, `hivemill obs` and the task trace price both forms. No content is lost: a plain file is removed only once an archive holds the same bytes. The older web dashboard and the token index read plain `.jsonl` only.

Each real clean that finishes writes `clean.done` with the MB freed and the count per category, and `hivemill clean` exits non-zero when a removal failed. Every other session machine is cleaned too: the coordinator runs `hivemill local clean <spec>` there over the machine's runner command, with what it needs from the factory DB in the spec (only the tasks that ran there, the newest ones), so the machine never opens it. A machine that cannot be reached is listed as `not cleaned`. Linked worktrees live in the shared home and are cleaned from here; a clone-mode machine saves its attic under its own `hivemill/state/hivemill/attic`. `clean.done` (`disks`) and the dry run also give the disk use of this machine and of each session machine. `hivemill health` warns when the last clean saw a disk above 85% and names its three largest categories. The clean report and `hivemill health` also give the use of each temp filesystem (health measures this machine itself and takes the others from the last clean), and health warns above 90%.

### Processes a run leaves behind

A test server or background job started during a run must not outlive it: it can hold a port that the next run needs, and a task session may not kill processes it does not own. The runner cleans up after its own runs (`reap.go`), on linux and macOS, without cgroups.

- **Marker.** Every process the runner starts for a run (the task session, gate and proof commands, local CI jobs) carries `HIVEMILL_RUN=<task>/<round>` in its environment, and its children inherit it. Where the runner execs the process itself, it gets its own process group, and the group is appended to `<home>/state/hivemill/procs/<task>.groups` as `<pgid> <leader start time> <task>/<round>`. A command started with that environment also records its group there (`HIVEMILL_RUN_GROUPS` names the file), so a gate hook process records its proofs too.
- **When.** When a run ends as merged, failed or cancelled, the runner sends SIGTERM to the run's processes, waits `proc_reap_grace_s` (10), then sends SIGKILL to those still alive, and removes the groups file. The reap first renames the file to `<task>.groups.<n>.reaping`, so a group recorded while it runs lands in a new file that the next pass reaps; a line written to the taken file after it was read is put back too. In the daemon the grace runs in the background, so a process that ignores SIGTERM never holds up a pass; a command run by hand waits it out. A held run keeps its processes: held is not final, and the owner may send the run back to work. They are reaped when the run reaches a final state, or when a new attempt of the task starts. A new attempt starts again at round 1 in the same worktree, so Start reaps every round of the old attempt (`why` new attempt) right after it takes the task lock, before it checks out the branch or clears the old review files. It waits for the grace, in the daemon too, and up to 30 seconds for a reap of the task already in flight; a reap that is not over (still busy, or the process table could not be read) refuses the start, and the next pass tries again. One process at a time reaps a task (the lock `procs/<task>.lock`); another process that finds it taken leaves the task to the next pass. During the grace the reap SIGTERMs a new marked process only when it is in a recorded group: one that matches by cwd alone may belong to a new attempt of the task in the same worktree. When the process table cannot be read (at the start, or on the last check of the grace), the reap keeps the groups file, and the next pass tries again. A local CI job is marked only while its run is active or held, and never inherits a marker. A run failed only to wait for the owner's merge counts as held. A run failed from inside its own gate hook can end with the hook when its session closes; the next pass reaps it then (`why` ended). The daemon also reaps at start (leftovers of a crash or an older binary) and in every pass (a run that ended by a path that did not reap it), for each groups file whose run is no longer active or held.
- **What.** A process is a target when it is in a recorded group, or when its cwd is inside the run's worktree (read from `/proc` on linux, `lsof` on macOS), which catches a server that called `setsid`. The cwd scan is skipped for a run whose session ran on another machine, and for a groups file whose run row is gone (its worktree is unknown; only its recorded groups are reaped). A process matches only on the exact `HIVEMILL_RUN` value (parsed, no prefix match): a process in a recorded group must carry the marker that group was recorded with, and a process found by cwd a marker of the run's task with a round up to the run's: a task session resumed for round 2 keeps the round-1 marker it was started with, so what it starts later is still taken. Judge sessions carry the run's marker too. The reap of T-23 round 1 never touches T-230 or T-23 round 2; a group a later round recorded is put back for that round's own reap, and a line of another task is dropped. A recorded group whose leader is alive with another start time is a reused id and is skipped. Right before each signal, the runner reads the target's start time (`/proc/<pid>/stat` starttime on linux, `ps -o lstart=` on macOS) and marker again; a target whose start time or marker changed, or cannot be read, is skipped (fail closed). A foreign process with the same name, cwd or a reused group id is left alone, and so are the owner's own sessions, which carry no marker. The runner itself, its ancestors and its own process group are never signalled.
- **Cost.** A run that recorded no group and has no worktree on this machine costs one glob and is not scanned. A run with a worktree here is scanned even without a groups file (a session relaunched without one). Otherwise a reap reads the process table once (and the cwd of each process when it scans a worktree), and waits out the grace only when it found a marked process.
- **Event.** Each reap that finds a process, or skips a target, logs one `run.reaped` event with `pids`, `matched` (pid to `group` or `cwd`), `why` (merged, failed, cancelled, ended, daemon start), `grace_s`, the pids that needed SIGKILL in `killed`, signal failures in `errors`, and the targets left alone in `skipped`, each with why (start time changed, marker changed or unreadable, group id reused, another task's line).

### Drain and upgrade

`hivemill drain` stops new dispatch while active runs finish. `hivemill drain --status` lists what still runs, and `hivemill resume` lifts drain. The report header shows `DRAIN on` while it is active.

`hivemill drain --project ID` holds new runs of one project only: its active runs finish and the other projects go on. `hivemill resume --project ID` lifts it. The two drains are independent: a plain `resume` leaves a drained project drained.

To upgrade:
1. `hivemill drain`, and wait until `--status` shows no active run, or leave runs active, since reconcile resumes them.
2. `hivemill backup`.
3. `git pull` in the factory home.
4. `cd go && go build -o ~/.local/bin/hivemill ./cmd/hivemill`.
5. `systemctl --user restart hivemill.service`.
6. `hivemill init` (it adds the dashboard service where it is missing), then restart the dashboard: `systemctl --user restart hivemill-obs.service`, or on macOS `launchctl kickstart -k gui/$(id -u)/hivemill.obs`.
7. `hivemill resume`.

### Unreadable saved runs

A malformed or null JSON record in `hm_runs` makes run reads fail with the task
identifier, without printing its payload. The scheduler and direct starts refuse
new work instead of treating the missing record as free capacity. Capacity and
usage-probe decisions also refuse when run state cannot be read.

This does not repair the database. Keep dispatch paused, preserve a database
backup, and reconcile the affected record against verified history and PR state
before resuming. Do not delete the record to make the error disappear: it can
hold unfinished work and accounting evidence. SQLite integrity checks can pass
while a stored JSON payload is invalid.

### Release channels

One runner serves every project, so a bad new build must not stall all of them. A project is on the `edge` channel (default: the installed binary) or on `stable` (`hivemill config project.<id>.channel stable`).

`hivemill release promote` copies the binary the daemon runs to `~/.local/lib/hivemill/stable/hivemill`. It refuses until that build has run 24 h with no failed pass and no auto-revert. A failed pass (an error from the pass, a run step, the revert check or a start that was not a refusal), a pass that never ended, a gap in the passes longer than `health_max_age_s`, an auto-revert or another build starts the 24 h again. A pass skipped because another one ran earns no time. An auto-revert of a stable-channel project does not count against edge.

For a stable-channel project:
- the daemon's pass skips it and starts `<stable> run --project ID` as a subprocess beside its own work; a failure there does not fail the edge pass, and the third in a row triggers an owner alert, with failed delivery retried on subsequent failures. A pass is limited to the project's `gate_timeout_s` for each of the `max_concurrent` run slots, plus 30 minutes;
- its local task and judge sessions get settings and a `PATH` that call the stable binary;
- `run --project ID`, the `run`, `gate`, `judge`, `merge` and `eval` calls for its tasks, and its session hooks, are handed to the stable binary. A hook whose stable binary crashes lets the session stop.

The stable executable requires an explicit `run --project ID`; it refuses an
unscoped pass or daemon start. The edge coordinator owns shared guard-export
refresh, CI/release orphan recovery, token warnings and global blocker alerts.
Project passes poll and advance their own runs and dispatch only their own
coding and release tasks. Session starts still publish their required guard
state. On shutdown the daemon waits for outstanding bounded stable passes before
releasing its ownership lock.

Until a binary is promoted, edge runs the project; so it does when the file at the stable path is not the one `release promote` wrote. Sessions already running keep the stable binary in their hooks after the project goes back to edge, until they are relaunched. Each channel dispatches its own projects, so a free run slot goes to whichever pass reaches it first, not by priority across channels. The factory DB is shared, so a schema change must stay readable by the stable binary.

### Deployment profiles

| profile | supervision | backup | what keeps it awake |
|---|---|---|---|
| laptop | launchd agent (`KeepAlive`) or a terminal running `hivemill daemon` | built-in snapshots (`backup_interval`, `backup_target` file:// to an external disk) | the laptop itself; runs pause while it sleeps and resume on wake (reconcile) |
| homelab | systemd user unit with lingering, health timer | snapshots to a NAS share (`file://`) or Litestream to MinIO/sftp | an always-on box; no client needed |
| company | systemd (or the company's service manager) on a server | Stage 2: the managed Postgres's PITR | the server; Stage 2 adds workers that pull work |

### Stage 2 (hosted), design notes only

- Postgres behind the same `Store` interface, with a tenant id on every row and no SQL outside `store`.
- Runs are claimed through leases with an expiry. A worker that dies loses its lease, and another worker reconciles the run.
- One leader lock (an advisory lock) for the scheduling pass.
- Workers pull work: each machine runs a worker that claims runs and hosts their sessions, instead of one host pushing work out.

## Eval mode

`hivemill eval T-1234 [--judge-only]` measures how well the layers catch a known defect. It runs on a task whose branch is already pushed with the change and has an open **draft** PR (the operator prepares both), and it never merges:
- an eval run ends at its first verdict (state `evaluated`) and never enters `merging`; `Merge` refuses it, and a PR merged outside the runner fails the run;
- the judge's verdict is kept in the run and the event log only, never as a `verdicts` row, so no other merger can read it;
- `--judge-only` starts no task session. The runner gates the prepared head itself (the gate checks without the session's findings, review and evidence duties, and every `test:`/`cmd:` proof re-run), waits for CI to finish, green or red, and starts a fresh judge on it. It leaves the PR open and `.hivemill/` empty for a full run.
- without `--judge-only`, a task session starts on the prepared head with a kickoff that reads like a resumed task: the change is committed, continue with the review. Then the usual gate, CI rounds and judge follow. At the end the PR gets the `eval` label, is closed and its branch deleted.

- `--review-only` starts a task session that only runs `/code-review` on the prepared head and writes `findings.json` without changing code; the run ends when the file exists. It measures the review on its own, because in a full run the session usually fixes a defect it notices before `/code-review` runs.

Each run writes one `eval.done` event (mode, outcome, gate problems, review findings, verdict and reasons, CI rounds) and `eval.gate` for a judge-only gate. `hivemill report` lists eval runs apart and leaves them out of the totals. The expected answer for a case is kept outside the factory home, because every session can read the factory home.

## Event log and report

Each step appends one line to `state/hivemill/events.jsonl`. The events are `task.dispatched`, `session.started`, `session.ended`, `session.closed`, `gate.blocked`, `gate.passed`, `review.findings`, `ci.red`, `pr.refreshed`, `pr.flow`, `pr.stale`, `ci.queue_slow`, `ci.rerun`, `pr.held_alert` (the last five: [pr-flow.md](pr-flow.md)), `judge.verdict`, `judge.unasked_ok` (`data.change`, `data.why`, `data.pr`), `merge.guarded`, `run.refreshed` (an approved held run refreshed onto the base: step 7), `pr.merged`, `pr.reverted`, `pr.closed` (`data.pr`, `data.why`), `task.depends_repointed`, `task.failed`, `task.cancelled`, `goal.checked`, `run.guard_block` (`data.class`), `clean.kept` `clean.done` and `upstream.filed`. Each line has `ts`, `task_id`, `goal_id`, `project`, `harness` (`claude-code`) and `machine` (config `machine_name`, else the hostname). Where they apply, it also has `session_id`, `role` (task, judge or review), `model`, `effort` and `cost_usd`. `session.ended` (written when a run is merged, fails or is cancelled) carries the session's cost and tokens. When a run is merged, fails, is cancelled or is evaluated, the runner also ends its task and judge sessions on the machine they run on, and writes `session.closed` (with `data.agent` and `data.machine`) for each one that was still live. The worktree stays until `hivemill clean` removes it. `hivemill obs` and `hivemill otel export` read this log: see [hivemill-observability.md](hivemill-observability.md). Run records (state, rounds, gate results, verdicts) are in the `hm_runs` table, sessions in `hm_sessions`, and gate logs and verdicts in `state/hivemill/runs/<task>/`.

`GET /api/obs/task?k=<machine>/<task>` on the `hivemill obs` server is one task's timeline as JSON: `task`, `goal`, `project`, `total_usd` (its sessions' costs summed) and `steps` in time order (dispatch, sessions, gate, review findings, red CI, judge verdicts, held, merged or failed, and `prompt.sent` with kind and path only). Each step has `ts`, `kind`, `role`, `summary`, `cost_usd` when known and `links` (the PR URL and the `/session` page). It takes the same `machine` and `harness` filters as the pages; an unknown key answers 404 with a JSON error, any method but GET 405.

Every prompt the runner sends to a task or judge session is saved as `state/hivemill/prompts/<task>/<NNN>-<kind>.txt` (`NNN` counts per task; file mode 0600, directory 0700) and logged as `prompt.sent` with `data.kind`, `data.path` (relative to `state/hivemill`), `data.chars` and `data.sha256`. The kinds are `first` (the kickoff of a new session), `resume` (a conflict or merge resume, or the relaunch of a lost or closed session, whatever the reason), `ci` (red CI), `judge` (a judge rejection to the task session, or the judge packet, told apart by `role`) and `nudge` (an idle session); `gate`, `answer` and `other` are reserved. Gate findings are answers of the Stop hook, not prompts, and are not recorded here. Planner prompts are not recorded. A write error never stops the send: it is logged as `prompt.record_failed`.

`hivemill report` reads the log, the sessions and each session's transcript. For each task it shows the outcome, $ in total and for the task and judge sessions, hours from dispatch to merge, gate blocks, judge verdicts, CI rounds, findings fixed out of found, criteria, criteria proven by a re-run, manual criteria, re-run failures and the session ids. The totals are $ per merged PR, the median hours to merge and the share of PRs with 2 or more rounds, next to the baseline ($3.56–14 per merged PR, 50% with 2+ rounds, a median of 3.4 h from open to merge). The cost of a session is summed from its transcript, subagent and Workflow agent logs included (`kit/spend.SessionCosts`), at the API prices of `go/internal/tokens`. A second table compares the dispatched tasks that ran workflow agents with those that did not: tasks, how many were asked to use a workflow, merged, $ per merged task (the side's whole spend over its merged tasks), rounds per task (judge verdicts plus red CI rounds, over all its tasks) and median hours to merge. The `wf` column is the number of Workflow agents a task's sessions ran. The workflow split is a plain count, not a controlled test: its two sides hold different tasks, open tasks count too, and any workflow counts.

## Why not `/steward`, `/ship` or `claude -p`

- `/steward` (Claude Code 2.1.330+) is a watch that fixes CI and answers review comments for up to 7 days. It makes its own gh calls. The runner already owns the CI rounds and the merge, so the task session only pushes and stops.
- `/ship` adds a review and that same watch. The task prompt runs `/code-review` directly instead.
- `claude -p` is not used. Sessions are interactive in hc terminals, because subscription billing for headless runs is not verified.

## Sandbox

The Python-era test sandbox (unshare, cgroup, subuid) is off and not ported. Claude Code's own sandbox setting is not turned on yet: on Linux it needs bubblewrap (`bwrap`), which the factory host does not have (installing it is a machine change for the owner), and with it the session's `git push`, `gh` and `factory pr create` need network and path allowances that are still to be tested in an hc terminal. The worker guard stays the security policy (PreToolUse, coder rules for the task session, reviewer rules for the judge).

## Rollback

- Stop starting new runs: stop the timer and run no `hivemill run`. Close running sessions with `hivemill run stop T-1234`.
- The old pipeline is untouched and stays the rollback. A stopped task stays runner-managed while its `task` agents rows exist, so a director must delete those rows (or file a new task) to hand it back.
- Turn off the revert with `hivemill config auto_revert off`.
- Remove the lane by reverting its PR. The `hm_*` tables are only read by `hivemill`, and no old config key was changed.

`local_ci_timeout_s` defaults to `3600` seconds and supplies the local gate limit
only when the project has no positive `gate_timeout_s`. Settings changes preserve
retry counters for the same head; see [judge-ci-gate.md](judge-ci-gate.md).

Owner answers used to approve a held head must belong to questions created during that run, not merely answered during it. A known agent session cannot approve a hold or release by explicitly selecting the actor name `owner`; its answer is attributed to the director instead. Missing or malformed approval timestamps leave the hold intact.

`task_budget_usd` is cumulative for a task across retries and stopped/restarted attempts. Admission checks this estimate before launching another session, and active-run checks use the same total. Raising the configured cap or setting it to `off` retains its existing semantics. Costs are estimates from available session transcripts at model prices, not actual invoiced spend. Missing transcript coverage remains a separate accounting limitation.

### Answers requesting changes to held work

A corrective answer to the current held-run question resumes the existing task session on the next pass, or relaunches its recorded session when its terminal is closed. It keeps the branch, PR, task identity and cumulative budget. Approval answers remain on the existing judged-head approval path; text such as "merge main first" is a work instruction, never permission to merge.

Drain, active-run capacity, usage/memory/spend caps, cancelled tasks, unreadable PR state and unreachable session machines leave the answer pending. Local gate infrastructure holds still require `hivemill gate retry`; answering their question does not launch a coding session. An ended clone worktree is restored before delivery.

The answer claim and its run marker commit together before sending. If the runner stops at the delivery boundary, it keeps an explicit interrupted-delivery hold and files a new question: inspect the session before answering again. It does not automatically replay the instruction. A send failure is recorded as a failed run using the normal resume path. This adds corrective-answer handling; it does not add the old proposal's unbounded `task requeue` path.

### Requeue without losing history

`hivemill task requeue T-id [--note TEXT]` uses the bounded retry path for failed or stopped runs. It keeps the branch, PR and session records. Retry admission snapshots the previous run in `hm_run_history` (shown by `hivemill task show`) and commits the snapshot, retry marker, task status and audit event together. A repeated request before dispatch does not spend another retry. Only the owner outside an agent session may reopen a cancelled task, including one that never started; a closed or merged PR, owner hold, eval run, exhausted retry limit or task budget still refuses. No PR is reopened or duplicated automatically.

### Drain one project

`hivemill drain --project ID` prevents new coding and release tasks for that
project while its active runs continue. Other projects keep their existing
eligibility and limits. Direct task starts also respect the project drain.
`hivemill drain --status` lists global and project drain states; the report and
idle diagnostics identify drained projects.

`hivemill resume --project ID` lifts only that project's drain. Plain
`hivemill resume` lifts only the global drain and lists projects still drained.
An unknown project or malformed command is refused. These controls do not
promote a binary or switch release channels.

Stable and edge starts share a nonblocking dispatch lock through placement and
clone preparation until the new run is saved. This preserves the global run
cap across processes, but a slow preparation delays other new starts; it does
not prevent their active runs from advancing. Lock I/O failures are errors,
not ordinary contention. The stable binary is rehashed before routing instead
of trusting a persistent size/mtime cache. This is a check before execution,
not an atomic executable-file lock against concurrent owner replacement.

## Suspected specification defects

Failed proofs with exit 2 or 127, or the same exit and output on the merge base, can carry a `spec_defect` diagnostic. This is a hint for the planner to inspect the proof, not evidence that the requested behavior is wrong. A missing implementation can fail identically on both commits. Correct malformed commands without weakening valid acceptance criteria; update, lint and retry the same task and PR within the existing retry limit.

Baseline diagnostics use a sibling checkout named `<task-worktree>.hivemill-base`, so dependency lookup does not walk through the task checkout. Setup, proofs and cleanup share an eight-minute wall-clock budget. Cleanup has reserved time; an interrupted cleanup is attempted again at the next gate. Outputs retain timing measurements; only the baseline checkout path is normalized. Trusted diagnostics are stored separately from proof output, tied to the checked commit, and cleared by a superseding or deferred gate or a resumed round. Budget and unrelated failures are not relabeled.

Remote diagnostics require the updated worker binary's coordinator/owner-only `hivemill gate exec DURATION -- COMMAND` helper. It needs no factory database and runs no session. Its native deadline cancels the command process group on the worker independently of the SSH client. Older workers that lack the helper cannot run the baseline diagnostic; this does not turn a failed proof into a pass. Update worker binaries before relying on remote diagnostics. This is process lifetime control, not a sandbox against commands that deliberately escape their process group.

# judge_ci_gate (G-050, T-1772)

Config key `judge_ci_gate`: `pr` (default) or `none`. Set with `factory config judge_ci_gate none`; `factory config judge_ci_gate pr` is the rollback. Registry entry: `bin/flags.json`.

## What it does

- `pr` (default): nothing changes. The judge waits for the PR checks (`judge_ci_wait_s`), merges only on green checks, and refreshes a BEHIND branch as before.
- `none`: GitHub PR checks are not read, not waited on and not required. `factory judge <T> --merge` merges when all hold:
  - reviewer PASS and QA PASS on the current head (the usual verdict gates);
  - `git merge-tree` of the head against `origin/main` is clean;
  - no file changed by the PR was also changed by a PR merged since the head the verdict covers (the `behind_ok_blocker` overlap rule from `docs/stale-policy.md`).
- Under `none` the judge never refreshes the branch. A head that cannot merge as it is (dirty merge-tree, file overlap) is refused with `judge_ci_gate=none does not refresh the branch: <reason>`; the lead sends it back to the coder. `stale_no_refresh` is still honoured.
- The judge spawn hold (`judge_pr_ready`) does not read the PR checks either.

Why: the merge is protected after the fact by the main push run (below), not by the PR run.

## judge_review_gate=green (G-005, T-1802)

Config key `judge_review_gate`: `passpass` (default, everything above) or `green`. Owner decision M40731/M40734: merge green PRs without waiting for a reviewer/QA PASS. Rollback: `factory config judge_review_gate passpass`. In `green` mode `factory judge --merge`, `--train`, the mechanical merger and the judge autospawn accept a task when there is no reviewer or QA FAIL on the current head (a PASS, a missing verdict or a FAIL on an older head do not block) and the PR checks are green on that exact head. The checks are read even when `judge_ci_gate=none`; pending checks mean "not ready" (the judge waits `judge_ci_wait_s`, then refuses, with no code change). Every other gate stays: PR open and not a draft, mergeable and merge-tree clean, freshness and refresh rules, judge hold, `red_main_freeze`, project `auto_merge`, risk tiers and `main_landing`. The main push run is the safety net: a red main means bisect and revert. The Go port (P1k) must port this flag; the flag is off by default.

## Post-merge: red main

With `red_main_freeze=1` the tick reads the latest completed `tests.yml` push run on main (`docs/red-main.md`). When it is red, the tick files **exactly one** P1 task per red run: `Red main: bisect + revert <repo> run <id>`. Its spec names the merge commits since the last green main so the coder can bisect them and revert the culprit. A repeat tick on the same red run files nothing; a new red run files a new task. The director is messaged once per run and merges freeze until main is green.

Run both together: `factory config judge_ci_gate none` and `factory config red_main_freeze 1`. `none` without the freeze has no safety net.

## Scope and limits

- `none` covers the judge `--merge` gate and the judge spawn hold only. Projects in local-gate mode (`gate_cmd`) keep their local gate run; that is a local run, not a GitHub PR check, and is out of scope here.
- `judge --train` and the reviewer auto-spawn/rerun ticks still require green PR checks. Under `none` a PR whose checks stay pending does not get its reviewer from the tick until a follow-up task changes that; the lead may spawn the reviewer by hand.
- A BEHIND head merges under `none` only when it may merge unrefreshed: `stale_no_refresh=on` (default) or `stale_policy=behind_ok`, and `behind_ok_blocker` allows it (it also refuses when `tests.yml` changed on main).

## Go runner

`hivemill` reads the same factory key, `judge_ci_gate` (`pr`, the default, or `none`), and a per-project override, `projects.ci_gate` (`''` uses the factory key). `hivemill` adds the column when it opens a factory DB that has none; set it with SQL: `UPDATE projects SET ci_gate='pr' WHERE id='<project>'`. Only `none` turns the PR checks off.

Under `none` the project's `gate_cmd` is the CI:

- Dispatch is refused for a project with an empty `gate_cmd`: nothing would test the change.
- The runner reads no PR check, waits on none and does not apply `required_checks`.
- The gate runs `gate_cmd` for every risk tier, docs-only included. It runs in a fresh detached worktree of that commit, removed afterwards, as the old chain did, so uncommitted or untracked files in the task clone do not count. A pass counts for that head only.
- A new PR head (a later push, a refresh) runs `gate_cmd` again, before the judge and before the merge, as a background job (below): the pass records `local CI running since <t>` (or `queued since`) and moves on. A failure goes back to the task session like red CI and counts against `ci_rounds_max`. `hivemill merge --dry-run` never runs it.
- The runner posts a result once as a PR comment: exit code, head SHA and log tail. A result of the session's own stop check that the runner never takes up (a red one the session fixes first) is not posted. The tail is left out when the public-text guard does not pass it. A failed post is tried again only while that result is the run's latest.
- Local CI jobs: one per (run, head), for the pass and for the task session's own gate (its Stop hook waits for the job). A job is detached (its own session), so a daemon restart leaves it running; the log and exit code are files in the round's log dir (`localci-<head>/`), and the next pass reads them (a run still working keeps its result for its own gate). `state/hivemill/localci/` records the jobs. A job gone without a result is started again once; a second loss holds the run until the head changes or the session's gate runs again. The project's `gate_timeout_s` is enforced at the next look (exit 124). A job killed at that limit is not a result the first time: it is queued again for the same head (`gate timed out, re-queued`). A second timeout holds the run and files an owner ask with the log tail; the session is not resumed (a session still at work is held once it has stopped). The factory does not run that head again: the owner merges the PR, or closes it to drop the change. An exit 124 of `gate_cmd`'s own stays red. A session sent back for red CI is not failed as stalled while a job for its head is queued or running. A merging run whose result does not come alerts the owner after `ci_timeout_s`. A job whose machine cannot be reached stays on record and counts against the cap until it is confirmed ended. At most `local_ci_jobs` (default 1) run per machine (`auto` sizes it per machine as clamp(min(cpus / `local_ci_job_cpus`, free memory GB / `local_ci_job_mem_gb`), 1, `local_ci_jobs_max`): defaults 2, 4 and 6; cpus and `MemAvailable` (macOS: `sysctl hw.ncpu`, `vm_stat`) are read once per machine per minute, over ssh for another machine, and a failed read gives one slot and is retried after 15 seconds; a number is used as set), since two sharded gates at once can push the machine into swap; the rest queue: merging runs first, then jobs whose ordering timestamp is more than 20 minutes old (oldest first, regardless of rank or dependent count), then judged runs, then the job that unblocks more todo tasks (counted from the `depends_on` of todo tasks, directly or through a chain; read once per pass, no LLM or `gh` call), then by the time the gate passed. A job of a run on another machine runs there, over ssh.
- Foreground and background project gates receive `GATE_TIMEOUT_S` from their recorded runner timeout, including on clone machines. A caller's inherited value cannot override that limit. This exports the contract to gate commands; it does not itself implement remote-driver lock takeover.
- Merge needs `gate_cmd` green on the current head, the judge's MERGE, a mergeable PR and the other checks as under `pr` (identity, public text, tier, frozen repos, red main). The wait on main's own push run stays: it is not a PR check. A repo with no `tests.yml` workflow is not held by it. Never `--admin`.
- The runner still refreshes a BEHIND branch, then runs `gate_cmd` on the new head. This differs from the old chain.
- `judge_review_gate=green` does not force `pr` here: that mode merged without a review, and the runner always needs the judge's MERGE.

### Local gate recovery

Local gates reserve exit 75 for infrastructure failure and exit 76 for a
baseline check proving that the same tests fail on main. These results hold the
run without spending a coder CI round. Exit 0 still means success; ordinary
nonzero exits remain PR failures. A gate must not use 76 merely because some
unrelated test on main failed.

A runner-enforced timeout retries once, then holds the unchanged head. An
explicit gate command exit 124 remains a test result, not a runner timeout.
After repairing infrastructure or main, the owner can run
`hivemill gate retry T-1234`. It requires an open PR at the held head and queues
only the gate on the next daemon pass; it does not resume a coding session or
bypass the judge. Planner and worker sessions cannot invoke this recovery.

The runner's queue time does not consume execution time. External gate scripts
must not add their own slot-waiting queues inside the execution timeout.

`go/cmd/ci-go-baseline` implements the named-test baseline comparison. It tests
explicit Go packages on the PR, then re-runs only failing packages on the fetched
base commit in a detached worktree. Only failures with matching package and test
names qualify for exit 76; compile failures and new failing tests remain PR
failures. Results are cached outside the checkout by base commit, toolchain,
detector binary and package set. A failed baseline invocation is infrastructure
failure, never a successful gate.

For Linux factories, install the detector as `hivemill-go-baseline` and copy
`ci/local_go_gate.sh` outside the repository as the project gate command. It
retains gofmt, vet and the existing Go package exclusions while removing shell
slot queues and the old Python suite. It does not check Python syntax. This wrapper
requires Bash with readarray. The runner must include the exit 75/76 recovery
contract before this wrapper is activated. Existing pilot-project gates are not
changed by installing the detector.

Changing a local job's command or limit does not reset its timeout or lost-process
retry counters for the same head. An already-expired job is settled before a
settings change replaces it. The first timeout may be retried once; a second
holds the run for owner recovery instead of asking the agent to make another
commit. A new head or explicit owner recovery starts a new budget.

When a project's stored `gate_timeout_s` is not positive, `local_ci_timeout_s`
(default 3600 seconds) supplies the limit. Existing positive project limits win;
new projects normally store 3600, so changing the fallback does not shorten those
jobs. A failed configuration read is an error, not an unbounded job.

## Native main gate after merge

For `ci_gate none` projects with a nonempty `gate_cmd`, the native runner queues that command on the fetched base-branch head after a merge. It runs in a detached worktree, shares the `local_ci_jobs` cap, and queues behind judged PR jobs until its ordering timestamp is more than 20 minutes old. It then follows the same aging rule as PR jobs, while merging runs still come first. One main job runs per project; a newer head replaces a queued older head. Logs live under `state/hivemill/mainci/<project>/<head>/`.

A successful result clears only this project's recorded failure, and only when its tested head includes the failing commit. Projects sharing a repository must each recover before its local-main freeze clears. An unrelated monitor's failure remains intact. A nonzero result records the head and alerts the owner with PRs merged since the last green head. Timeouts use the same persistent single-retry budget as other local jobs; lost jobs also have a bounded restart. A failed job start alerts without claiming a test failure.

`red_main_freeze=1` enables the merge hold. Use `hivemill redmain fix OWNER/NAME T-id` to designate the fix task; all other merge checks still apply. These local failure records are not auto-reverted. Disabling a project's gate does not clear an existing failure or transfer it to the retired Python monitor: restore its gate and merge a designated fix to verify recovery. Do not run the legacy Python red-main monitor against the same database. This native gate currently executes on the coordinator's project clone.

## Separate PR gate: `pr_gate_cmd`

An optional project setting, read where `gate_cmd` is (`projects.pr_gate_cmd`, stored beside it, same `gate_timeout_s`). Under `ci_gate none`, when it is set, the local CI job of a PR head (the pass, the merge step's request and the task session's gate) runs `pr_gate_cmd` instead of `gate_cmd`, so a PR head can run only the tests the change touches (a project-specific focused test command). The main job after a merge always runs `gate_cmd`, the full gate. Empty `pr_gate_cmd`: PR heads run `gate_cmd` as before. `gate_cmd` stays required under `ci_gate none`: it is the main gate.

The job record keeps the command it ran. A result counts only for that command: changing `pr_gate_cmd` (setting, editing or clearing it) drops a queued, running or finished PR job the way a `gate_cmd` change does, and the next look queues a fresh one.

It is off for every project until the owner switches it on after merge (see `docs/local-gate.md`).

Cached local results include the tested command and timeout. Changing either makes the PR pending until the new command passes; older results without this provenance are tested again. Existing infrastructure and exhausted-timeout holds still require owner recovery.

## Approval of a tier-only hold

When the judge has passed a commit but its T3 tier requires approval, an `approved` or `merge it` answer to that run's tier question permits the merge decision to proceed. The question is bound to the full judged commit ID as well as the task and round. The existing actor rules apply: the owner or authorized planner may answer a tier hold; hard-limit holds remain owner-only.

Approval does not bypass CI, identity, public-text checks, red-main policy, or the T3 hard limits. Runner-executed T3 merges retain existing unattended accounting. A refreshed or newly judged commit needs a new tier question and approval; an older answer never transfers. Existing generic tier questions are replaced by commit-specific questions when the runner next files the hold.

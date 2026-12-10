# CI gate: `ci_gate`

Where the runner gets its CI result for a PR head: from the PR's GitHub checks (`pr`, the default) or from the project's own gate command (`none`). The merge flow around it is in [option-b-runner.md](option-b-runner.md); scheduling limits and the ssh gate are in [local-gate.md](local-gate.md).

## Go runner

`hivemill` reads the config key `judge_ci_gate` (`pr`, the default, or `none`), and a per-project override, `projects.ci_gate` (`''` uses the factory key). `hivemill` adds the column when it opens a factory DB that has none; set it with SQL: `UPDATE projects SET ci_gate='pr' WHERE id='<project>'`. Only `none` turns the PR checks off.

Under `none` the project's `gate_cmd` is the CI:

- Dispatch is refused for a project with an empty `gate_cmd`: nothing would test the change.
- The runner reads no PR check, waits on none and does not apply `required_checks`.
- The gate runs `gate_cmd` for every risk tier, docs-only included. It runs in a fresh detached worktree of that commit, removed afterwards, so uncommitted or untracked files in the task clone do not count. A pass counts for that head only.
- A new PR head (a later push, a refresh) runs `gate_cmd` again, before the judge and before the merge, as a background job (below): the pass records `local CI running since <t>` (or `queued since`) and moves on. A failure goes back to the task session like red CI and counts against `ci_rounds_max`. `hivemill merge --dry-run` never runs it.
- The runner posts a result once as a PR comment: exit code, head SHA and log tail. A result of the session's own stop check that the runner never takes up (a red one the session fixes first) is not posted. The tail is left out when the public-text guard does not pass it. A failed post is tried again only while that result is the run's latest.
- Local CI jobs: one per (run, head), for the pass and for the task session's own gate (its Stop hook waits for the job). A job is detached (its own session), so a daemon restart leaves it running; the log and exit code are files in the round's log dir (`localci-<head>/`), and the next pass reads them (a run still working keeps its result for its own gate). `state/hivemill/localci/` records the jobs. A job gone without a result is started again once; a second loss holds the run until the head changes or the session's gate runs again. The project's `gate_timeout_s` is enforced at the next look (exit 124). A job killed at that limit is not a result the first time: it is queued again for the same head (`gate timed out, re-queued`). A second timeout holds the run and files an owner ask with the log tail; the session is not resumed (a session still at work is held once it has stopped). The factory does not run that head again: the owner merges the PR, or closes it to drop the change. An exit 124 of `gate_cmd`'s own stays red. A session sent back for red CI is not failed as stalled while a job for its head is queued or running. A merging run whose result does not come alerts the owner after `ci_timeout_s`. A job whose machine cannot be reached stays on record and counts against the cap until it is confirmed ended. At most `local_ci_jobs` (default 1) run per machine (`auto` sizes it per machine as clamp(min(cpus / `local_ci_job_cpus`, free memory GB / `local_ci_job_mem_gb`), 1, `local_ci_jobs_max`): defaults 2, 4 and 6; cpus and `MemAvailable` (macOS: `sysctl hw.ncpu`, `vm_stat`) are read once per machine per minute, over ssh for another machine, and a failed read gives one slot and is retried after 15 seconds; a number is used as set), since two sharded gates at once can push the machine into swap; the rest queue: merging runs first, then jobs whose ordering timestamp is more than 20 minutes old (oldest first, regardless of rank or dependent count), then judged runs, then the job that unblocks more todo tasks (counted from the `depends_on` of todo tasks, directly or through a chain; read once per pass, no LLM or `gh` call), then by the time the gate passed. A job of a run on another machine runs there, over ssh.
- Foreground and background project gates receive `GATE_TIMEOUT_S` from their recorded runner timeout, including on clone machines. A caller's inherited value cannot override that limit. This exports the contract to gate commands; it does not itself implement remote-driver lock takeover.
- Merge needs `gate_cmd` green on the current head, the judge's MERGE, a mergeable PR and the other checks as under `pr` (identity, public text, tier, frozen repos, red main). The wait on main's own push run stays: it is not a PR check. A repo with no `tests.yml` workflow is not held by it. Never `--admin`.
- When the runner refreshes a BEHIND branch, it runs `gate_cmd` on the new head. Under the default `stale_policy=behind_ok`, some clean BEHIND heads merge without a refresh, so `gate_cmd` has not run against the new base; `strict` always refreshes ([the merge step](option-b-runner.md)).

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
bypass the judge. The boss may run it too, with `--owner-words` quoting the
owner, whose whole latest message must be just a gate retry of that task (for
example "gate retry T-1234"); each message works once and the audit event says
`by: owner (via boss)`. Planner and worker sessions cannot invoke this recovery.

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
slot queues. It does not check Python syntax. This wrapper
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

## Main gate after merge

For `ci_gate none` projects with a nonempty `gate_cmd`, the native runner queues that command on the fetched base-branch head after a merge. It runs in a detached worktree, shares the `local_ci_jobs` cap, and queues behind judged PR jobs until its ordering timestamp is more than 20 minutes old. It then follows the same aging rule as PR jobs, while merging runs still come first. One main job runs per project; a newer head replaces a queued older head. Logs live under `state/hivemill/mainci/<project>/<head>/`. A failed main job keeps up to 40 generated step logs in `failing-steps/` before removing the checkout. It prefers a `.gate-tmp/pr.steps` failure-status manifest and otherwise discovers generated log files, skipping dependency/build trees. It reads a bounded 8 MiB tail even for larger inputs, discards any opening partial line or orphan private-key ending, and scrubs before retaining at most 256 KiB per step. Up to 200 short strong diagnostic lines are also read from each complete input, so an earlier failure outside the tail remains in the index. Total per-job collection time is limited to one minute. The bounded `failing-output.log` index names those files and retains diagnostic lines from before their tails, so later successful output does not hide an earlier failed test. Total retained step content is bounded to 10 MiB plus headers; the index is bounded to 256 KiB plus its truncation notice. `gate-cmd.log` holds only what the gate printed, usually a summary. Gate commands and exit codes are untouched. A gate that leaves none keeps its summary, with a line saying so. `hivemill mainci recheck PROJECT --reason TEXT` (boss or owner) queues one rerun at the unchanged main head after a result; it is refused while a main job is queued or running, when main moved since the last result (the last tested head is the one the last job finished on; state from before that was recorded takes the head of the project's recorded main failure in the red-main record, else the last green head), when that head is unknown or ambiguous (no failure and no green head, a failure recorded for another head, an unreadable red-main record: refused, nothing queued), and for a second recheck at the same head unless the owner adds `--again`. The result is adopted like any main job.

A successful result clears only this project's recorded failure, and only when its tested head includes the failing commit. Projects sharing a repository must each recover before its local-main freeze clears. An unrelated monitor's failure remains intact. A nonzero result records the head and alerts the owner with PRs merged since the last green head. Timeouts use the same persistent single-retry budget as other local jobs; lost jobs also have a bounded restart. A failed job start alerts without claiming a test failure.

`red_main_freeze=1` enables the merge hold; `hivemill config` has no setter for it (nor for `judge_ci_gate`), so the owner writes the `config` table of the factory DB: `INSERT OR REPLACE INTO config(key,value) VALUES('red_main_freeze','1')`. Use `hivemill redmain fix OWNER/NAME T-id` to designate the fix task; all other merge checks still apply. The command fixes nothing by itself: it names the one task allowed through, keeps the failure record, and records the choice with an audit event. It is for the owner (outside an agent session), the boss or the director, and refuses unknown or completed tasks, tasks of another repository, and missing or malformed records. These failure records are not auto-reverted. Disabling a project's gate does not clear an existing failure: restore the gate and merge a designated fix to verify recovery. This gate runs on the coordinator's project clone.

## Separate PR gate: `pr_gate_cmd`

An optional project setting, read where `gate_cmd` is (`projects.pr_gate_cmd`, stored beside it, same `gate_timeout_s`; no `hivemill` command sets it, so write it with SQL: `UPDATE projects SET pr_gate_cmd='<command>' WHERE id='<project>'`). Under `ci_gate none`, when it is set, the local CI job of a PR head (the pass, the merge step's request and the task session's gate) runs `pr_gate_cmd` instead of `gate_cmd`, so a PR head can run only the tests the change touches (a project-specific focused test command). The main job after a merge always runs `gate_cmd`, the full gate. Empty `pr_gate_cmd`: PR heads run `gate_cmd` as before. `gate_cmd` stays required under `ci_gate none`: it is the main gate.

The job record keeps the command it ran. A result counts only for that command: changing `pr_gate_cmd` (setting, editing or clearing it) drops a queued, running or finished PR job the way a `gate_cmd` change does, and the next look queues a fresh one.

Cached local results include the tested command and timeout. Changing either makes the PR pending until the new command passes; older results without this provenance are tested again. Existing infrastructure and exhausted-timeout holds still require owner recovery.

## Approval of a tier-only hold

When the judge has passed a commit but its T3 tier requires approval, an `approved` or `merge it` answer to that run's tier question permits the merge decision to proceed. The question is bound to the full judged commit ID as well as the task and round. The existing actor rules apply: the owner or authorized planner may answer a tier hold; hard-limit holds remain owner-only.

Approval does not bypass CI, identity, public-text checks, red-main policy, or the T3 hard limits. Runner-executed T3 merges retain existing unattended accounting. A refreshed or newly judged commit needs a new tier question and approval; an older answer never transfers. Existing generic tier questions are replaced by commit-specific questions when the runner next files the hold.

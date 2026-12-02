# Local merge gate

Use the native Go runner guidance first. The `factory gate` commands and Python
slot settings documented later are retained history for old installations, not
instructions for configuring a native Hivemill factory. Current runner behavior
is described in [judge-ci-gate.md](judge-ci-gate.md#go-runner) and
[option-b-runner.md](option-b-runner.md).

## Native PR validation

The retired Python PR gate has been replaced by native validation. From the
committed PR worktree:

    hivemill affected --base origin/main --run
    hivemill affected --base origin/main --list

The command tests all Go packages in the root or nested `go/` module, including
reverse dependencies and external test packages. List mode prints `./...` and
runs nothing. A deadline or incomplete test run is a failure, never a pass left
for CI to decide. See [testing.md](testing.md#native-affected-test-command).

For factory merge decisions, configure the project gate to use the owner-installed
`ci/local_go_gate.sh` outside the PR checkout. That gate checks formatting and vet,
runs Go tests through the baseline comparison helper, and reports infrastructure
or baseline failures distinctly from regressions. Project gates for other languages
continue to use their explicitly configured command.

## Native scheduling and resource limits

The runner schedules local CI for projects using `ci_gate=none`; this selects
local validation, not a bypass. `gate_cmd` supplies the project's trusted gate;
`pr_gate_cmd`, when set, overrides it for PR heads. Main still uses `gate_cmd`.
Install the gate outside the PR checkout so the PR cannot replace its own gate.

`local_ci_jobs` defaults to one job per machine. A positive integer fixes that
limit; `auto` sizes it from CPUs and available memory, using
`local_ci_job_cpus` (default 2), `local_ci_job_mem_gb` (default 4), and
`local_ci_jobs_max` (default 6). Auto sizing always allows at least one job.
Successful resource readings are cached for one minute; a failed reading falls
back to one job and is retried after 15 seconds. Configuration changes apply to
the cached reading immediately.

The scheduler counts jobs whose state is unknown as running. It queues excess
jobs and avoids starting more on a machine that could not be contacted. It also
allows at most one main job per project at a time. These limits belong to this
runner's job records; they are not the legacy host-wide Python test-slot locks.
Do not add another slot-waiting shell loop around `ci/local_go_gate.sh`.

This policy is not the old load-average threshold in `tests/_slot.py`. Those
Python safeguards still serve remaining legacy callers; keep them until those
callers are retired. Native task sessions run targeted checks and leave the full
gate and CI watching to the runner. See [testing.md](testing.md).

## Historical Python gate and judge wiring

The commands, tables and settings below describe the legacy implementation.
They do not configure the native scheduler described above. Later sections
explicitly marked native document additional native features.

Owner rule (M8698): no paid GitHub Actions, every test runs on your own machine. The gate is a plain python process, not an agent:
`factory gate run` runs a project's gate command on the exact PR head (or on main) and records the result in the
`gate_runs` table. Step 1 (T-0515) builds and records; step 2 (T-0516, below) makes the judge, `judge_pr_ready` and the tick read it.

## Commands

| command | who | what |
|---|---|---|
| `factory gate run <task>` | boss, director, lead, owner (never a worker role) | gate the task's PR head |
| `factory gate run --main <project>` | same | gate the verified current main of the project |
| `factory gate show <task or run-id>` | anyone | one run (a task id shows its latest run) |
| `factory gate list [--project P] [--limit N]` | anyone | recent runs, newest first |
| `factory project update <id> --gate-cmd C --gate-count-cmd C --gate-timeout-s N` | director, owner | set the project's gate |

Exit code of `gate run`: 0 pass, 1 fail (the command exited non-zero), 5 error (infrastructure: no slot, timeout, head
mismatch, unreadable count). A project is in local mode once `gate_cmd` is set.

## What a run does

1. Row in `gate_runs` (status `queued`, runner pid recorded).
2. Verified fetch, as in `head_has_main`: private refs under `refs/factory-judge/`, hardened git flags, main compared with
   `gh api repos/<r>/commits/main`. The fetched PR head must equal the head GitHub reports, else `error` (also when `gh pr view` fails).
3. Result cache: a `pass` row of the same (project, head sha, main sha, `gate_cmd`) is reused (new row, note `cached: pass of run #N`,
   no slot, no run); fail/error are never reused. `gate run --no-cache` runs anyway.
4. Waits until fewer than `gate_max_parallel` runs are `running` (default 1, so one of the two test slots stays free for workers),
   then for a `tests/_slot.py` slot with `acquire(require=True)`: it never runs slot-less. No slot in time: status `error`, note
   `no slot`, and the command is not started.
5. `git worktree add --detach ~/.cache/factory-gate/<id>/head <sha>`; HEAD is asserted to be exactly that sha.
6. `projects.gate_cmd` (from the DB, never from a script in the PR tree) runs through `bash -c` in that worktree in its own
   process group, output to `logs/gate/<id>.log`. After `gate_timeout_s` (default 3600) the whole group is killed: status
   `error`. The child gets no `FACTORY_AGENT`, no gh/ssh credentials, a scratch empty `FACTORY_HOME`, `FACTORY_MAIN` (the checkout
   running the gate, for trusted tools and configuration) and `FACTORY_TEST_SLOT_HELD=1` (the suite must not take a
   second slot).
7. If `gate_count_cmd` is set, it prints the test count as its last line; it runs on the head and on the verified main (a second
   worktree; cached per main sha). An unreadable count is `error`, never `pass`. Without it, `gate show` says "not counted".
8. Record `pass`/`fail`/`error`, exit code, counts, log path. Worktrees are removed on every path (also SIGTERM and failures).
   A `queued` or `running` row whose runner pid is gone is marked `error` (`runner died`) by the next run.

A head that does not contain the verified main still runs; the row's note says the tested tree is not the merge result.

## Retired Python shard wrapper

The Python `tests/gate_shards.py` wrapper and its tests are removed. Native CI and
remote gates already run Go directly. Before using an older saved `gate_cmd`,
replace any invocation of that wrapper with the project's native validation
command; for a trusted remote gate, use `ci/remote_gate.sh` with its configured
host. Do not retain the old Python compile/shard command as a prerequisite.

The native remote driver reports individual Go step results and their exit
status. It does not produce the retired Python module-count or slowest-module
summary. `ci/shard.py` remains temporarily for other legacy test-tool consumers;
it is not used by the native remote driver.

## Config

| key | default | meaning |
|---|---|---|
| `gate_max_parallel` | 1 | runs at once |
| `gate_shards` | 4 | parallel shard processes per run (capped by free CPU) |
| `gate_post_status` | 0 | 1: mirror each PR result as commit status `factory/local-gate` (write only, never read back) |
| `gate_retry_error` | 1 | error (infra) runs of one head retried this many times by `judge_pr_ready` |

`factory res` shows the running gate runs. A run's log is `logs/gate/<id>.log` under the factory home.

## Judge wiring (step 2, T-0516)

A project is in **local mode** iff `projects.gate_cmd` is non-empty; every other project keeps the GitHub-checks path unchanged.
In local mode:

- `factory judge --merge` (`local_gate_problems`): the latest `gate_runs` row of this exact PR head decides. No row, `queued`,
  `running`, `fail`, `error` refuse; a pass never carries across a head change. A pass is also refused when its test count is below
  main's and the PR body has no `tests-removed: <reason>` line (same bypass line as `ci-test-count-gate check`). GitHub checks
  are read with `local_checks_problems` (T-1634), not `checks_ok`; see "GitHub checks in local mode" below. With no run yet
  the judge enqueues one and waits (`judge_ci_wait_s`) for it, like it waits for CI.
- A stale head is refreshed by the judge as before; it then enqueues a gate run for the new head and exits `REQUEUED` without
  waiting (exit 0, nothing merged). The tick spawns a judge again once the run passes.
- `judge_pr_ready` (the tick's hold on a queued judge) reads `gate_runs` of the PR's current head: pass = ready, queued/running =
  not ready, none = enqueue one and not ready, fail = not ready plus one message to the team lead per run, error = retried up to
  `gate_retry_error` times, then like fail.
- The tick (`tick_gate`) reaps dead runners and launches queued runs that have no runner yet (`gate_runs.pid` NULL) as detached
  `factory gate run --run-id N` processes while fewer than `gate_max_parallel` are active. Enqueue is deduped per PR.

### GitHub checks in local mode (T-1634)

The local gate takes over the heavy jobs; a light GitHub job (e.g. `smoke`) can still be required. On the PR's exact head
(the `statusCheckRollup` that `gh pr view` reports for it):

| check | named in the project's `required_checks` | not named |
|---|---|---|
| green (SUCCESS, SKIPPED, NEUTRAL) | ok | ok |
| pending (queued, in progress, ...) | refuse `smoke=IN_PROGRESS`; the judge waits for it (`judge_ci_wait_s`) | **ignored**: never refuses, never waited for |
| red (any other completed state) | refuse `smoke=FAILURE` | refuse `unittest (1)=FAILURE` |
| absent | refuse `required check smoke missing` | n/a |

- Only `projects.required_checks` counts in local mode; the global `factory config required_checks` is not a fallback there.
  An empty value keeps the T-0516 behaviour (no check required) except that pending checks no longer block.
- `judge --merge` needs both: a `pass` gate row of this head and the table above clear. A pass row alone is never enough
  when `required_checks` is set.
- `judge_pr_ready` (`gate_pr_ready`) applies the same table after the gate pass when `required_checks` is non-empty, so the
  tick holds the judge until the named checks are green (reason `CI not green: ...`). With empty `required_checks` it reads
  only `gate_runs`, as before.
- Non-local projects (empty `gate_cmd`) are unchanged: every check must be completed green and `required_checks_for` applies.

### `gate_fast_projects` and turning factory local

`gate_fast_projects` (default `factory`) only changes the command a gate run executes: `gate_cmd_for` uses the fast
lint + `ci/affected.py --quick` command instead of `projects.gate_cmd`, and `factory prcheck` skips its local run. It does
not decide local mode; `gate_cmd` does. Today project `factory` has an empty `gate_cmd`, so it is not in local mode at all:
the judge uses the GitHub-checks path and no `gate_runs` row is read or written for its PRs.

To make factory local with one GitHub smoke check (director/owner decision, not done by T-1634):

```
factory project update factory --gate-cmd 'GATE_REMOTE_HOST=<alias> bash $FACTORY_MAIN/ci/remote_gate.sh' \
    --gate-count-cmd 'bash $FACTORY_MAIN/ci/remote_gate.sh --count'
factory project update factory --required-checks smoke
factory config gate_fast_projects ''   # else every gate run is the fast command, not the full suite
```

With `gate_fast_projects` still containing `factory`, the judge would merge on a pass of the fast command plus `smoke`,
while the heavy GitHub jobs are ignored while pending: the full suite would then gate nothing. Clear it in the same change.

## Sandbox (`gate_sandbox`, T-0632)

`factory gate run` runs PR code as the owner uid. With `factory config gate_sandbox 1` the gate command and `gate_count_cmd`
run under `scout/gatebox.py` (the nsbox allow-list mode) instead of plain `bash -c`:

- `$HOME`, `$XDG_RUNTIME_DIR`, `/tmp`, `/var/tmp` and `/dev/shm` are empty tmpfs (credentials, the user bus, ssh-agent are not
  there). `/var/tmp` is disk-backed on the host, so it is hidden too: a PR must not leave files there for a later run.
- The checkout running `bin/factory` (`$FACTORY_MAIN`) and the repo's git common dir (hooks, config, refs, objects) are
  read-only; `$FACTORY_MAIN`'s `db`, `run`, `logs`, `worktrees`, `exports`, `state` are masked.
- Writable: the gate tree itself, `<wt_root>/reports` (`$GATE_REPORT_DIR`), `<wt_root>/factory-home` (scratch `$FACTORY_HOME`)
  and `<wt_root>/tmp` (`$TMPDIR`, disk-backed). The gate tree is rw because the suite writes into its own tree (`docs/demo/out`,
  rendered settings); that is acceptable because it is a throwaway detached checkout: every run makes a fresh
  `<gate_dir>/<run id>/head` with `git worktree add --detach` and removes it afterwards, so a write never reaches a later run
  or the result cache. The git common dir stays read-only even though the tree's `.git` file points into it.
- The box sets `FACTORY_GATEBOX=1`. The two nested-user-namespace tests that cannot observe what they assert inside the outer
  box (`test_skilleval_nsbox`: own pid namespace, hiding `.claude`) skip on it with the reason; unboxed runs and CI run them.
- No network (own net namespace, loopback only), own pid namespace, capabilities dropped. Only an allow-list of environment
  variables passes (no `GH_TOKEN`, no agent identity). The scratch `$FACTORY_HOME` is always the run's own; a caller's
  `FACTORY_HOME` never overrides it.
- The memory-backed tmpfs sizes are small (`$HOME` 8m, `/tmp` 64m, `/var/tmp` and `/dev/shm` 16m): anything the suite writes
  under `$HOME` is lost at the end of the run.

Fail closed: when user namespaces are unavailable, the sandbox cannot be built, or `gate_sandbox` is neither `0` nor `1`, the run
ends `error` with a note saying the command was **not run unsandboxed**; the command never runs outside the box. A boxed run's
note says `sandboxed`. The result cache is unchanged (same head, main and `gate_cmd`), so a `pass` from before the flag was
turned on is still reused; `gate run --no-cache` forces a boxed run.

Rollback: `factory config gate_sandbox 0` (the default). The next run is byte-identical to the unsandboxed gate.

The flip is proven end to end by `tests/test_gate_sandbox.py` `FlagRollback.test_on_then_rollback_then_on_again`: in a temp
`FACTORY_HOME` it runs a real unittest module (`test_nsbox_allow.GoldenDefaultsTests`) through `factory gate run` with
`gate_sandbox 1` (pass, note says `sandboxed`), then after `factory config gate_sandbox 0` (pass, no `sandboxed`), then with
`1` again (pass, `sandboxed`). The test skips with the reason where user namespaces are unavailable.

## Remote gate over ssh (T-1633)

`ci/remote_gate.sh` runs the Go coverage of `.github/workflows/tests.yml` for the gate tree on a remote ssh host
(`GATE_REMOTE_HOST`, an ssh alias; a 16-CPU test box) instead of on this box. Set it from the main checkout, so a PR cannot edit its own gate:

    factory project update factory --gate-cmd 'GATE_REMOTE_HOST=<alias> bash $FACTORY_MAIN/ci/remote_gate.sh' \
        --gate-count-cmd 'bash $FACTORY_MAIN/ci/remote_gate.sh --count'

and drop `factory` from `gate_fast_projects` (fast mode never runs `gate_cmd`).

- **What runs**: the script header maps each step to its tests.yml job: toolchain, go module download / gofmt / vet /
  `test -race` / build, guard-build (`cmd/worker-guard` alone, `GOPROXY=off`) and docs-check (`ci-tier docs-check`, built
  from the base tree), repository hygiene and the generic scrub scan. Python unittest shards are not invoked;
  some Go parity tests still call Python references until their removal lands. It is stronger than CI:
  no tier (everything runs every time) and always `-race`.
  Not covered: ci-tier (nothing to classify) and the test-count gate (the runner does it with `--count`).
  `--plan` prints the steps.
- **What is shipped**: the tracked files of the gate tree (`git ls-files -z | tar --null --no-recursion -T -`; not
  `git archive`, which obeys the PR's own `.gitattributes`: `export-ignore` could hide a test module from the gate and
  `export-subst` could rewrite files). Right before shipping the script re-checks that `HEAD` is still the recorded head
  and that nothing is staged, modified or deleted, and refuses otherwise. `git archive` of the base (merge base of HEAD with
  `refs/factory-judge/main`, else `origin/main`; its parent when that is HEAD itself; no merge base is refused;
  `GATE_BASE` overrides) for the jobs that compare with the
  base, and one file of the main checkout (`ci/remote_gate_driver.sh`).
  Nothing else: no `.git`, gh token, `~/.ssh`, `~/.claude` or factory DB. ssh runs with `BatchMode=yes`, `SendEnv=-*`,
  no agent or port forwarding, and the remote side starts under `env -i` with an explicit allow-list (`HOME`, `TMPDIR`,
  `FACTORY_HOME` all inside the run dir, `GATE_SHARDS`, Go cache paths, `PATH`). A dirty tree is refused before any ssh.
  On the remote host the history is rebuilt as two commits (base, head) so `git diff <base> HEAD` works as in CI's checkout.
- **Cores and RAM** (T-1679): at most 8 CPUs: the remote driver runs under `taskset -c 0-7` and `nice -n 5`, and
  `GOMAXPROCS` is capped at 8. The job count (`go test -p`) is
  `min(GATE_SHARDS, CPUs, MemAvailable / 2048 MiB, MemTotal / 2560 MiB)`, at least 1,
  read when the run starts: 4 on an 8-CPU / 12 GB host, 8 on a 16-CPU / 64 GB host. A CPU-only cap of 8 drove this
  8-CPU / 12 GB box to load 30 with swap full. `remote_gate_driver.sh --jobs <cores> <shards> <meminfo file>` prints
  the cap. The summary line reports peak CPU, used RAM, load1 and used swap (and swap at the start).
- **One run at a time**: the trusted Go `gate-supervisor` holds `~/factory-gate/.lock`; queued runs wait without replacing its inode. The driver builds the standard-library-only supervisor from the trusted checkout's shipped source with the host Go toolchain.
- **Lifetime**: the supervisor watches the run directory and caller identity (PID plus start time), including the nearest sshd ancestor for remote mode. Local mode additionally watches the invoking script. Connection sharing is disabled. `GATE_TIMEOUT_S` (default 3600) starts when the lock is acquired, excluding queue time, using a monotonic timer. Cancellation or timeout terminates the owned process group; Linux subreaper adoption also catches descendants that start separate sessions. Adopted descendants are killed and reaped before the lock is released. Normal exits clean up leftover descendants too. The owned run directory is removed afterwards.
- **Recovery boundary**: existing legacy holders are allowed to finish; this does not forcibly take over their lock. If the supervisor itself is killed with SIGKILL, surviving children deliberately retain the lock rather than permit overlapping gates. An uninterruptible kernel task can also delay release. Those cases still require operator recovery after verifying process ownership. This supervisor is process-lifetime management, not a sandbox against hostile code.
- **Run dir** (T-1679): each run has its own `<root>/fg-XXXXXX` (`mktemp -d`) on the gate host, with `HOME`, `TMPDIR`,
  `GOTMPDIR` (go test's build temp) and `FACTORY_HOME` inside it. `<root>` is the first of `/var/tmp`, `/tmp` that is
  on disk, not tmpfs (`remote_gate_driver.sh --pick-root`): a run writes about 1 GB, and on a host whose `/tmp` is a
  RAM-backed tmpfs that starved the box and held all spawns. Only when neither is on disk does it use `/tmp` with a
  warning. The path is short on purpose: unix sockets bound under `TMPDIR` must fit 108 bytes (`go/internal/sandbox`
  binds `<TMPDIR>/<subtest name>NNN/001/p.sock`, up to 82 chars after `TMPDIR`; `/var/tmp/fg-XXXXXX/tmp` is 22 chars).
  The old `~/factory-gate/<sha12>-<ts>-<pid>` failed those tests. The run dir and `TMPDIR` are `0711`: the subuid
  sandbox tests run as another host uid that must traverse to its files under `TMPDIR`, as under CI's `/tmp`.
- **Cleanup**: the run dir is removed on every path: by the
  remote driver on exit (it kills its own process group first; a lost ssh connection ends it within 5 s), and again
  by the local script's EXIT trap (pass, fail, and SIGTERM from the runner). Under the lock, the driver sweeps the
  user's own `<root>/fg-XXXXXX` dirs and old `~/factory-gate/*` run dirs that are older than 12 h.
  Only the Go module and build caches (`~/go/pkg/mod`, `~/.cache/factory-gate/go-build`) persist between runs.
- **Local mode**: `GATE_REMOTE_HOST=local` runs the same driver on the box that runs `factory gate run`, with no ssh.
  Use it when the runner already is on the test host. Shipping, `env -i`, the CPU and RAM cap, the lock and cleanup are
  the same; the run dir is `<root>/fg-XXXXXX` and the lock is the caller's `~/factory-gate/.lock`.
- **Count**: `--count` prints the Go test count of the gate tree (lines matching `^func Test` in the tracked
  `go/**/*_test.go`) as its last line, locally (no ssh). A count of main taken before T-2255 was a Python count: do not
  compare the two.
- **Sandbox**: the remote gate needs the network, so it needs `gate_sandbox 0` (the box has no network). The runner
  already passes what ssh needs: it strips `SSH_AUTH_SOCK` but keeps `HOME`, so ssh reads `~/.ssh/config` and the key
  file directly; the key for the remote host must therefore be a file key usable without an agent.
- **Access**: this box needs a `Host <alias>` ssh client entry and its key in the remote host's `authorized_keys`.
  `GATE_REMOTE_HOST` is set in the DB `gate_cmd`, never in this repo, and is refused unless it is a plain host name.
- **Toolchain on the remote host**: the `toolchain` step fails unless `go env GOVERSION` equals the
  `toolchain` line of `go/go.mod`, and zsh and gcc (cgo for `-race`) exist. It never installs anything.
- **Trust limit**: the remote side has no sandbox. PR code runs as the remote ssh user, so it can write the shared Go
  caches (`~/go/pkg/mod`, `~/.cache/factory-gate/go-build`) and the Go toolchain under `~/.local/go` (reached through the
  symlink), and so poison later runs. Use a dedicated remote user that owns nothing else, and wipe its caches if a run
  is suspect.
- **Measured**: the first full run (wall time, peak RAM and CPU, per-step times) is in the notes of task T-1633
  (`factory task show T-1633`), written by the director after merge.

### Running on the gate host itself (T-1773)

- `GATE_REMOTE_HOST` equal to this machine's `hostname -s` or `hostname` runs the gate locally (same as `local`): no ssh to
  ourselves, no `~/.ssh/config` alias or host key needed. The log says `is this host: running locally, no ssh`.
- `GATE_RUN_ROOTS="/var/tmp /tmp"` (space separated) overrides the run root candidates; the pick still needs a disk-backed,
  socket-short dir.
- The `toolchain` step log has an `nsbox:` line: user namespaces available (nsbox-dependent tests run) or unavailable with
  the reason (those tests skip with `user namespaces unavailable`). Native preflight, run-root selection (disk preference and socket-path limits), and sandbox availability diagnostics are tested in `go/internal/citools/remotegate`; process lifetime and locking are tested in
  `go/cmd/gate-supervisor`. Native Linux transport contracts exercise the real driver and supervisor for
  environment isolation, failure cleanup, process-group cancellation and lock handoff. Their SSH and project Go
  commands are stand-ins. The Python transport fixture and shard wrapper tests are retired. Invalid timeout values are rejected before contacting a host.

## Gate on push, the merge signal (T-1828, M41466)

For a project with a non-empty `gate_cmd`, the tick (`gate_push_tick`, once a minute, before `tick_gate`) does three things:

- **Queue**: an `in_review` task whose PR head on origin has no `gate_runs` row gets one `queued` run (no second one while a run of
  that PR is queued or running). `tick_gate` launches it within `gate_max_parallel` (default 1). A new push is a new head and gets
  its own run once the earlier one finished.
- **Note**: each finished run (pass, fail, error) is written once to the task as a note: `local gate PASS|FAIL|ERROR on head <full
  sha> (run #N); log <path>`. A fail or error adds the run's note.
- **Signal**: `judge_pr_ready` and the mechanical merger already read a `gate_runs` pass on the exact PR head; GitHub checks that are
  still pending do not block, a red check or a missing/pending check named in `projects.required_checks` still does (T-1634).
  Review does not wait for GitHub checks either (docs/review-autospawn.md). GitHub CI keeps running; the push run on main stays the
  safety net for bisect and revert.

The director's merge-ready report to the boss lists: reviewer PASS, QA PASS, local gate PASS on head <sha> (roles/director.md S4).
A project with an empty `gate_cmd` is unchanged.

## `pr_gate_cmd` (PR heads) and `gate_cmd` (main)

For `ci_gate none` projects (native Go runner, see `docs/judge-ci-gate.md`), `projects.pr_gate_cmd` is an optional command that tests a PR head instead of `gate_cmd`; main still runs the full `gate_cmd` after each merge. Empty means PR heads run `gate_cmd`. It shares `gate_timeout_s`. The DB column is added on the first open by the native runner.

Owner switch (not done by any task; run it once after merge, per project). Replace `make test-pr` with the project's tested focused command:

    sqlite3 "$FACTORY_DB" "UPDATE projects SET pr_gate_cmd='make test-pr' WHERE id='<project>'"

Switch off: `UPDATE projects SET pr_gate_cmd='' WHERE id='<project>'`. A change drops the queued or finished PR job of the old command.

Cached local results include the tested command and timeout. Changing either makes the PR pending until the new command passes; older results without this provenance are tested again. Existing infrastructure and exhausted-timeout holds still require owner recovery.

# Local gate

Project gates that run on your own machines. How the runner uses them: [judge-ci-gate.md](judge-ci-gate.md#go-runner) and [option-b-runner.md](option-b-runner.md).

## Native PR validation

From the committed PR worktree:

    hivemill affected --base origin/main --run
    hivemill affected --base origin/main --list

The command tests all Go packages in the root or nested `go/` module, including
reverse dependencies and external test packages. List mode prints `./...` and
runs nothing. A deadline or incomplete test run is a failure, never a pass left
for CI to decide. 

For merge decisions, configure the project gate to use the owner-installed
`ci/local_go_gate.sh` outside the PR checkout. That gate checks formatting and vet,
runs Go tests through the baseline comparison helper, and reports infrastructure
or baseline failures distinctly from regressions. Project gates for other languages
continue to use their explicitly configured command.

## Native scheduling and resource limits

The runner schedules local CI for projects using `ci_gate=none`; this selects
local validation, not a bypass. `gate_cmd` supplies the project's trusted gate;
`pr_gate_cmd`, when set, overrides it for PR heads. Main still uses `gate_cmd`.
Install the gate outside the PR checkout so the PR cannot replace its own gate.

PR and main jobs run on a `session_machines` machine that shares this machine's
files (not clone mode, and it sees the project clone at the same path): the run's
own machine when it has a free slot, else the shared machine with the most free
slots, else this machine. Slots are counted per machine. A shared machine that
fails its placement probe is skipped. A job that was confirmed started and then
disappeared without a result can be queued again on another machine.

The scheduler writes a checkout record before preparing the worktree and a
launch record before invoking the wrapper. Check `hivemill health` after a
timeout, disconnect or daemon restart.

* **Preparing** means the wrapper has not been invoked. Verify that the checkout
  operation has ended and check the exact head before attempting recovery.
* **Launch unknown** means the runner lacks a durable receipt. Verify the
  original machine, checkout, process identity and result for this job. An
  absent PID, a reachable machine or a result file alone cannot prove which
  attempt finished. Older `StartLost` records without a start time count too.

An interrupted start keeps its checkout and its slot. The scheduler records a
`ci_gate.start_held` event when it first sees the hold. It remains pending
across passes and restarts. The runner will neither repeat the launch nor
use an unverified result. Preserve the job file under `state/hivemill/localci/`
for operator reconciliation. Keep older runners away from unresolved records.
Automatic relocation of an interrupted checkout is deferred.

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
runner's job records.
Do not add another slot-waiting shell loop around `ci/local_go_gate.sh`.

A gate exit 75 (gate infrastructure failure) is retried once per head on another
machine before the run is held: a job that failed on a clone-mode machine runs
again here, from the run's mirror, and the runner emits `ci_gate.infra_retry`
with `from` and `to`. A second exit 75 at that head, or a run whose code is on
no other machine (a shared-home run), is held as before, with a reason naming
each attempt. A run held only for this does not count toward `max_waiting`.
Exit 76 (baseline failure) is held without a retry.

Task sessions run targeted checks and leave the full
gate and CI watching to the runner. See [tests-and-ci.md](tests-and-ci.md).

## Remote gate over ssh (T-1633)

`ci/remote_gate.sh` runs the Go coverage of `.github/workflows/tests.yml` for the gate tree on a remote ssh host
(`GATE_REMOTE_HOST`, an ssh alias; a 16-CPU test box) instead of on this box. Use it as the project's gate command (`hivemill project add ... --gate`), naming the script in the main checkout, so a PR cannot edit its own gate:

    GATE_REMOTE_HOST=<alias> bash /path/to/main/checkout/ci/remote_gate.sh

- **What runs**: the script header maps each step to its tests.yml job: toolchain, go module download / gofmt / vet /
  `test -race` / build, guard-build (`cmd/worker-guard` alone, `GOPROXY=off`) and docs-check (`ci-tier docs-check`, built
  from the base tree), repository hygiene and the generic scrub scan. It is stronger than CI:
  no tier (everything runs every time) and always `-race`.
  Not covered: ci-tier (nothing to classify) and the test-count gate (`--count` only prints the count; the runner does not compare it).
  `--plan` prints the steps.
- **What is shipped**: the tracked files of the gate tree (`git ls-files -z | tar --null --no-recursion -T -`; not
  `git archive`, which obeys the PR's own `.gitattributes`: `export-ignore` could hide a test module from the gate and
  `export-subst` could rewrite files). Right before shipping the script re-checks that `HEAD` is still the recorded head
  and that nothing is staged, modified or deleted, and refuses otherwise. `git archive` of the base (merge base of HEAD with
  `refs/factory-judge/main`, else `origin/main`; its parent when that is HEAD itself; no merge base is refused;
  `GATE_BASE` overrides) for the jobs that compare with the
  base, and one file of the main checkout (`ci/remote_gate_driver.sh`).
  Nothing else: no `.git`, gh token, `~/.ssh`, `~/.claude` or hivemill database. ssh runs with `BatchMode=yes`, `SendEnv=-*`,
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
- **Local mode**: `GATE_REMOTE_HOST=local` runs the same driver on the box that runs the gate, with no ssh.
  Use it when the runner already is on the test host. Shipping, `env -i`, the CPU and RAM cap, the lock and cleanup are
  the same; the run dir is `<root>/fg-XXXXXX` and the lock is the caller's `~/factory-gate/.lock`.
- **Count**: `--count` prints the Go test count of the gate tree (lines matching `^func Test` in the tracked
  `go/**/*_test.go`) as its last line, locally (no ssh). 
- **SSH key**: the key for the remote host must be a file key usable without an agent.
- **Access**: this box needs a `Host <alias>` ssh client entry and its key in the remote host's `authorized_keys`.
  `GATE_REMOTE_HOST` is set in the project's `gate_cmd`, never in this repo, and is refused unless it is a plain host name.
- **Toolchain on the remote host**: the `toolchain` step fails unless `go env GOVERSION` equals the
  `toolchain` line of `go/go.mod`, and zsh and gcc (cgo for `-race`) exist. It never installs anything.
- **Trust limit**: the remote side has no sandbox. PR code runs as the remote ssh user, so it can write the shared Go
  caches (`~/go/pkg/mod`, `~/.cache/factory-gate/go-build`) and the Go toolchain under `~/.local/go` (reached through the
  symlink), and so poison later runs. Use a dedicated remote user that owns nothing else, and wipe its caches if a run
  is suspect.

### Running on the gate host itself (T-1773)

- `GATE_REMOTE_HOST` equal to this machine's `hostname -s` or `hostname` runs the gate locally (same as `local`): no ssh to
  ourselves, no `~/.ssh/config` alias or host key needed. The log says `is this host: running locally, no ssh`.
- `GATE_RUN_ROOTS="/var/tmp /tmp"` (space separated) overrides the run root candidates; the pick still needs a disk-backed,
  socket-short dir.
- The `toolchain` step log has an `nsbox:` line: user namespaces available (nsbox-dependent tests run) or unavailable with
  the reason (those tests skip with `user namespaces unavailable`). Native preflight, run-root selection (disk preference and socket-path limits), and sandbox availability diagnostics are tested in `go/internal/citools/remotegate`; process lifetime and locking are tested in
  `go/cmd/gate-supervisor`. Native Linux transport contracts exercise the real driver and supervisor for
  environment isolation, failure cleanup, process-group cancellation and lock handoff. Their SSH and project Go
  commands are stand-ins. Invalid timeout values are rejected before contacting a host.

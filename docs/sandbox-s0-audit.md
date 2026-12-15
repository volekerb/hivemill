# Sandbox S0 audit: what a task run can reach today

Audit for goal G-086, step S0 (task T-2394), 8 December 2026, against commit `1e019c2ee`. Documentation only: nothing
was installed, configured or changed. The decision that follows from it is
[ADR 0011](adr/0011-task-isolation-boundary.md) (Proposed). S1 to S7 are not approved for implementation.

Paths without a directory are in `go/internal/hm/`. Line numbers are those of the audited commit.

## Baseline

**Result: no launch path has an OS-enforced boundary.** Every path runs as the account that runs the factory, or as
the ssh user of a worker machine. Nothing in the launch code creates a namespace, changes user, applies a Seatbelt
profile or sets a CPU, memory, process or disk limit. A search of `systemd/`, `launchd/`, `ci/`, `go/internal/hm` and
`go/cmd/gate-supervisor` for `MemoryMax`, `TasksMax`, `CPUQuota`, `ulimit`, `cgroup`, `Setrlimit`, `NoNewPrivileges`
and `ProtectHome` found no limit being set. [SECURITY.md](../SECURITY.md) ("Known limits") says the same. The one CPU
cap is in the optional remote gate script (below): a scheduling cap, not a boundary.

Linux and macOS take the same launch code: the files below have no platform branch for isolation. They differ in how
the runner reads the process table during cleanup (`/proc` on Linux, `ps` and `lsof` on macOS, `reap_unix.go:19-181`),
and in how it makes the task clone: macOS first tries a copy-on-write clone of a base checkout and falls back to the
`git clone --shared` that Linux uses (`run.go:592-613`).

**Cleanup, on the coordinator.** Local sessions, proofs, gate commands and run CI jobs carry a run marker. When the
run ends the runner signals the recorded process groups, and processes whose working directory is in the run's clone,
if they carry that marker (`reap.go:15-22`, `reap.go:176-276`). This is lifetime management, not confinement: a process
that leaves both the recorded group and the clone, or drops the marker from its environment, is not found. **On a
session machine this does not apply:** remote proofs and CI jobs are started without the marker
(`proofrun.go:179-181`, `localjob.go:255-259`), and the worktree scan is skipped (`reap.go:182-184`), so nothing looks
for a background process they leave behind. Not every deadline reaches that machine either. Queued CI jobs are killed
there (`localjob.go:359-370`), shared-home proofs run under `timeout` where it exists (`proofrun.go:30-37`), and
base-commit re-runs and required checks under a bounded helper (`boundedproof.go:22-29`, `required_checks.go:169`). On
a clone-mode machine the other proofs, the `gate_cmd` and `affected --run` have a deadline only on the ssh client
(`clonemachine.go:173-179`), so a hung command can keep running there.

### Task session

| Property | Effective today | Decided at |
|---|---|---|
| Identity | The runner's account. `hc run --bg ... sh <script>` starts `env -i ... claude`; no user change or wrapper that confines | `session.go:182-185`, `session.go:244-263` |
| Filesystem and mounts | The host filesystem, with no mounts. The working directory is the task clone, made with `git clone --shared`, so it borrows objects from the project repository (macOS tries a copy-on-write clone first). `--add-dir` names the whole factory home | `run.go:592-613`, `session.go:150-152` |
| Credentials reachable | `HOME` is the account's real home, so its Claude login, `gh` login, ssh keys, factory token files and factory database are readable by any process the session starts | `session_env.go:17-23` |
| Optional GitHub wrapper | Off unless config `worker_gh_roles` names the role. It redirects `gh` and git to a token file through environment variables; the same account can still read every other credential | `session_credentials.go:116-190`, `go/internal/workercred/setup.go:104-110` |
| Network egress | Unrestricted | no code limits it |
| Process and resource limits | None. Machine memory and load only decide where a run is placed | `placement.go:172`, `placement.go:280-310` |
| What does restrict it | `env -i` with a fixed variable list; Claude permission rules (prefix matching, mode `auto`); the worker guard hook; no MCP servers | `session.go:92`, `session.go:150-185`, `roles/hivemill/task.json.in:5-208` |

The permission rules allow `go test` and `go run` (`roles/hivemill/task.json.in:130-147`). Either executes arbitrary
code that the session wrote, and no permission rule or hook sees what that code does.

Sessions on the coordinator share `GOCACHE` and `GOTMPDIR`; for a session placed on another machine those variables
are removed, so it uses that user's defaults (`session_env.go:17-41`).

### Judge session

| Property | Effective today | Decided at |
|---|---|---|
| Identity | Same as the task session; same `StartSession` | `judge.go:339-343` |
| Filesystem and mounts | The **same clone the task session wrote** is its working directory | `judge.go:339-343` |
| Credentials reachable | Same as the task session; the `judge` role is in the default read-write token list when the wrapper is on | `session_credentials.go:151` |
| Network egress | Unrestricted | no code limits it |
| Process and resource limits | None | |
| What does restrict it | Rules also deny `Edit`, `Write`, `git commit` and `git push`; guard runs with reviewer rules; `go test` and `go run` stay allowed | `roles/hivemill/task-judge.json.in:40-47` |

### Proof commands

The `test:` and `cmd:` proofs are re-run by the runner, not by a Claude session, so no permission rule or hook applies.

| Property | Effective today | Decided at |
|---|---|---|
| Identity | The runner's account (locally) or the worker's user | `proofrun.go:173`, `proofrun.go:179-181` |
| Filesystem and mounts | `bash -c` in the run clone, with the whole filesystem of that account | `gate.go:339-409` |
| Credentials reachable | Local: the runner's environment minus `CLAUDE*`, `GH_TOKEN` and `GITHUB_TOKEN`, so other variables and agent sockets pass through, and all files stay readable | `gate.go:320-329`, `proofrun.go:173` |
| Network egress | Unrestricted | no code limits it |
| Process and resource limits | Time only: 15 minutes, 10 on a shared-home worker; see Cleanup for what reaches a remote machine | `proofrun.go:15-21`, `proofrun.go:30-37` |

A proof can change machines. For a shared-home run, one that cannot run on its worker moves to another session machine
or to the coordinator, and one cut at the 10-minute worker limit is run again on the coordinator
(`proofrun.go:86-158`). A required-isolation policy has to cover every fallback target.

### Gate commands in the Stop hook

When a session stops, the gate runs code from the run's clone: on the coordinator, or on the session machine for a
clone-mode run (`clonemachine.go:151-156`). These are launch paths of their own, separate from the queued CI job
below.

| Command | When | Decided at |
|---|---|---|
| The project's `gate_cmd` | CI gate is not `none`, tier above T0 | `gate.go:790-794`, `projectgate.go:133-141` |
| `hivemill affected --run` (runs the clone's Go tests) | Same, with no `gate_cmd` | `gate.go:795-801`, `gate.go:556-568` |
| Required checks listed on the base branch | The project lists any | `gate.go:805-809`, `required_checks.go:169` |
| Failed proofs re-run on a base-commit checkout | A proof failed | `gate.go:470-492` |

They have the identity, files and network of the proofs above, with a time limit and no other limit.

### CI gate job

| Property | Effective today | Decided at |
|---|---|---|
| Identity | The runner's account or the worker's user | `localjob.go:255-284` |
| Filesystem and mounts | A detached `git worktree` of the task clone under the factory state directory; it shares that clone's git directory. The gate command runs through `bash -c` | `localjob.go:80`, `localjob.go:225-234` |
| Credentials reachable | Local: as for proofs, also without the caller's `FACTORY_*` and `WORKER_GUARD_*` variables. A run's job gets its own run marker; a main-branch job gets none. Files stay readable | `localjob.go:272-288`, `localjob.go:341-348` |
| Network egress | Unrestricted | no code limits it |
| Process and resource limits | A deadline that kills the process group, and a number of concurrent slots. `setsid` and `flock` manage lifetime, not access | `localjob.go:84-112`, `localjob.go:507-528`, `localjob.go:718-745` |
| Output | The log is redacted before a tail is posted to the PR | `localjob.go:1018-1040`, `cigate.go:206-281` |

This queued job is used only when the project's CI gate is `none`.

**Remote gate over ssh.** A `gate_cmd` may be `ci/remote_gate.sh` ([local-gate.md](local-gate.md)). It runs wherever
the gate or job runs, so for a clone-mode run on the session machine. In ssh mode it connects to another host with an
ssh file key (which that machine then needs), ships the tree and runs the tests there as the ssh user, with no sandbox.
It caps that run at 8 CPUs (`ci/remote_gate_driver.sh:139-142`). This mode needs network access and the key, which a
no-network, no-credential boundary around the gate command would block. In local mode (`GATE_REMOTE_HOST=local`, or this
machine's own host name) the tests run on the same machine with no ssh or key (`ci/remote_gate.sh:118-126`); only the
module download step needs the network (`ci/remote_gate_driver.sh:249`).

### Recovery and resume

| Property | Effective today | Decided at |
|---|---|---|
| Identity, files, credentials, network, limits | The same as the first launch: `resumeSession` calls `StartSession` with `--resume`, the same environment and settings | `resilience.go:102-133`, `session.go:153-155` |

There is no recorded policy to compare against, so a resume cannot detect that it runs with less isolation than the
first attempt. Today there is none to lose.

### Remote placement

| Property | Shared-home worker | Clone-mode machine |
|---|---|---|
| Identity | The worker's user, started by `hc run --on` (`session.go:244-263`) | The ssh user (`clonemachine.go:95-109`) |
| Filesystem | The factory home, checkouts and `~/.claude/projects` are shared with the coordinator; `hivemill` forwards to the coordinator over ssh (`placement.go:17-22`) | Its own clone; the whole filesystem of the ssh user |
| Credentials reachable | Whatever that user holds, plus the shared directories and the ssh login back to the coordinator | Whatever that user holds. The coordinator's environment is not sent (`clonemachine.go:101-109`); `CLAUDE*` and GitHub token variables are unset for commands (`clonemachine.go:169`) |
| Network egress | Unrestricted | Unrestricted |
| Limits | None; the memory floor and load only choose the machine (`placement.go:172`) | None; CI jobs have the same time limit (`localjob.go:255-266`) |

The judge runs on the coordinator, except for clone-mode runs (`resilience.go:117-120`). Planner and boss sessions
use the same `StartSession` (`planner.go:100`, `boss.go:273`); they are outside the five paths in scope.

### Earlier sandbox work, reconciled

The Python factory and the Go packages `go/internal/sandbox` and `go/internal/spawn` were removed
(`fa4dec124`, `4b3c62523`; [old-chain-deletion-map.md](old-chain-deletion-map.md)).

| Claim | Source | Today |
|---|---|---|
| Worker panes run inside `nsbox`/`workerbox` namespace profiles | ADR 0002, ADR 0006 | **Stale.** Removed with the old chain; no replacement |
| `factory test` runs tests in a hardened testbox with no network | ADR 0002, ADR 0006 | **Stale.** No such command in this repository |
| `GOPROXY=off` is set for workers | ADR 0006 | **Stale.** `sessionEnv` does not set it |
| A `test_sandbox` setting moves tests into the sandbox | ADR 0002, console settings | **Stale and misleading.** The guard still reads it (`go/internal/guard/commands.go:371-440`): set to `1`, it only refuses bare test runners, `go test` included, and tells the agent to use the removed `factory test`. The console still shows "1 = tests run in the sandbox" (`obs_settings_guard.go:388-389`). The default is `0` (`guardexport.go:46`). It is not a boundary |
| Test runs are grouped under a cgroup parent with limits | ADR 0002 | **Not present.** Only `test_cgroup` rows remain in test fixture data; no code sets a cgroup |
| The docker socket is a root-equivalent hole for same-uid namespace profiles | ADR 0002 | **Still true** of the account: on the audit host it is in the `docker` group. A deny rule on the `docker` command prefix does not stop a program from opening the socket |
| `newuidmap` is installed; `/dev/kvm` is not accessible to the account | ADR 0002, ADR 0006 | **Still true** on the audit host |
| `bwrap` is not available | ADR 0006, [option-b-runner.md](option-b-runner.md) | **Stale.** `bwrap` 0.12.0 is installed in the account's own `~/.local/bin` |
| `go test` is denied to workers by the permission check; add it to the allow list | ADR 0006 | **Built.** The task and judge settings allow it |
| macOS: separate `_hivemill_ro`/`_hivemill_rw` users, sudoers and Seatbelt, with a fail-closed preflight | ADR 0003 (Proposed) | **Built, never wired.** `go/internal/macbox` and its two commands exist; the runner does not import them. Its profiles are for the old roles, not `task`/`task-judge` |
| macOS facts: `sandbox-exec` works, does not nest, and the Claude login is a Keychain item | ADR 0003 | **Not re-checked.** No Mac was used in this audit |
| A `docs/worker-sandbox.md` page describes the profiles | ADR 0003 | **Stale.** The file does not exist |
| Unix socket paths are sized for `go/internal/sandbox` | [local-gate.md](local-gate.md) | **Stale** package reference; `unasked.go:22` also still lists the removed path |
| There is no sandbox; the guard is a tripwire; the remote CI side is not sandboxed | [SECURITY.md](../SECURITY.md), README, [worker-guard.md](worker-guard.md), local-gate.md | **Still true** |

The stale items outside this task's four files are left as they are; the PR graph below fixes them in S4 and S7.

## Threat model

**Actors** (from SECURITY.md): an agent that makes a mistake; an agent that follows injected instructions from a
task, a repository, a web page or a log; the author of an outside change whose code the factory builds or tests.

**Assets:** the owner's home (Claude login, `gh` login, ssh keys, factory tokens), the factory database and state,
other projects' repositories, the host and its control sockets (container daemon, terminal multiplexer, ssh agent),
the coordinator login held by worker machines, and the machine's memory, CPU and disk.

| # | Threat | Reachable today | Required control | Left over after the control |
|---|---|---|---|---|
| T1 | Code run by tests, proofs or the gate reads owner credentials | Yes, all paths | Owner home is not mounted | Credentials deliberately given to the run |
| T2 | That code writes outside its workspace: factory database, other repositories, shell profile, guard binary | Yes | Writable mounts are the workspace and scratch only | Whatever the broker lets the run ask for |
| T3 | Data leaves over the network | Yes | No network by default; a host-side proxy with an allowlist | Exfiltration through an allowed destination (model API, GitHub, package mirror) |
| T4 | Escalation through a control socket or privileged group (`docker`, `sudo`, terminal socket, ssh agent) | Yes | Sockets not mounted; no setuid privilege inside | Kernel vulnerabilities |
| T5 | Resource exhaustion starves the factory | Yes | cgroup memory, process and CPU limits; deadlines | Disk, unless the filesystem can bound it |
| T6 | The run plants code that is later executed outside it: filters and other command settings in the clone's git config, hooks or `core.fsmonitor` where they are not overridden, poisoned build cache, settings files | Yes: the build cache is shared. The runner's local git disables hooks and `core.fsmonitor` (`go/internal/gitx/gitx.go:106-111`); its remote git (`clonemachine.go:158-165`) and the git for the base-commit checkout (`gate.go:434`, `gate.go:477`) disable only hooks; git started by gate scripts and proofs has neither override | The runner treats everything the run wrote as data: it never runs git there with the run's config, and caches are per run or read-only | Bugs in the parsers that read that data |
| T7 | The task session influences its own judge through the shared clone | Yes | The judge gets a fresh checkout of the pushed commit | Content of the diff itself (prompt injection) |
| T8 | A resumed, remote or unsupported run silently executes on the host | Yes (host is the only mode) | Isolation is recorded per attempt; "required" fails closed | An explicit, visible unsandboxed mode |
| T9 | Processes survive the run | Partly: on the coordinator, marked processes are reaped at run end and one that sheds the group, directory or marker survives; on session machines, leftovers of proofs and CI are not looked for, and some clone-mode commands outlive their deadline | Kill the whole cgroup | Nothing known |

**Out of scope:** a hostile owner account, a compromised kernel or hardware, the model provider, and review quality
(whether the judge accepts a bad change is not an isolation question).

## Platform matrix

### What each boundary needs and does

| | Dedicated worker account | Namespaces or rootless containers | VMs |
|---|---|---|---|
| Linux | `useradd` once, with root; the account must not be in `sudo` or `docker` | Unprivileged user namespaces (work on the audit host; some distributions restrict them). `bwrap` needs no daemon or image. Rootless containers also need an engine and images | KVM access (the audit account has none), a VM monitor, a kernel and root filesystem, a network helper that needs privilege |
| macOS | `sysadminctl` and a sudoers rule, with root (ADR 0003, untested) | No equivalent. Seatbelt (`sandbox-exec`) is deprecated and does not nest (ADR 0003) | Virtualization.framework; Apple's `container` tool needs Apple silicon and macOS 26 (ADR 0003) |
| Remote machines | The same setup on every machine | The same probe and backend on every Linux machine; no root per run | KVM on every machine; often unavailable inside a rented VM (estimate: depends on the provider offering nested virtualization) |
| Stops | Reading or writing owner files whose modes deny other users; signalling owner processes | T1, T2, T4, T9; T3 with a network namespace; T5 with cgroup limits | The same as namespaces, plus kernel escapes from the guest |
| Does not stop | Network; world-readable files; one run reading another under the same account; resource exhaustion | Kernel vulnerabilities; anything mounted in; exfiltration through allowed destinations | Exfiltration through allowed destinations; anything shared or passed into the guest |

T6, T7 and T8 are not solved by any of the three: they are rules the runner has to follow.

### Startup overhead

Measured on the audit host (Linux 6.12, 8 CPUs, 11.6 GiB RAM), 50 runs each of `/usr/bin/true`, wall time from a
Python parent:

| Launch | Median | p90 |
|---|---|---|
| none (plain process) | 0.35 ms | 0.43 ms |
| `unshare -r -m` | 0.85 ms | 0.99 ms |
| `unshare -r -n -m --pid --fork --mount-proc` | 1.37 ms | 1.47 ms |
| `bwrap --unshare-all --die-with-parent`, read-only `/usr`, `/proc`, `/dev`, tmpfs `/tmp` | 2.52 ms | 2.79 ms |

Not measured, so these are estimates:

| Boundary | Estimate | Source |
|---|---|---|
| Dedicated account (`sudo -u` per launch) | no noticeable start cost | ADR 0003 comparison table, marked untested there; `sudo` is denied to sessions |
| cgroup scope setup | tens of ms | ADR 0002 |
| Rootless container start | 150 to 400 ms | ADR 0002 ("typical"); not installed |
| MicroVM | about 125 ms to guest user space, 0.3 to 1 s with a root filesystem | ADR 0002; not installed |
| VM cloned for each run | 10 to 60 s | ADR 0002 |
| MicroVM memory floor | 128 MiB for a minimal guest; a Go build needs far more | Firecracker design document, quoted in ADR 0006 |

The larger cost of any boundary is likely a cold build cache, not process start: ADR 0006 recorded about 11 s for a
cold, tiny `go test -race` inside the old profile. S3 has to measure it for the cache layout it picks, and S7 has to
measure task wall time and merge turnaround.

## Backend decision

**Linux, local and remote: unprivileged namespaces started by `bwrap`, cgroup v2 limits, no network except a
host-side allowlist proxy, and a host-side broker for the few actions that need factory state or credentials.**
**macOS: no native backend; work that requires isolation goes to a Linux worker or is refused.** Reasons and
alternatives are in [ADR 0011](adr/0011-task-isolation-boundary.md).

This is a recommendation until the owner accepts the ADR. A dedicated worker account that is in neither `sudo` nor
`docker` is a useful interim control and extra layer, but it leaves network and resources open, so it does not meet
the G-086 success criteria alone.

Known gaps of the chosen backend, which S3 must report as unsupported rather than assume:

- **Disk.** The audit host delegates the `cpu`, `memory` and `pids` controllers to the user manager, not `io`, and
  namespaces set no disk quota. A tmpfs can be sized but counts against memory.
- **cgroup setup.** It was not exercised: `systemd-run` is blocked for sessions.
- **The `bwrap` binary** on the audit host is user-installed. The runner must use a copy the run cannot write, and a
  distribution package is preferable (an owner machine change).
- **Shared-home workers** share the factory home with the coordinator. A required-isolation run must either use clone
  mode or mount none of those shared paths.

## S1-S7 PR graph

Each row is one PR with one behaviour, at most about 300 changed lines with tests. None is approved yet. Task numbers
are the existing drafts.

| PR | Task | Behaviour | Depends on |
|---|---|---|---|
| 1a | S1, T-2395 | Typed launch policy (mounts, cwd, network, credentials, limits, deadline) and its validation | ADR 0011 accepted |
| 1b | S1 | Executor interface; task, judge and resume launches go through a `host` executor, no change in behaviour | 1a |
| 1c | S1 | Proof, Stop-hook gate and CI job launches, local and remote, go through the executor | 1b |
| 1d | S1 | Record requested and effective mode, policy version and backend for each attempt (schema change) | 1b |
| 1e | S1 | "Required" isolation refuses to launch without a capable backend; unsandboxed mode is explicit and shown | 1c, 1d |
| 2a | S2, T-2396 | The runner treats a run's clone as data: no run-controlled git config or hooks on the host (T6) | 1e |
| 2b | S2 | Broker on a per-run unix socket with a fixed verb list; caller bound to one run | 1e |
| 2c | S2 | Guard and Stop hooks and `hivemill` calls from a session use the broker, not the database | 2b |
| 2d | S2 | Push and PR creation happen in the broker; no GitHub write token inside | 2a, 2b |
| 2e | S2 | Claude authentication delivered to sessions only, from an owner-made worker token | 1e |
| 2f | S2 | Egress proxy: allowlist per role and phase, denials logged | 1e |
| 3a | S3, T-2397 | `bwrap` capability probe and argument builder; unsupported hosts and limits are reported | 1e, 2f |
| 3b | S3 | Mount sets per role: writable clone for the task, a read-only fresh checkout of the pushed commit for the judge, read-only toolchain and shared objects, per-run cache | 2a, 3a |
| 3c | S3 | Provisioning phase with registry access, then proofs and CI with no network and no credentials | 2f, 3b |
| 3d | S3 | Sessions run inside the backend with the proxy and broker sockets; terminal visibility and cancel still work | 2c, 2d, 2e, 3b |
| 3e | S3 | cgroup memory, process and CPU limits; limit hits are reported as such | 3a |
| 4a | S4, T-2399 | Evidence written outside the boundary, keyed by task, attempt, commit, policy and instance | 3c, 3d |
| 4b | S4 | Console shows start, stop, denials, timeouts, limit hits and cleanup; fix the `test_sandbox` note and retire the setting | 4a |
| 4c | S4 | Redaction and retention for boundary logs; replay with synthetic inputs | 4a |
| 5a | S5, T-2400 | Completion, cancel and timeout kill the whole cgroup, with the deadline enforced on the machine that runs it | 3d, 3e |
| 5b | S5 | Ownership record per instance; idempotent removal of only owned scratch, mounts and temporary credentials | 5a |
| 5c | S5 | After a restart or a lost worker, find and clean orphans, keeping logs and unmerged work | 5b |
| 6a | S6, T-2401 | Each machine reports its capabilities; neither placement nor a proof fallback puts required work on one that lacks them | 1e, 5c |
| 6b | S6 | The Linux backend on remote clone-mode machines, with broker and proxy reachable from there | 3d, 6a |
| 6c | S6 | macOS route: required work goes to a Linux worker or is refused with the reason | 6a, 6b |
| 6d | S6 | Remote gate under required isolation: the transport runs outside the boundary (on a clone-mode machine too), the tests inside the backend on the gate host | 6b |
| 7a | S7, T-2403 | Boundary canaries with disposable fixtures and canary credentials (T1 to T9) | 3e, 4a, 5c, 6c, 6d |
| 7b | S7 | Measure start time, task wall time, CI and merge turnaround, resource use and cleanup residue | 7a |
| 7c | S7 | Opt-in per project, then per worker; rollback holds required jobs instead of running them on the host | 7a |
| 7d | S7 | SECURITY.md, setup docs, console and release text state the observed guarantees; remove stale sandbox references | 7b, 7c |

## Launch paths at HEAD

Added for task T-2506, 15 December 2026, against commit `9b5579a9a`. The audit above was made at `1e019c2ee`; this
section and the two after it re-check the launch code at the newer commit. Documentation only: nothing was installed,
configured or changed. Start point: a search of `go/internal/hm`, `go/internal/install` and `go/cmd` for `exec.Command`
and `CommandContext`. Paths without a directory are in `go/internal/hm/`. In these three sections "HEAD" is `9b5579a9a`
and every line number is that commit's, not the one in the first paragraph. The gate, proof dry run and project gate
rows share launch sites (`projectgate.go`); they are listed apart because each is reached from a different caller, so
count call sites, not rows. The Baseline and the sections before this one cite `1e019c2ee`, so the same code has
different line numbers there (for example `execProjectGateAt` is `projectgate.go:133-141` there). On a clone-mode
machine `execProjectGateAt` also passes `GATE_TIMEOUT_S` to the gate command; that is a value the command may read, not a
limit the runner enforces, so the Baseline statement that only the ssh client has a deadline still holds.

"Whose code" is the code the process can run: the runner's own, the base branch, or the task branch (code a model
wrote). "Executor" says whether ADR 0011 decision 2 ("all paths go through one executor") has to cover the row: yes when
the process can run task-branch or model-written code, or hold a credential.

| Path | File and function | What it runs | Whose code | Credentials and network | Must use the executor |
|---|---|---|---|---|---|
| task session | `session.go` `StartSession` (`hc run --bg`, `env -i ... claude`) | A Claude session with shell tools in the task clone | Task branch, and whatever the model writes | The account's real home, so its logins and keys; open network | Yes |
| judge | `judge.go:350` `StartSession` | A Claude session in the clone the task session wrote | Task branch | As the task session | Yes |
| gate (Stop hook) | `gate.go` `rerunProofs` (bash at `gate.go:386-403`), `execProjectGateAt` in `projectgate.go`, `required_checks.go:169` | Proofs, `gate_cmd`, required checks, `affected --run`, base-commit re-runs | Task branch; required checks come from the base branch | Runner environment minus Claude and GitHub token variables; open network; all files readable | Yes |
| proof dry run | `proofdryrun.go` `DryRunProof` (`bash -c` through `runCtxAttr`); `projectgate.go` `DryRunProjectGate` for a proposed gate | One proof, or a proposed gate command, when a task is filed or a gate is replaced | Base branch checkout, but the command text comes from a task spec or the owner | `jobEnv()` (no Claude, GitHub, `FACTORY_` or guard variables); open network | Yes |
| main CI | `mainci.go` `queueMainCI` builds a `ciJob` (`Main` set, `Clone` is the project repository); `keepFailingOutput` (`mainci.go:469-504`) runs `bash -c` and `tail` in the job's checkout | The project's gate command on the merged base head, as a queued local job | Base branch (after merge, so it includes merged task code) | `jobEnv()`; open network; no run marker | Yes |
| review stage | `review.go` `reviewJob`: no direct launch. It builds a `ciJob` with `Review = true` and queues it | The project's review command, in a fresh detached checkout of the gated head | Task branch head; the command itself is project configuration | Job environment plus `HIVEMILL_PR`, `HIVEMILL_PR_URL`, `HIVEMILL_HEAD`, `HIVEMILL_BASE` and `HIVEMILL_TASK`; a headless reviewer needs the model API, so it needs credentials and network | Yes |
| local jobs | `localjob.go:117` `exec.Command` with `setsid` and a `flock` file; `localjob.go:724` for the machine-size probe | Every queued job: run CI gate, main CI, review stage | Task branch or base branch, by job | `jobEnv()`; open network; time limit and slot count only | Yes |
| self-update build | `selfupdate.go:183` and `:194` `Tools.Sh` (`go build` of `hivemill` and `worker-guard` in a detached worktree of the target commit) | A compiler run over the target commit | Base branch (a commit of the project's own repository); build steps and generators run code | Runner environment through `goBuildEnv(os.Environ())`; the module download needs the network | No. Runner code; listed so the policy says why it is out |
| planner | `planner.go:100` `StartSession` (role `planner`) | A long-lived Claude session whose working directory is a per-role directory under the factory state directory (`planner.go:93`), next to the database and run records | Runner configuration and what the model writes | As the task session; its working directory is not a task clone | Yes if it keeps shell tools; decide, do not assume |
| boss | `boss.go:274` `StartSession` (role boss) | A long-lived Claude session in a per-role directory under the factory state directory (`boss.go:267`) | As the planner | As the task session | As the planner |
| project gate | `projectgate.go:103` (`DryRunProjectGate`), `projectgate.go:171` (`execProjectGateAt`) | The project's `gate_cmd` with `bash -c`; local with a run marker, remote through `place.sh` | Task branch | `cleanEnv()`; on a clone-mode machine run under `env GATE_TIMEOUT_S=`; open network | Yes. Same launch as the gate row |
| release task | `releasetask.go:625` `runReleaseCmd` (no shell; `releaseArgv` splits the text); started detached at `releasetask.go:228` as `hivemill release-run` | The project's `release_cmd`, in a fresh worktree of the base branch, twice (dry run, then real) | Base branch plus the project's configuration | Cleaned environment, plus whatever the command expands from the home (signing identity, upload credentials, `secretstore.go` on a Mac); open network | Decide: it needs credentials by design, so it cannot take a no-credential profile |
| remote placement | `placement.go` (`hc exec --on` probes at `:327`), `clonemachine.go:101-179` `rsh` and `place.sh` over ssh, `session.go:244-263` `hc run --on` | The same launches as above, on another machine | As the row it carries | The worker's user or the ssh user; open network | Yes: every fallback target as well |

Other launches found in the search, none of which runs task-branch code: `merge.go:1572` and `:1588` (`bash -n` and
`type`, which parse text), `spec.go:255` (`bash -n`), `tools.go:86` (the shared `git` and `gh` wrapper),
`caps.go:129-133` and `load.go` (`sysctl`, `vm_stat`), `obs_pull.go:68` and `obs_service.go:37` (read-only ssh and
service calls), `reap_unix.go:186` (`ps`, `lsof`), `secretstore.go:100` (the macOS keychain tool) and
`go/internal/install/host.go` (install steps). `go/cmd/hivemill/delegate.go`, `forward.go` and `standalone.go` forward a
session's `hivemill` call to the coordinator, which matters for the broker (see Review findings).

Where the review was right or wrong:

- **Right:** `gate.go`, `proofdryrun.go` and `mainci.go` start `bash -c` directly or through the job queue, outside
  `StartSession`. So does `projectgate.go`.
- **Right, with a refinement:** `review.go` has no launch of its own, because the review stage is a queued local job.
  Its process starts in `localjob.go`, so one policy placed in the local-job launcher would cover the review stage, main
  CI and the run CI job together; a policy placed only in `StartSession` and the proof runner would miss them.
- **Missing from the review's list:** the release task (`releasetask.go`) and the self-update build (`selfupdate.go`).
  The first runs project-configured code with credentials by design. The second builds a commit of the project's
  repository and is outside the task boundary, but it should be named so the policy does not look as if it skips a path
  by accident.
- **Missing:** the planner and boss sessions, which use `StartSession` but are not task runs.

## Run data at HEAD

Everything below is a file under the account's `~/.claude` (the account of the runner, or of the worker's user on a
session machine) or under the factory state directory. Today a session runs as the same account, so every item is
readable, and most are writable, by code the session starts.

| Data | Where | Written by | Read by | Decisions that depend on it |
|---|---|---|---|---|
| Session transcripts | `~/.claude/projects/*/<session>.jsonl` | The Claude process of each session (task, judge, planner, boss) | `caps.go` `ReadCaps` and the per-task spend through `SessionCosts` (`caps.go:204`, `:316`); `sessionend.go:52` for the usage on a `session.ended` event; `background.go:71-82` for busy detection; `boss.go:106-112` and `resilience.go:113` for resume; `clean.go:1488-1560` for cleanup | Task spend limit and daily and weekly dollar caps; background-job detection (a session that waits on a job reads idle); whether a boss or task session can be resumed; transcript compression |
| Plan usage reading | `~/.claude/usage-limits.json`, written by the status line | The Claude status line of the account | `caps.go:53` (`ReadUsage`); `placement.go:327` reads each session machine's copy over `hc exec --on` | The 5-hour and 7-day usage caps, "usage unknown" holds (`caps.go:387-433`), the one probe run that refreshes a stale reading |
| Claude trust and login state | `~/.claude.json` and `~/.claude` | Claude, and the runner for workspace trust (`placement.go:387` `trustOn`; `clean.go:735` and `:974` remove it) | Claude at start | Whether a session starts without a trust prompt; trust cleanup after a run |
| Run records and logs | Factory state directory (database, events, per-run log directory) | The runner | The runner, and `hivemill` calls forwarded by sessions | Stop detection, rounds, holds, resume, cleanup |
| Task clone | Under the factory home, or the session machine's own directory in clone mode | Created by the runner (`run.go:592-613`); written by the session | The runner, the gate, the judge | Gate results, resume, cleanup (`clean.go`, `reap.go`) |

What follows from the table:

- The transcript files that the spend caps, stop detection and resume read are in the same account home as the session.
  A session, or any code it starts, can write them, and the runner treats their content as measurements.
- `caps.go:204` sums spend from transcripts at model prices; it does not read a runner-side count. If transcripts moved
  out of reach, spend and usage would need a runner-side source, or the session's own record would be the only one.
- `placement.go` and `session.go` assume `~/.claude/projects` is the same path on the runner and, for a shared-home
  worker, on the worker. A boundary that gives a run its own Claude configuration directory has to give `caps.go`,
  `background.go`, `boss.go` and `clean.go` a way to find it, or those four stop seeing the run.
- Stop detection (`background.go`) uses the last write time and the contents of the transcript. A run that can write
  its transcript can make that check read idle or busy.
- Cleanup (`clean.go`) gzips transcripts of ended runs and never deletes them. A per-run Claude directory needs the
  same rule, or the record of what a session did goes with the directory.

## Review findings

The review of ADR 0011 called the plan sound with changes. Each finding is checked against `9b5579a9a`. "Confirmed"
means the code shows it; "partly" means it holds with a stated difference; "not confirmed" means HEAD does not show it.

| Finding | Result | Evidence |
|---|---|---|
| Launches do not share one entry point | Confirmed | Sessions use `StartSession` (`session.go`); proofs, gate commands and dry runs use `runCtxAttr` or `place.sh` (`projectgate.go:103`, `projectgate.go:171`, `proofdryrun.go:44`, `gate.go:334`); queued jobs use `localjob.go:117`; the release task uses `releasetask.go:625`. The review stage has no launch of its own and rides the local job path, so that part of the concern is smaller than stated |
| Transcripts and usage are read from data a session can write | Confirmed | `caps.go:53`, `caps.go:204`, `sessionend.go:52`, `background.go:82`, `boss.go:112`; a session runs as the account that owns `~/.claude` |
| GitHub access by network allowlist versus broker verbs | Partly | Today there is neither: egress is open (Baseline), and push and PR creation use the account's `gh` login or the token file of the optional wrapper (`session_credentials.go`). `prcreate.go` narrows PR creation to the session's own task and branch and checks the text, but it does so in code the session calls as the same account, so it is a convention, not a boundary. The record's choice of broker verbs over an allowlist fits this: an allowlist does not stop a leak through an allowed host |
| How commits leave a run | Partly | The session pushes its own branch with git, with the guard hook limiting the command form, and `hivemill pr create` opens the PR. The guard is a hook inside the session, not a boundary, and no attempt-level policy is recorded for the push. The record's step "push and PR are done by the broker" is new work, not a rename of something present |
| Where the gate runs | Confirmed | On the coordinator, or on the session machine for a clone-mode run (`clonemachine.go:151-156`), as the runner's account or the ssh user, in the task clone, with open network (`gate.go`, `projectgate.go`). A required-isolation policy has to cover both places and the base-commit re-runs (`gate.go:470-492`) |
| Open question: resume | Confirmed | `resilience.go:102-133` resumes with the same launch and keeps no policy to compare against, so a resume with less isolation than the first attempt cannot be detected until a policy is recorded per attempt. `boss.go:83-112` resumes from a transcript on the same machine |
| Open question: rollback | Confirmed, with a note | The record's rollback is an owner setting that switches required to off. No such setting or held state exists in `Defaults` or the run record at HEAD, so it is new state. The old `test_sandbox` setting (see Earlier sandbox work) must not be reused for it |
| Open question: disk | Confirmed | No code sets a disk limit; `clean.go` and `clean_pressure.go` free space after the fact, and `placement.go` chooses a machine by free memory and load. The record already says disk is unsupported on the audit host, which matches HEAD |
| iOS and Xcode outcome on Macs | Partly | The record has no native macOS backend and routes required work to a Linux worker or refuses it. Release builds run through `releasetask.go` with `release_cmd` on the runner's own Mac account, and signing material is reached through the account (`secretstore.go:100`). A Linux worker cannot run Xcode, so an iOS project under required isolation would be refused at every building step, and the release task has no isolated route. The record has to state that outcome |

# ADR 0011: Task isolation boundary: namespaces with a broker and an egress proxy on Linux

## Status

Status: Proposed (8 December 2026, goal G-086, step S0). Only the audit and this ADR are approved. Implementing S1 to
S7 needs a separate owner decision. If accepted, it replaces the runtime choice of
[ADR 0002](0002-sandbox-runtime-v3.md), whose code no longer exists, and the macOS route of
[ADR 0003](0003-macos-support.md) for task isolation.

## Context

Hivemill runs task sessions, judge sessions, proof commands and CI gate jobs as the account that runs the factory, or
as the ssh user of a worker machine. There is no OS boundary and no network restriction; time limits, concurrency
slots and the CPU cap of the optional remote gate script are the only bounds. Sessions may run `go test` and `go run`, and the runner re-runs
their proofs through `bash -c`, so code written by a run executes with everything that account can reach. The full
inventory, threat model (T1 to T9) and measurements are in [the S0 audit](../sandbox-s0-audit.md).

G-086 asks for: effective isolation on every launch, validation and resume path with no silent downgrade; boundary
and cleanup tests on each advertised platform, with unsupported combinations refused; an end-to-end canary with logs
kept and no leaked credentials or orphans; measured and accepted overhead; and documents that match what is enforced.

## Options

| Option | Meets the criteria? | Cost |
|---|---|---|
| A. Dedicated worker account | No. It protects owner files with strict modes, but leaves network, world-readable files, run-to-run access and resources open | Root once per machine; cheap to run |
| B1. Namespaces through `bwrap`, with cgroup v2 | Yes on Linux, together with a broker, an egress proxy and runner rules. Shares the host kernel | No daemon or image; starts in about 2.5 ms (measured); we own the mount and network policy |
| B2. Rootless containers | Yes on Linux, with the same additions | An engine, images and their upkeep on every machine; 150 to 400 ms to start (estimate, ADR 0002) |
| B3. Raw `unshare` and our own mount code | Yes in principle | About 1.4 ms (measured), but we would write and maintain the security-critical setup that `bwrap` already is |
| C. VMs | Yes, strongest against kernel escapes, still needs the proxy and broker | KVM access, kernel and image pipeline, guest memory on an 11.6 GiB host, 125 ms to tens of seconds (estimates) |

The smallest option that meets the criteria is B1.

## Decision

Proposed:

1. **Boundary (Linux, local and remote).** Each task session, judge session, proof, Stop-hook gate command and CI job
   runs in its own user, mount, process, IPC and network namespaces started by `bwrap`, in a cgroup with memory,
   process and CPU limits. The gate, proofs and CI jobs run as broker verbs in a second sandbox without network or
   credentials (see "Gate sandbox"). Nothing of the host is visible unless the launch policy mounts it.
2. **One launch policy.** All paths, including resume and remote placement, build the same typed policy and go through
   one executor. The effective backend and policy are recorded per attempt.
3. **Fail closed.** Where isolation is required and the backend or a limit is not available, the run does not start.
   Running without isolation is an explicit setting, shown in the console and the audit trail.
4. **Broker.** The factory database, push, PR creation and hook decisions stay outside. A run reaches them through a
   per-run unix socket with a fixed list of requests.
5. **Network.** The namespace has loopback only. The only way out is a socket to a host-side proxy with an allowlist.
6. **Runner rules.** What a run wrote is data: the runner does not execute its git hooks or config, build caches are
   per run or read-only, and the judge does not work in a clone the task session can change.
7. **A dedicated worker account** (not in `sudo` or `docker`) is an optional interim control and extra layer. It is
   not the target and is never reported as isolation.

### Run data and usage

Each run gets its own Claude configuration directory, outside the run's writable area on the host side of the boundary
and mounted into the run only for that run. It holds the run's transcript, trust state and login material for that run.
Per-run data (transcript, logs, usage record) is kept by the runner after the run, compressed and never deleted by
cleanup, as transcripts are today.

- **Transcripts are untrusted input.** A session can write its own transcript, so the runner parses it defensively
  (size limits, no execution, no path taken from it) and never lets it decide a boundary, a limit or a credential.
- **Spend and usage come from a host-side source.** Today spend is summed from transcripts and the plan usage reading is
  a file the status line writes, both in the account's home. Required: the model API traffic that already passes the
  host-side proxy is counted there (requests, token counts reported in responses) and stored in the run record. The
  transcript sum stays as a cross-check, not as the cap input.
- **When the host-side source is missing** (proxy down, no count for a run) the run is treated as "usage unknown", the
  same hold the runner already uses for a missing plan reading: no new dispatch for that project, a running session is
  not killed on a guess, and the console says why. Spend caps are never evaluated from a transcript alone under required
  isolation.
- **Finding the run's data.** Stop detection, resume, spend and cleanup (`caps.go`, `background.go`, `boss.go`,
  `clean.go`) read the per-run directory through one lookup that the runner owns; none keeps assuming the account home.
  Stop detection must not rely on the last write time of a file the session can write.

### GitHub access

| | A. GitHub on the network allowlist | B. Broker verbs for fetch and PR reads | C. Auth proxy with a worker token |
|---|---|---|---|
| What a run can do | Anything the token and the allowed host permit, from any code in the run | Only the listed verbs for its own project, task and branch | The proxy adds the token to requests that match a rule; the run never holds it |
| Leak risk | Data can leave through the allowed host; a token in the run can be copied | Output of a verb is data the run chose to ask for; no token inside | No token inside, but the rule set is broad: every allowed request shape is open |
| Cost | Least code | A fixed verb list to write and keep (fetch of the task base, PR and check reads, comments read) | A request-rewriting proxy, a rule language and a worker token to rotate |
| Fits | Not the goal | Same mechanism as push and PR creation | Heavier, and still allows a leak through an allowed request |

**Recommendation: B, broker verbs.** It reuses the broker that already has to exist for push and PR creation, keeps every
GitHub credential on the host and gives a fixed list that tests can assert. The cost is that each new read a session
needs is a new verb, so a tool that wants arbitrary GitHub access fails until a verb is added; `git fetch` of the
project's own repository is the first verb. GitHub is then not on the session allowlist. C stays as the fallback if the
verb list grows past a handful.

### Commit import

A run's commits reach GitHub only through the broker, in four steps:

1. The run asks for an import of a named branch. The broker reads the objects from the run's clone as data: it does not
   run the clone's hooks or config, and it does not trust refs or the object database there.
2. The broker fetches the commits into its own repository on the host, which no run can write.
3. The broker checks them there: the branch belongs to the task, the base is the recorded base, size and file-mode
   limits hold, paths stay inside the repository, no submodule or symlink escape, and protected paths (such as the
   workflow and guard files) are only changed where a field of the task record allows it. The field is set by the
   planner or owner on the host side, and the broker reads it from there; a run cannot write it.
4. Only then the broker pushes from its own repository, with its own credential, and records the pushed commit for the
   attempt.

The judge and the gate read the broker's checked copy, not the run's clone. A failed check is returned to the run as a
reason and nothing is pushed.

### Launch paths

The audit's table of launch paths at HEAD ([Launch paths at HEAD](../sandbox-s0-audit.md#launch-paths-at-head)) is the
list this decision covers. Whether each goes through the one executor:

| Path | Through the executor |
|---|---|
| Task session, judge session | Yes |
| Planner and boss sessions | Decide in S1; they keep shell tools, so the default is yes with a profile of their own |
| Gate (Stop hook), proof dry run, project gate, base-commit re-runs | Yes (the gate runs as the next section says) |
| Main CI, run CI, review stage, and every other queued job (all start in the local-job launcher) | Yes, at the local-job launcher |
| Remote placement and every fallback target | Yes, on the machine that runs it |
| Resume | Yes, with the policy of the first attempt as a floor |
| Release task | Decide. It needs credentials by design, so it cannot take a no-credential profile; until decided it is listed as outside and shown as unsandboxed |
| Self-update build | No. Runner code on the base branch; named so the exclusion is visible |

Other launches in the audit parse text or read the process table and run no task code.

**Required test.** A test walks the source of the runner (the packages that start processes) and fails when a process
launch is not in the executor and not in a small allowlist file that names each exemption with a reason. A second test
launches each path under required isolation with a deliberately unavailable backend and fails if any of them starts.
A new launch added without the executor, or an allowlist entry without a reason, fails the build.

### Gate sandbox

The gate is a broker verb, not a command the run executes itself. A run asks the broker to gate its checked commit; the
broker starts the gate in a second sandbox that has no network and no credentials, a read-only checkout of the checked
commit, a writable scratch area and the same limits and cgroup rules. Provisioning (dependency fetch) is a separate
earlier phase with registry access only. The gate's result is written by the broker. This covers the Stop-hook gate, the
proof re-runs, the base-commit re-runs and the CI job, on the coordinator and on a clone-mode machine. The remote gate
over ssh keeps its transport outside and runs the tests inside the backend on the gate host.

### Spike before S1

A throwaway spike, not merged, answers the unknowns before S1 starts. It is run on one disposable host with `go`
tooling and the real multiplexer. Go only if every line passes. Any no-go stops the plan and goes back to the owner with the numbers, with a proposed
redesign, an accepted cost or an abandoned step.

| Check | Go | No-go |
|---|---|---|
| Claude under `bwrap` inside the multiplexer: start, type, cancel, terminal output visible | Yes | Any of them fails |
| Worker token: session logs in and works with only the worker token; child processes cannot read it from the environment or files | Yes, and no child sees it | The session needs the owner's profile, or children see the token |
| Proxy: model API reachable only through the proxy; a request to any other host fails | 0 requests succeed to a host not on the list | 1 or more |
| Proxy with the Claude client: streaming responses work and a 10 minute session does not drop | Yes | A drop or buffering that stalls output |
| Resume: a session restarted with its per-run config resumes with its transcript | Yes | New session or lost history |
| cgroups: memory and process limits set by a non-root user; whole-group kill removes every process | Yes, 0 survivors in 10 runs | 1 or more survivors, or limits need root |
| Cold-cache time: first `go test` of the audit project in a fresh run with a read-only warm cache | At most 2 times the host time | More than 2 times |
| Start overhead of the sandbox itself | At most 100 ms | More |
| Host restrictions on unprivileged namespaces | Allowed, or the probe refuses clearly | Silent failure |


### iOS and Xcode on Macs

In plain words: Xcode runs only on a Mac, and this decision gives no native Mac boundary. So an iOS or Xcode build
cannot run inside the boundary at all. What happens:

- **Runs on a Linux worker:** planning, code reading, Linux-buildable code and the gate for anything that builds there.
- **Refused under required isolation:** every step that needs Xcode, the simulator or signing, on the project that
  requires isolation. The run says so and is held; nothing is moved to the Mac silently.
- **Stays unsandboxed, explicitly:** a Mac-only install, and the release task (`release_cmd`, with signing and upload
  credentials) run on the Mac account as today, marked unsandboxed in the console and the record. They are not reported
  as isolated.
- **Later option:** a Linux VM on the Mac does not help with Xcode; a Mac VM would be a separate decision.

### Rollback and disk

**Rollback.** The owner switches a project (or a machine) from required to off through a new setting stored in the run
record; the existing `test_sandbox` setting is not reused. Required jobs that have not started are held, not run on the
host. Running jobs finish or are cancelled by the whole-group kill. The switch and the time are in the audit trail.

**Resume after a rollback.** A run has a recorded policy per attempt. A resume never runs with less isolation than its
first attempt unless the owner's setting is off at that moment; the new attempt then records "off" and the reason. A run
started under isolation that is rolled back resumes from its per-run directory and the checked commits in the broker's
repository; a run that was off is not upgraded in place; it restarts under the policy.

**Disk.** The backend does not bound disk on the audit host, so limits are the runner's. Per run: a writable area with a
size cap (starting value 10 GiB for clone, scratch and cache together) checked by the runner during the run and at
stop; past the cap the run is stopped with a limit-hit reason. In total: a cap for all run areas (starting value 50
percent of the volume, never leaving less than 20 GiB free); dispatch holds when it is reached and cleanup runs first.
The warm cache is read-only and shared, so it is not counted per run.

### Steps

The steps below supersede the grouping of the audit's S1 to S7 graph where they differ and add rows it lacks (gate
sandbox, commit import, host-side usage, disk caps, the spike). Each PR in the graph is placed in the step named here.
None is approved. The first sandbox step is S3.

| Step | What it builds | Also in the step |
|---|---|---|
| S1 | Typed policy, one executor, attempt record, "required" refusal | The launch-path tests from "Launch paths"; policy states clone mode (local clone, or the machine's own clone in clone-mode runs) |
| S2 | Clone as data, broker (push, PR, commit import, GitHub read verbs), worker token, egress proxy, host-side usage | Canaries for the broker (a forged request, another run's socket) and for the proxy (a denied host, a leak through the allowed API) |
| S3 | `bwrap` backend and mount sets; cgroup limits | Warm cache mounted read-only; memory policy (per-run limit and the out-of-memory result); `bwrap` root-owned and not writable by the account; whole-group kill on stop; canaries for filesystem, process and network boundaries; the gate sandbox |
| S4 | Evidence outside the boundary, console, redaction | Canary that a run cannot alter its own evidence or usage |
| S5 | Cleanup, ownership, orphans | Canary: no orphan or mount after kill and restart |
| S6 | Capabilities per machine, remote and clone mode, Mac routing | Canary on a clone-mode machine; the iOS refusal |
| S7 | End-to-end canary, measurement, opt-in and rollback, documents | The disk limits and rollback are exercised |

### Open owner decisions

| Question | Options | Recommendation | Blocks |
|---|---|---|---|
| Which backend? | `bwrap` namespaces with cgroup v2; rootless containers; VMs | `bwrap`, using the distribution package. Containers if image toolchains are needed; VMs if outside contributors' code runs here | S3 (and so everything after) |
| What happens on macOS? | Required work goes to a Linux worker or is refused; or wire Seatbelt; or a Linux VM later | Route or refuse, and say so; Seatbelt is deprecated and unfinished | S6 |
| How do runs reach GitHub? | A. allowlist; B. broker verbs; C. auth proxy | B | S2 broker design |
| How do sessions authenticate to Claude? | Worker token from the owner; auth-adding proxy; mount the owner's profile | Worker token; never the owner's profile. The spike must show it works | S2 token step, S3 sessions |
| What about the planner, boss and release task? | Inside with their own profile; outside and marked | Planner and boss inside; release task outside and marked until the owner decides | S1 launch coverage |
| Remote gate over ssh under required isolation? | Ship step outside and tests inside; or refuse such projects | Ship step outside, tests inside; refuse until built | S6 remote gate |
| What network policy? | Deny by default with per-role allowlists; or open egress with logging | Deny by default; no network for proofs, gate and CI | S2 proxy |
| What are the disk limits? | The starting values above; or other numbers | The starting values, tuned at S7 | S5 and S7 |
| How is credential delivery done? | Broker does push, PR and reads, no GitHub write token in a run; or a token file inside | Broker; no GitHub token in a run, proofs, gate or CI | S2 |
| Who accepts the cost? | Accept at the S7 canary; or set a limit now | At S7 with measured numbers | S7 opt-in |

## Consequences

- Credentials, the factory database, other repositories and host control sockets are no longer reachable from a run,
  once S1 to S3 are built. Until then nothing changes, and SECURITY.md stays correct as written.
- Code in a session can still use whatever the session is given: its Claude token and the allowed destinations (the model API; GitHub is reached through the broker, not the allowlist). A
  kernel vulnerability crosses the boundary. Both stay documented limits.
- Disk use is not bounded by this backend on the audit host. The runner's per-run and total caps ("Rollback and disk") do that, and the backend is not claimed to.
- The broker and the proxy are new trusted components and the main new code. Hooks, `hivemill` calls from sessions,
  git access and caches all change behaviour.
- Linux hosts must allow unprivileged user namespaces. Some distributions restrict them; the probe refuses there.
- Runs that need a tool or a network destination outside the policy fail until the policy names it.
- macOS-only installs get no isolation from this decision, and the console must say so.
- Rollback is switching isolation from required to off by an explicit owner setting; required jobs are held, not
  silently run on the host.
- Process start costs milliseconds. Cold caches, the proxy and cleanup are unmeasured; the owner accepts the overhead
  at the S7 canary, not here.

## Alternatives

- **Account separation as the target** (ADR 0003's first layer): rejected above (option A).
- **Claude Code's own sandbox setting:** it confines the commands of a session, not the proof and CI commands that the
  runner starts itself, so it cannot be the factory's boundary. It was not tested in this audit.
- **Restoring the old `nsbox` profiles:** the code and the Python factory around it were removed; this decision keeps
  their primitive (namespaces) and takes none of the code.
- **Tighter permission rules and guard checks only:** they inspect commands, not what the executed programs do.

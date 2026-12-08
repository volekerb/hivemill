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
   process and CPU limits. Nothing of the host is visible unless the launch policy mounts it.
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

### Open owner decisions

| Decision | Recommendation | Other choices and why not |
|---|---|---|
| Backend | B1: `bwrap` namespaces with cgroup v2. Prefer the distribution's `bwrap` package on each machine | Rootless containers if image-based toolchains become a need. VMs if the factory starts running code from untrusted outside contributors, or the shared kernel is not acceptable |
| macOS route | No native backend. Required work goes to an isolated Linux worker or is refused; a Mac-only install runs explicitly unsandboxed | Wiring `go/internal/macbox` (Seatbelt) rests on a deprecated mechanism and is unfinished. A Linux VM on the Mac is the later option, running this same backend inside |
| Credential delivery | Push and PR creation are done by the broker, so no GitHub write token enters a run. Where reading is needed, a per-project read-only token with an expiry. Proofs, gate commands and CI get no credentials | Mounting a token file inside is simpler, but any code in the run can copy it |
| Claude auth inside the boundary | A separate long-lived token that the owner creates for workers (`claude setup-token`), given only to session launches, never a copy of the owner's profile. S2 has to verify this works and whether child processes see the token | An auth-adding proxy would keep the token outside; it is unverified with subscription login. Mounting the owner's `~/.claude` is rejected |
| Remote gate over ssh (`ci/remote_gate.sh`, ssh mode) | The shipping step runs outside the boundary and the gate host runs the tests inside this backend. For a clone-mode run that step, and so the ssh key, is on the session machine. Until that exists, required isolation refuses a project that uses it | Giving the gate command the network and the ssh key puts both within reach of code from the run |
| Network policy | Deny by default. Sessions: the model API, plus GitHub read for the project. Provisioning phase: package registries. Proofs, gate commands and CI: no network. Denials are logged | Open egress with logging keeps exfiltration trivial. A host allowlist alone does not prevent leaking through an allowed host, so it is not described as doing so |

## Consequences

- Credentials, the factory database, other repositories and host control sockets are no longer reachable from a run,
  once S1 to S3 are built. Until then nothing changes, and SECURITY.md stays correct as written.
- Code in a session can still use whatever the session is given: its Claude token and the allowed destinations. A
  kernel vulnerability crosses the boundary. Both stay documented limits.
- Disk use is not bounded by this backend on the audit host. It is reported as unsupported, not claimed.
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

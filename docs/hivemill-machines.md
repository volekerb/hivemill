# hivemill on several machines, and on macOS

The Option B runner (`hivemill`) runs on one machine, the **coordinator**. The coordinator holds the factory DB
(SQLite), runs the daemon and the hc core. It can start task sessions on other hc machines, called **workers**. A
worker is only a place to run a Claude Code session. This page covers workers that share the coordinator's home; for
machines that share nothing, see [machines.md](machines.md). Every `hivemill` call that a session or its hooks make on a
worker runs on the coordinator.

## Placement

Two config keys, read when a task session is about to start (and again by a gate that needs another machine, below):

| key | default | meaning |
|---|---|---|
| `session_machines` | empty | hc machine names in order, for example `worker1,local`. Empty: every session runs on the local core, as before. `local` (or the core's own name) means the coordinator itself. |
| `machine_mem_floor_mb` | `2500` | the MemAvailable a listed machine needs to take a new task session. |

The runner walks `session_machines` in order and takes the first machine that qualifies. If none qualifies, the
session runs on the local core. A worker qualifies only when one `hc exec --on <machine>` probe shows all of this:

- **Same factory home.** The runner writes a fresh random marker under `<home>/state/hivemill/placement/`. The
  worker must read the same token at the same path. Nothing about the filesystem is assumed.
- **Same user home path.** Settings, `~/.claude/projects` and the spawn script use absolute paths.
- **A forwarding `hivemill`.** `~/.local/bin/hivemill local coordinator` must print a coordinator (see below). The
  runner asks only after the marker matched, so a machine that runs its own hivemill is never touched.
- **CPU headroom.** A machine whose 1-minute load average is above 1.5 x its CPU count takes no new run while
  another machine that qualifies is below that. If every one is above it, load excludes none, and a load that cannot
  be read excludes nothing. The same probe reads load and CPU count, and one reading holds for 60 s.
- **Enough memory.** On Linux this is MemAvailable from `/proc/meminfo`. On macOS it is free, inactive and
  speculative pages from `vm_stat`, and 0 while the memory pressure level is not normal.

After the clone exists, the runner also checks that `git -C <clone> rev-parse HEAD` on the worker equals the local
value. The clone shares objects with the project checkout, which the home marker does not prove. A mismatch puts the
session on the local core.

Each skipped machine and its reason go into the `task.dispatched` event (`skipped`).

When `session_machines` is set, the dispatch memory cap (`mem_floor_mb`) checks the coordinator only when the
session would run there. A busy coordinator then does not hold dispatch while a worker has room.

### Claude login before launch

Before starting or resuming a Claude session, the runner uses `hc exec --timeout 15` on its target Herdr core to run
`claude auth status` in the session directory. The check uses the launch environment and any GitHub credential wrapper.
It sends no prompt. The required `authMethod` is `claude.ai` by default. If a different billing route is intentional,
set `hivemill config claude_auth_method METHOD` to the exact method reported by your CLI. Verify the billing route
before changing it. The check establishes local sign-in only. It cannot confirm remaining quota or a future response.

A signed-out result, unexpected method, missing executable, timeout or unreadable status prevents launch. The runner
records the reason without storing account details. It alerts once per condition and skips that core for new sessions
for ten minutes, including after a restart. Check the login in Herdr on the affected machine. A subsequent successful
probe clears the alert. New tasks wait for the next placement without using a coding retry. This applies to local
fallbacks and the one local usage probe too. A Claude login failure leaves CI eligibility unchanged.

Verification note: `TestClaudeAuthAdmission` checks that a signed-out login, an unexpected method, a timeout, a
missing executable and unreadable output each refuse the launch without leaking account details, and that a successful
login starts the session after one probe. `TestClaudeAuthCooldownAndRecovery` checks that repeated unexpected-method
failures, each after the cooldown has expired, raise one alert and start no session, and that once the probe is accepted
the session launches and the cooldown and alert clear. Both tests answer the probe with a fake Herdr stub, so they cover
the runner's decisions only. They do not verify the login of a real machine; check that in Herdr on the machine itself.

### Gate proofs

The gate re-runs the `test:` and `cmd:` proofs on the run's machine (the eval re-run and the goal's checks too), in the
same clone path over the shared home, so they use that machine's CPU and toolchain. A worker is reached with
`hc exec --on <machine>`, under `env -i` with `PATH`, `HOME`, `LANG` and `FACTORY_HOME` only. No other variable of the
coordinator reaches a proof there. The exit code rules are the same as on the coordinator.

A proof on a worker has 10 minutes: `hc exec --timeout 600`, the most hc allows (its default is 60 s). A proof that
limit cuts runs again on the local core with the coordinator's 15 minutes, and that result counts. Both runs write
`gate.proof_run`, and the move writes `gate.proof_fallback`. The next proof goes to the worker again. The gate note of
an exit 124 names the limit of the run that counted (`timed out after 10m` or `15m`).

If the run's machine cannot be reached or cannot read the clone, the proofs go to the least loaded (1-minute load per
CPU) other machine in `session_machines` that qualifies, else to the local core. A connection that drops under a proof
runs that proof again on the next choice.

### What is recorded

- Each gate proof writes `gate.proof_run` with `data.machine` (where it ran), `criterion`, `exit` and `seconds`. A move
  to another machine writes `gate.proof_fallback` with `machine`, `to` and `why`. The Machines table of the obs now page
  sums the proofs and their minutes (wall time, not CPU time) per machine.
- The run records its machine, `Machine` in `hm_runs.data`. Empty means the local core.
- `session.started` and `task.dispatched` events carry `data.machine`: where the session runs (`local` for the local
  core). The top-level `machine` of an event is the coordinator that wrote it (`hivemill obs`).
- `hivemill run status` prints `on <machine>`.
- Reconcile relaunches a lost task session with `claude --resume` on the recorded machine. The transcript and the
  worker's trust entry are there.
- While hc lists that machine as disconnected, the session is not counted as lost. hc keeps the terminal and lists it
  again after reconnect.
- The judge and the planner always run on the local core.
- Before a session starts on a worker, the runner trusts the clone in the worker's own `~/.claude.json`, through
  `hivemill local trust <clone>`.

## Hook forwarding

On a worker, the factory DB is reachable only over the shared filesystem. SQLite in WAL mode is not safe across
hosts, so a worker's `hivemill` never opens the DB. Configure it with either of these:

- the file `~/.config/hivemill/coordinator`, one line: the coordinator's ssh name. This is what counts for
  sessions. They start under `env -i`, so the placement probe also asks under `env -i`. Keep this directory local to
  the worker: a shared `~/.config/hivemill` would make the coordinator forward to itself.
- the environment variable `HIVEMILL_COORDINATOR=<name>`. It only helps interactive use, and it overrides the file.

Every call, the session's own and its Stop and SessionStart hooks', then becomes:

```
ssh -o BatchMode=yes -- <coordinator> 'PATH="$HOME/.local/bin:$PATH"; export PATH; cd <cwd> || exit 1;
  exec env HIVEMILL_FORWARDED=1 FACTORY_...=... hivemill <args>'
```

- Every argument, the cwd and every `FACTORY_*` variable (`FACTORY_HOME`, `FACTORY_AGENT`, ...) are shell-quoted.
- stdin passes through, so hook JSON reaches the coordinator.
- The exit code is the remote one. 255 means ssh could not connect, and 1 means the cwd does not exist on the
  coordinator.
- `HIVEMILL_FORWARDED` stops a second forward, and `hivemill local ...` never forwards.
- `hivemill guard`, `hivemill check` and `hivemill affected` open no DB and run on the worker. These are the guard
  hook, the clone's pre-push check and the affected-test runner. `hivemill pr create` is forwarded and runs `gh` on
  the coordinator.
- The worker needs non-interactive ssh to the coordinator (`BatchMode`) and a `hivemill` in the coordinator's
  `~/.local/bin` or PATH.

Worker install:

```
go -C go build -o ~/.local/bin/hivemill ./cmd/hivemill    # or copy the binary built for that OS
mkdir -p ~/.config/hivemill && echo <coordinator> > ~/.config/hivemill/coordinator
hivemill local coordinator    # prints <coordinator>
hivemill run status           # runs on the coordinator
```

Then, on the coordinator: `hivemill config session_machines worker1,local`.

### Known limits

- **Only the proofs move.** The Stop hook (`hivemill gate hook`) is forwarded, so the rest of the gate, including its
  affected-test run, still uses the coordinator's CPU and toolchain.
- **A lost proof is not stopped.** After a dropped connection the first process may still run on its worker (up to
  the 15-minute limit where the worker has `timeout`) while the proof runs again in the same clone.
- **Plan usage.** Each worker writes its own `~/.claude/usage-limits.json`. The runner reads the listed session machines as well as the local reading; an unreachable machine supplies no fresh reading. The normal freshness and usage-probe rules still apply.
- **The worker guard runs on the worker,** through the native guard shim or `hivemill guard`. There is no Python fallback. Guard exports avoid opening the coordinator database from the worker.
- **The old `factory` CLI is not covered.** A worker that also runs old-pipeline sessions needs that CLI's own
  forwarder.

## Running on macOS

hivemill builds and runs natively on macOS (arm64). The table below records the original macOS-port checks, not current suite counts or a fresh release validation.
Use the pinned toolchain in `go/go.mod` and [tests-and-ci.md](tests-and-ci.md) for a current check.
The original run used a clean clone, a scrubbed PATH (no hc, no factory CLI) and a temporary `HOME`:

| check | result |
|---|---|
| `go vet ./...` | exit 0. Before this change it failed, because `internal/factorytest/sandbox2` tests use `syscall.Mount`. Those tests are now `//go:build linux`. |
| `go test ./internal/hm/... ./cmd/hivemill/... ./internal/kit/...` | all packages ok. 162 tests pass, none skipped or failed. Linux runs 166; the 4 extra are Linux-only `/proc` reader tests in `kit/clean/procx`. |
| memory reading | `MemAvailableMB` returned -1 on macOS: it read only `/proc/meminfo`. So `hivemill report` printed "mem -0.0 GB free" and the `mem_floor_mb` cap was silently skipped. It now uses `vm_stat` and the memory pressure level, and a reading that fails counts as 0 (the cap holds), as in the old pipeline. On the test Mac it read about 10 GB, matching `vm_stat` by hand. |
| placement probe | a Mac listed in `session_machines` that does not share the coordinator's home is refused at the marker check, and its own hivemill is never called. |

To run the daemon on a Mac, use `hivemill launchd daemon` (a launchd agent) in place of the systemd unit. A Mac can
also be a worker: shared mode needs matching factory and user home paths; [clone mode](machines.md)
works without a shared mount or matching home paths.

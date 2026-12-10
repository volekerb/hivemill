# Session machines without a shared home (clone mode)

A session machine can take task sessions in one of two modes, set per machine in `machine_<name>_mode`:

| mode | what the machine needs | where the task's worktree is |
|---|---|---|
| `shared` (default) | the coordinator's factory home and user home at the same paths ([hivemill-machines.md](hivemill-machines.md)) | the coordinator's clone, over the share |
| `clone` | ssh in both directions, and nothing shared | its own clone under `<its home>/hivemill/worktrees/` |

Clone mode works across operating systems and user home paths, for example a Mac (`darwin/arm64`, home under
`/Users`) with a Linux coordinator.

## Adding a machine

Do this once on the new machine:

1. Install `claude`, `git`, `gh` and `go` where a `sh` over ssh finds them. The runner puts `~/.local/bin`,
   `/opt/homebrew/bin`, `/usr/local/bin` and `/usr/local/go/bin` in front of the PATH.
2. Run `claude` once and log in. Run `gh auth login` and `gh auth setup-git`, so `git push` works without a prompt.
3. Make `ssh <coordinator>` work without a prompt from the machine (key and `known_hosts`). The session's hooks use it.
4. If the coordinator has a public-text terms file configured, put your own copy at the same place under the
   machine's home. The runner never reads or copies that file.

Then, on the coordinator, with the machine connected to hc under the same name as its ssh name:

```
hivemill machine add NAME --mode clone [--coordinator NAME] [--binary PATH]
hivemill config session_machines local,NAME
```

- `--coordinator` is the ssh name under which the machine reaches the coordinator. Default: the local hc core's name.
- `--binary` is a `hivemill` built for the machine. Without it, the runner copies its own binary when the platform is
  the same, and otherwise cross-builds `<factory home>/go`.

`machine add` checks the tools and logins above, installs `~/.local/bin/hivemill`, writes
`~/.config/hivemill/coordinator` and the role settings, and then runs the installed guard hook once: a force push to
main must be blocked and `ls` allowed. **If any step fails, the machine is refused** and its mode is not recorded.
Run the command again after a fix, and after a `hivemill` upgrade.

On the machine, `<its home>/hivemill` is its factory home. Its `db/factory.db` is an empty directory, a marker: the factory
DB stays on the coordinator. A machine that already has a factory DB there is refused.

## What happens in a run

- **Placement.** `session_machines` and `machine_mem_floor_mb` work as in shared mode. A clone machine qualifies
  when its `hivemill` is executable, its coordinator file names this factory home, and it has the memory.
- **Worktree.** The runner keeps one bare cache per repository under `<its home>/hivemill/cache/` and runs
  `git clone --reference <cache>` into `<its home>/hivemill/worktrees/<goal>-<task>`, on the task branch. It installs
  the public-text pre-push hook and trusts the folder for `claude`.
- **The coordinator's clone** still exists. It is a mirror that follows the pushed branch; the session never sees it.
- **Gate, proof re-runs and judge** run on the machine, in its worktree. The runner reads `.hivemill/*.json`, the
  HEAD and the diff over ssh, never from a local path.
- **Events.** The session's hooks forward their `hivemill` calls to the coordinator over ssh, so every event is
  written to the coordinator's log by the runner.
- **Costs.** The runner copies the run's transcripts from the machine's `~/.claude/projects` to the coordinator's,
  when it checks the task budget and when the run ends. So budgets, reports and obs count these sessions.
- **A lost connection** decides nothing: a gate whose ssh calls failed neither passes nor counts a block, and a judge
  that cannot start is retried. A worktree missing on a reachable machine is cloned again from the pushed branch.
- **Guard.** The session runs the machine's own `hivemill guard`. The runner refreshes the guard export there; the
  guard blocks everything (and the pre-push hook refuses) when the export is more than 15 minutes old, so both fail
  closed while the coordinator is away.
- **Cleanup.** When a run ends, the worktree is removed once its commits are pushed. A worktree with uncommitted or
  unpushed work is kept, and the runner says so in its log. `hivemill clean` later saves a kept worktree to
  `<its home>/hivemill/state/hivemill/attic` and removes it, once its task has been done, cancelled or failed for
  `clean_attic_after_d` days, or `clean_pressure_age_h` hours while the machine's disk is under pressure (see
  Disk pressure in [option-b-runner.md](option-b-runner.md)). A reserved task keeps its worktree.
- **A refused re-add** of a clone machine leaves it in `shared` mode, so it takes no sessions until the command
  succeeds.

## How builds reach every runner and session machine

A merged fix does nothing until each runner runs it. `hivemill update` (owner or planner only) is the one command for that, and the daemon runs it by itself.

- **The command.** `hivemill update` fetches `origin/main`, picks the newest main commit whose main CI run passed, builds `hivemill` and `worker-guard` from it in a scratch worktree under `state/hivemill/builds`, checks that the new binary reports that commit, and installs both beside the build they replace, which is kept as `previous`. It needs the factory home to be a checkout of the hivemill repository. `hivemill update --check` changes nothing: it prints the installed commit, the target commit and how many commits behind. A commit that was rolled back is marked bad in `state/hivemill/build.json` and is never installed again; the update waits for a newer CI-green commit.
- **The trigger.** After each pass the daemon starts one update at most every `update_every_min` minutes (default 15; `0` turns it off). It does not start one while drain is on, while a new build has not yet completed a pass, over a dev or modified build, or beside another update. A commit whose automatic update failed is not tried again.
- **The restart.** When `build.json` names a build the daemon is not running, the daemon waits until no gate, CI job, clean, judge or merge is in flight, stops like a clean stop and re-executes the installed binary. Task sessions run outside the daemon; reconcile picks them up again. The dashboard (`obs`) restarts the same way once no request is being served. A binary without a commit (`dev`) never restarts.
- **Rollback.** A new build is pending until a pass completes. A daemon start on a pending build is counted; the third start without a completed pass, or no completed pass `update_health_min` minutes (default 10; `0` = no time limit) after the latest start, restores the previous build, marks the replaced commit bad, raises an owner alert and exits so the service starts the previous build. `hivemill health --alert` applies the same rule, so a build whose daemon never starts is caught. `hivemill update --rollback [REASON]` does the same by hand.
- **Session machines.** After an install, and on a later "up to date" update, the runner pushes the build to every clone-mode machine in `session_machines` that has no active run, reusing the binary and guard install of `machine add` and none of its coordinator, settings or config writes. A busy machine is left alone and gets the build on a later pass. A failed push leaves the machine on its old build; it is retried each pass, at most 3 times per commit, then one owner alert names the machine. The commit on each machine is kept in `build.json`.
- **The behind check.** `hivemill health` prints one build line per runner, clone-mode machine and reachable peer (`hivemill run status --peers` shows the same for peers), and raises the `build_behind` owner alert for any of them that is more than `update_behind_max` main commits behind (default 20) or whose oldest missing main commit is more than `update_behind_hours` hours old (default 24); `0` turns a limit off. A runner whose hivemill reports no commit or a modified build is alerted too; a dev build is shown and never alerted. Behind is counted against this home's `origin/main` as the last `hivemill update` or `update --check` fetched it, so the check does not fetch.
- **One-time manual update.** A runner whose installed build predates `hivemill update` has no command to run and no daemon trigger. On each such runner do the manual steps of Drain and upgrade in [option-b-runner.md](option-b-runner.md#drain-and-upgrade) once. After that the runner adopts merged builds itself.

## Known limits

- **Plan usage.** The machine writes its own `~/.claude/usage-limits.json`; the runner reads the files of the listed
  machines.
- **Cost freshness.** While the machine is unreachable, its costs are those of the last copy.
- **Time limits.** A time limit on a command ends the local `ssh`; the command on the machine can run on.
- **The old `factory` CLI** is not covered.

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
  `clean_attic_after_d` days, or `clean_attic_pressure_h` hours while the machine's disk is under pressure (see
  Disk pressure in [option-b-runner.md](option-b-runner.md)). A reserved task keeps its worktree.
- **A refused re-add** of a clone machine leaves it in `shared` mode, so it takes no sessions until the command
  succeeds.

## Known limits

- **Plan usage.** The machine writes its own `~/.claude/usage-limits.json`; the runner reads the files of the listed
  machines.
- **Cost freshness.** While the machine is unreachable, its costs are those of the last copy.
- **Time limits.** A time limit on a command ends the local `ssh`; the command on the machine can run on.
- **The old `factory` CLI** is not covered.

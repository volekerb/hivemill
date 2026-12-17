# Clean on every runner: macOS finding and disk report (G-093, 2026-12)

Scope: success criteria SC2 and SC5 of G-093. Sources: the code on main (`go/internal/hm/clean.go`, `clean_pressure.go`, `config.go`) and the merged G-093 pull requests (T-2445 to T-2485). Written from a coder session, so only this runner's disk was measured.

## macOS runner

What the code on main does:

- **The daemon clean runs on any runner whose daemon runs.** `keepClean` (started beside the pass loop) calls `Clean` whenever `CleanDue` says `clean_every_min` has passed since the last clean. The default is 60 minutes; `0` or `off` switches it off, and the value is limited to 1 to 1440 in the console.
- **A runner that has its own factory cleans itself.** `Clean` always cleans the local machine. It reaches other machines only through `session_machines` (`otherMachines`), which leaves out this machine, the core and the local entry. A macOS runner with its own factory is therefore cleaned by its own daemon. Another factory cleans it only if it is listed in that factory's `session_machines`.
- **macOS has extra categories.** `cleanHere` adds Xcode DerivedData, simulator clones and Maestro output only when the runtime is darwin, and early reclaim (`earlyReclaim`) runs the Xcode step first on darwin.
- **What a clean skips, and why.** It keeps a task worktree with an active or held run, a reserved task, anything a live process uses (a process working directory or open path), anything written in the last 30 minutes (the constants `earlyRecent` and `tmpSizeRecent`, not config keys), and anything it cannot read; each kept item is reported with its reason. Go build caches are not trimmed while a gate is running on the machine, except the age cap `go_cache_max_gb`, which also runs during CI. A disk below `disk_trim_pct` (default 80) gets only the ordinary age rules.

Which merged task fixed each cause:

| Cause | Fixed by |
| --- | --- |
| Clean could not say what each machine's disk held | T-2445: `clean --dry-run` reports disk use per category for every machine |
| Unknown `worktrees/` entries, stale temp dirs and idle session scratch were never reclaimed | T-2448 |
| Stale blocked, in-review and todo worktrees stayed on disk | T-2447: saved to the attic, no-`.git` leftovers removed |
| A machine whose clean failed or never ran went unnoticed | T-2446 (alert after 3 intervals without success) and T-2450 (a registered machine that never cleaned) |
| Go build caches grew without a cap, also during CI | T-2469 (`go_cache_max_gb`) |
| Claude session temp folders were not sized or trimmed | T-2482 |
| DerivedData, simulators, build dirs and idle worktrees stayed until the warning level | T-2483 (reclaimed from `disk_trim_pct`) |
| A local clean on a session machine panicked | T-2485 |
| Runners ran old builds that lacked these fixes | T-2460 to T-2466 (update, self-restart, behind-main alert) |

Not checkable from this session: whether the macOS runner's daemon ran a clean before these fixes, how often it really ran, its recorded last-clean time and the disk it showed at the time. These live in the factory database and event log of that runner. That runner's first cause of record is therefore the code reading above, not an observation.

## Disk report

Measured with `df -P` on 2026-12-17 (UTC), on **this runner only** (Linux runner 1, the one this session runs on). The factory clean report is not available in a coder session and was not tried.

| Filesystem | Used | Mounted as |
| --- | --- | --- |
| home | 45% (about 88 of 206 GB used) | root filesystem; home lives on it |
| temp | 6% | its own tmpfs |

Disk warning threshold on main: `diskWarnPct` is 85 (used percent), and pressure also starts when free space is below `clean_pressure_free_gb` (60 GB, default) or used space reaches `clean_pressure_pct` (85, default). Home has about 110 GB free of 206 GB, so neither trigger is met. Both measured filesystems are well under the 85% warning. Early reclaim starts at `disk_trim_pct` (80), and the home filesystem is also under that.

## Open

- Linux runner 2: not measured from this session; a factory-side clean report is still needed for SC5.
- macOS runner: not measured from this session; a factory-side clean report is still needed for SC5, and its clean history (first cause above) needs a look at its own event log.
- Above the warning threshold: nothing among the measured filesystems; the unmeasured runners are unknown.
- SC5 stays open until a clean report that covers every runner is recorded.

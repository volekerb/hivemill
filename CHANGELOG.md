# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

v0.1.0 summarises the changes merged during private development.

## [Unreleased]

- A later answer on a task that does not approve takes back an earlier approval of its held run, also when the run is already merging: the run is held again and the hold names the overruling question. A judge HOLD, a tier hold and a hard limit each keep their own approval. A run whose tier was approved before this version is asked about once more.
- A build cop task: when main stays red after the runner's own retest, a gate infrastructure failure repeats after its retry, a machine's worker guard binary is missing or stale, or a run sits held for a mechanical reason beyond `buildcop_held_hours`, the pass files one top-priority task for the incident (CI, gate, main and toolchain only) and alerts the owner once if it fails twice. `buildcop` off turns it off.
- The spec gate refuses a `cmd:` proof that cannot pass under the gate's pipefail (a non-final `grep` followed by a zero check) and a `go test`/`vet`/`build` proof with relative packages run outside a module that is not at the repo root, and names the fix. Filing or promoting a task to `todo` also runs each `cmd:` proof once on the base commit in a fresh clone (`proof_dryrun_timeout_s`, default 120, 0 = off) and refuses only a proof that cannot run there (command not found, shell syntax error, package outside the module); a proof that fails or times out is filed. The planner role prefers an existing test target and names the proof's directory.
- Filing refuses manual criteria no worker can prove (a review tied to one head, an owner confirmation, a manual capture) and names the flow:, test: or cmd: proof to use; [owner-checked at merge] marks a deliberate exception. The planner prompt writes visual checks as flow: or test: proofs.
- A coder's not-run note that quotes a criterion's own proof, such as one the session guard denies it, no longer holds the run when the gate reran that proof green on the same head.
- After the runner refreshes a judged run itself, it re-runs the project's required checks on the refreshed head (only when that head merely merges the base in) instead of holding the run for the owner over missing records; a failing re-run still holds.
- A judge that gives no valid verdict (malformed output twice in one session) is replaced by a fresh judge on the same head once, without a REJECT round; only a second invalid verdict at that head fails the task. Before, one malformed judge output failed work whose gate and CI had passed.
- An owner or boss approval of a held run now carries over a refresh that only merged main when main also changed a file the PR touches: the own-diff compare ignores blob ids and hunk positions, which only name main's side, and still keeps every added, removed and context line. Before, such refreshes asked again each time until the refresh limit handed the PR to the owner.
- A red main no longer refreshes the runs waiting on it: a behind run is held first, so a red main costs no refresh, CI run or refresh-limit step. While main CI holds main red, a main that moved without a runner merge (a direct push) is tested again at its new head, and any gate job (a PR head or main) that exits 75 (it could not test) runs once more at the same head before it counts. On 2026-12-08 single exit-75 results kept main red for 25 h and held T-2385 and T-2387 for the owner for 23 h each.
- An owner or boss approval of a held run carries over a refresh when every merge since the approved head is git's own clean merge of its parents (replayed with `git merge-tree`), so main changes next to the PR's (a CHANGELOG entry, a file both touch) no longer ask again; a merge with a hand-made change, or one git cannot replay, falls back to the byte-identical own-diff compare. This replaces the earlier key that ignored hunk positions, which a merge moving the approved change into another function could pass.
- Keep a refreshed run's merge slot while it repeats required checks, CI and review; prioritize those CI jobs and make other merges wait, preventing new base commits from repeatedly invalidating the same work. Held, ended and expired slots still release.
- Required-check retries explain the full gate handoff: current-head review findings and acceptance evidence must be written before stopping, so successful manual builds do not leave a completed worker waiting outside the gate.
- A re-file (`task add --refile-of`) starts on its own branch from the base, with the old branch kept as a read-only source, when a commit of the old branch is refused by the public-text guard or its PR was closed by a person; `task add --refile-of T-x --fresh-branch` asks for it. A clean old branch with an open PR is still continued. No force-push is allowed.
- Give local Go gate packages a bounded 15-minute timeout and each full test invocation 20 minutes, preventing healthy runner integration tests from being killed at five minutes on factory hosts.

- Verify synced file permissions on both Linux and macOS; make Go validation fixtures portable across cache and temporary-directory layouts and stable across clock boundaries and process startup delays.

- Disk pressure in `hivemill clean`: below `clean_pressure_free_gb` (60) GB free or at `clean_pressure_pct` (85%) used on the disk of the worktrees, ended tasks keep their worktrees `clean_pressure_age_h` (2) hours instead of a day (or three for dirty and unmerged ones, still saved to the attic first). Still under pressure, the gitignored build directories (`node_modules`, `.next`, `DerivedData`, `dist`, `build`) of idle todo and blocked tasks go too (`clean_pressure_drop_deps`), checked with `git check-ignore` and `git ls-files`. Reserved tasks, active runs and worktrees a process works in are never touched. The report and `clean.done` carry `disk_pressure`; the owner gets one alert per pressure episode.
- Boss wake: the daemon types one short note into an idle boss with an empty input line when open asks or held runs are new to it, so it settles what is within its authority with `--reason` and leaves the owner's items open. Each item is a durable row, delivered once and redelivered until the boss's hook acks it; at most one note per 5 minutes. A prompt holding the note is never recorded as owner words. `boss_wake` (on|off, owner-reserved) turns it off.
- Budget guards: the task session is warned at 50% and 75% of its task's limit (`budget_warn_pct`); a budget failure keeps its PR open as a draft with the spend and limit instead of closing it; `task retry` needs `retry_min_headroom_pct` (33%) of the limit left; judge sessions no longer count against the task's coding limit and have their own cap, `judge_budget_usd` ($6), past which the run is held for the owner.
- Added a task investigation view with selectable trace evidence, recorded prompts, stage timing and session cost coverage in light and dark themes. Branch relationships remain a later instrumentation step.

## [0.6.0] - Unreleased

See [What's new in v0.6.0](https://github.com/volekerb/hivemill/blob/main/docs/releases/v0.6.0-announcement.md) for a short plain-English summary of this release.

Hivemill v0.6.0 is a pre-release. The runtime is now Go only: the `hivemill` runner replaces the `factory` command and the old chain of role agents, and the Go guard is the only guard.

### Highlights

- **Go-only runtime.** The `hivemill` runner takes a task from the queue to a merged pull request. The Python tools and tests are gone.
- **The old chain is removed.** One session owns a task; a separate judge reads its pull request before the factory merges. `roles/` and its skills stay for people who want to try the old roles.
- **The Go guard is the only guard.** A missing or stale binary blocks every tool call.
- **A planner and a boss chat.** The planner fills the queue and handles failures; you talk to the boss chat.
- **A web console.** Goals, the board, task story pages, settings, and a hub over several factories.

### New and changed

- **Bounded task work.** Mid-run budget and working-time stops preserve checked branch work before ending a session; owner-only per-task increases retain cumulative costs and do not lift usage halts.
- **Verified native deployment.** The readiness record now includes a deployed boss-to-runner-merge flow with one automatic spec correction, fresh-home checks and refreshed console captures. This is not a clean-first-pass or performance claim.

The entries under "Changes as merged" were written as each change merged. Some describe the old Python chain, which was removed later in this release.

- **The planner takes boss authority.** It answers asks and approves held merges and judge holds, with an owner alert for each.
- **Owner words and standing approvals.** A held run can merge on verified owner words, and a listed T3 task that has not changed can use a standing approval. Hard limits and releases still ask.
- **Outside handoffs.** A task can keep its pull request a draft until `hivemill run handoff`, or be reserved for an outside owner with its pull request and worktree kept.
- **Release tasks.** A release is its own task, with owner approval, cancel and recovery.
- **Project gates.** `hivemill project gate` sets the command the runner uses as CI.

### Changes as merged

- `hivemill task budget T-1234 USD --owner-words WORDS` raises the cost limit of one task without changing `task_budget_usd` or resetting its cost (T-2383). `task show` and `run status T` print the effective limit and its source, the mid-run budget stop uses that limit, and the usage halts ignore it.
- **Runs stop mid-run at the task budget and the working limit.** A run whose task spend across attempts passes `task_budget_usd` has its branch pushed (after the public-text guard passes its commits), its session stopped and fails as `budget`. `run_max_working_min` defaults to 120 and its deadline (round start + limit + 30 minutes) is fixed: a late runner pass, a failed send or a relaunch no longer restarts the grace, and a run past it is failed, branch pushed first, instead of resumed; one whose open PR is at its head goes to evaluation instead. A clone on a worker is pushed too: its head is copied into the run's mirror, where the guard reads it. A branch the stop does not push names why in the fail reason. After the upgrade, a run already past 150 minutes in working fails on the first pass (T-2282).
- `plugins/hivemill/scripts/install.sh` and `hivemill machine add`'s cross build find go as the installer does (`HIVEMILL_GO`, `~/.local/bin`, PATH, Homebrew, `/usr/local/go`, `~/.local/go`) and run it by absolute path with `GOTOOLCHAIN=local`, so a source checkout builds on a machine whose go is not on PATH (T-2355). With no usable go they stop with the installer's one fix line.
- The spec gate (`task add`, `task lint`, `task update`) refuses a spec whose `FILES:` line names a markdown file under `docs/` without `docs/README.md`: the documentation index test needs a link for every doc, so such a task could never pass (T-2354).
- `hivemill health` lists every queued or running local CI job under its first line, with machine, state, age and, for a queued job, why it has not started: slots full (with the tasks that hold them), machine down, main job busy, or start failed (only until the error is read and the job dropped).
- `hivemill project gate ID --gate CMD...` replaces the gate command of an existing project and logs `project.gate_changed` with the old and new value. It is owner-reserved (a boss needs `--owner-words`) and cannot remove a gate.
- `hivemill --version` names the build revision of the executable that runs, from its build info as `go version -m` shows it, never a checkout HEAD (T-2350). On a worker it no longer forwards to the coordinator, which printed the coordinator's revision and hid a stale install. A build without a revision prints `(git unknown)`, for example `hivemill dev (git unknown)`.
- ci: the Python risk tier module, test sharder and shlex golden generator under `ci/` are deleted (T-2269); `ci-risk-tier` classifies tiers and `go/internal/shlex/testdata/golden.json` stays as the checked-in record. In the paused `bin/factory`, `factory task tier --classify`, the mechanical merger's tier and the fix carry-over now fail closed; a manual `factory task tier T up TX` still works. `ci/affected.py` and `ci/shard_timings.json` stay while the guard tests read them.

- `task add|update --depends` takes goal ids (`G-NNN`) beside task ids: the task is not startable until that goal is done; an unknown goal id is refused. `task show`, `task lint` and `task list --blocked` show the goal, and a cancelled goal counts as a dead dependency.
- obs: the Overview's "Needs you" rows are told apart at a glance: held runs first, then questions, oldest first; each row leads with its task id and title, gives the reason in two lines, offers the PR as a button and the whole question behind a disclosure; a held run and its own question share a row; rows past the first eight sit behind "N more"; a line above gives the command that answers (`hivemill ask answer N`). The summary's question rows gain `ask` (the question's number), and `key`, `title` and `pr` where the text or the task gives them.

- obs: the rail's Machines block shows swap in use, disk use (with a bar) and load beside free memory, from the probe placement already runs (`/api/obs/v1/summary` machines gain optional `swap_used_mb`, `disk_used_pct`, `load_1m`, `cpus`); a reading near its limit says so in words, and a reading that was not taken is left out. The session cap is shown once for the factory, and each machine shows what runs on it.
- obs: a read-only Limits page (`/limits`) lists every setting of `/api/obs/v1/limits` by group, with its value, its default, a mark when it was changed, the reading against the limit with a warning near it, and the command that changes it.
- obs: the Board is six compact lanes whose cards fold under the reason they wait, and a card opens its task as a panel beside the lanes (`/board?t=<key>`: state, facts, current phase, latest steps, a link to the full task) instead of leaving the board. An empty lane is one narrow quiet line.
- obs: Inter and JetBrains Mono ship inside the binary as Latin subsets (about 44 KB), so every machine shows the same type; the content security policy adds `font-src 'self'`.
- obs: the Overview opens with one sentence and six figures, then four tabs with counts (Needs you, Worth a look, Activity, Results) instead of one long page; the tab is a link (`?tab=`), so it works without script.
- obs: the Machines section, the Machines page and the Timeline say what is empty and the next step instead of showing an empty table.
- Retire the Python worker guard and comparison tooling; retain complete Go corpus coverage and fail-closed shim routing.

### Changed

- **An obs page that fails to load stays in the shell.** The 500 shows the rail and top bar, what failed, "reload to retry" and a link to Overview, instead of plain text. JSON routes keep their error body.
- **obs Now shows how fresh each machine is.** The Machines section adds an age beside the newest-event and pulled times, and the word "stale" past 30 minutes.

- **A session with a background job is not stalled.** The stall check also treats a task session as busy while its transcript shows a background task, background shell, background skill or monitor that has not completed and is younger than the project's gate timeout, or was written in the last 15 minutes.

- Retire the unused Go `ci-shard` wrapper around Python unittest shards. CI and remote gates run native Go tests directly.

- **`hivemill task show` says why a run failed.** After the `run:` line it prints `fail:` with the run's failure reason and `last gate block:` with the time and the problems of the newest block of that run. `hivemill run status T-x` prints only that run, with its failure reason; without an id it still lists every run.

- **The `hivemill obs` charts and the Spend page are redrawn.** The cost-per-day and merged-per-day charts are thin bars with no frame, round axis labels that are never clipped (`$500`, `$1,000`), dates as `26 Nov`, a label on the highest day, and each day's values on hover. The empty days before the first value are left out, with a note. The series colours are new and checked for colour-blind readers in both themes. Spend opens with the total, the cost per merged PR and today's cost; one sentence above the chart says what it shows; "Group by" is a segmented choice; goal and task rows show their titles; the unattributed share is a note under the table. `/api/obs/spend` adds `title` on rows and `today_usd`, `merged_prs`, `per_merged_pr_usd` and `sessions`; nothing was removed. See the Charts section of [docs/design/obs-ui.md](docs/design/obs-ui.md).

- **The obs Filters menu is a tidy form.** Range, machine and harness have aligned labels and equal controls, an Apply button and a Reset link; the summary shows active filters in the accent colour. The project is no longer repeated there, since the left rail picks it, and the Board has no Filters menu.

- **A task's page in `hivemill obs` reads as a story.** It opens with the task's id and title, its state in one sentence (held and why, failed and why, what it is doing and for how long against the limit, merged after how long), a button to the PR and up to five facts in words. Phases follow, each with its time as a thin bar, its cost and a sentence. Steps are grouped by attempt, newest first with only the latest open; a long step and each prompt's text open in place. Sessions are one compact table, and the trace id and the raw events sit at the end under "All events (N)". The two task APIs are unchanged.

- **`hivemill obs` has a new page shell.** A compact rail lists the factory's projects with their open runs, the other factories of the hub, the screens and each machine's running sessions and available memory, with a honey dot on what waits for you. A slim top bar has the breadcrumb, "N things wait for you", the render time, the filters behind "Filters" and the theme links. Type is Inter and JetBrains Mono where the machine has them, a screen change cross-fades, and the first screen is now called Overview. No URL changed. See [docs/design/obs-ui.md](docs/design/obs-ui.md).
- The worker-guard shim runs only the Go binary and blocks every call (exit 2) when it is missing or stale; there is no Python fallback or shadow mode. Go config reads refuse a `guard_impl` other than `go` and default it to `go`; the Python CLI keeps its old values until it is removed (T-2250).

- **Failed tasks are retried in place, not filed again.** `hivemill task retry T-x [--note TEXT]` sets a failed task back to todo; the next pass starts a fresh session on its own branch, which updates its open PR, and the kickoff carries the failure reason and the note. `retry_max` (default 2) bounds the retries. `task add --refile-of T-x` is refused while T-x's PR is open, and `task cancel` closes the cancelled task's open PR (branch kept). `hivemill pr create` on a branch whose PR is already open answers with that PR. The planner retries by default; a split is the rare exception.

- **The Herdr app dashboard reads each factory's obs API.** One headline for the runs that wait for you, the factories as one table, a Resources table per machine, and a Spend view, and no number shown as live after its source stopped answering. The spawn gate, lanes and the old server's address are gone. `install.py --herdr-app` takes `--factory [LABEL=]URL` in place of `--factory-url`, `--factory-machine`, `--factory-web-url` and `--orgs`, and drops the old settings keys with a note. See [docs/herdr-app-dashboard.md](docs/herdr-app-dashboard.md) and [docs/design/multi-factory.md](docs/design/multi-factory.md).

### Fixed

- **The worker guard reads `case` patterns as data.** A pattern on its own line (`*)`) was taken for a command word, and the glob `*` matched `doas`, so an argument-parsing `while`/`case` loop was blocked as privilege escalation. Privilege words in a case arm's commands, and a quoted `"case"`, stay blocked (T-2223).

- **The obs board took seconds to load on a busy factory.** `/api/obs/v1/board` and `/board` read the spending caps (a sum over the week's session transcripts) on every request. They are now read only when a task is ready to start, at most once a minute, and a board is served from memory for 10 seconds.

- **The Herdr dashboard's Board opened on an idle factory.** Board and Traces now open on the factory with the most open runs, each factory's chip shows its open count, and an empty board says so in a sentence with a link to the busy factory.

- **Runs with a finished PR land by themselves.** A run that would fail as stalled, timed out or with the gate finding no PR goes to CI and the judge when its branch has an open PR; a running Stop gate hook no longer counts as an idle session (a hook past its timeout fails as `gate hook timed out`); and answering a held run's question with `approved` or `merge it` counts as the judge's MERGE for the held head (T-2188).

- **`hivemill proofs touched --ios-dir` no longer passes on a mistyped directory.** An iOS directory that is missing under the root, or differs in letter case from the real one, is now a usage error (exit 2) that names it, not `SKIP xcodebuild: no iOS change` (T-2074).

### Added

- **Stable runner channel per project and per-project drain.** `project.<id>.channel` is `edge` or `stable`; a stable project's pass runs through the stable binary, which `hivemill release promote` updates only after 24 hours clean on edge. `hivemill drain --project` and `resume --project` stop and restart starts for one project. The stable binary dir is a guard protected tree (T-2085).

- **The obs API lists the factory's limits.** `GET /api/obs/v1/limits` gives the spending caps, usage stops, capacity, patience, models and housekeeping settings with their defaults, the current reading against each, and the `hivemill config` command that changes it. Read only; keys that can hold a command or an address are left out.

- **The Now page of `hivemill obs` opens with what waits for the owner.** A count, each held run and open question with its title, reason and PR button, the factory in one line, and a list of failed and stuck runs worth a look. The Running table shows task titles. See [docs/hivemill-observability.md](docs/hivemill-observability.md).

- **A task's page in `hivemill obs` shows its run by phase.** Build, gate, CI, judge and merge each have their time and cost; steps that repeat are one row with a count; a prompt step opens the prompt's text in place. See [docs/hivemill-observability.md](docs/hivemill-observability.md).

- **A Board page in `hivemill obs`.** `/board` shows a factory's tasks as cards in six columns (queued, working, in CI, to merge, held for you, done today), grouped by the reason they wait, with the title on every card and a link to the task. See [docs/hivemill-observability.md](docs/hivemill-observability.md).

- **A PR flow controller keeps runner PRs moving.** Each pass reads all open runner PRs with one batched GraphQL query, gives every flow state a time budget with a fixed action when it runs out, merges a train of PRs that share no file, and emits `pr.stale` for a PR that stops changing. New config keys: `ci_queue_max_min`, `merge_train`, `stale_pr_min`. See [docs/pr-flow.md](https://github.com/volekerb/hivemill/blob/main/docs/pr-flow.md) (T-2079).

- **Board and Traces tabs in the Herdr app dashboard.** Board shows one factory's tasks as cards in six columns, grouped by the reason they wait; Traces shows a task's run as phases with time, cost and the start of each prompt. Both need a factory on a build with `/api/obs/v1/board`; an older one is named as such. See [docs/herdr-app-dashboard.md](docs/herdr-app-dashboard.md).

- **A task board and full traces in the obs API.** `GET /api/obs/v1/board` puts every task of a factory in its column (queued, working, in CI, to merge, held, done today) under the reason it waits there, with its title. `GET /api/obs/v1/task?k=<key>` is the trace with the task's title, stage, PR and the text of each prompt the runner sent (64 KB per prompt at most). Both are read-only, like the rest of the page. See [docs/hivemill-observability.md](docs/hivemill-observability.md).

- **A summary API and a hub for several factories.** `GET /api/obs/v1/summary` gives one factory's identity (`obs_label`), run counts, one "needs you" list (questions with their text, held runs with reason and PR, failures that were not re-filed, runs over a per-stage limit, system lines), planner state, merges, spend, budget and machines. With `obs_peers` set, a factory's obs serves the All factories page at `/all`; `hivemill obs --hub --peers ...` serves it on a machine with no factory. Bound beyond loopback, obs no longer names file paths or pull sources. See [docs/hivemill-observability.md](docs/hivemill-observability.md#several-factories-the-summary-api-and-the-hub).

- **The Go guard no longer runs python3.** It lists tar/zip archive members itself and treats a DB value with no export row as absent; `--py-hook` is accepted and only locates the checkout (T-2112). Where it cannot follow Python it refuses: xz, a gzip FEXTRA field, a second bzip2 stream, and any non-zero data after the first gzip member, which `gzip -d` would also extract (T-2132).

- **Task sessions keep temp files on disk.** `TMPDIR` is `~/.cache/hivemill/tmp/<session>`, removed when the session is closed; `CLAUDE_CODE_TMPDIR` stays `/tmp` so the worker guard still finds the scratchpad; `GOTMPDIR` and `GOCACHE` are under `~/.cache/hivemill/go`, so parallel go builds no longer fill a small `/tmp`. Sessions placed on another machine keep that machine's defaults (T-2083).

- **A run cannot stay in working forever.** Past `run_max_working_min` (default 180; `0` or `off` = no limit) without a passing gate, the session gets one resume and the run fails 30 minutes later as `timed out`; `run.long_working` shows on obs Flow. A todo task that depends on a cancelled or failed task makes a planner work item, and `hivemill task list --blocked` lists it as `deps: T-x cancelled` or `deps: T-x failed` (T-2049).

- **Warm standby.** `docs/standby.md` is the failover runbook; `hivemill standby check --from HOST` restores the primary's newest snapshot into a temporary home (the daemon runs it monthly when `standby_from` is set), and a `daemon.lock` stops a second writer on another machine unless `hivemill daemon --take-over` is given (T-2086).

- **Re-filed tasks re-point their dependents.** `hivemill task add --refile-of T-x` (or a title with `(re-file of T-x`) makes every todo or draft task that depends on a cancelled or failed T-x depend on the new task, logged as `task.depends_repointed` (T-2072).

- **A red CI resumes the task session with the failed logs.** The runner names each failed job and sends the last 80 lines of its failed log (read through `ghx`); a session whose pane has closed is relaunched by its session id. A startup failure counts as red. (T-2001)

- **The runner reports todo tasks that cannot start.** `hivemill task list --startable` and `--blocked` (with the reason: lint, deps or a run) show what a pass starts and skips. A todo task failing the spec gate logs one `task.unstartable` event and gives the planner one wake reason; when a run slot is free and nothing is startable, the wake says how many tasks deps and lint block. The idle alert counts startable tasks (T-2048).

- **A task session that stops on a worker-guard block fails at once.** The Stop hook fails the run with `guard block: ` and the guard message instead of leaving it idle until it fails as stalled (T-2012).

- **`hivemill obs` serves a task's timeline as JSON.** `GET /api/obs/task?k=<machine>/<task>` returns its steps in time order with the cost per step, the total, and the PR and session links (T-2025).

- **The runner records every prompt it sends to a task or judge session.** Each one is saved under `state/hivemill/prompts/<task>/` and logged as a `prompt.sent` event with its kind, path, length and sha256; a write error is logged as `prompt.record_failed` and the prompt is still sent (T-2020).

- **The spec gate refuses whole-module Go test proofs.** `hivemill task lint`, `task add` and `task update` reject a `cmd:` or `test:` proof that runs `go test ./...` (with any flags): name the packages the task touches, CI runs the full suite. The new `hivemill task lint --all` lists the todo and draft tasks that fail; tasks filed before the rule are still dispatched (T-2018).

- **Task sessions are asked to use dynamic workflows for large tasks.** `task_workflows` = `off` | `large` (default) | `all` puts the owner's request for the Workflow tool, with at most `task_workflow_agents` (6) agents, into the first prompt of a task session. Large means 4 or more acceptance criteria, 6 or more scope paths, or T3. The task role allows the Workflow tool. Workflow agents' spend and tokens now count toward their task (they were missed), and `hivemill report` compares tasks with and without workflows: $ per merged task, rounds per task and time to merge (T-1986).

### Removed

- **CI and the remote gate no longer compile or run `bin/factory`.** The two `unittest-shard` steps and the gate's `py-compile` and `factory-help` steps are gone; the gate test's probe is the head-tree Python sharder (T-1973; deleted in T-2269).

- **The release check drops its `cursor-runtime` check.** `ci/release_check.py` and the Go gate no longer require the `scout/` runtime files or the cursor adapter by name; the other checks are unchanged (T-1934).

- Old-chain delete step 1: the `factory-forward` ssh forwarder, the `factory-go-version` command and their packages (`internal/forward`, `internal/buildinfo`) are gone, with the tests that built or exercised the forwarder (T-1932).

### Fixed

- **A lost local CI job on this machine no longer leaves its `gate_cmd` running.** With the wrapper dead but not yet reaped, the restart skipped the group kill; it now waits for the reap (T-2183).

- **Gate proofs over 60 s no longer fail on a worker machine.** `hc exec` ended them at its own default of 60 s. A remote proof now has `--timeout 600`, one cut at that limit runs again on the local core, and the timeout note names the limit that applied (T-2040).

- **`hivemill obs` shows the machine a run was placed on.** A run on a session machine showed as the coordinator. Every `session_machines` entry and pulled source is now listed, even with no run (T-1987).

- **The PR body check accepts a runner given by path**, such as `~/.local/go/bin/go test ./...`: it compares the base name of the first word (T-1940).

- **`factory schedule` works on a box running the Python defaults.** The tick built `factory-go` and the guard binary only when `cli_impl`, `tick_impl` or `guard_impl` asked for Go, so `factory schedule add` failed with "needs the Go CLI binary". Both binaries are now built on every tick when a `go/` tree and a Go toolchain exist. Dispatch is unchanged: no command routes to Go unless its impl flag says so (T-1804).

### Added

- **`ci/guard_mutation_check.sh PATCH TESTREGEX` proves the ported guard tests catch a broken rule**: the tests pass, the patch is applied in place, the same tests must fail, and the patch is undone on exit (T-1963).

- **`ci/guard_port_check.py` checks a guard port case map**: every old guard test in the map exactly once, each new name a test added to `go/internal/guard`, and the test count grown by the non-duplicate lines. Format in [docs/guard-port.md](https://github.com/volekerb/hivemill/blob/main/docs/guard-port.md) (T-1937).

- **`hivemill goal status G-NNN active|blocked|done|cancelled`** parks, reopens, finishes or cancels a goal, replacing the old Python CLI for this (T-1896).

- **Token-spend spike alert.** The tick now runs `hm-spend report` every 15 minutes and sends the boss one escalation per clock hour when the last hour cost more than $20 or more than twice the 24 h hourly average, naming the top 3 sessions, their agents and findings. A failing hm-spend writes one event, never an alert. See [docs/spend-alert.md](https://github.com/volekerb/hivemill/blob/main/docs/spend-alert.md) (T-1824).

- **The boss role may merge on hivemill and hivemill-www (owner fallback merge path).** By the owner's decision (M40734) the boss can run `gh pr merge <N> --squash --delete-branch`, with `--repo volekerb/hivemill` or `--repo volekerb/hivemill-www` (the repo is required). `--admin`, `--auto`, `--merge`, `--rebase`, any other repo and every other role stay refused, in the boss settings and in both worker-guard implementations.

- **Opt-in `judge_review_gate = green`.** Before, the merge gate needed a reviewer PASS and a QA PASS on the head. With `factory config judge_review_gate green` a PR merges when its checks are green on the head and no reviewer or QA FAIL is on the head; the main push run is the safety net. The default stays `passpass`. See [docs/judge-ci-gate.md](https://github.com/volekerb/hivemill/blob/main/docs/judge-ci-gate.md).

- **Scheduled jobs now fire from the tick.** Before, `factory schedule` only stored jobs and nothing fired them. Now the Python tick runs `factory-go schedule due --json` and mails each due job to the director, the run's token cap is applied through the goal's `token_limit`, and days the tick missed are not back-filled. See [docs/schedule.md](https://github.com/volekerb/hivemill/blob/main/docs/schedule.md#tick-claiming-due-jobs) (#777).

### Changed

- **The tests workflow classifies the tier with the Go `ci-tier`.** The three classify steps and the docs-check step build `go/cmd/ci-tier` from the base commit's archive instead of running `ci/ci_tier.py`, so a PR still cannot loosen its own tier; a base without the Go tool still gets the full suite (T-1933).

- **The hivemill runner waits for CI itself after the gate.** It reads a gated run's PR every `ci_poll_s` (60), starts the judge once the checks are green with the required ones present (without a required list: still green one poll later), and alerts the owner once after `ci_timeout_s` (2700) while the run stays (T-2000).

- **The tests workflow uses the Go `ci-shard` and `ci-test-count-gate`.** `tests.yml` builds `go/cmd/ci-shard` and `go/cmd/ci-test-count-gate` once per job and runs them for shard `run` and `verify` and the test-count `count` (with `--python-only`, so the gate compares the same numbers) and `check`, instead of the Python sharder and `ci/test_count_gate.py`, which stay for now (the sharder was deleted in T-2269). Until `ci-shard` ports the `SHARD_DEEP`/`SHARD_BASE` scoping and parallel module runs, every shard runs all its modules one at a time (T-1927).

- **The release workflow uses the Go `ci-changelog`.** `release.yml` builds `go/cmd/ci-changelog` once and runs it for `--check-version`, `--release-notes` and `--prerelease` instead of `ci/changelog.py`, which stays for now (T-1948).

### Security

- The Go guard is the only guard, and it fails closed.
- The guard refuses an App Store release without the owner's answer, and only a human owner answer approves a release.
- The App Store Connect key is scrubbed from output, including background CI logs.
- The planner can now answer asks and approve held merges. Each such answer is recorded as the planner's and alerts the owner. Release approvals, T3 hard limits, owner-merge holds and reserved config keys stay with the owner.

### Known limits

This is a pre-release, so interfaces may change before 1.0.

- The [readiness check](https://github.com/volekerb/hivemill/blob/main/docs/releases/v0.6.0-readiness.md) says "not ready": no full unattended flow was verified on an install of the main it checked. It is a dated snapshot: the role migration it lists as open has merged since.
- No speed-up of the tests is shown: see [test time](https://github.com/volekerb/hivemill/blob/main/docs/releases/v0.6.0-test-time.md).
- On Linux the worker guard is built by hand after an install.

### Upgrade

**Database.** `hivemill` is a different runner from the v0.5.0 `factory` command. There is no documented migration of a v0.5.0 database: install into a new, empty factory home and add your projects and goals there.

**Config.** Runner settings live in the new factory's own database (`hivemill config`). The v0.5.0 flags and caps are not read. `max_concurrent` defaults to 2.

**Flags.** None carry over. The Go opt-in switches of v0.5.0 are gone, and a `guard_impl` other than `go` is refused.

**Steps.** The service commands are for Linux. On a Mac, remove the v0.5.0 launchd agents instead (`hivemill.up`, `hivemill.tick`, `hivemill.serve`, `hivemill.herdr-server`), and install from source as SETUP describes, not with step 5. If you used the v0.5.0 web page, a rollback needs `--with-serve` on its `install.sh`.

1. Stop the v0.5.0 factory and keep it from starting at boot: `systemctl --user disable --now factory-tick.timer factory-up.service`, then `systemctl --user disable herdr-server.service`. Also disable `factory-serve.service` if you enabled it. Then close every terminal that still runs a v0.5.0 agent.
2. Pin the old home to v0.5.0, which is the rollback target (the last release with the Python installer), because its live checkout fast-forwards to main by itself. These commands assume it is `~/factory`. First run `git -C ~/factory log origin/main..main` and back up anything it lists, because the next command resets `main`: `git -C ~/factory switch -C main v0.5.0`, then `git -C ~/factory branch --unset-upstream main`. A plain checkout of the tag is not enough: v0.5.0 switches back to main.
3. The v0.6.0 installer always clones into `~/factory`, whatever `FACTORY_HOME` says. If the old home is there, move it aside: `mv ~/factory ~/factory-v0.5.0`. To roll back, first run `hivemill planner stop`, `hivemill drain` (wait until `hivemill drain --status` shows no active run) and `hivemill boss stop`, then `systemctl --user disable --now hivemill.service hivemill-obs.service hivemill-digest.timer hivemill-health.timer`, then move the new home aside and the old one back, run `bash ~/factory/systemd/install.sh` and start `factory-up.service` and `factory-tick.timer`.
4. If the v0.5.0 plugin is installed, update it first, or its old installer runs: `claude plugin marketplace update hivemill`, then `claude plugin update hivemill@hivemill`, then restart Claude Code.
5. Install as [SETUP](https://github.com/volekerb/hivemill/blob/main/docs/SETUP.md) describes. The installer clones the newest tag.
6. On Linux, build the worker guard before the first session: `cd ~/factory`, then `bash ci/build_guard.sh . ~/.local/lib/factory "$(command -v go)"`. Without it every tool call is blocked. The builder does not support macOS; build from source there. The build replaces the guard in `~/.local/lib/factory`: if v0.5.0 used the Go guard, the v0.5.0 tick rebuilds it after a rollback.

## [0.5.0] - Unreleased

See [What's new in v0.5.0](https://github.com/volekerb/hivemill/blob/main/docs/releases/v0.5.0-announcement.md) for a short plain-English summary of this release.

Hivemill v0.5.0 is a pre-release. It starts a Go rewrite of the factory's own tooling (the worker guard hook and a large part of the `factory` CLI), makes herdr-core (`hc`) the default terminal backend, adds a Hivemill dashboard for the Herdr desktop app, an opt-in worker sandbox, a Cursor runtime beside Claude, recurring scheduled jobs and a few merge-queue changes. Python stays the default for everything that was Python in v0.4.0. Every Go path is opt-in and falls back to Python.

**Where you run and watch it**

| Surface | What it is | Status in v0.5.0 |
|---|---|---|
| herdr-core (`hc`) | The headless core of herdr. Hivemill runs its agent panes through it. | The default backend: `terminal_backend = auto` prefers `hc` when both binaries are installed. See [docs/terminal-backends.md](https://github.com/volekerb/hivemill/blob/main/docs/terminal-backends.md). |
| Classic herdr terminal UI | The herdr TUI you attach to and watch panes in. | Still supported, opt-in: set `terminal_backend = herdr`. |
| Herdr desktop app plugin | The Hivemill dashboard: a status bar and a dashboard tab in the Herdr desktop app, installed with `/hivemill:setup`. | Available. See [docs/herdr-app-dashboard.md](https://github.com/volekerb/hivemill/blob/main/docs/herdr-app-dashboard.md). |
| Web view | `factory serve`: the web UI with goals, agents, cost and throughput. | Available. |

### Highlights

- **Go rewrite, opt-in.** The worker-guard hook has a Go build (opt-in through `guard_impl`; the Python guard stays the default). In the measured table (2026-11-04, run on the hook through its real entry point) the median call takes about 8 ms in Go against about 69 ms in Python, about 8.5x to 9x for every role in the table. The `factory` CLI also has a Go binary, `factory-go`: it is opt-in through `cli_impl` (default `python`) and `cli_go_cmds`, and the commands it can take are `whoami`, `flags`, `agents`, `config`, `task`, `goal`, `inbox`, `lesson`, `msg`, `report`, `plan`, `team`, `project`, `verdict`, `scorecard`, `digest`, `alerts`, `gate` and `schedule`. `factory schedule` runs only in Go. Still Python: the default guard, the default CLI, the tick (`tick_impl` exists and defaults to `python`; the Go tick is not part of this release) and the web UI. See [docs/worker-guard-go.md](https://github.com/volekerb/hivemill/blob/main/docs/worker-guard-go.md) and [docs/cli-go.md](https://github.com/volekerb/hivemill/blob/main/docs/cli-go.md) (#576, #579, #581, #583, #603, #609, #615, #623, #628).
- **herdr-core is the default backend.** `terminal_backend = auto` now prefers `hc` when it is installed; the classic herdr terminal UI stays supported as an opt-in (`terminal_backend = herdr`). The terminal-backends page was rewritten and has an Upgrade section. See [docs/terminal-backends.md](https://github.com/volekerb/hivemill/blob/main/docs/terminal-backends.md) (#642, #666).
- **Worker sandbox (opt-in).** A listed role's worker runs `claude` in a user and mount namespace with a worker-only login and a per-role GitHub token, so it cannot reach the owner's credentials. It is off by default (`sandbox_roles` is empty), Linux only (it needs `unshare` user and mount namespaces), not a full security boundary and has no egress filter. The 24-hour verification of the coder step is still running. See [docs/worker-sandbox.md](https://github.com/volekerb/hivemill/blob/main/docs/worker-sandbox.md) (#562, #569, #570, #598).
- **Cursor beside Claude.** Claude stays the default runtime. Cursor can be chosen per role through `agent_runtimes`. See [docs/runtimes.md](https://github.com/volekerb/hivemill/blob/main/docs/runtimes.md).
- **Fast PR lane.** The mechanical merger skips the main run when the local gate already covers it (#573), and a push to main that does not touch the guard corpus no longer runs the guard corpus (#634). The `refresh_lane` key (default `off`) lets only the head of the merge queue refresh; see [docs/refresh-lane.md](https://github.com/volekerb/hivemill/blob/main/docs/refresh-lane.md).
- **Scheduled jobs.** `factory schedule add/list/remove` defines up to five recurring jobs, each on its own Claude-org goal with a per-run token cap. See [docs/schedule.md](https://github.com/volekerb/hivemill/blob/main/docs/schedule.md) (#623, #628).

### New and changed

- **Go CLI.** `factory-go` answers these in Go: task list, ready, show, add, note, reopen and update forms without external side effects; goal list, show, new, edit, status, audit, signoff, close and org; inbox read forms; lesson commands; `msg` and `report` (store only); `plan`; team and project commands; `verdict`; `scorecard`; `digest` (including `--send`); `alerts`; `gate show/list`; `goal tokens`. A golden parity harness compares Go with Python, and `FACTORY_IMPL=python|go|diff` runs the test harness against either (#581, #582, #583, #584, #585, #586, #588, #592, #593, #594, #599, #600, #601, #602, #603, #606, #608, #610, #615). When the Go binary cannot answer a form, the call goes back to Python (#611).
- **Go guard.** Mirrors the `hc` and herdr-core rules and the `R2SetHit` check, the Go toolchain is read-only inside the worker sandbox with a private build cache, and guard tests run under a fake home (#609, #598, #604).
- **Herdr app dashboard.** A status bar and a dashboard tab in the Herdr desktop app, installed with the installer's `--herdr-app` flag or the optional step in `/hivemill:setup`. See [docs/herdr-app-dashboard.md](https://github.com/volekerb/hivemill/blob/main/docs/herdr-app-dashboard.md) (#633).
- **Tick units.** A hidden `tick --phases` option and a tick units table, plus the `tick_impl` key (#626).
- **Schedules.** A `schedules` table and a schema version bump (#623); `schedule` runs only in Go (#628).
- **Merge queue.** Mechanical merge no longer waits for a main run the local gate covers (#573), P1 goals waiting on the owner or on CI are not starved (#612), the `stale_behind_ok` rule set has a fallback (#565), and `merged_go_proof` (default `1`) proves a Go-touching merge-tree with `go vet` and `go test` before a `behind_ok` merge (#616).
- **Coder push.** The coder's push is pinned to one exact form run from the worktree (#605).
- **Agents and clones.** A done or stopped agent row with a dead pane no longer protects a clone (#578), `factory reap-agent` reaps a dead row pinned by a reused pane (#567), owner trust is registered for a task clone on an unsandboxed spawn (#570), and `sandbox_required` forces only the task's own role (#569).
- **Block conditions.** A parser for typed block conditions, used by the tick only when `block_conditions` (default `0`) is `1` (#577).
- **CI.** The Go jobs have longer timeouts (#617, #625), a check forbids new Python files (#560), a freshbox check fails when test processes survive cleanup (#571), test fixtures ignore fake proc directories on the live home (#568, #574), and a golden-regeneration check runs in CI (#588). Other test-only and CI-only changes are not listed.
- **Docs.** New [docs/schedule.md](https://github.com/volekerb/hivemill/blob/main/docs/schedule.md), [docs/cli-go.md](https://github.com/volekerb/hivemill/blob/main/docs/cli-go.md) and [docs/refresh-lane.md](https://github.com/volekerb/hivemill/blob/main/docs/refresh-lane.md), a rewritten [docs/terminal-backends.md](https://github.com/volekerb/hivemill/blob/main/docs/terminal-backends.md), sandbox status lines in [docs/worker-sandbox.md](https://github.com/volekerb/hivemill/blob/main/docs/worker-sandbox.md) and an ADR amendment for the Go port (#562, #572, #642).

### Security

- **Go toolchain in the sandbox.** Inside the worker sandbox the Go toolchain is read-only and the build cache is private to the worker (#598).
- **Sandbox and trust.** `sandbox_required` forces only the task's own role, and trust is registered for a task clone on an unsandboxed spawn (#569, #570).
- **Guard.** The Go guard mirrors the `hc` and herdr-core rules, and the coder push is pinned to one allowed form run from the worktree (#609, #605).
- **Tests.** Fake proc directories are ignored on the live home (#568, #574).

### Known limits

- **Pre-release.** Interfaces and behaviour may change before 1.0.
- **Go is opt-in.** Python stays the default guard and the default CLI. The Go CLI answers only the commands listed above; `factory schedule` is Go only, so it needs a built `factory-go`. The Go tick is not part of this release.
- **herdr-core.** The classic herdr terminal UI stays supported (`terminal_backend = herdr`); agents already running when you upgrade stay on it until they exit.
- **Sandbox.** Opt-in, Linux only, not a full security boundary and no egress filter. The 24-hour verification of the coder step is still running, so the rollout is not finished.
- **Herdr app dashboard.** It installs on the machine where the Herdr desktop app runs, which may not be the factory's box, and the app must be set up there first.
- **Single box.** It runs on Linux today (Debian or Ubuntu) on one machine; macOS support is next. It needs herdr and either Claude Code or Cursor.

### Upgrade

- **Database.** New table `schedules` and a bumped schema version (`PRAGMA user_version`). The CLI migrates the schema on first run; no table or column is removed or renamed.
- **Config.** New keys, none renamed or removed: `cli_impl` (default `python`), `cli_go_cmds` (default empty), `tick_impl` (default `python`), `block_conditions` (default `0`) and `merged_go_proof` (default `1`). The registry is `bin/flags.json`; run `factory flags` to see all keys.
- **Flags.** The value of `terminal_backend` stays `auto`, but what `auto` picks changed: installs that have both `herdr` and `hc` switch to `hc` on upgrade, because `terminal_backend = auto` now prefers `hc`. Set `terminal_backend = herdr` to keep the old behaviour. No other default of an existing key changed. Everything Go stays off until you set it: `guard_impl`, `cli_impl` and `tick_impl` default to Python. Active after the upgrade: `merged_go_proof` (`1`; `factory config merged_go_proof 0` turns it off).
- **Steps.** A live factory needs no checkout: the tick fast-forwards `~/factory` main to the tag commit within a minute (after `git -C ~/factory fetch --tags`, check that main contains the tag: `git -C ~/factory merge-base --is-ancestor v0.5.0 main && echo ok` prints ok); `git checkout v0.5.0` is only for a fresh, non-live install. Then run any `factory` command once so the migration runs, and run `factory flags` to review the keys. `factory schedule` needs the built `factory-go` binary (see [docs/schedule.md](https://github.com/volekerb/hivemill/blob/main/docs/schedule.md)). See [docs/SETUP.md](https://github.com/volekerb/hivemill/blob/main/docs/SETUP.md).

## [0.4.0] - 2026-11-11

See [What's new in v0.4.0](https://github.com/volekerb/hivemill/blob/main/docs/releases/v0.4.0-announcement.md) for a short plain-English summary of this release.

Hivemill v0.4.0 is a pre-release. It adds a daily retro report on why work was rejected, an experimental second terminal backend, a one-prompt installer and Claude Code plugin, a per-goal token limit, a redesigned web UI, an optional phone alert feed and a large round of worker-guard hardening, including more of the Go guard. Everything new that acts on its own is off by default or advisory only; the Upgrade section lists the few changes that are active after the upgrade.

### Highlights

- **Daily retro loop.** Once a day the tick starts one advisory agent that reads the day's rejections and gate refusals and files a report with the top causes, evidence and one or two proposed fixes. The report reaches the owner in the daily digest under a `## Retro` heading. The agent cannot merge, push, edit role files or change a gate. It is on by default (`retro_enabled`, `1`); set it to `0` to turn it off. See [docs/retro.md](https://github.com/volekerb/hivemill/blob/main/docs/retro.md).
- **Terminal backend choice.** `terminal_backend` (`auto`, `herdr` or `hc`) selects whether factory drives the herdr terminal UI or the herdr-core `hc` binary. The `hc` backend is experimental and off by default: it is never chosen on its own while `herdr` is installed, `auto` prefers `herdr` when both are on `PATH`. A pane with no reported status is treated as unknown, never idle (the `hc` status signal is mapped, #551). See [docs/terminal-backends.md](https://github.com/volekerb/hivemill/blob/main/docs/terminal-backends.md).
- **One-prompt install.** A Claude Code plugin (`/plugin marketplace add`, `/plugin install hivemill`, `/hivemill:setup`) and a non-interactive installer (`plugins/hivemill/scripts/`) replace the long manual steps; the README install section is three commands. A CI job runs the installer in clean containers. See [docs/SETUP.md](https://github.com/volekerb/hivemill/blob/main/docs/SETUP.md).
- **Go worker guard closer to parity.** The Go guard (opt-in through `guard_impl`; Python stays the default) now mirrors many more rules of the Python guard, and a guard-diff check compares the two. See [docs/worker-guard-go.md](https://github.com/volekerb/hivemill/blob/main/docs/worker-guard-go.md).
- **Per-goal token limit.** `factory goal edit` with `--token-limit N` sets a limit; the tick tallies tokens per goal (`goal_token_tally_s`, `0` = off), warns once at 80% and refuses new coder and pm spawns on a goal that has reached its limit. The limit applies only to goals in the Claude org. See [docs/goal-lifecycle.md](https://github.com/volekerb/hivemill/blob/main/docs/goal-lifecycle.md).
- **Web UI redesign.** Phone-first layouts, a goal-and-team tree with a "needs you" strip on the Overview, cost per merged PR and unattended share on the throughput page, a per-task cost line, and a changelog page (#460, #465, #472, #474, #486, #440, #441, #443).
- **Cost per merged PR.** Before, the web UI showed one average cost per merged PR and a cost line per task. Now the task page shows a lifecycle by stage, tokens and estimated cost per agent and a rework line (sessions of agents that started after the first rejection), a goal page has a "Cost and time" card with task cost and goal overhead apart, and `/throughput` shows the median and p90 cost and tokens per merged PR, and `/tasks` can sort by cost, tokens and wall time (#534-#540). All costs are estimates at list prices from `web/prices.py`, not a bill. See [docs/web-ui.md](https://github.com/volekerb/hivemill/blob/main/docs/web-ui.md).

### New and changed

- **Retro.** New `retro` role and `factory retro` commands (packet, file); every rejection now stores a cause, and `--cause` is required (see Upgrade). Config keys `retro_enabled` (default `1`), `retro_hour` (default `6`, local hour from which the tick may claim the day's retro) and `retro_max_minutes` (default `20`). A missed day is not backfilled (#515, #516, #521, #523).
- **Terminal backends.** `factory doctor` and `factory res` print the configured and the effective backend. On `hc`, `factory spawn` starts agents through a generated spawn script that clears the environment and passes only what the role needs (#485, #489, #495). On `hc` the tick also closes terminals of finished agents. Reviewer and qa rule text now posts with `gh pr comment --body-file` (#418).
- **Install.** The installer takes `--check`, `--dry-run`, `--yes`, `--ref`, `--project-id`/`--project-repo`, `--no-systemd` and `--resume`, never prompts and refuses to run as root. A plugin marketplace manifest and the `/hivemill:setup` skill ship in the repository (#438, #457, #458, #494).
- **Owner alerts.** `owner_alert_feed` (default `0`) records the owner's needs-you list as a deduplicated feed read with `factory alerts`; nothing is sent. `owner_alert_send` (default `0`, needs the feed on) sends each open row over ntfy with fixed fields only; the topic is read from a private file and is never stored in the database. See [docs/boss-mail.md](https://github.com/volekerb/hivemill/blob/main/docs/boss-mail.md) (#439, #442, #453).
- **Boss wake.** The tick wakes the boss when an escalation or request has been unread for `boss_wake_after_s` (default `900`), at most once per `boss_wake_cooldown_s` (default `1800`). Reports never wake it. Alerts about a goal go to that goal's org lead, else its director (#428, #513).
- **Spend and limits.** `goal_token_tally_s` (default `0`), the goal token limit above, `factory goal tokens`, a per-goal token tally on the web UI and a limit-aware dispatch throttle (#445, #446, #447, #497).
- **Pull request loop.** The tick caches PR probes and uses REST check-runs instead of GraphQL (#505, #510), a judge is not auto-started on a head without current verdicts or while the red-main freeze refuses merges (#452, #483), the judge refuses to merge when the agent is stopped or the task is on hold (#500), the hold event is logged once per hold (#451), and coder CI resume gets a role filter, a dropped-resume record and a probe throttle (#437). The mechanical merger waits until the latest push test run on main is green and matches main's current commit (#503), and skips tasks under a status-only judge hold (#499). A judge is also not started on a head that already has current verdicts (#504).
- **Tick resilience.** A failed start of one queued row, or an exception raised while starting one, no longer ends the tick (#455, #502). The tick sweeps stale CI leftovers in `/tmp` (#463). `factory stop` closes leftover shells and the reaper checks panes that share a working directory (#484).
- **Research and review skills.** Research skills require hypotheses, counter-evidence and a verification gate; the multi-angle review skill records the workflow run id; the reviewer skill reports the quick run on the PR head (#436, #480, #464).
- **Other CLI.** `factory inbox --show` lets the sender read its own message (#476). `factory task note` refuses a bad or duplicate task id (#507). Starting a researcher on the Cursor runtime is refused, and start diagnostics are saved when it is unclear whether a start worked (#514). Utilization counts the researcher as a worker (#430). A temp-home tick no longer touches the live checkout (#512).
- **Cursor runtime.** Cursor policy files now live outside every git work tree, so a worker pane at the repository root loads its policy hooks; the adapter logs early-deny paths. A script audits Cursor session logs for tool calls that ran unguarded. A failed Cursor start exits 3, marks the agent exited and saves a redacted scrollback in the start log, and a relaunch is proved by its own pane session (#545, #546, #544, #547, #543, #552).
- **Agent start and identity.** `factory spawn` keeps the bare HQ role names and allows one live boss and one live director per org (#555). The git credential config honours the owner's `includeIf` identity, and the worker sandbox resolves the owner identity in the pane's working directory with `--includes` (#554, #559). When the Claude weekly gate is closed, the boss is offered a move of the goal to the Cursor org (#532). Claude workspace trust is pre-registered for per-task clones under `worktrees/` only (#525).
- **Clean-up.** `factory clean` checks a clone's own tips inside the clone and ignores `refs/replace`, grafts and the commit-graph when it checks clone ancestry, so it cannot delete unmerged work (#548, #549, #550).
- **Config.** `factory config --changed` lists the keys whose live value differs from the default, and `factory config --check` validates every live value and exits 2 if any is bad (read-only; the set path is unchanged).
- **Worker plugins.** Account plugins are disabled on roles other than the boss through `enabledPlugins`, and coder and qa may not edit the live checkout's `plugins/` or the top-level `.claude-plugin` (#491, #450, #461).
- **CI.** The guard-diff test is split across shards, the guard-diff and guard-equiv jobs share a 30 minute cap, binary diffs and new top-level paths count as risky and run the full suite, clone-trust refusals gain tests (#528), and GitHub Actions are updated (checkout, setup-python, setup-go, upload and download artifact) (#481, #471, #479, #467, #487, #488, #490, #522).
- **Docs.** The README describes both runtimes, the user docs and screenshots match this release (#556), the stale boss-wake and goal-token refusal docs are fixed (#526), `docs/worker-guard-go.md` documents the `guard_impl` rollback and `docs/worker-sandbox.md` the live `worker_gh_roles` rollout (#542, #558), and the coder, qa and reviewer guidance asks for no new Python files (#557). New [docs/terminal-backends.md](https://github.com/volekerb/hivemill/blob/main/docs/terminal-backends.md), [docs/retro.md](https://github.com/volekerb/hivemill/blob/main/docs/retro.md), [docs/web-redesign-brief.md](https://github.com/volekerb/hivemill/blob/main/docs/web-redesign-brief.md), [docs/guard-diff.md](https://github.com/volekerb/hivemill/blob/main/docs/guard-diff.md) updates and a documented milestone step in the release steps (#449, #466).

### Security

- **Worker guard (Python).** Restricted roles can no longer: pass `git config` arguments built from a shell expansion, or put a value option before `--get` to get past the key check; close `~user` targets, copy into a parent directory, run `find -delete` or `git init` in a protected tree; run `git push` through `git submodule foreach`, `rebase -x`, `bisect run` or `difftool -x`. Roles that may not push also lose `gh issue`, `gh workflow` and `gh pr` writes (reviewer and qa keep `gh pr comment`), `gh pr/issue/release new`, and `gh repo`, `label`, `secret` and `variable` writes. Hook entries now carry a 120 second timeout and block on failure (#429, #448, #395, #454, #462, #470, #473, #342).
- **Live checkout.** The tick's own git helper refuses `git checkout`, `switch` and most `reset` on the live factory checkout, so a sync path cannot move it off main (#508). The Python guard also refuses live-checkout `git remote` and repo-config writes (including alias, include and push-URL overrides, also when they follow verbose flags), and `send-pack` for the judge and cleaner (#511). The lead's goal-only command runs the same guard descent, closing a trap and git alias hole (#408).
- **Go guard.** Mirrors of the live-checkout remote guard and the retro role refusals (#541, #530, #553), and of the `gh api` non-GET refusal, `env -S`, the git config read rules and expansion refusal, the coder push pin and `xargs`, the `gh` no-push writes, owner-terms brace handling and the earlier flag and archive rules (#433, #427, #432, #496, #498, #519, #509, #518, #390, #520, #517, #501, #493, #468, #434).
- **Owner-terms check.** The brace check ignores words that appear only inside single-quoted `grep`, `rg`, `jq` or `gh --jq` arguments, and handles `cd` before `gh --jq` (#475, #506).
- **Sandbox and alerts.** `owner_alert_send` sends fixed fields only and reads its topic from a private file (#453). Account plugins are off for workers (#491).

### Known limits

- **Pre-release.** Interfaces and behaviour may change before 1.0.
- **hc backend.** Experimental and off by default. In one trial `hc wait` printed its output but did not return, so automation must not rely on it. Worker-guard parity and the full spawn path are not complete for `hc`; keep `terminal_backend` at `herdr` or `auto`.
- **Worker sandbox.** Opt-in through `sandbox_roles` (empty, so off) and unchanged in this release. It is a tripwire, not a boundary against a determined adversary, and has no egress filter. Read [SECURITY.md](https://github.com/volekerb/hivemill/blob/main/SECURITY.md) first.
- **Go guard.** Python stays the default guard; the Go guard is opt-in through `guard_impl` and its parity is still being completed.
- **Retro.** The retro agent runs on the Cursor runtime; a host without Cursor set up gets no daily report. A real Cursor session needs `agent login` or `CURSOR_API_KEY`.
- **Cursor runtime.** Policy hooks for the boss, director and evaluator roles under Cursor are covered by live pane checks of the HQ panes plus configuration and documentation evidence, not by a full session sweep.
- **Single box.** It is built for one machine, and it needs herdr and either Claude Code or Cursor.

### Upgrade

- **Database.** New tables `rejection_incidents`, `retro_runs`, `retro_reports`, `owner_alert_feed` and `goal_token_tally`, and a new column `goals.token_limit` (empty means no limit). The CLI creates them itself on the first run and the migration is idempotent. No table or column is removed or renamed.
- **Breaking: `--cause`.** `factory verdict --fail` and `factory judge --reject` now exit 2 without `--cause`, and record nothing. Allowed values: `unclear_spec`, `bug`, `missing_test`, `stale_or_conflicting_branch`, `wrong_review`, `gate_refusal`, `other`. Update any script or role text that calls them without it (#492).
- **Config.** 10 keys added since v0.3.0, none renamed or removed: `boss_wake_after_s`, `boss_wake_cooldown_s`, `cap_fallback_offer`, `goal_token_tally_s`, `owner_alert_feed`, `owner_alert_send`, `retro_enabled`, `retro_hour`, `retro_max_minutes` and `terminal_backend`. The registry is `bin/flags.json`; run `factory flags` to see all keys.
- **Flags.** No default of an existing key changed. Off by default: `cap_fallback_offer` (`0`), `owner_alert_feed`, `owner_alert_send`, `goal_token_tally_s` (`0`) and every `hc` use (`terminal_backend` is `auto`, which keeps `herdr` when it is installed). Active after the upgrade: `retro_enabled` (`1`; `factory config retro_enabled 0` turns the daily retro off), and the boss wake (`boss_wake_after_s` `900`, `boss_wake_cooldown_s` `1800`).
- **Steps.** A live factory needs no checkout: the tick fast-forwards `~/factory` main to the tag commit within a minute (after `git -C ~/factory fetch --tags`, check that main contains the tag: `git -C ~/factory merge-base --is-ancestor v0.4.0 main && echo ok` prints ok); `git checkout v0.4.0` is only for a fresh, non-live install. Then run any `factory` command once so the migration runs, and run `factory flags` to review the keys. To use the daily retro, make sure the Cursor runtime is set up (see [docs/runtimes.md](https://github.com/volekerb/hivemill/blob/main/docs/runtimes.md)); otherwise set `retro_enabled` to `0`. See [docs/SETUP.md](https://github.com/volekerb/hivemill/blob/main/docs/SETUP.md).

### All merged changes since v0.3.0

#### Added

- **Weekly-cap offer.** Before, when the Claude weekly cap was reached, queued Claude goals waited and nobody was told they could move. Now, with `cap_fallback_offer` on (default `0`), the tick mails the org's boss once per goal and cap window with the ready `factory goal org G-xxx cursor` command, and never moves a goal itself. See [docs/runtimes.md](https://github.com/volekerb/hivemill/blob/main/docs/runtimes.md) (#532).
- T-1270: no-new-Python guidance for coder, qa, reviewer (G-041 SC4)
- test: drop dead home continue in HQ add-dir loop
- T-1145: treat new top-level paths as risky full CI

#### Changed

- T-1284: workerbox owner_identity resolves in pane cwd with --includes
- T-1265: spawn keeps bare HQ role names, one live boss/director per org
- T-1259: worker-sandbox.md states the live worker_gh_roles rollout
- T-1262
- T-1264: ghcred gitconfig honours the owner's includeIf identity
- T-1268: v0.4.0 docs: README for two runtimes, user docs pass, regenerated screenshots
- T-1261: relaunch cursor-agent by-pane session proof
- T-1214: map hc OSC 7501 status and never treat missing as idle
- T-1258: factory clean clone ancestry ignores grafts and commit-graph
- T-1257: factory clean ignores refs/replace in clone ancestry checks
- T-1256: factory clean checks a clone's own tips inside the clone
- T-1255: cursor_session_audit follow-ups (since padding, field escaping, outcome labels)
- T-1253: Cursor session-log audit script
- T-1252: Cursor policy dir outside every git work tree
- T-1247
- T-0357
- T-1213
- T-1229: offer claude-boss a goal move to cursor when the Claude weekly gate is closed
- T-1228: factory config --changed and --check
- T-1244: usage follow-ups: Cursor by agents.org, parsed-time row order, goal_usage single scan
- T-1219
- T-1242: /tasks sortable Cost, Tokens and Wall time columns
- T-1243: per-PR metrics lines in docs/web-ui.md and v0.4.0 release note
- T-1241: goal Cost and time card, median/p90 cost and tokens per merged PR on /throughput
- T-1240: /task/<id> lifecycle, cost-and-tokens and rework panel
- T-1239: task_usage()/goal_usage() per-agent tokens, cost, rework share, Cursor rows
- T-1238: task_lifecycle() stages for one task
- T-1235: pin TZ in clock-dependent schedule and blocker tests
- T-1234: FactoryEnv defaults retro_enabled=0 so tick tests do not depend on the clock
- T-1232: tests for clone-trust foreign-uid, race-retry and clean-side refusals
- T-1231: make test_db_layout independent of the wall clock (retro schedule)
- T-1223: draft v0.4.0 release notes and changelog entry
- T-1220: pre-register Claude workspace trust for per-task clones under worktrees/ only
- T-1226: link retro.md from docs index under Operate it
- T-1209: document daily retro loop and config keys
- T-1142
- T-1207
- T-1040: Go mirror of T-0907 coder push pin and xargs
- T-1167: Go mirror of terms_brace_view and dash rule
- T-0990
- T-1206
- T-1200
- T-1199
- T-1198
- T-1155: mirror T-0995/T-1154/T-1156 gh no-push writes in Go
- T-1197
- T-1078
- T-1194: cache tick PR probes with REST check-runs
- T-0836: let terms_brace_view handle cd before gh --jq
- T-0988
- T-0969
- T-0917
- T-1184: keep cmd_tick alive when dequeue spawn raises Exception
- T-1085: refuse judge merge when agent is stopped or task is on hold
- T-1137: Go mirror of T-1097 git config parsed-arg checks
- T-1125
- T-1103: Go mirror of T-1063 git config expansion refusal
- T-1188
- T-1093: README install = 3 commands + link; SETUP documents the installer
- T-1175
- T-0644: disable account plugins via enabledPlugins on non-boss roles
- T-1043
- T-1189
- T-1084: terminal backends (herdr/hc), doctor/res, missing status
- T-1187
- T-1181: bump actions/setup-python to v7 in CI workflows
- T-1172
- T-1180: bump actions/setup-go to v7 in tests workflow
- T-1179: use actions/checkout@v7 in GitHub workflows
- T-1178: actions/download-artifact v4 to v8 in tests workflow
- T-1177: bump actions/upload-artifact to v7 in tests workflow
- T-1153: tick does not autospawn a judge while the red-main freeze refuses merges
- T-1157: multi-angle-review skill: record workflow run id; empty result is not clean-diff evidence
- T-1168: split test_guard_diff across unittest shards by test id
- T-0822
- ci: classify binary numstat diffs as risky tier (T-1166)
- T-1147: reviewer skill S1 reports quick run on PR head, merged-tree check left to CI/judge
- T-1165: allowlist goal-light-phone.png random-byte email false positive
- T-1162: inbox --show lets the sender read its own message
- T-1160: R4 redesign: chart labels, quality/resources phone cards, throughput grid, changelog, width pass
- T-1159: R3 phone cards, task title block, goal Intent and Teams first
- T-1148: R2 F-27 goal-and-team tree and Needs-you strip on Overview, same goal row on /goals
- T-1150: tmp_sweep_harness passes the closed comm list to _proc_holds
- T-0995: no-push roles: gh issue, workflow and pr writes refused; reviewer and qa keep gh pr comment
- T-1146: tick sweeps stale CI leftovers in /tmp
- T-1152
- T-1083: Go mirror git config exact-table read rules (T-1035/T-1064)
- T-1141: R1 shell redesign: stacked phone header, no-wrap switches, Filters disclosure, More on demand, Over cap row
- T-0908: coder push pin covers git submodule foreach, rebase -x, bisect run, difftool -x
- T-1135: a failed start of one queued row no longer ends the tick
- T-1092: hivemill plugin marketplace manifest and /hivemill:setup skill
- T-1091: CI job runs the installer in clean containers
- T-1139: test Host.download uses HttpsOnlyRedirect; curl test independent of tmpdir name
- T-1136: ntfy sender for the needs-you feed (flag off), closed-feed pruning
- T-1090: non-interactive installer plugins/hivemill/scripts/install.py
- T-1098: judge autospawn needs verdicts on the current head; tick resumes count as attempts
- T-1097: git config value option before --get no longer passes the glob check
- T-1117: refuse coder and pm at the goal's token limit (F-74, L3)
- T-1130: judge-hold event once per hold, not every tick
- T-1104: coder_ci_resume_tick follow-ups (role filter, resume-dropped, probe throttle, Cursor test)
- T-1128: milestone step in release steps; setup label in owner commands
- T-1105: research skills: hypotheses, counter-evidence, verification gate
- T-1116: per-goal token limit, one warning at 80% (F-74, L2)
- T-1120: test cmd_tick calls owner_alert_feed_tick (F-50)
- T-1114: per-goal token tally in the tick, factory goal tokens (F-74, L1)
- T-1111: dark needs-you feed and factory alerts (F-50)
- T-1115: Cost per merged PR on /throughput (F-06)
- T-1113: per-task list-price cost line on the task page
- T-1112: Unattended share tile on /throughput (F-06)
- T-1110: owner_attention(con), one narrow needs-you selector
- T-1073
- T-1067: utilization counts researcher as a worker (UTIL_WORKER_ROLES)
- T-1057: reviewer/qa rule text posts with gh pr comment --body-file <path>
- T-1080: tick alerts about a goal reach the goal org's lead, else its director

#### Fixed

- T-1254: log adapter early-deny paths; fix policy_workspace docstring
- T-1230: fix stale boss-wake and goal-token refusal docs
- Fix tick check-runs gh api to use GET with -f query params.
- T-1176: Web UI SC4 visual fixes (G-015)
- T-1164: R6 redesign evidence: after screenshots, review doc, screenshot tool fixes
- T-1144: deny coder/qa edits to top-level .claude-plugin (fixes red main)
- T-1140: R0 redesign brief, 44 before screenshots, screenshots --evidence, web-design.md fix

#### Security

- Skip retro in guard-equiv --roles all until T-1219.
- T-1208: retro role guard (SC3)
- T-1134: limit-aware dispatch throttle, owner-alert hardening, token limit cleanup
- T-0983: guard closes ~user targets, copy into a parent, find -delete, git init for every protected tree
- T-0985: Go guard mirror of T-0808 (python flags, ar @file, python -c extract, inline writer)
- T-1190: split hc guard parity from PR #485
- T-1038: Go mirror gh api non-GET method guard (T-0987/T-1030)
- T-1118: reap same-cwd guard; stop closes leftover shells
- T-0960: worker-guard hook entries: timeout 120 and onFailure block
- T-1071: Go mirror env -S/--split-string deny (T-1037)
- T-1121: worker-guard: owner-terms brace check ignores single-quoted grep/rg/jq/gh --jq words
- T-1156: worker-guard: gh repo/label/secret/variable writes for no-push roles; -R-first frozen gap
- T-1154: worker-guard: gh pr/issue/release new count as create
- T-1158: guard-diff job cap 20 to 30 min, same as guard-equiv
- T-1149: docs/guard-diff.md: guard_diff ignores modes; untagged runs every role plus hq
- T-1132: deny Edit/Write on live checkout plugins/ for coder and qa
- T-1063: worker-guard refuses git config args built from an expansion

## [0.3.0] - 2026-11-05

Hivemill v0.3.0 is a pre-release. It adds a versioned release process and flag registry, a second agent runtime (Cursor) with support for several orgs side by side, a tighter pull request loop and a lot more worker-guard hardening. Most new automations are opt-in and off by default; a few small housekeeping changes are active after the upgrade, and the Upgrade section lists them and how to turn them off.

### Highlights

- **Cursor runtime and two orgs.** Roles can run on Cursor instead of Claude Code, and two orgs (`claude` and `cursor`) can run side by side with their own boss and director. Both are off by default: `agent_runtimes` is empty and `orgs_enabled` is `claude`. See [docs/runtimes.md](https://github.com/volekerb/hivemill/blob/main/docs/runtimes.md) (#242, #255, #269).
- **Pull request loop.** A coder can hand a pull request to review while CI is still running (`coder_ci_handoff`), the judge can wait for the main push run (`judge_wait_main_run`), reviewers and QA can start automatically for a new green head (`review_autospawn`, still off by default), and the tick skips optional GitHub probes when the API quota is low. The two merge and handoff switches are off by default; the quota guard (`gh_quota_min`, `300`) is active (#379, #400, #229, #384).
- **Worker-guard hardening.** Many more ways for a restricted worker to reach `git push`, `gh` writes, git config, protected trees or archive extraction are refused, and a Go version of the guard can run behind a shim (`guard_impl`, default `python`). See [docs/worker-guard.md](https://github.com/volekerb/hivemill/blob/main/docs/worker-guard.md) and [docs/worker-guard-go.md](https://github.com/volekerb/hivemill/blob/main/docs/worker-guard-go.md) (#234, #241, #359, #358, #319).
- **Versioned releases.** A `VERSION` file, `factory --version`, and a release workflow that refuses a tag that does not match `VERSION`. The process is in [docs/RELEASING.md](https://github.com/volekerb/hivemill/blob/main/docs/RELEASING.md) (#213, #215).
- **Flag registry and release gate.** `bin/flags.json` lists every config key with its default and state, and `factory flags` prints it. `ci/release_check.py` checks a merge commit against the release rules and prints the owner's tag commands (#219, #220, #269).
- **Issue intake.** Opt-in (`issue_intake_repos`, empty and so off by default): the tick sends the director one message per new open public issue. See [docs/ISSUES.md](https://github.com/volekerb/hivemill/blob/main/docs/ISSUES.md) (#225).

### New and changed

- **Cursor runtime.** `agent_runtimes` takes `role=runtime` pairs or `*=cursor`; `cursor_pilot_roles` is the older alias. Cursor agents get their own isolated policy, count in the spawn gate and `factory res`, skip the Claude usage caps, and show as a runtime chip in the web UI. Spawns are refused when a pane limit is recorded, and the `evaluator` role always stays on Claude (#242, #255, #236, #262, #308, #315, #397).
- **Orgs.** `orgs_enabled` (default `claude`) lists the orgs whose boss and director `factory up` keeps running; `org_prefix_default` (default `0`) gives the default org prefixed agent names too. Each goal belongs to one org, the daily digest is grouped by org, and mail to a bare `boss` or `director` goes to the sender's own org (#242, #317, #403, #426).
- **Researcher role.** A new `researcher` role answers one research question from public sources in a sandbox, with six research skills; docs in [docs/researcher.md](https://github.com/volekerb/hivemill/blob/main/docs/researcher.md) and [docs/research-team.md](https://github.com/volekerb/hivemill/blob/main/docs/research-team.md) (#247, #250, #263, #284).
- **Pull request loop.** `coder_ci_handoff` (default `off`; `resume` or `fresh`, and it needs `review_autospawn` on) lets a coder finish at PR open and the tick starts review at green; `coder_ci_resume_max` (default `2`) limits restarts on a red head. `judge_wait_main_run` (default `0`) makes merges wait for a green main push run. `red_pr_owner_alert` (default `0`) mails the lead about a red or conflicted PR with no coder. `idle_coder_reap` (default `off`, also `dry-run` and `on`) stops an idle coder with a clean tree and a pushed head. `pr_view_ttl_s` (default `120`) caches the tick's PR probes and `gh_quota_min` (default `300`) skips optional probes when the GraphQL quota is low. A lead or director can hold a task from the judge. A mechanical merge is held while QA has a pending live run. `behind_ok` no longer applies when main changed a file the PR also changes (#379, #400, #363, #398, #384, #393, #321, #386, #324).
- **Tick and housekeeping.** `exited_pane_reap_mode` (default `dry-run`, so it only records what it would close; `on` closes the pane of a worker that has exited), `state_dump_interval_s` (default `3600`) throttles state-branch exports, and the red-main alert names the real repo and re-checks a red repo every tick. A dirty tracked file in the live checkout alerts the director once (#349, #280, #245, #346).
- **Install and upgrade.** Setup installs from the latest release tag, and [docs/SETUP.md](https://github.com/volekerb/hivemill/blob/main/docs/SETUP.md) has an Upgrade section (#214).
- **Issues and releases.** `ci/release_check.py` also checks the Cursor runtime (#269). [docs/ISSUES.md](https://github.com/volekerb/hivemill/blob/main/docs/ISSUES.md) describes the triage labels (#216, #218).
- **CLI.** `factory task note` refuses an empty body, `factory task update --spec` and `--acceptance` refuse empty input, `factory task update --role` changes a task's role, and `factory spawn --task` takes the goal and team from the task (#419, #327, #330, #314).
- **CI.** The guard-diff job runs on guard-path pull requests, and the guard unit tests run in three shards (#328, #407).

### Security

- **Worker guard.** Restricted roles can no longer assign `HOME`, `PATH` or `GIT_*` through shell builtins, reach git config through a `.git` gitfile or an archive extract, run interpreter inline code or stdin that launches `git push` or `gh` writes, or use `env -S`. Coders must use a literal git subcommand and may push only their own branch. `gh api` write methods, `gh release` writes and `~/.local/bin` are protected, and worker settings now call one guard shim (#210, #222, #212, #241, #413, #416, #359, #340, #391).
- **Researcher sandbox.** The researcher always runs in the worker sandbox, and may use `gh api` only for GET (#266, #292).
- **Cursor.** Cursor commit and PR attribution is switched off, and Cursor's MCP and edit tools follow the same guard rules (#279, #291).

### Known limits

- **Pre-release.** Interfaces and behaviour may change before 1.0.
- **Worker sandbox.** Opt-in and not a security boundary: it is a tripwire, not a boundary against a determined adversary, and it has no egress filter. Read [SECURITY.md](https://github.com/volekerb/hivemill/blob/main/SECURITY.md) first.
- **Go guard.** Python stays the default guard; the Go guard is opt-in through `guard_impl`.
- **Cursor.** A real Cursor session needs `agent login` or `CURSOR_API_KEY` on the host, and the Claude process cap counts Claude processes only.
- **Single box.** It is built for one machine, and it needs herdr and either Claude Code or Cursor.

### Upgrade

- **Database.** Three columns are added, and the CLI adds them itself on the first run (the migration is idempotent): `goals.org` (default `claude`, so existing goals stay in the default org), `agents.org` and `tasks.judge_hold_reason`. Nothing is removed or renamed.
- **Config.** 16 keys added since v0.2.0, none renamed or removed: `issue_intake_repos` and `agent_runtimes`, `coder_ci_handoff`, `coder_ci_resume_max`, `cursor_pilot_roles`, `exited_pane_reap_mode`, `gh_quota_min`, `guard_impl`, `idle_coder_reap`, `idle_coder_reap_s`, `judge_wait_main_run`, `org_prefix_default`, `orgs_enabled`, `pr_view_ttl_s`, `red_pr_owner_alert`, `state_dump_interval_s`. The registry is `bin/flags.json`.
- **Flags.** No default of an existing key changed. The new flags (`agent_runtimes`, `cursor_pilot_roles`, `coder_ci_handoff`, `idle_coder_reap`, `judge_wait_main_run`, `red_pr_owner_alert`, `guard_impl`) are off, or keep the old behaviour, by default. Active after the upgrade: `gh_quota_min` (`300`; set `0` to never read the quota), `pr_view_ttl_s` (`120`; `0` turns the cache off), `state_dump_interval_s` (`3600`; `0` exports every tick), `exited_pane_reap_mode` (`dry-run`; `off` stops the log entries) and the live-checkout dirty-file alert to the director (no setting). The only wording change in the registry is the summary of `red_main_interval_s`; its default is still `120`. Run `factory flags` to see the full list. See [docs/SETUP.md](https://github.com/volekerb/hivemill/blob/main/docs/SETUP.md).

## [0.2.0] - 2026-10-30

Hivemill v0.2.0 is a pre-release: a redesigned web UI, a faster pull request loop and a much harder worker sandbox, on top of the v0.1.0 chain of Claude Code agents. Most new automation is opt-in and off by default.

### Highlights

- **New web UI.** A redesigned cockpit with an overview page, goal, task and agent pages, and new insight pages for quality, throughput, resources and token use. Self-hosted font, no external requests, and a phone layout. See [docs/web-ui.md](https://github.com/volekerb/hivemill/blob/main/docs/web-ui.md).
- **Faster pull request loop.** Review and QA can start the moment a PR opens (opt-in), the merge queue refreshes only its head, agents start without blocking the tick, and an opt-in mechanical merger can land low-risk PRs without a judge agent. A project can run its tests on your own machine through a local gate (set per project), and CI runs in tiers so a docs change does not run the full suite.
- **Opt-in worker sandbox.** Workers can run in an unprivileged user and mount namespace with an allow-list view of the home directory, a worker-only Claude login and sandboxed test and gate runners. It is off by default (`sandbox_roles` is empty). See [docs/worker-sandbox.md](https://github.com/volekerb/hivemill/blob/main/docs/worker-sandbox.md).
- **Go quick win.** The first pieces of the worker guard move to Go: a byte-exact port of Python's `shlex`, the guard front end and command analyser, and the git rules. The Go guard is built and tested but not wired in yet; Python stays the default.
- **A new README.** New layout, fresh screenshots and a social preview image.

### New and changed

- **Insight pages.** `/quality`, `/throughput`, `/resources` and `/tokens` show how the factory is doing. Every page renders on the demo database in the render-time benchmark. See [docs/web-ui.md](https://github.com/volekerb/hivemill/blob/main/docs/web-ui.md).
- **Review autospawn.** Opt-in (`review_autospawn`, off by default): the tick starts the reviewer and QA at PR open and reserves review slots. See [docs/review-autospawn.md](https://github.com/volekerb/hivemill/blob/main/docs/review-autospawn.md).
- **Mechanical merger.** Opt-in (`mech_merge`, default `off`, with a shadow mode first): the tick merges tier T0 to T2 PRs through the same gate checks the judge uses. See [docs/mech-merge.md](https://github.com/volekerb/hivemill/blob/main/docs/mech-merge.md).
- **Local gate.** `factory gate run` runs a project's gate command and records the result per PR head; it applies once a project sets `gate_cmd`. `factory test` runs tests in a sandboxed runner with resource caps (`test_sandbox`, default `0`). See [docs/local-gate.md](https://github.com/volekerb/hivemill/blob/main/docs/local-gate.md).
- **`factory prcheck`.** Catches the usual PR misses before review. `prcheck_required` (default `0`) makes `factory done` require it.
- **Red-main freeze.** Opt-in (`red_main_freeze`, default `0`): merges stop while `main` is red. See [docs/red-main.md](https://github.com/volekerb/hivemill/blob/main/docs/red-main.md).
- **Contributor flow.** How an outside PR is gated and why forks are safe. See [docs/contributor-flow.md](https://github.com/volekerb/hivemill/blob/main/docs/contributor-flow.md).

### Security

- **Opt-in worker sandbox.** Namespace allow-list view, worker-only login, masked `/run` and detection of sandbox escapes. Per-role GitHub token files are supported; scoping those tokens is part of your own setup, see [SECURITY.md](https://github.com/volekerb/hivemill/blob/main/SECURITY.md) and [docs/worker-sandbox.md](https://github.com/volekerb/hivemill/blob/main/docs/worker-sandbox.md). Design: [ADR 0002](https://github.com/volekerb/hivemill/blob/main/docs/adr/0002-sandbox-runtime-v3.md).
- **Public text guard.** Pull request text, commits and pushed diffs are scanned for private data, with a pre-push hook installed in task worktrees and a check again at merge.
- **Branch protection.** The publish script sets admin enforcement on the public `main`, and the tick alerts when it is missing.
- **Worker guard.** Coder pushes are pinned to the coder's own task branch, and more launcher and test-runner routes fail closed.

### Known limits

- **Pre-release.** Interfaces and behaviour may change before 1.0.
- **Worker sandbox.** Opt-in and not a security boundary: it is a tripwire, not a boundary against a determined adversary, and it has no egress filter. Read [SECURITY.md](https://github.com/volekerb/hivemill/blob/main/SECURITY.md) first.
- **Go guard.** The Go port of the worker guard is partial and not used by default.
- **Single box.** It is built for one machine, and it needs herdr and Claude Code.

### Upgrade

- **From v0.1.0.** Pull `main` and follow [docs/SETUP.md](https://github.com/volekerb/hivemill/blob/main/docs/SETUP.md). The opt-in features above (sandbox, review autospawn, mechanical merger, local gate, `prcheck_required`, red-main freeze) stay off until you turn them on. The guard and CI changes apply on upgrade: the pre-push public-text hook is installed on every spawn, coder pushes are pinned, CI tiers and the branch-protection alert are active, agent start is non-blocking and the merge queue refreshes head-only. The sandbox needs the prerequisites listed in that guide.

## [0.1.0] - Initial public release

First public release of the factory, published from a fresh repository.

Hivemill v0.1.0 is a pre-release: the first public cut of an AI factory that runs a chain of Claude Code agents on one box.

### Highlights

- **Chain of command.** An owner talks to a boss, which hands goals to a director, team leads and workers (pm, coder, qa, reviewer, judge, cleaner).
- **Merge gate.** Only the judge merges, and only when the reviewer and QA verdicts pass.
- **One SQLite DB and one CLI.** Every goal, plan, task, message and verdict lives in a single database that you read and write through `factory`.
- **Web UI.** Read-only pages show goals, tasks, agents, throughput and quality.
- **Resource-aware spawning.** Agents start only when the box has the memory and CPU for them.

### Features

- **Setup and operations.** Install, boot units and reboot recovery are described in [docs/SETUP.md](https://github.com/volekerb/hivemill/blob/main/docs/SETUP.md) and [docs/operations.md](https://github.com/volekerb/hivemill/blob/main/docs/operations.md).
- **Verdict gates.** The rules for reviewer, QA and judge verdicts are in [docs/verdict-gates.md](https://github.com/volekerb/hivemill/blob/main/docs/verdict-gates.md).
- **Goal lifecycle.** A request becomes a goal with a plan and success criteria, see [docs/goal-lifecycle.md](https://github.com/volekerb/hivemill/blob/main/docs/goal-lifecycle.md).
- **Worker guard.** Hooks block actions outside a role's job, see [docs/worker-guard.md](https://github.com/volekerb/hivemill/blob/main/docs/worker-guard.md).
- **Web UI.** Pages for goals, tasks and agents are covered in [docs/web-ui.md](https://github.com/volekerb/hivemill/blob/main/docs/web-ui.md).
- **State branch.** Markdown exports and a database dump are pushed to a state branch, see [docs/state-branch.md](https://github.com/volekerb/hivemill/blob/main/docs/state-branch.md).

### Known limits

- **Pre-release.** Interfaces and behaviour may change before 1.0.
- **Worker sandbox.** The per-agent worker sandbox is unfinished. Agent isolation is a tripwire, not a sandbox: it stops honest mistakes and makes bypasses visible, but it does not contain a determined adversary. Read [SECURITY.md](https://github.com/volekerb/hivemill/blob/main/SECURITY.md) first.
- **On-demand agents.** Starting agents on demand is not done yet.
- **Single box.** It is built for one machine, and it needs herdr and Claude Code.

### Install

- **Requirements.** Python 3.11+, git, gh, herdr and Claude Code.
- **Steps.** Follow [docs/SETUP.md](https://github.com/volekerb/hivemill/blob/main/docs/SETUP.md) and the quickstart in the [README](https://github.com/volekerb/hivemill/blob/main/README.md). The command line tool is `factory`.

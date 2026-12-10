# hivemill planner, owner queue and digest

The runner ([option-b-runner.md](option-b-runner.md)) runs only the tasks it is given or finds ready. Before the planner, nobody kept the ready queue full: with `projects` empty, or with backlog specs that fail the spec gate, a night passed with no dispatch. Work held for the owner also waited without the owner being told. The planner replaces the old director for planning; the owner talks to the factory through the [boss chat](#boss-chat), a separate session that only the owner types into.

## Planner session

```
hivemill planner start          # turn it on and start the session (the daemon keeps it alive from now on)
hivemill planner status         # on/off, terminal state, last wake, pending reasons, levels, open questions
hivemill planner wake [REASON]  # wake it now, past the debounce
hivemill planner stop           # turn it off and close the terminal
```

- One interactive Claude Code session in an hc terminal named `planner`, pinned to the local hc core like task sessions (`StartSession`). Model `planner_model` (default `claude-opus-5-5`), effort `planner_effort` (`medium`). Fable is refused. The session runs in `state/hivemill/planner`, with workspace trust pre-registered.
- Prompt: `roles/hivemill/planner.md`. Settings: `roles/hivemill/planner.json.in`. Both are built into the binary like the task roles (`go generate ./internal/hm`).
- Its agents row has role `planner`, and its session ids go to `hm_sessions` with task `planner`. They never count toward a run's budget or the scoreboard.
- The planner owns the active goals. It keeps each project's ready queue at `planner_queue_min` (default 3) lint-passing tasks, sized for one session under `task_budget_usd`, and splits oversized ones. A failed run is retried in place: `hivemill task retry T-x --note TEXT` (after `hivemill task update` when the spec or a proof was wrong) starts a fresh session on the same branch, which updates the same PR, up to `retry_max` (default 2) times; after that it becomes an owner question. The same command restarts a run that `hivemill run stop` ended (task `todo`) once the cause of the stop is gone, on its branch and PR and without using a retry. A re-file (`task add --refile-of`) is refused while the old task's PR is open, and `hivemill task cancel` closes the task's open PR (the branch stays), so a split cannot leave an orphan PR.
- Neither the planner nor the boss adds or changes acceptance on a run past its gate (gated, judging, judged, merging or held). The run goes back to the worker (retry with a note, or an answer to the hold that says what to fix), so the gate reruns every criterion on the new head. Retry is refused for active and held runs. For a failed run, retry with a note; for a judge HOLD, answer its question with what to fix. Owner-only holds stay with the owner. A new criterion goes in a follow-up task.
- **What it may run.** The CLI lets the `planner` role run `goal`, `task`, `lesson list|show`, `run status|handoff`, `report`, `health`, `upstream add|status`, `ask add|list|answer|withdraw`, `config` (it sets only `projects`, `max_concurrent` and `planner_queue_min`; limits, budgets, models, retries, alerts and guard keys are the owner's, and secret values are not readable), `drain` (never `resume`: lifting a pause is the owner's), `planner wake` and `planner done ID... [--note TEXT]`. It acts for the owner like the old boss: a planner answer approves a judge HOLD (not a T3 hard limit or an owner-only merge) and is recorded `by=planner` with one owner alert line; a release stays owner-only. Starting and stopping the planner remain owner-only. It refuses `task update` on a task with an active run, and a status of `done`, `in_progress` or `in_review`. Its PreToolUse hook (`hivemill planner hook`, fail closed) allows in Bash only those hivemill commands, read-only `git` (`-C DIR` allowed, no `-c`, no `--output`) and `gh pr|issue|run list|view`, optionally piped into `head`, `tail`, `wc`, `grep`, `cut`, `sort` or `jq`, which read stdin only (no file operands, no file-reading flags; `git --no-index` is refused). It refuses `;`, `&&`, `||`, redirects and command substitution. One quoted heredoc (`<<'EOF'`) may feed stdin. Edit, Write and NotebookEdit are refused. Read, Grep and Glob are refused under hidden directories of the home directory (a relative path is resolved against the session's cwd first).

## Wakes

The daemon runs `PlannerPass` after every pass:
1. Each held run gets one owner question (ref `held:<task>:<round>`; a gate that timed out twice adds `:gate:<head>`). It is withdrawn once the run is no longer held.
2. With the planner on and its terminal gone, the planner is resumed with `claude --resume <last session id>` (the SessionStart hook keeps the id current), at most `resume_max` times in 24 h. After that: one owner alert `hivemill-planner` and no more tries until `planner start`.
3. Otherwise `DecideWake` decides. It is a pure function, and its state is kept in `hm_config` meta.
   - **Event reasons** come from `events.jsonl` after a byte cursor: `task.failed`, `run.held`, `budget.reached`, `goal.checked`, `ask.answered`. A `task.failed` for a run blocked by policy arrives as `task.refile`.
   - **Level reasons** come from the DB: `queue_low:<project>=<startable>/<min>` for a project with an active goal, `unstartable:<task>` for each todo task of `projects` that fails the spec gate (one work item per task; the pass also logs `task.unstartable` once), `none_startable:todo=N,blocked_by_deps=N,blocked_by_lint=N[,have_a_run=N]` (new only when it appears, not when its counts change) when a run slot is free and todo tasks exist but none can start, `not_dispatched:<project>` for an active goal outside `projects`, and `goal_done:<goal>` when all its tasks are done. `dead_dep:<task>=<dep>(cancelled|failed)` is a todo task of an active goal whose `depends_on` names a task that can never be done: the planner's work item is to re-point or drop the dependency. `hivemill task list --blocked` shows such a dependency as `deps: T-x cancelled` or `deps: T-x failed` (other open dependencies as `T-x (<status>)`); the command covers `projects` only, and a task skipped for a run or the spec gate shows that reason first.
   - It wakes when an event happened, or a level appeared that the planner has not heard about. A level that went away (a refilled queue) is not news.
   - A level that was in a delivered wake within `planner_level_quiet_s` (3600; 0 = off) is not news when it comes back, so one that flaps (`none_startable` while `max_waiting`, drain or full slots hold dispatch) does not wake again. Meta `planner_heard` keeps `key=unix` for each level and `planner_gone` the keys whose project or task dropped out since. A level that held all along is not quieted: its work item is still delivered again after `planner_ack_s`. If it still holds once the window is over, it wakes once. A level with a new key (another project, or another count when `queue_low` returns) is news, and so is every event; both go before quieted levels in `items=`. A count that changes while a delivered work item stays open is told with its next redelivery.
   - At most one wake per `planner_min_gap_s` (900; not for an owner answer or a manual wake). A `run.held` or `task.failed` row closed with `planner done` and a level row closed likewise stay closed until the run state or the level counts change; while main is red, `queue_low` and `none_startable` do not wake it (`planner.wake_skipped` is emitted once an hour). It never types into a working planner. A deferred reason stays pending: the cursor moves only after a delivered wake, so the next wake coalesces everything (`task.failed:T-1,T-2`).
4. The wake is one line: `hivemill-wake v1 at=<utc> asks_open=<n> reasons=<reason> ...`.

## Stuck-session recovery

A work item still open after three deliveries and another `planner_ack_s` (default 900 seconds) triggers a planner restart. A continuously busy planner also restarts when work is due after `planner_busy_max_s` (default 1800 seconds; 0 disables this busy limit). An idle observation or a gap longer than ten minutes resets the busy timer.

The old terminal must be confirmed stopped before a replacement is launched. A failed kill or unavailable terminal listing preserves the restart budget and delivery history for the next pass. Successful termination resumes the planner session and marks open work for redelivery. These recoveries share the `resume_max` rolling 24-hour budget with crash recovery. At the limit the live planner stays running and the owner is alerted once per stuck work item. `planner.restarted` records the cause. The planner acknowledges handled items with `hivemill planner done`; reopening work without resolving its cause can exhaust this budget.

## Boss chat

```
hivemill boss start     # turn the owner's chat back on and open it (resumes the last boss session when it can)
hivemill boss status    # terminal, model, session, recorded owner prompts
hivemill boss stop      # turn it off and close the terminal (its transcript stays resumable)
hivemill brief [--since-cursor]   # the factory at a glance, or only what changed since the last cursor read
```

- One interactive Claude Code session in an hc terminal named `boss`, launched by `StartSession` like the planner, in `state/hivemill/boss`. Model `boss_model` (default `claude-opus-5-5`, never Fable), effort `boss_effort` (`medium`). `boss start` resumes the session id in meta `boss_sid` with `claude --resume` and falls back to a new session. A session id with no transcript (`~/.claude/projects/*/<sid>.jsonl`; Claude Code saves none until someone types) is not resumed, and a resume whose terminal ends at once falls back to one new session. The planner's restart does the same. It sends no kickoff: the owner types first. Its tab is `hivemill/boss` in Herdr.app, next to the planner.
- It is on by default. A factory where meta `boss` is unset (a new one, or one where nobody ran `boss stop`) counts as on. When the daemon starts (launchd on a Mac, systemd on Linux) and after each pass, it opens the boss terminal if it is missing: a resume of `boss_sid`, else a new session. Each open counts against `resume_max` in 24 hours, like the planner's restarts. Past that limit the boss stays closed, the owner gets one `hivemill-boss` alert, and `hivemill boss start` resets it. `hivemill boss stop` sets meta `boss` to `off`, and the daemon then never opens it until `boss start`.
- The owner types into it. The daemon reopens a lost boss terminal, and its only text there is a wake note (`boss_wake`, default `on`, owner-reserved; owner decision 2026-12-09). Each open ask (`ask:<id>`, any author) and each held run (`held:<task>@<judged head>`) is a durable `hm_boss_work` row. Rows not yet delivered, and rows delivered over 15 minutes ago that the boss's hook never acked (at most 3 deliveries), go out in one line: `hivemill-wake boss v1 id=<wake>: new open asks #12,#15; new held runs T-1 ...`, ids only, no question text or quotes, telling the boss to settle what is within its authority (an ask with `hivemill ask answer N` and its reason, a held run with `--reason`) and leave the owner-only items open. The existing backlog counts as new the first time. A row closes once its item is answered, withdrawn or no longer held; a new boss session gets the open rows again. The note is typed (`hc send`, never `--force`) at most once per 5 minutes and only while `hc ls` shows the boss `idle` or `done` (not `working`, not `blocked` on a dialog) and `hc read` shows an empty input line; otherwise it waits and meta `boss_wake_pending` says why. The boss's UserPromptSubmit hook acks the note's id and never records a prompt that holds `hivemill-wake boss v1` (anywhere, any case or spacing) as `owner.said`, and no reader of the recorded prompts (`--owner-words`, the latest-message checks) sees a stored prompt that holds it, so nothing the daemon types counts as the owner's words. `Prompt` still refuses the name `boss`, a boss launch with a kickoff is refused, and the daemon presses no other key there. If the session stops at Claude Code's workspace trust prompt, it is closed unanswered and the owner gets one alert. The daemon then waits an hour before it tries again; `hivemill boss start` after trusting the folder opens it at once.
- On a machine without Herdr/`hc` (hc cannot list terminals), the daemon skips the boss and `hivemill health` prints `boss: on, not opened: ...`. `hivemill health` also reports a boss that hit the restart limit or stopped at the trust prompt.
- Prompt: `roles/hivemill/boss.md`. Settings: `roles/hivemill/boss.json.in`. Its agents row has role `boss`, which the CLI lets run every command, with these limits:
  - Its PreToolUse hook `hivemill boss guard` (fail closed) and its deny rules refuse `gh pr merge`, any `--admin`, `sqlite3`, `git push` and `git commit`, `hc send|run|kill`, `herdr pane send`, `hivemill boss`, the event log and the DB file, and Edit and Write. Code changes go only through hivemill tasks.
  - The owner types no commands (owner 2026-12-09: "I don't want to type commands in any ways."). The boss never hands the owner a command, a CLI line or an exact phrase to type: it proposes an owner-only command as a question with the command attached and records the owner's plain answer (see [Owner queue](#owner-queue)). Owner-only commands run on such an approval, or directly with `--owner-words` (checked as for `ask answer`) when the owner said exactly that request unasked: `resume`, `release promote` (never a proposal), `task requeue` of a cancelled task, `gate retry T` (the owner's whole latest message is just a request to retry the gate of T, such as `gate retry T-1234`, and names no other task; each message is used once; without words, the boss's own decision with `--reason`, below), `merge T` (see below; without words, the boss's own decision with `--reason`), `task budget T` above `boss_budget_max_usd` (the owner's whole latest message is just a request such as `raise T-1234's budget to $25`, with that task and that amount), `project gate`, `project checks` that removes or replaces a check (adding one is the boss's own decision, below), `task update T --acceptance` of a task with a run other than a `manual:` amendment (below), and `config` of an owner-reserved key (the usage halt keys, the budgets, `t3_auto_merge`, `auto_revert`, `alert_cmd`, the models, the `boss_*` keys, any key with `guard` in its name, and every factory key; `task_budget_usd` up to `boss_budget_max_usd` is the boss's own decision, below). Each such command is logged (`boss.owner_words`) and sent to the owner as one alert line.
  - `hivemill merge T --owner-words '...'` (the quote is the owner's whole latest message, just a request to merge, approve or ship; each message is used once) has the runner merge a held or merging run. A held run needs an open, mergeable PR at the held head (or a head that only merged the base in), green CI, a judge verdict, and the identity, public text, frozen repo and red main checks. The owner's words approve a judge HOLD, a tier hold or a T3 hard limit. A conflicted PR is never merged. A run behind the base is refreshed first and merges on a later pass. The merge is pinned to the checked head, never bypasses branch protection, and writes `run.merged` with `data.by` = `owner (via boss)` and the words.
  - **The boss's own decisions** (owner 2026-12-09: the boss is unblocked for these; the owner is informed, not asked). Each is recorded `by=boss` with its reason as event `boss.decision` (`data`: command, task or key, old and new value or head, reason) and sent to the owner as one `hivemill-boss-decision` alert line, such as `boss merged T-1234 (#56 at 10fe279, now merged): ...` or `boss set task_budget_usd 5 -> 18: ...`.
    - `hivemill merge T --reason 'WHY'` without owner words: the boss merges a held run on its own judgment, also signing off `manual:` criteria from the PR's evidence. It runs the same checks as an owner merge (open and mergeable PR, the gate ran, no handoff, the judged head or a head that only merged the base in, a judge verdict, and the merge decision once approved), without the owner-message checks, and answers the hold's question `approved (boss decision): WHY` as `by=boss`. It covers a tier hold, a refresh-limit hold and a T3 hard limit of rules e, f and g (PR state, the `t3_auto_merge` default, guard code). It refuses a T3 hard limit of rules a-d (deny/ask/hooks, guard tests, workflows, merge rights), one whose rule letters cannot be read (fail closed), and a judge HOLD: those stay the owner's. `run.merged` has `data.by` = `boss` and the reason. `--reason` is required; the planner and other agents are refused.
    - `hivemill config task_budget_usd USD --reason 'WHY'` and `hivemill task budget T USD --reason 'WHY'` without owner words, up to `boss_budget_max_usd` (default `40`; lowering `task_budget_usd` is always allowed; `off`, `0` and a missing reason are refused). Above it the owner's words are needed as before. `boss_budget_max_usd` itself is owner-reserved, as are `project_daily_budget_usd`, `weekly_budget_usd` and the other reserved keys. A task budget set this way shows `set by boss, reason: ...`.
    - `hivemill gate retry T --reason 'WHY'` without owner words: the boss retries the gate of a run held on a gate infrastructure or baseline failure (`ci_gate.owner_retry` with `data.by` = `boss` and the reason), with the same limits as the owner's retry (only such a hold, the PR open at the timed-out head, no reservation), once per head: a second retry at the same head is the owner's (a proposal).
    - `hivemill task retry T` of a run that `run stop` ended while it was held for the owner (by the owner, the boss or the planner) puts it back on its hold: state held, the same hold, PR and judged head, no new session or round, once `gh` reads its PR as open. The hold's question is filed again if the stop withdrew it, so an approval given before the stop applies on the next pass. `hivemill merge T` (with words or `--reason`) brings such a run back the same way first.
    - `hivemill task update T --reserve 'who and why' --reason 'WHY'` and `--unreserve --reason 'WHY'` (owner 2026-12-09, a second decision): the boss reserves a failed or held task for an outside owner to finish by hand on reviewed evidence, and gives it back. From the boss, both need `--reason` (event data: the task and the reservation).
    - `hivemill task update T --acceptance NEW --reason 'WHY'` on a task that has a run: the boss amends `manual:` criteria a headless session cannot produce so they accept equivalent evidence (for example a runtime accessibility check instead of a screen reader capture). Only `manual:` criteria change, and they stay `manual:`; the same criteria keep the same numbers, order and surrounding text, and nothing else rides along (`--acceptance` alone). It is refused while a run is active. The event records the old and the new text of each changed criterion. The boss then sends the run back (a retry with a note, or an answer to its hold with what to fix), so the gate reruns every criterion on the new head. Changing an automatic criterion, or adding or removing one, on a task with a run needs the owner's words; a task that never ran is unchanged.
    - `hivemill project checks P --check ... --reason 'WHY'`: the boss adds required checks; the new list keeps every current check and adds at least one (event data: old and new list). Removing or replacing a check, `--clear`, and adding a config list over a committed `.hivemill/required-checks` (which it would replace, or which cannot be read) stay the owner's, as does `project gate`.
    - Still the owner's alone: public releases, `resume` after a halt, the weekly usage halt keys, the other reserved config keys, guard and deny rules, credentials and new recurring cost.
- Its UserPromptSubmit hook (`hivemill boss hook`) runs only when the owner submits a prompt:
  - It records the prompt as an `owner.said` event `{sid, ts, sha256, text}` (secrets scrubbed, text up to 2000 characters). Meta `boss_said` keeps the last day's prompts for the quote check. A prompt from a session that is not the current `boss_sid` is not recorded.
  - It adds the change since the previous prompt as context: the `hivemill brief` lines that are new (meta `boss_brief` is the cursor), or one line `factory: N asks open, nothing new`. Nothing runs while nobody types.
- `hivemill brief` prints at most about 1500 characters: drain, drained projects, weekly usage and the planner's state; each open ask (id, scope, 100 characters); held runs; failed runs the planner has not handled yet; and the queue levels (`queue_low`, `none_startable`, ...).
- To pass a request to the planner, the boss runs `hivemill planner wake 'owner: ...'`. To change code, it files a task.

## Owner queue

```
hivemill ask add [--task T|--goal G|--project P] TEXT   # planner, boss or owner
hivemill ask add ... --action 'HIVEMILL ARGS' TEXT       # the boss proposes an owner-only command the owner approves in plain words
hivemill ask list [--all]
hivemill ask answer N TEXT                              # owner, planner or boss; wakes the planner (ask.answered)
hivemill ask answer N --owner-words 'VERBATIM' TEXT     # the boss records an owner decision (by=owner)
hivemill ask withdraw N [WHY]
```

- An owner answer is `by=owner`. A planner or boss answer is `by=planner` or `by=boss`: it may approve a judge HOLD or a tier hold, never a release; of a T3 hard limit only a boss answer counts, and only for rules e, f and g (a planner approval, or a boss approval of rules a-d, is reopened for the owner). Each one is sent to the owner as one alert line.
- With `--owner-words`, the boss records the owner's own decision. The quote must be part of a prompt the owner typed in the boss pane, in the current boss session, within `boss_quote_ttl_s` (whitespace and case do not count; a quote under 8 characters must be the whole prompt). The answer is stored `by=owner` as `owner (via boss): "VERBATIM" TEXT`, `ask.answered` carries `via=boss` and the prompt's sha256, and the owner gets the alert line `boss recorded your answer to #N: ...`. A release needs "release build N" inside the owner's quoted words, not in the boss's text.

- **Proposals** (`--action`, the boss only). The boss attaches the exact owner-only command that settles its question; `ask add` refuses any other: it must be `task budget T USD` above `boss_budget_max_usd`, `merge T` of a hold only the owner settles (a T3 hard limit of rules a-d or with unreadable rules, or a judge HOLD), `project gate P ...`, `project checks P ...`, `config KEY VALUE` of a reserved key (not a key with `guard` in its name, a factory key, the usage halt keys, `t3_auto_merge` or `alert_cmd`; `task_budget_usd` only above the ceiling), `resume [--project P]`, `task requeue T` of a cancelled task, `goal approve G-N --tasks ...` (a standing approval) or `gate retry T` once the boss used its own retry at that head. `release`, `--owner-words` and `--reason` are refused. The command is stored on the question (`hm_asks.action`) and shown by `ask list`. The owner answers in plain language and the boss records it with `ask answer N --owner-words 'QUOTE' 'ANSWER'`:
  - The message approves when it is just an approval ("yes", "ok", "approve", "go ahead", "do it", "approve 12", "approve 12 and 13", "yes to all", "approve all"), after a lead-in that holds no negation, condition, hedge, stop or question (the lead-in rule of the direct paths). The quote must be the owner's whole latest message or the whole approval in it.
  - Binding (fail closed): a message that names numbers binds exactly those questions, each an open proposal asked no later than the message, or nothing; "all" (or "both", with exactly two) binds every open proposal asked no later than the message; a bare approval binds only when exactly one proposal is open and it was asked no later than the message, and only once. Each message approves each question once, and a message used by a direct `--owner-words` command approves none.
  - On a bound approval the CLI checks the command again and runs it in this process with the owner's authority (never through the stable binary), then answers the question `owner (via boss): "QUOTE" ANSWER (ran `hivemill ...`)` (event `ask.action_ran`), spends the message and alerts the owner. If the command fails, the question stays open and the message unspent. A T3 hard limit merge still needs an approving word of the owner's ("yes", "ok", "approve"), as its held question does.
  - A message that turns it down ("no", "hold", "change X") is recorded without running anything; the answer may then not start with "approved". A message with an approving word that is no plain approval ("approve it if CI passes", "do it?") is refused and the question stays open.

There is one table, `hm_asks`. A question never blocks other work: the planner keeps filing and the runner keeps dispatching unblocked tasks.

## Alerts (`hivemill health --alert`)

These run whether or not the dead-man check passes. They write owner alert feed rows, never a message to the boss; each row they open (like `hivemill-planner` and `hivemill-digest`) also goes out as an owner alert: `<home>/logs/alerts.log`, then `alert_cmd` or a macOS notification ([option-b-runner.md](option-b-runner.md#health-and-alerts)). `hivemill health` prints them without `--alert`. The exit code reflects the heartbeat and whether `hivemill obs` answers ([option-b-runner.md](option-b-runner.md#health-and-alerts)), never these checks.

- `hivemill-idle`: no task was dispatched for `idle_alert_min` (20 minutes; when `idle_alert_min` is 0, `idle_alert_h` hours is the fallback) while an active goal exists and a run slot is free (drain off). The text names the likely causes: `projects` is empty, the goal's project is not in `projects`, dispatch is held by a cap, there are 0 startable tasks (with how many todo ones wait on deps, fail the spec gate or have a run; `hivemill task list --blocked` lists them), or the planner is off or lost. It is raised at most once per `alert_every_s`, and closed when the condition clears.
- `hivemill-asks`: open owner questions older than `ask_alert_h` (1), in one digest row. A new row replaces the open one only when the list changes.

### `hivemill-blocked` (every runner pass)

Each pass raises this one itself, not `health --alert`: no task could start for `blocker_alert_s` (30 minutes) while todo tasks wait. Drain or a full `max_waiting` restarts the delay. Full working slots restart it too, unless the planner has already heard `none_startable` (the same level as its [wake](#wakes)). It goes out at most once per `alert_every_s`, and its feed row closes once a task is startable or no todo task is left.

The text comes from the store alone, with no model call. The first line counts the todo tasks by what holds them. Then come at most 5 blocking tasks (direct dependencies that are not done), most dependents first: id, todo tasks waiting on it, run state and for how long, PR url. A run in local CI (`ci_gate` `none`) adds the line `hivemill run stop T-x` when its job has run longer than the project's `gate_timeout_s`, or its whole wait (queue included) is longer than `ci_timeout_s`. After inspecting and resolving the cause, `hivemill task retry T-x` can restart stopped work while preserving owner holds and failure budgets. The runner already retries its own timeout once before asking the owner; inspect the run before stopping it.

```
no task can start for 45m: 4 todo (4 blocked by deps, 0 by lint, 0 have a run)
T-0001: 2 todo waiting; judging for 12m https://github.com/o/r/pull/7
T-0004: 1 todo waiting; local CI running for 50m
hivemill run stop T-0004
after resolving the cause: hivemill task retry T-0004
```

## Morning digest

`hivemill digest [--date YYYY-MM-DD] [--json] [--send]` covers one local day (default yesterday):
- merged PRs with each task's $;
- the $ of every session started that day (task, judge, planner; failed runs included);
- runs dispatched and failed that day;
- runs held for the owner now;
- open owner questions;
- each active goal's done/total, running and ready.

`--send` writes `state/hivemill/digests/<date>.md` and opens one `hivemill-digest` feed row that points at it.

Schedules at 07:30:
- **Linux:** `systemd/hivemill-digest.timer` with `hivemill-digest.service`. Install with `install -m 644 systemd/hivemill-digest.* ~/.config/systemd/user/ && systemctl --user daemon-reload && systemctl --user enable --now hivemill-digest.timer`.
- **macOS:** `hivemill launchd digest --out ~/Library/LaunchAgents/hivemill.digest.plist && launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/hivemill.digest.plist`.

## Herdr app spaces

A terminal shows in Herdr.app only when it carries the labels `herdr.space=<id>` and `herdr.tab=<id>`. With `herdr_spaces` on (the default), every `hc run` the runner issues for a session adds:

```
--label herdr.space=<hivemill|workers> --label herdr.tab=tab-<terminal name>
--label where=<machine label> · <space> / <tab title>
```

The planner and the boss are in the space `hivemill`, task and judge sessions are in `workers`. The tab title is `planner`, `boss`, `T-1234 · <task title>`, or the same plus ` (judge)`. The machine label is `machine_label.<hc machine>` (`hivemill config machine_label.worker1 "Build box"`), else the hc machine name. A daemon with the planner enabled starts its terminal before the first pass, and the daemon opens the boss (on by default) at the same time, so the `hivemill` space exists as soon as hivemill runs. Labels are set when a terminal starts: one that already runs gets none until it is restarted (`hivemill planner stop`, then `start`).

`hivemill herdr names` prints the names the app should show, for a Herdr mod or a namer script. It lists the planner, task and judge sessions the runner records as live (and the planner while it is enabled), one entry per space and hc machine:

```json
{"spaces": [{"id": "workers", "name": "Build box · workers", "machine": "worker1",
  "tabs": [{"id": "tab-<terminal>", "terminal": "<terminal>", "name": "T-1234 · add a footer"}]}]}
```

## Config keys

| key | default | meaning |
|---|---|---|
| `planner_queue_min` | `3` | lint-passing ready tasks wanted per project with an active goal |
| `planner_model` | `claude-opus-5-5` | the planner's model (never Fable) |
| `planner_effort` | `medium` | its `--effort` |
| `boss_model` | `claude-opus-5-5` | the boss's model (never Fable) |
| `boss_effort` | `medium` | its `--effort` |
| `boss_quote_ttl_s` | `1800` | an owner quote (`--owner-words`) must come from a prompt this recent |
| `boss_budget_max_usd` | `40` | the highest `task_budget_usd` or task budget the boss sets on its own (`--reason`, no owner words); owner-reserved |
| `planner_min_gap_s` | `900` | at most one wake per this many seconds |
| `planner_level_quiet_s` | `3600` | a level that comes back within this long of the last wake that carried it does not wake again; 0 = off |
| `idle_alert_min` | `20` | starvation alert after this many minutes without a dispatch (20 minutes) |
| `idle_alert_h` | `2` | fallback in hours when `idle_alert_min` is 0 |
| `ask_alert_h` | `1` | owner questions older than this go out in the digest alert |
| `blocker_alert_s` | `1800` | no task could start for this long: the `hivemill-blocked` alert |

## Rollback

- `hivemill planner stop` turns the planner off. The daemon then only files questions for held runs.
- `hivemill boss stop` closes the boss, and the daemon no longer reopens it. Nothing else depends on it; the owner can answer with `hivemill ask answer` directly.
- The tables and meta keys are only read by `hivemill`. Reverting the PR leaves `hm_asks` unused.

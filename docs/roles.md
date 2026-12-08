# Roles

`roles/`, `roles/plugins` and the skills are kept so people can try the old chat-agent roles. They are unsupported: the runner uses only `roles/hivemill/` and the guard hook, the Python CLI they originally called has been removed, and some of them link to pages that are gone (git history has them).

## Old factory CLI calls in roles/

The files under `roles/` (outside `roles/hivemill/`) called the old Python CLI, written `factory ...` or `bin/factory ...` (the permission rules in `roles/settings/` now name hivemill). This table maps the historical call forms to hivemill.

How to read it:

- A `hivemill` cell is the replacement, with the flags that exist. Old flags that are not listed there do not exist.
- **not supported in hivemill** means the step has no command. The reason follows.
- `G` is a goal id (`G-001`), `T` is a task id (`T-1234`).
- Not every session may run every command. A task session (or a `coder`) may run `task lint|list|show`, `lesson list|show`, its own `pr`, `report`, `health`, `inbox`, `affected`, `proofs` and `check`, plus read-only `goal show|tokens`, `run status`, `spend`, `digest` without `--send`, and `waste` without `--alert`. A planner session may run `goal`, `task`, `lesson list|show`, `run status|handoff`, `report`, `health`, `upstream add|status`, `ask`, `drain`, `planner done|wake` and a limited `config`: it must name a key, may not read a secret one, and may set only the keys left to it. The owner, a director and a boss may run what the tables name, with these exceptions: `launchd`, `init` and `machine` are the owner's alone, a boss session may not run any `hivemill boss` command, `pr create|ready` is only for a task or `coder` session, a boss sets an owner-reserved `config` key only with `--owner-words`, a director may not set `max_day_pct` or `day_start_hour`, and a planner may not run `goal edit --token-limit`. Any other agent session (lead, qa, reviewer and so on) has the common task-read list without `pr` or the additional task/coder report commands (a lead may also `lesson add|edit|reopen|link|apply`), so it cannot run `ask`, `task add|update`, `run`, `goal` or `obs` (the exceptions, `obs --hub --peers URL` and `obs --preview`, are not checked by role).
- `TestRolesNameOnlyExistingHivemillCommands` (`go/cmd/hivemill`) fails when a file under `roles/` names a hivemill command that does not exist. It reads any lowercase word after `hivemill` as a command, so prose there says "the runner", not "the hivemill runner".

### Session, messages and reports

| Old call | hivemill |
|---|---|
| `factory --help`, `factory <cmd> --help` | `hivemill --help` for the command list; check exact subcommand usage/help and source for flags |
| `factory whoami` | not supported in hivemill: there are no named agents; the runner starts each session for one task or role |
| `factory inbox`, `inbox --show M####` | `hivemill inbox [--all] [--peek] [--full] [--show M123] [--limit N] [--agent NAME]` (`--agent` is for privileged readers). It only reads the mailbox kept from the old runner: nothing in hivemill sends to it, so for new information use `ask list`, `brief` or `task show` |
| `factory msg owner ...` or `factory msg boss ... --kind request\|escalation`: a question or escalation for the owner | `hivemill ask add [--task T \| --goal G \| --project ID] "TEXT"`; then `hivemill ask list [--all]`, `ask answer N [--owner-words 'WORDS'] TEXT` (only a boss session passes `--owner-words`), `ask withdraw N [WHY]`. Only the owner, a director, a boss and a planner may `ask`; a task session that is blocked writes `.hivemill/blocked.md`, and for other sessions it is not supported in hivemill |
| `factory msg boss ... --kind report [--goal G]` | not supported in hivemill: reports are not sent; the owner reads `hivemill digest` and `hivemill goal show G`. A report that needs a decision is a `hivemill ask add` |
| `factory msg director ...` from the boss | `hivemill planner wake 'REASON'` (wakes the planner, which takes the director's place, with that reason; the owner may run it too) |
| `factory msg <agent\|role\|lead:team\|staff-engineer> ...` (other than the rows above, including `msg director` from any other session) | not supported in hivemill: sessions do not message each other |
| `factory report "<headline>" - --goal G` | not supported in hivemill: there are no status messages (`hivemill report` is the cost report, a different thing) |
| `factory done "<summary>"` | not supported in hivemill: a task session pushes, opens its PR and stops; a blocked one writes `.hivemill/blocked.md` |
| `factory digest` | `hivemill digest [--date YYYY-MM-DD] [--json] [--send]` |

### Goals and plans

| Old call | hivemill |
|---|---|
| `factory goal new --title T --project P --priority N --intent -` | `hivemill goal new --project ID --title TEXT [--intent TEXT] [--criteria TEXT \| --criteria-file FILE] [--priority N]` (`--criteria-file -` reads stdin; `--intent` does not) |
| `factory goal list` | `hivemill goal list [--status S]` |
| `factory goal show G [--full]` | `hivemill goal show G` (no `--full`) |
| `factory goal edit G --success -` | not supported in hivemill: criteria are set by `goal new`; `hivemill goal edit G --token-limit N` changes only the token limit |
| `factory goal close G --reason TEXT` | `hivemill goal close G [--cancel] [--force]` (no `--reason`) |
| `factory goal status G active --note TEXT` | `hivemill goal status G active\|blocked\|done\|cancelled` (no `--note`) |
| `factory goal audit G --ready\|--gaps --report -` | not supported in hivemill: there are no goal audits |
| `factory goal signoff G --audit N --reason TEXT` | not supported in hivemill: there is no sign-off step before `goal close` |
| `factory plan G -`, `factory plan show` | not supported in hivemill: there is no stored plan; the tasks are the plan |

### Tasks

| Old call | hivemill |
|---|---|
| `factory task show T [--full]` | `hivemill task show T` (no `--full`) |
| `factory task list` | `hivemill task list [--goal G] [--status S]`, or `task list --startable`, `task list --blocked` |
| `factory task ready [--goal G]` | `hivemill task list --startable` (all goals; it takes no `--goal`) |
| `factory task add --goal G --team X --role R --title TEXT --spec - [--after T,T] [--follow-up-of T]` | `hivemill task add --goal G --title TEXT (--spec TEXT \| --spec-file FILE) (--acceptance TEXT \| --acceptance-file FILE) [--priority N] [--depends T,T] [--refile-of T] [--draft]` (no `--team`, `--role` or `--follow-up-of`; `--after` is `--depends`; spec and acceptance are required unless `--draft`; `--spec -` would store a literal dash, so stdin is `--spec-file -`) |
| `factory task update T --spec -`, `--acceptance -` | `hivemill task update T --spec-file FILE`, `--acceptance-file FILE` (`-` reads stdin) |
| `factory task update T --status in_progress`, `--status in_review --pr URL` | not supported in hivemill: there is no `--pr`; the runner moves the task and records the PR, so role files do not set these states (the CLI accepts the status from a non-planner, outside the runner's flow) |
| `factory task update T --status done [--note TEXT]` | `hivemill task update T --status done` (no `--note`; refused for a planner session, and while the task has an active run: `hivemill run stop T` first) |
| `factory task update T --status done --merged-externally --reason TEXT` | not supported in hivemill: these flags do not exist, and nothing checks a hand merge on request |
| `factory task update T --judge-hold-clear` | not supported in hivemill: there is no judge hold flag to clear |
| `factory task note T TEXT` | not supported in hivemill: tasks have no free-text notes (`task retry T --note TEXT` only briefs the next session) |
| `factory task reopen T --reason TEXT` | not supported in hivemill: there is no reopen command (`task retry` refuses a done task, and setting `task update T --status todo` by hand is not a reopen path); file a new task with `hivemill task add` |
| `factory lesson link` | `hivemill lesson link ID (--task T \| --pr URL) [--via METHOD]` |

### Agents and teams

| Old call | hivemill |
|---|---|
| `factory spawn coder --task T [--prompt -]` | no spawn call: the runner (`hivemill daemon`) starts todo tasks as dependencies, drain and run limits allow (`task list --blocked` says why not; a task stopped by `run stop` waits for `task retry`); `hivemill run T` starts one by hand, and `hivemill task retry T [--note TEXT]` restarts a failed or stopped one with a note |
| `factory spawn director` | `hivemill planner start` (the planner takes the director's place) |
| `factory spawn pm\|qa\|reviewer\|judge\|researcher\|cleaner ...` | not supported in hivemill: these roles are not spawned (the task session reviews itself, the runner starts the judge, `hivemill clean` cleans) |
| `factory stop <agent> --reason TEXT` | `hivemill run stop T` (names the task, not the agent; no `--reason`) |
| `factory relaunch <name> [--when-idle] [--fresh]` | not supported in hivemill: no relaunch; `hivemill planner stop` then `planner start`, or `boss stop` then `boss start`, restarts those two sessions (a boss session cannot run the `boss` pair) |
| `factory unblock <agent> [--reason TEXT] [--dry-run]` | not supported in hivemill: there is no command to answer a session's permission dialog |
| `factory park "<note>"` | not supported in hivemill: there are no leads and no panes to hand back |
| `factory reap-agent` | not supported in hivemill: the runner tracks runs, not agent rows |
| `factory dequeue` | not supported in hivemill: there is no spawn queue (`hivemill task cancel T` cancels a task) |
| `factory team new\|close\|wake ...` | not supported in hivemill: there are no teams |
| `factory eval <team> --score N --notes TEXT` | not supported in hivemill: there are no team scores (`hivemill eval T` is an evaluation run, a different thing) |
| `factory scorecard` | not supported in hivemill: there is no per-team table (`hivemill report` shows cost per merged task) |
| `factory agents` | not supported in hivemill: there is no agent list (`hivemill run status [T]` shows runs) |
| `factory res` | not supported in hivemill: there is no resource or spawn gate report (`hivemill health` is the nearest) |
| `factory up --no-boss` | not supported in hivemill: there is no rebuild command; the daemon runs as a service (`hivemill launchd daemon`, which only the owner may run, prints the macOS service file and starts nothing) |

### Review, merge and repository work

| Old call | hivemill |
|---|---|
| `factory pr create --title 'T-1: name' --body -` | `hivemill pr create --title 'T-1234: name' --body -` |
| `factory pr ready` | `hivemill pr ready` |
| `factory prcheck` | not supported in hivemill: the checks run when a task session stops, and again in the project gate |
| `factory verdict T --pass\|--fail --sha SHA --summary -` | not supported in hivemill: there are no qa or reviewer verdicts; the judge reads the PR |
| `factory judge T --merge\|--reject [--no-code-change] --reason TEXT` | not supported in hivemill: the runner starts the judge and merges (`hivemill merge T [--dry-run]` is a merge attempt by hand, not a verdict) |
| `factory judge T --record-merged` | not supported in hivemill: there is no command to record a merge |
| `factory gate show` | not supported in hivemill: no `gate show` (`hivemill task show T` prints the last gate block) |
| `factory refresh T` | not supported in hivemill: the runner brings a stale branch up to date itself |
| `factory src <tree-id> <dir>` | not supported in hivemill: there is no tree export |
| `factory test <cmd>` | not supported in hivemill: there is no test sandbox command |
| `factory clean`, `factory clean --dry-run` | `hivemill clean [--dry-run]` |
| `factory clean --remote-branch factory/<x>` | not supported in hivemill: `clean` has no remote branch flag |
| `factory serve --bind HOST --port N` | `hivemill obs [--listen HOST] [--port N]` |
| `factory serve --port 0` (the qa web check on a free port) | `hivemill obs --preview` (an empty temporary factory on a free loopback port, open to any session); `hivemill obs --port 0` serves the real factory on a free port and keeps the role check |

### Projects, settings and background jobs

| Old call | hivemill |
|---|---|
| `factory project add` | `hivemill project add ID --repo OWNER/NAME --path DIR [--gate CMD]... [--base BRANCH] [--name NAME]` (`--repo` is now the GitHub name and `--path` the folder); then add `ID` to the `projects` list with `hivemill config projects`, keeping the entries already there |
| `factory project update <id> --gh OWNER/NAME`, `--repo`, `--gate-cmd`, `--gate-count-cmd` | there is no `project update`: `hivemill project gate ID --gate CMD...` replaces the gate command (owner-reserved) and `project profile` sets sensitive paths, tier rules and the release command; the rest is not supported in hivemill |
| `factory config`, `factory config KEY VALUE` | `hivemill config [KEY [VALUE]]` (limited for a planner session, see above) |
| `factory config` with `max_live_agents`, `max_live_leads`, `reserved_worker_slots`, `lead_parking`, `nudge_cooldown_s`, `director_cycle_s`, `blocked_alert_s`, `hq_unblock_s`, `stop_timeout_s`, `judge_ci_wait_s`, `judge_max_refreshes`, `dispatch_max_per_tick`, `dispatch_max_team_workers`, `test_slots`, `gate_max_parallel`, `scout_triage_per_run`, `scout_max_minutes`, `recycle_context_tokens` | not supported in hivemill: these are not hivemill settings (the nearest are `max_concurrent`, `merge_refresh_max`, `ci_timeout_s` and `local_ci_jobs`) |
| `factory scout fetch` | not supported in hivemill: no candidate collector; review only facts supplied by the owner |
| `factory scout pending` | not supported in hivemill: no candidate inventory or pending queue |
| `factory scout triage` | not supported in hivemill: recommendations may be returned in the session, but cannot be recorded as triage |
| `factory skilleval` | not supported in hivemill: there is no skill evaluation command |
| `factory retro packet` | not supported in hivemill: no daily rejection packet; use only incidents supplied by the owner |
| `factory retro file` | not supported in hivemill: no advisory-report storage; a session response is not a saved report |
| `factory retro show` | not supported in hivemill: no saved daily rejection report (`hivemill lesson add` records a single lesson) |

The removed executable paths are no longer role instructions. Scout collection/triage and retro packet/report storage have no native replacements: their retained role files now say so explicitly and allow only an advisory review of facts supplied by the owner. Broad deny rules for the removed executable remain in the native task settings; they are protections, not runnable instructions. The permission patterns in `roles/settings/` are already converted (next section).

### Permission rules in roles/settings/

The rules in `roles/settings/*.json.in` now name hivemill. Each old rule became the rule for its row above, with the same scope: `Bash(factory:*)` became `Bash(hivemill:*)` (the whole CLI; its role check limits the worker roles, but it lets a `director` run every command, so the director's ask rules below stand in for the owner caps), and an exact rule stays exact. Deny and ask rules were never dropped, only renamed or made stricter:

- The deny rules of `researcher` and `staff-engineer` for `factory judge:*`, `factory spawn:*` and `factory config:*` became `Bash(hivemill judge:*)`, `Bash(hivemill merge:*)`, `Bash(hivemill run:*)`, `Bash(hivemill task retry:*)`, `Bash(hivemill planner start:*)`, `Bash(hivemill boss start:*)` and `Bash(hivemill config:*)`. Because hivemill starts work in more ways than one spawn command, `Bash(hivemill daemon:*)`, `Bash(hivemill eval:*)`, `Bash(hivemill release:*)` and `Bash(hivemill redmain:*)` are denied too, as are `task requeue`, `task add`, `gate retry`, `resume`, `planner wake`, `release-run` and a leading `--owner-words` flag. The CLI takes `--owner-words` from any position, so a later one is stopped only by the CLI's own owner-words check.
- The `director` ask rules for `--gate-cmd`, `--gate-count-cmd` and `--gate-c` became one `Bash(hivemill project * --gate*)`, which matches all three. `--rep*` stays, and `Bash(hivemill project * --path*)` asks too, since `--path` now names the folder that `--repo` used to. hivemill's flags also take one dash (`-gate`), so `Bash(hivemill project * -gate*)`, `Bash(hivemill project add *)`, `Bash(hivemill project gate:*)` and `Bash(hivemill project profile *)` ask as well (`profile` sets the release command and tier rules). `Bash(hivemill config * *)` asks before any setting changes, since the broad allow would otherwise let a director set owner limits such as `max_concurrent`; reading with `hivemill config` or `config KEY` is still allowed. The owner-level commands `resume`, `drain` (but not `drain --status`), `merge`, `restore`, `release` and `release-run`, `daemon`, `redmain`, `boss`, `planner`, `run repair`, `backup`, `eval`, `task requeue`, `ask answer|withdraw`, `otel`, `digest --send`, `obs --listen`, `upstream add`, status changes through `task update --status`, `task add --kind` (a release kind runs release_cmd), the whole-queue passes `run` and `run --project` and a leading `--owner-words` flag ask too.

`hivemill clean` and `hivemill run status` are refused for a `cleaner` session by the CLI's own role check, so the `cleaner` rules for them only matter if that role is given those commands. The cleaner's auto-mode text no longer covers deleting `/tmp/claude-<uid>/` scratchpads, since no command it may run lists every live session.

These allow rules were removed, because their row says not supported in hivemill:

| Role | Removed allow rules |
|---|---|
| `cleaner` | `factory clean --remote-branch factory/*`, `factory agents`, `factory agents *`, `factory done *` |
| `judge` | `factory judge * --merge *`, `factory judge * --reject *`, `factory done *`, `factory gate show *` |
| `director` | `factory spawn cleaner`, `factory spawn cleaner *`, `factory spawn pm\|qa\|reviewer\|judge *`, `factory project update * --gh *`, `factory config KEY *` for the 14 tuning keys (`nudge_cooldown_s` to `recycle_context_tokens`), `factory reap-agent *`, `factory task note *`, `factory task reopen *`, `factory relaunch *`, `factory dequeue *`, `factory unblock *`, `factory team *`, `factory goal signoff *`, `factory clean --remote-branch factory/*`, `factory judge * --record-merged *`, `factory res`, `factory agents`, `factory agents *`, `factory scorecard *` |

The `director` rule `factory spawn coder *` became `Bash(hivemill run T-*)` and `Bash(hivemill task retry *)`, `factory msg *` became `Bash(hivemill ask add *)`, and `factory task ready *` became `Bash(hivemill task list --startable)`. `factory eval *` is covered by the broad allow but asks first (`Bash(hivemill eval *)`), since an eval starts sessions.

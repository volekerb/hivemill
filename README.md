<a id="readme-top"></a>

<!-- README media slots. Each SLOT marker names a block that T-0480 (new screenshots) or T-0708 (video v2) swaps by
     changing only the file path or URL inside it, never the surrounding layout. See docs/readme-media.md. -->

<p align="center"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/wordmark-dark.svg"><img src="docs/images/wordmark-light.svg" alt="Hivemill" height="72"></picture></p>

<h3 align="center">Every merged PR proven against its spec, at a known cost.<br>A self-hosted runner for Claude Code: one session per task, a gate that re-runs the proofs, and a fresh judge.</h3>

<p align="center">
  <img src="https://img.shields.io/badge/written%20in-Go-00ADD8.svg" alt="written in Go">
  <a href="https://github.com/volekerb/hivemill/actions/workflows/tests.yml"><img src="https://github.com/volekerb/hivemill/actions/workflows/tests.yml/badge.svg?branch=main&event=push" alt="CI"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="License: MIT"></a>
  <a href="docs/go-toolchain.md"><img src="https://img.shields.io/badge/go-runner-00ADD8.svg" alt="Go (the runner)"></a>
  <a href="https://github.com/volekerb/hivemill/releases"><img src="https://img.shields.io/github/v/release/volekerb/hivemill?include_prereleases&sort=semver" alt="Release"></a>
</p>

<p align="center">Go accounts for 100.0% of Go/Python nonblank lines (lang-share, 2026-12-07); other languages are not included.</p>

<p align="center">
  <a href="#quickstart"><b>Quickstart</b></a> ·
  <a href="docs/option-b-runner.md">How the runner works</a> ·
  <a href="docs/README.md">Docs</a> ·
  <a href="SECURITY.md">Security</a> ·
  <a href="https://github.com/volekerb/hivemill/discussions">Discussions</a>
</p>

<!-- SLOT:HERO: the seeded current-console tour; keep the 860 px presentation width. -->
<p align="center">
  <a href="docs/images/obs-v2/console-tour.gif"><img src="docs/images/obs-v2/console-tour.gif" width="860" alt="A tour of the current Hivemill console, using demo data"></a>
</p>
<p align="center">Static Home screenshots: <a href="docs/images/obs-v2/home-light-desktop.png">light</a> · <a href="docs/images/obs-v2/home-dark-desktop.png">dark</a>.</p>

## Where you run and watch it

| Profile | Supervision | Backup | Notes |
|---|---|---|---|
| Laptop | a launchd agent or a terminal running `hivemill daemon` | built-in snapshots, optionally copied to an external disk | runs pause while the laptop sleeps and resume on wake |
| Homelab | a systemd user unit with lingering and a health timer | snapshots to a network share, or Litestream to S3-compatible storage or sftp | an always-on box; you can close your laptop |
| Company | systemd or your service manager on a server | built-in snapshots today | hosted Postgres and workers that pull work are planned, not built |

Sessions run in [herdr-core](https://herdr.dev) (`hc`) terminals that keep running after you log out. A reboot or a lost session is repaired on the next pass. You talk to the factory through the boss. It opens in the Herdr tab `hivemill/boss` when the daemon starts, and the daemon reopens it if it is lost (`hivemill boss stop` turns it off). You can also watch the runner from the terminal: `hivemill run status`, `hivemill report`, `hivemill ask list` and the morning digest (`hivemill digest`). Or open the console, the runner's own web page, with `hivemill obs` (see [The console](#the-console)).

## What you get

You write a task with acceptance criteria. Each criterion names its proof. Hivemill starts one Claude Code session for the task, checks the work with code before the session may stop, asks a fresh read-only judge whether the diff does what was asked and nothing else, and merges mechanically when every check passes.

There are five roles: four are Claude Code sessions, and the fifth, the runner, is deterministic Go code.

| Role | What it does |
|---|---|
| **Boss** | Your chat with the factory: one session that only you type into. It answers from the factory's state, records your decisions with your exact words, wakes the planner and files tasks. Nothing else types into it. |
| **Planner** | One long-running session. It keeps each project's queue of ready tasks full, splits tasks that are too big, turns failures into new tasks, and files a question in the owner queue when it needs your decision; the boss shows it to you. |
| **Task session** | One Claude Code session per task. It implements the task, runs the affected tests, runs `/code-review`, fixes the findings and opens the PR. |
| **Judge** | A fresh, read-only session that never wrote the code. It lists every behaviour change in the diff and maps each one to a criterion. It answers MERGE, REJECT or HOLD. |
| **Runner** | The Go binary `hivemill`, with no model in the loop. It starts the sessions, runs the gate and CI rounds, asks for the judge and merges. |

The runner also keeps budgets and usage caps, reconcile and backups, the owner question queue and the morning digest. Each is listed under [Features](#features).

## One change, five steps

1. **You write the spec.** Each acceptance criterion names its proof: `test:`, `cmd:`, `flow:` or `manual:`. The spec gate refuses a task with a criterion that names none. The planner can write and split tasks for you.
2. **One session builds it.** The task session implements the change in its own clone, runs the affected tests, runs `/code-review`, fixes the findings and opens the PR.
3. **Code checks the work.** Before the session may stop, the Stop-hook gate checks the tree, the PR body, the findings and the evidence, and re-runs every `test:` and `cmd:` proof itself. Red CI goes back to the same session.
4. **A fresh judge reads it.** It maps every behaviour change in the diff to a criterion. MERGE, REJECT (back to the same session, two rounds at most) or HOLD (parked for you). A plausibly fine unasked change merges and is listed for you afterwards (a PR comment and the digest); an unasked change in a risk-tier path, or one the judge cannot call safe or unsafe, is a HOLD.
5. **Code merges it.** On MERGE the runner checks the exact head, green checks, the risk tier, main's state and authorship, then merges. A T3 diff runs additional hard-limit checks; unresolved holds wait for your approval.

## Quickstart

Needs: Linux or macOS, Go 1.27 to build, git, a logged-in Claude Code, a logged-in `gh`, and herdr-core (`hc`), which hosts the sessions ([how to install it](docs/SETUP.md#install-herdr-core)). The home is any empty directory; it needs no checkout of this repository. Hivemill itself needs no Python runtime; a project’s proof commands may need their own language tools.

Go is needed only to build from source: a built `hivemill` binary, its daemon and the launchd or systemd jobs that run it need no Go. On macOS, Homebrew puts go in `/opt/homebrew/bin` (Apple silicon), which may not be on PATH; build with `GOTOOLCHAIN=local` so go never downloads another toolchain. The installer uses `HIVEMILL_GO=/path/to/go` if set, else go on `~/.local/bin` and PATH, else `/opt/homebrew/bin`, `/usr/local/go/bin`, `/usr/local/bin` or `~/.local/go/bin`, and takes the first that is Go 1.27 or newer.

```
git clone https://github.com/volekerb/hivemill && cd hivemill/go
GOTOOLCHAIN=local go build -o ~/.local/bin/hivemill ./cmd/hivemill   # macOS Homebrew: /opt/homebrew/bin/go
hivemill init --home ~/hivemill-home --noreply-email YOU@users.noreply.github.com
export FACTORY_HOME=~/hivemill-home
hivemill project add app --repo OWNER/NAME --path ~/src/app --gate 'make test'
```

To run unattended, start `hivemill daemon` under systemd or launchd ([steps](docs/option-b-runner.md#supervision)), turn on the planner with `hivemill planner start`, then type in the Herdr tab `hivemill/boss` (the daemon opens your boss chat there by default), and let `hivemill config projects app` pick ready tasks. The plugin installer (`/hivemill:setup`) installs the newest release, which does not ship `hivemill` yet ([setup](docs/SETUP.md)).

## A task's life in commands

```
hivemill goal new --project app --title 'Export filtered orders as CSV'
hivemill task add --goal G-001 --title 'CSV export' --spec-file spec.md --acceptance-file acc.md
hivemill task lint T-0001      # the spec gate
hivemill run T-0001            # start the task, or advance it
hivemill run status            # one line per run
hivemill judge packet T-0001   # what the judge reads
hivemill merge T-0001 --dry-run
hivemill report                # cost, rounds and verdicts per task
hivemill report flow           # first-try merge rate and hours held by hold reason (--days 7)
```

Acceptance criteria with proofs look like this. A `test:` proof with a space is a shell command that must exit 0; without one it is a Python unittest. A `cmd:` expectation is an exit code (`=> exit N`):

```
1. one header row and one row per order - cmd:test "$(./app export --format csv --fixture tests/orders.json | wc -l)" -eq 4 => exit 0
2. an account sees only its own orders - test:pnpm --filter app test
3. only the export code changes - cmd:git diff --name-only origin/main...HEAD >/dev/null && git diff --name-only origin/main...HEAD | grep -vE '^(app/export/|tests/)' => exit 1
```

## How it works

```mermaid
flowchart LR
    owner([owner]) <-->|"chat"| boss
    boss -->|"owner requests (wakes)"| planner
    planner -->|"questions"| asks[("owner queue")]
    asks -->|"brief"| boss
    planner -->|"ready tasks"| specgate["spec gate"]
    specgate --> task["task session: build, test, /code-review, PR"]
    task --> stopgate["Stop-hook gate: re-runs proofs"]
    stopgate -->|"blocked"| task
    stopgate --> ci["CI"]
    ci -->|"red"| task
    ci -->|"green"| judge{"fresh judge"}
    judge -->|"REJECT"| task
    judge -->|"HOLD"| asks
    judge -->|"MERGE"| merge["mechanical merge checks"]
    merge -->|"owner approval needed"| asks
    merge --> main["merged to main"]
```

**The parts.** The runner, daemon, gate and merge are in one Go binary, `hivemill` ([source](go/cmd/hivemill)), which also starts the judge session.

| Part | What it is |
|---|---|
| **Runner** | Moves each task through spec gate, session, Stop-hook gate, CI, judge and merge. State is one SQLite file in the factory home. |
| **Daemon** | `hivemill daemon` runs the runner's pass in a loop, repairs lost sessions, takes backups and wakes the planner. |
| **Gate** | The Stop hook of a task session: checks the work and re-runs the proofs before the session may stop. |
| **Judge** | A separate read-only session that reads a packet of the task and diff (`hivemill judge packet`) and returns a verdict. |
| **Merge** | Plain code that rechecks the head, checks, risk tier and main, then merges. |

**Who talks to whom.** You talk only to the boss. It answers from the factory's state, records your decisions with your exact words (`hivemill ask answer N --owner-words '...'`), passes requests to the planner (`hivemill planner wake 'owner: ...'`) and code changes to tasks. The planner plans and is woken by factory events; task sessions and judges do the work. The daemon wakes the planner, and types only a short wake note into the boss when new asks or held runs wait (`boss_wake`); that note never counts as your words.

**Why the judge matters.** The judge does not only check that the asked-for change is there. It must also list every behaviour change in the diff (failure paths, defaults, limits, timers, shared functions) and quote the criterion that asks for each one. A change with no criterion turns a MERGE into a REJECT, unless the judge marks it plausibly fine and says why: then it merges and is listed for you. In a risk-tier path, or where the judge cannot tell safe from unsafe, it is a HOLD for you. The judge packet also flags files changed outside the task's declared scope. This rule exists because the first version missed things: in the second pilot the judge passed three side effects that no criterion asked for. The fix shipped in [#904](https://github.com/volekerb/hivemill/pull/904) ([ADR 0009](docs/adr/0009-option-b-runner.md#pilot-results)).

**Model choice comes from files, not words.** Task and judge sessions run Sonnet 5.5 at medium effort; the boss and the planner run Opus 5.5 by default. A task whose declared files, or for the judge whose changed files, match a sensitive path runs Opus 5.5, as does an explicit T3 task.

**The old chat-agent roles.** Before the runner, Hivemill was a chain of chat agents: a boss, a director, team leads, pm, coder, reviewer, QA and a judge. The runner replaced it ([ADR 0009](docs/adr/0009-option-b-runner.md)) and the code that drove it is gone. `roles/`, `roles/plugins` and the skills are kept so you can try the old chat-agent roles; they are unsupported ([docs/roles.md](docs/roles.md)). Teams are now projects (`hivemill project add`). Research and design as task kinds are planned.

Details: [docs/option-b-runner.md](docs/option-b-runner.md), [docs/hivemill-planner.md](docs/hivemill-planner.md).

## Features

| Feature | What it does | Docs |
|---|---|---|
| **Gate the work** | | |
| Spec gate | Every criterion names its proof before dispatch (`hivemill task lint`) | [runner](docs/option-b-runner.md#flow) |
| Stop-hook gate | Checks tree, PR body, findings and evidence; re-runs every `test:` and `cmd:` proof | [runner](docs/option-b-runner.md#flow) |
| Judge | Fresh and read-only; maps every behaviour change to a criterion; MERGE, REJECT or HOLD | [runner](docs/option-b-runner.md#flow) |
| Mechanical merge | Judge MERGE on the exact head, green checks, tier T2 or lower (T3 only when the automatic T3 rules allow it or with your approval), main green, noreply, public text | [runner](docs/option-b-runner.md#flow) |
| **Control cost** | | |
| Budgets | A cap per task, optional caps per project per day and per week | [config keys](docs/option-b-runner.md#config-keys) |
| Usage caps | Holds new runs near the Claude plan's 5-hour and 7-day limits or when memory is low | [config keys](docs/option-b-runner.md#config-keys) |
| Report | Cost per merged PR, hours to merge, rounds, verdicts and proofs per task | [report](docs/option-b-runner.md#event-log-and-report) |
| **Run unattended** | | |
| Daemon | One pass a minute under systemd or launchd, with a health check and alerts | [supervision](docs/option-b-runner.md#supervision) |
| Reconcile | Resumes lost sessions, recreates clones, notices PRs merged by hand | [reconcile](docs/option-b-runner.md#reconcile-and-resume) |
| Backup | SQLite snapshots, file copies or Litestream replication | [backup](docs/option-b-runner.md#backup) |
| **Work with you** | | |
| Planner | Keeps ready queues full, splits tasks, files questions | [planner](docs/hivemill-planner.md) |
| Boss chat | Your one chat with the factory; records your decisions with your exact words | [boss chat](docs/hivemill-planner.md#boss-chat) |
| Owner queue | Questions wait in one queue and never block other work (`hivemill ask`) | [owner queue](docs/hivemill-planner.md#owner-queue) |
| Morning digest | Merges, cost, failures, holds and open questions for one day | [digest](docs/hivemill-planner.md#morning-digest) |

Each feature has its own file under docs/ (all pages: [docs/README.md](docs/README.md)).

<p align="right"><a href="#readme-top">back to top</a></p>

## How it compares

| | One Claude Code session | A chain of chat agents | Hivemill runner |
|---|---|---|---|
| Definition of done | The agent says so | Reviewer and QA verdicts | Every `test:` and `cmd:` proof re-run by code, then a judge |
| Unasked changes | Unchecked | Up to the reviewer | Every behaviour change mapped to a criterion; plausibly fine ones merge and are listed, others REJECT or HOLD |
| Merge | You merge by hand | An agent merges | Deterministic checks, then `--match-head-commit` |
| Cost control | None | Agent caps | A budget per task, per project per day and per week, and plan usage caps |
| Sessions per task | 1 | 4–6 | 2 (task and judge) |
| Recovery after a reboot | Start over | Restart the agents | Reconcile resumes the session |

Pilot numbers, against Hivemill's own legacy chain. These are small pilots on Hivemill's own backlog, not a benchmark. Cost is estimated from session transcripts at API list prices, not from invoices.

| | runner | legacy chain |
|---|---|---|
| Cost per merged PR | $1.33 (pilot 1, 4 of 5 merged) and $4.64 (pilot 2, 3 of 6 merged) | $3.56–14 |
| Median time to merge | 0.39 h | 3.4 h |
| PRs needing 2+ rounds | 22% | 50% |

The pilots were 11 tasks. The median and the rounds share cover all 13 runner tasks to date (9 merged), as `hivemill report` printed them on 2026-11-25. `hivemill report` prints the same figures for your own runs.

Works with: Claude Code, `gh`, [herdr-core](https://herdr.dev), systemd or launchd, and the [Moshi](#use-it-from-your-phone) phone app.

## The console

The console is the runner's own web page. `hivemill obs` serves it at `http://127.0.0.1:7461/` (the port is the config key `obs_port`), and the installer runs it as a service next to the daemon. It reads the runner's event log and database, so it shows the runner's state on every machine. Details: [docs/hivemill-observability.md](docs/hivemill-observability.md) and the design in [docs/design/obs-ui.md](docs/design/obs-ui.md).

Anyone who can reach the port can read the pages. To act on them, sign in: run `hivemill console login` on the factory's machine and open the link it prints. The link works once and for 10 minutes, and the session lasts 12 hours. `hivemill console logout` signs every browser out. Every change is checked like the same `hivemill config` command and recorded in the audit list ([ADR 0010](docs/adr/0010-obs-console-writes.md)).

The pages:

- **Home**: what needs you first. Each held run and open question has its buttons: answer, approve the merge, keep holding. Approving a T3 hold or a release goes through a confirm step. Then the agents, usage and what shipped.
- **Board**, **Tasks** and **Goals**: the work, by stage, by task and by goal.
- **Spend & tokens**, **Flow** and **Quality**: cost per day and per merged PR, how fast work moves, and how often it merges on the first try.
- **Changelog**: what shipped, by day.
- **Machines**: each machine's slots, memory and the sessions running on it.

The settings, under Settings in the sidebar:

- **Limits**, **Projects**, **Agents**, **Review bot** and **Machines**: the runner's knobs. Each row also shows the `hivemill config` command that does the same.
- **Models**: a read-only view of the week's usage by model, the roles set to each model, and reference prices.
- **Skills** and **MCP**: the installed skills and plugins, and the MCP servers.
- **Guardrails**: they can only be tightened here. Loosening one stays in the boss chat or the CLI.
- **API keys & secrets**: write-only. The page shows whether a key is set, never its value.
- **Notifications** and **Audit**: where alerts go, and who changed what.

The console is not the chat. You talk to the factory in the boss chat, in the Herdr tab `hivemill/boss` (it opens when the daemon starts). The console shows the state and takes the decisions that sit next to it.

The tour and the screenshots come from fictional demo data only; click a screenshot for the full-size light image.

<p align="center">
  <img src="docs/images/obs-v2/console-tour.gif" width="860" alt="A 28-second tour of the console in its light theme: Home with the needs-you inbox, then Tasks, Goals, Spend and tokens, Machines, Quality and the Agents settings">
</p>

<!-- SLOT:GALLERY (T-0480): seven page shots in a 3-column table; swap paths and alt text only. -->
<table>
  <tr>
    <td align="center" width="33%">
      <a href="docs/images/obs-v2/home-light-desktop.png"><picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/obs-v2/home-dark-desktop.png">
        <img src="docs/images/obs-v2/home-light-desktop.png" width="280" alt="The Home page: the needs-you inbox with Approve merge and answer buttons, current work and usage">
      </picture></a><br>
      <sub><a href="docs/hivemill-observability.md">Home</a>: what needs you, with the buttons</sub>
    </td>
    <td align="center" width="33%">
      <a href="docs/images/obs-v2/tasks-light-desktop.png"><picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/obs-v2/tasks-dark-desktop.png">
        <img src="docs/images/obs-v2/tasks-light-desktop.png" width="280" alt="The Tasks page: every task with its state, project, cost and PR">
      </picture></a><br>
      <sub><a href="docs/hivemill-observability.md">Tasks</a>: every task, its state and PR</sub>
    </td>
    <td align="center" width="33%">
      <a href="docs/images/obs-v2/goals-light-desktop.png"><picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/obs-v2/goals-dark-desktop.png">
        <img src="docs/images/obs-v2/goals-light-desktop.png" width="280" alt="The Goals page: goals with their progress, tasks and cost">
      </picture></a><br>
      <sub><a href="docs/hivemill-observability.md">Goals</a>: progress and cost per goal</sub>
    </td>
  </tr>
  <tr>
    <td align="center" width="33%">
      <a href="docs/images/obs-v2/spend-light-desktop.png"><picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/obs-v2/spend-dark-desktop.png">
        <img src="docs/images/obs-v2/spend-light-desktop.png" width="280" alt="The Spend and tokens page: cost per day by role, cost per merged PR and a table by goal, task, model or machine">
      </picture></a><br>
      <sub><a href="docs/hivemill-observability.md">Spend &amp; tokens</a>: cost per day and per merged PR</sub>
    </td>
    <td align="center" width="33%">
      <a href="docs/images/obs-v2/machines-light.png"><picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/obs-v2/machines-dark.png">
        <img src="docs/images/obs-v2/machines-light.png" width="280" alt="The Machines page: the spawn gate, each machine's sessions, memory, disk and load, and the live agents">
      </picture></a><br>
      <sub><a href="docs/hivemill-observability.md">Machines</a>: slots, memory and live agents</sub>
    </td>
    <td align="center" width="33%">
      <a href="docs/images/obs-v2/quality-light-desktop.png"><picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/obs-v2/quality-dark-desktop.png">
        <img src="docs/images/obs-v2/quality-light-desktop.png" width="280" alt="The Quality page: the share merged without a judge rejection, activity per merge, time to merge and rejections by source and per week">
      </picture></a><br>
      <sub><a href="docs/hivemill-observability.md">Quality</a>: merges without a judge rejection</sub>
    </td>
  </tr>
  <tr>
    <td align="center" width="33%">
      <a href="docs/images/obs-v2/settings-agents-light-desktop.png"><picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/images/obs-v2/settings-agents-dark-desktop.png">
        <img src="docs/images/obs-v2/settings-agents-light-desktop.png" width="280" alt="The Agents settings page: the boss, the planner and the models and efforts each role uses">
      </picture></a><br>
      <sub><a href="docs/adr/0010-obs-console-writes.md">Settings: Agents</a>: models, boss and planner</sub>
    </td>
  </tr>
</table>

## Herdr desktop dashboard

The Herdr desktop dashboard ([docs/herdr-app-dashboard.md](docs/herdr-app-dashboard.md)) shows every factory you run in one tab and in the status bar: what waits for you, the factories as one table, and every machine's resources. It reads each runner's `hivemill obs` API.


## Status and limits

- **Claude Code only.** Every session is Claude Code. A Codex harness is planned.
- **Model judgement remains.** `/code-review` and the judge are model judgement. The gate and the proof re-runs are the deterministic part. `flow:` and `manual:` criteria are not re-run; the report marks those tasks "needs owner check".
- **Not every PR merges by itself.** T3 diffs face additional hard limits. Eligible tasks can merge automatically or under a recorded standing approval; unresolved holds require the owner. See [merge rules](docs/option-b-runner.md#flow).
- **Sandbox.** The worker guard hook is the security policy. Claude Code's own sandbox is not on yet: on Linux it needs bubblewrap, and macOS support is planned. Isolation is a tripwire, not a boundary. Read [SECURITY.md](SECURITY.md) before you point it at anything you cannot afford to lose.
- **One machine.** State is one SQLite file behind a `Store` interface. Hosted Postgres is planned, not built.
- **Your usage.** Sessions use your Claude plan or API usage. Dollar figures are estimates at API list prices.
- **Install from source.** Build the runner with Go. No release ships the `hivemill` binary yet.

Not affiliated with Anthropic. Claude and Claude Code are products of Anthropic.

## Use it from your phone

Install [Moshi](https://getmoshi.app) on your phone and connect to your box over SSH. Run `hivemill brief` or `hivemill ask list` there, and answer a question with `hivemill ask answer`. At a desk, tell the boss instead. Moshi is a third-party app, not part of Hivemill.

<p align="right"><a href="#readme-top">back to top</a></p>

## Resources

- [docs/option-b-runner.md](docs/option-b-runner.md): the runner in full: flow, gate, judge, merge, config keys, daemon, backup and deployment profiles.
- [docs/hivemill-planner.md](docs/hivemill-planner.md): the planner, the boss chat, the owner queue, alerts and the morning digest.
- [docs/adr/0009-option-b-runner.md](docs/adr/0009-option-b-runner.md): the decision record and the pilot results.
- [docs/README.md](docs/README.md): index of every docs page.
- [CHANGELOG.md](CHANGELOG.md), [SECURITY.md](SECURITY.md), [THIRD_PARTY.md](THIRD_PARTY.md), [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md).

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) first. A feature PR adds or edits its docs/<feature>.md page and does not edit this README. Report vulnerabilities as described in [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE). Third-party notices: [THIRD_PARTY.md](THIRD_PARTY.md).

<p align="right"><a href="#readme-top">back to top</a></p>

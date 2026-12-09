# hivemill observability: costs, traces, machines

The Option B runner ([option-b-runner.md](option-b-runner.md)) writes one line per step to `state/hivemill/events.jsonl`. The console combines that event history with native database state, transcript cost accounting and current machine readings. Remote factories expose their own state through their observability APIs. It has three parts:

- `hivemill obs`: a local console; reads need no sign-in, while owner actions require a console session.
- `hivemill obs pull`: copies other machines' logs.
- `hivemill otel export`: sends tasks as OpenTelemetry traces to any OTLP collector.

The installer and native initialization configure the obs service by default. Pull and export collect evidence; authenticated console actions can change settings, answer questions and control supported task actions, as described below.

Code: `go/internal/hm/obs.go` (the model), `obs_http.go` (the server), `obs_pages.go` and `assets/obs/` (the page shell, the Now, Spend, Flow and drill pages, and `app.css`), `obs_pull.go`, `otel.go`, `sessionend.go`. Tests: `go test ./internal/hm -run 'Obs|Otel|Portfolio|Pull|Emit|FailedRun'`.

## What the events carry

Every line has `ts`, `event`, `harness` and `machine`. Where they apply, it also has `task_id`, `goal_id`, `project`, `session_id`, `role`, `model`, `effort` and `cost_usd`.

- **`machine`** is the config key `machine_name`, or the short hostname when that is empty. Give every machine a unique name: two boxes with the same name merge their task keys. Make it the name hc and `session_machines` use for the box, or its pulled log shows as a second machine. When a line written before this field existed is read, it gets the name of the log it came from. For a pulled log whose stamped lines all name one machine, that name is used rather than the pull label, so a box never shows up under both its ssh alias and its own name.
- **`harness`** is `claude-code` today. An adapter for another harness (codex, pi) sets its own value, and `Emit` keeps it. The page and the traces only group by this field. Nothing in them depends on Claude Code.
- **`session.ended`** has the session's `cost_usd` at API prices. Its `data` has `input_tokens`, `output_tokens`, `cache_read_tokens` and `cache_write_tokens`, counted from the session's transcript (subagents included).
  - It is written when a run is merged, fails or is cancelled, and when an eval finishes.
  - The figures are cumulative. A later line for the same session replaces an earlier one; the lines are never added together.

## Zoom levels

| level | key | what it shows |
|---|---|---|
| portfolio | all | per project: $ today, 7 days and 30 days; tasks, active, merged; $ per merged PR; 2+ rounds %; median hours to merge; open owner questions |
| project | `project` | per goal: tasks, merged, active, failed, $, rounds, machines |
| goal | `goal_id` | per task: outcome, $ (task and judge), rounds, gate blocks, hours to merge, sessions |
| task | machine/`task_id` | its state in one sentence, the PR, cost, attempts, gate and judge results, time and cost per phase, its steps by attempt, its sessions, the trace id and its raw events |
| session | `session_id` | role, model, effort, harness, machine, start and end, $, tokens, and its events |

- **Task key.** Task ids are numbered by each factory DB, so two machines can both have a `T-0042`. A task is therefore keyed by the machine that wrote its log and the task id. Projects and goals are grouped by name across machines.
- **Placed runs.** A run placed on another machine (`session_machines`) is logged by the coordinator. The views, the `machine` filter and the traces show such a task's events and sessions on the placement machine (the `data.machine` of its `task.dispatched`; `local` means the coordinator). A session whose `session.started` names its own machine, such as the judge, shows there. The machine filter keeps each task with a line on that machine as a whole, under the machine of its latest run; spend and planner sums count only that machine's sessions, while task, goal and outcome figures are whole-task totals. A trace's resource is the task's placement; each span's `hivemill.machine` is its session's. A machine's newest event is the latest line about its work, including lines the coordinator wrote. The key keeps the coordinator's name.
- **Which machines are listed.** Every machine in the logs, every placement, every `session_machines` entry and every pulled copy, including those with no run. Before `hc server status` first answers, the coordinator may show twice (its config entry and its own name).
- **Spend columns.** These sum the sessions *started* in the window. A session's whole cost counts on its start day, as in the digest.
- **Outcome columns.** These are `hivemill report`'s rules (`Summarise`), applied to the tasks with an event in the last `days` days (30 by default):
  - $ per merged PR is the $ of those tasks divided by the number merged.
  - 2+ rounds means judge verdicts plus red CI rounds is 2 or more, counted among merged tasks.
  - Hours are from dispatch to merge.
  - Eval runs are left out.
- **Pending cost.** A session with no `session.ended` line and no transcript on this machine is shown as cost *pending*. An example is a run that is still active on another machine.
- **Local sessions.** For sessions this machine ran, the page reads the transcripts and prices them. The server starts one background transcript read before serving visitors. The first request returns immediately with a calculating state; later requests use the last completed read while a single background refresh runs, at most once a minute (or after ten seconds when a new session appears). Until the first read finishes, cost and token totals, charts and cost ordering are explicitly incomplete; reload the page to see the completed read. Spend-cap meters have no reading during this period. Runtime budget enforcement uses separate accounting and is not changed by this display cache. Newly discovered sessions use recorded end-of-session costs or remain pending until their transcripts have been priced. When retention removes a known session, its previous cost is carried forward while remaining transcripts refresh. A failed transcript read keeps the last successful snapshot and its timestamp, with a visible failure note and a one-minute retry interval. Pages show the snapshot's age; the Home and Spend JSON responses and summary spend include it as `usage_read`. Costs are estimates from that completed read, not a live meter.
- **Planner sessions** belong to no project. They are shown as `(no project)`.

- **Task questions and lifecycle.** A task records cancellations, queued retries and merge approvals in its steps. A separate Questions & decisions section shows question IDs, status changes and times from that task’s originating factory. It does not copy question text or answers, create task rows, or change run accounting. Both task JSON APIs include these entries as `questions`.
- **Tool calls.** Each task links to its sessions’ Conversation and Tool calls views. Tool disclosures show the recorded timestamp, result presence, explicit tool errors and elapsed time when both timestamps exist. Missing timestamps/results stay labelled as missing. Inputs, results and messages retain the existing secret and owner-term redaction and excerpt limits. Costs cover the whole session; individual calls are not priced separately.

## `hivemill obs`

Every page has the same shell. A rail on the left lists this factory's projects with their open runs (a project narrows the current screen to it), the other factories of the hub, the screens, and each machine's running sessions and available memory; a honey dot marks what waits for you. A top bar has the breadcrumb, "N things wait for you" when anything does, the render time, the filters (project, range, machine, harness) behind "Filters", and the light and dark links. The screens are grouped as Home (`/`), Work (Tasks `/tasks`, Board `/board`, Goals `/goals`, Machines `/machines`), Insights (Flow `/flow`, Quality `/quality`, Spend & tokens `/spend`, Changelog `/changelog`) and Settings (`/settings/limits`); the project, goal, task and session drill-down belongs to Work, and the All factories scope shows only Home. Home opens with the "Needs you" inbox: each held run and open question with its reason, a button to its PR and, when signed in, the answer actions. Under it are three tabs, each a link (`?tab=activity`, `?tab=results`; the first tab is the plain address). "Worth a look" has the current work counts, plan usage, and failed runs nobody re-filed and runs past their stage's limit. "Activity" has the agents, the running runs, the planner's sessions and how fresh each machine's log is. "Results" has the shipped figures and the projects table. The current work counts and the "Worth a look" list come from the summary API, which covers the whole factory, so a machine or harness filter hides them. Board is the answer of `/api/obs/v1/board` as six columns of cards: queued, working, in CI, to merge, held for you, done today. Inside a column the cards sit under the reason they wait there, trouble in red, longest waiting first; a column shows five cards per reason and keeps the rest behind "and N more". A title opens the task's page. A project in the rail, or the project filter, narrows it. A task's page (`/task?k=<key>`) reads top to bottom. First the task's id and title, its state in one sentence (held and why, failed and why, what it is doing and for how long against the limit, merged after how long), a button to the PR, and up to five facts in words: cost, attempts, gate, judge and CI, criteria. Then Phases: build, gate, CI, judge and merge, each with its time as a thin bar, its cost and one sentence. Then Steps, grouped by attempt (a new attempt starts at each dispatch or resume), newest first and only the latest open; each step is one line with its time and phase, steps that repeat are one row with a count, a long step opens in place, and so does the text of each prompt behind "Show the prompt". Last come the sessions, the trace id and the raw events, closed under "All events (N)". Links at the top jump to the latest trouble and the judge's verdict. Flow also lists the runs past half of `run_max_working_min` in `working` (event `run.long_working`), with the time worked, the limit and the share passed; the table is hidden when there are none. Spend opens with the total for the range, the cost per merged PR and today's cost. Its chart of cost per day by role starts at the first day with a cost (never fewer than 14 days) and says so; hovering a day shows its values, and "Values per day" has every day as a table. The table under it groups by goal, task, model or machine; a goal or task row shows its title when the goal or task is in this factory's own DB, and `/api/obs/spend` carries it as `title`, with `today_usd`, `merged_prs`, `per_merged_pr_usd` and `sessions` on the page. Spend separates **Recorded cost patterns**, the factory-wide rule-based report with its own window and report time, from **Short-output requests**. The session-start estimate states the selected date, project, machine and harness cohort beside its amount. A short Read or git response can be useful; the estimate does not establish avoidable work, actual billing or a reason to change a command. Its definition remains the full model-priced cost of every request after the first in each session that wrote fewer than 300 output tokens. Flow's merged-per-day chart is drawn the same way.

Spend also attributes estimated tiny-output request cost by tool for ended runs, as `hivemill spend polling` does (docs/token-discipline.md). Its transcript scan runs in the background and is cached for five minutes. The page and JSON API return immediately without waiting for this optional breakdown: while it loads, they show a loading note or mark the previous estimate as an earlier read. Reload to see the completed estimate. These are model-priced estimates, not invoices or proof that a request was wasteful. The native **Inspect ended-run sessions by tool** disclosure labels this as an ended-run estimate over local transcripts, with its own cohort; it is not additive with the session-start estimate. The page states that a matching request breakdown for the session-start total is unavailable. Known local sessions link directly to their redacted tool-call view, preserving the selected context. Missing event records, foreign sessions and ambiguous session IDs do not get a local evidence link. A session page explains when its transcript is unavailable.

```
hivemill obs                     # http://127.0.0.1:7461/ (config obs_port), Ctrl-C stops
hivemill obs --port 7470
hivemill obs --preview          # empty isolated factory, loopback/free port, cleanup on exit
hivemill obs --listen 127.0.0.1 --port 0   # choose a free port; prints the bound URL
hivemill obs --listen 0.0.0.0   # reachable from other machines (config obs_listen); prints a WARNING
hivemill obs --json [--days N] [--machine M] [--harness H]   # the portfolio as JSON
hivemill obs sources             # the logs it reads
```

- **Isolated previews.** `hivemill obs --preview` creates its own empty temporary factory and user home, binds to a free port on `127.0.0.1`, and prints the URL. It accepts no extra options, does not open the caller's factory or user data, and disables external factory tools. Session actors may use this isolated entry point; ordinary `obs` permissions are unchanged. Stop it with SIGTERM or Ctrl-C to remove its temporary state. It checks empty-state HTTP rendering, not real factory data or agent activity. QA prompt migration is tracked separately.
- **Temporary listeners.** Explicit `--port 0` asks the OS for a free port, for both the factory and `--hub`. The first stdout line reports the actual URL only after binding succeeds. Omitting `--port` still uses `obs_port`; a configured zero remains invalid. For isolated checks, use a temporary factory home and stop the process in the same shell call. This does not change role permissions.
- **Runs by default.** The installer and `hivemill init` set obs up as a service next to the daemon, and `hivemill health` reports when it does not answer: see [supervision](option-b-runner.md#supervision).
- **Binding and requests.** The page binds to 127.0.0.1 by default and answers only GET and HEAD, except the console's POST routes (see [Console](#console-sign-in-and-settings)). A request whose `Host` is not a loopback name gets 403, which blocks DNS rebinding.
- **Other machines.** `--listen HOST`, or the config key `obs_listen`, picks the bind address: an IP address or `localhost`. A host name is a usage error (exit 2). An IPv4 address, `0.0.0.0` included, is served over IPv4 only. When the address is not loopback, one `WARNING` line goes to stderr: the console is readable by anyone on that network. Reading needs no sign-in, so use a wide bind only on a network you trust; a change needs `hivemill console login` (see [Console](#console-sign-in-and-settings)). A `Host` that is an IP address is then answered too; a DNS name still gets 403.
- **Self-contained.** It is plain HTML from `html/template` with one embedded stylesheet (`app.css`). There is no script, and nothing is loaded from another origin; the CSP header starts with `default-src 'none'` and allows stylesheets only from its own origin, so inline styles are blocked. The only outbound links are the PRs' own `https://github.com/...` URLs.
- **Custom dates.** Spend, Flow, Quality, Changelog and Tasks accept `from=YYYY-MM-DD&to=YYYY-MM-DD`: both UTC calendar dates are inclusive, ordered, and at most 366 days apart including both endpoints. Invalid or incomplete dates return HTTP 400 with correction controls in the page shell (JSON errors on the report APIs). Preset links keep the existing `days` ranges and clear custom dates. Tasks defaults to all activity; a range matches the latest recorded event, and tasks without a recorded event date remain available under All activity. Flow uses the same latest-activity selection for its full-history stage durations. Spend assigns whole sessions to their start date; merges and rejections use their event dates. Quality compares against the equally long preceding range and keeps its 12–52 week context ending at the chosen To date. Live usage, stuck runs, bouncing runs and waste reports retain their own windows. Date filters survive grouping, sorting, search, theme changes and task drill-down links; a task trace always shows its full history.
- **Filters.** `machine`, `harness` and `days` are query parameters, and every link keeps them. `GET /api/portfolio` returns the same filters' portfolio as JSON.
- **Open owner questions.** This machine's come from its `hm_asks` table. A pulled machine's are counted from its log: `ask.added` minus `ask.answered` and `ask.withdrawn` (same id).

## Console (sign-in and settings)

The pages are read-only for anyone who can reach the port. A signed-in owner can also act: answer questions and approve held runs from Home, and change settings under `/settings/*`. These are the only routes that accept POST (`/settings/*` and `/act/*`); every other route still answers GET and HEAD only.

```
hivemill console login    # prints a one-time link: 10 minutes, single use; the session lasts 12 hours
hivemill console logout   # signs out every browser and voids unused links
```

- **Who.** `console login` is owner-only and runs on the factory's machine, so signing in needs a shell there. Agents are refused.
- **Checks.** A write must come from the page's own origin and carry the session's form token. It goes through the same Go function as `hivemill config KEY VALUE`, with the console's own checks on top.
- **Settings.** Limits, Projects, Agents, Review bot, Machines, Skills, MCP, Guardrails, API keys & secrets, Notifications and Audit. Guardrails only tighten from the page. Owner-reserved keys need a confirm page or stay in the boss chat. A secret is write-only: the page shows "set" or "not set", never the value.
- **Confirm step.** Approving a T3 hold or a release on Home, and every owner-reserved change, asks again and restates what changes.
- **Audit.** Every change emits `console.change` (`by`, `what`, old and new value, address; only the name for a secret) and shows under Settings, Audit.

The design, threat model and the list of reserved keys are in [ADR 0010](adr/0010-obs-console-writes.md).

## Several factories: the summary API and the hub

A factory is one runner with its own database and obs server. Two factories never share an event log: their task and goal ids are their own. What joins them is a small API and a page that lays the factories side by side.

**`GET /api/obs/v1/summary`** is everything one card of a factory needs. Every `v1` answer carries `"api": 1`; within a version a field is only ever added.

| Field | Meaning |
|---|---|
| `runner` | `id` (stable, says nothing about the machine), `label` (config `obs_label`), `version` (the build's commit), `projects`, `hub` (config `obs_hub_url`) |
| `counts` | open runs: `working` (building, in the gate, with the judge), `ci`, `merge`, `held` |
| `needs_you` | one list, in this order: `question` (an open owner question, with its text), `held` (with the hold's reason and PR), `failed` (in the last 24 h and not re-filed), `stuck` (longer in a stage than `obs_stuck_<stage>_min`), `system` (planner off or lost, a machine down, the weekly budget reached). `act` is true for questions and held runs. |
| `needs_you_count` | the `act` rows: the number a bar or a card shows |
| `planner` | `on`, `last_wake`, `pending`, `lost_since`, from the runner's own record |
| `merged`, `spend` | merged PRs today and per day (7 days); spend today, 7 days, per merged PR |
| `budget` | each cap that is set (`weekly_cap_usd`, `project_daily_cap_usd`, `task_cap_usd`) and the account's usage reading with its caps |
| `machines` | name, `label` (config `obs_machine_labels`), coordinator, down, running, free slots, memory, last seen |

The answer is built at most every 10 seconds, however many clients ask.

**`GET /api/obs/v1/board`** (`?project=` narrows it) is every task in the column of where it is now: `queued`, `working`, `ci`, `merge`, `held`, `done`. Inside a column the cards are grouped by cause, trouble first: "Main's checks still running", "Behind main, refreshing", "CI red, repairing", "Idle after a nudge", "Waiting for a dependency". A card has the task's title, its time in the stage and one note. Queued tasks come from the task table, so a task shows before it ever ran. `done` counts today's merged, failed and re-filed, failed, and cancelled tasks, and lists the failures nobody re-filed and the last merges.

**`GET /api/obs/v1/task?k=<key>`** is the trace of `/api/obs/task` plus the task's title, outcome, stage, PR and `prompts`: for each `prompt.sent` step, the text the runner sent, up to 64 KB. Only files under the state directory's `prompts/` are read. Prompt text can hold anything the task spec holds, so keep obs on a network you trust.

**`GET /api/obs/v1/limits`** lists the settings an owner may want to adjust, in six groups: money, Claude usage, capacity, patience, models, housekeeping. Each has its value, its default, whether they differ, what it is measured against now where that applies (`now`, `now_pct`) and the command that changes it (`cmd`). Keys that can hold a command, a path or an address, such as `alert_cmd` and `backup_target`, are never in the answer.

**The hub** is the All factories page: what needs you over every factory, then one row per factory, each linking into that factory's own pages. It keeps no data of its own.

```
hivemill config obs_peers http://HOST2:7461,http://HOST3:7461   # on one factory: its obs now serves /all, itself first
hivemill obs --hub --peers http://HOST1:7461,http://HOST2:7461  # on a machine with no factory: only the hub
```

![The All factories page, light theme](img/obs-hub-light.png)
![The All factories page, dark theme](img/obs-hub-dark.png)

- Every peer is asked at once, with a 3 second limit each, and at most every 15 seconds. `GET /api/obs/v1/factories` returns each factory's `summary` with `fetched_at`, `age_sec`, `stale` and `error`.
- A factory that stops answering keeps its row and its last numbers, marked stale or unreachable with their age. Its needs are no longer listed; one line says it does not answer.
- Peer addresses come only from this config or the command line, never from a request. The hub is read-only, with the same headers and the same `Host` rule, so peers are named by IP address.
- The browser follows the links itself, so it must reach each factory's obs. Set `obs_listen` on each factory for that.
- A factory that is not the hub shows an "All factories" link when its `obs_hub_url` names the hub.

When obs listens beyond loopback, the pages and the API name no file path and no pull source.

## Several machines: `hivemill obs pull`

```
hivemill obs pull --from box-b:                       # ~/factory/state/hivemill/events.jsonl on box-b
hivemill obs pull --from op@box-b:/srv/hm/state/hivemill/events.jsonl --from box-c:
hivemill obs pull --from /mnt/share/box-d/events.jsonl --as box-d   # a mounted share
```

- **How it reads.** For a remote host it runs `ssh -o BatchMode=yes -- HOST 'cat -- PATH'`, which is read-only and never prompts. It writes the copy to `state/hivemill/obs/<label>/events.jsonl` and replaces the file each time, so pulling twice gives the same result as pulling once.
- **Labels.** The label defaults to the host without `user@`. A local file needs `--as NAME`. A label equal to this machine's own name is refused.
- **Duplicates.** The page and `otel export --pulled` read this machine's log plus every pulled copy. A line that appears in more than one source (the same bytes) counts once. Repeats inside one log are kept, as `hivemill report` counts them.
- **Keeping it fresh.** Pull from cron or a timer at whatever freshness you need, for example every 10 minutes. Nothing pulls on its own.
- **Several roll-up machines.** Several machines can each pull from the others. Each machine still writes only its own log.

## OpenTelemetry

```
hivemill otel export [--since 24h|2026-11-01] [--endpoint URL] [--pulled] [--dry-run]
hivemill config otel_endpoint https://otel.example:4318     # the daemon then exports finished tasks
```

### Protocol

The protocol is OTLP/HTTP with the JSON encoding, POSTed to `<endpoint>/v1/traces`. The suffix is added unless the URL already ends with it. The request is built by hand, so no SDK dependency is needed.

- **Endpoint.** The first of these that is set is used:
  1. `--endpoint`
  2. the config key `otel_endpoint`
  3. `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`
  4. `OTEL_EXPORTER_OTLP_ENDPOINT`
- **Credentials.** Headers come only from `OTEL_EXPORTER_OTLP_HEADERS` (`k=v,k2=v2`, URL-encoded values), for example `Authorization=Bearer%20...`. They live in the environment, never in the config table.
- **Batches.** At most 50 traces go in one request.

### The trace

| OTel | hivemill |
|---|---|
| trace | one task on one machine. The trace id is the first 16 bytes of sha256 of `machine/task` (the machine that wrote the log, also for a placed run), so exporting a task again gives the same ids |
| resource | `service.name=hivemill`, `host.name` and `hivemill.machine` = the machine |
| root span `task T-…` | from the first event to the terminal one. Attributes: `hivemill.task_id`, `goal_id`, `project`, `machine`, `harness`, `outcome`, `usd`, `rounds`, `gate_blocks`, `ci_rounds`, `pr`, `eval`, and the token totals. Status is OK when merged and ERROR on FAIL |
| child span `session <role>` | one per session (task, judge, planner). Attributes: `hivemill.session_id`, `role`, `model` (also `gen_ai.request.model`), `effort`, `harness`, `machine`, `usd`, `tokens`, `gen_ai.usage.input_tokens`, `gen_ai.usage.output_tokens`, `hivemill.tokens.cache_read`, `hivemill.tokens.cache_write`; `hivemill.cost_known=false` while the cost is pending |
| span events | an event with a `session_id` (gate blocked and passed, review findings, judge verdicts) is an event on that session's span. Every other event (dispatch, red CI, refresh, held, merge, failure, goal check) is an event on the root. `data` fields become `hivemill.<key>` attributes |

### The daemon tail

With `otel_endpoint` set, each daemon pass exports every task on this machine that reached a terminal event (merged, failed, cancelled, reverted, eval done) since its last export.

- It records what it sent in `state/hivemill/otel-exported.json`.
- A task that changes again later, such as a revert, is sent again with the same ids.
- The first pass after you set the key sends the whole history.
- Each request times out after 5 s. A failure is printed to the daemon log and retried on the next pass, and it never fails the pass.
- The tail exports only this machine's own log, so with several machines each one exports its own tasks. `otel export --pulled` is for one-off backfills from a roll-up machine.

### Backends

Any OTLP/HTTP receiver works: an OpenTelemetry Collector (`otlphttp` receiver on `:4318`), Grafana Tempo, Jaeger (OTLP enabled), Honeycomb, or a hosted vendor's OTLP endpoint. Costs then sit next to whatever else the org already traces. Sum `hivemill.usd` by `hivemill.project` and `hivemill.machine`, or by `gen_ai.request.model`.

## Config keys

| key | default | meaning |
|---|---|---|
| `machine_name` | empty | the `machine` of every event; empty means the short hostname |
| `obs_listen` | `127.0.0.1` | `hivemill obs` bind address (IP or `localhost`); `--listen` overrides it |
| `obs_port` | `7461` | `hivemill obs` port |
| `obs_label` | empty | this factory's display name in the API, the page title and the hub |
| `obs_machine_labels` | empty | display names of machines, `name=Label,name2=Label 2`; task keys and links keep the names |
| `obs_peers` | empty | other factories' obs URLs, comma-separated; turns on the All factories page at `/all` |
| `obs_hub_url` | empty | the hub's URL, for the "All factories" link on a factory that is not the hub |
| `obs_stuck_<stage>_min` | 120, 15, 45, 15, 120 | minutes a run may stay in `dispatched`, `gate`, `ci`, `judge`, `merge` before the summary, the Board and Flow's Stuck now list it as stuck |
| `otel_endpoint` | empty | OTLP/HTTP base URL for the daemon tail; empty or `off` means no export |

## Limits

- **Pull is a snapshot.** Data from another machine is as fresh as its last pull.
- **Remote cost freshness.** Pulled event logs alone do not read remote transcripts. Clone-mode runs copy transcripts for accounting; live peer APIs expose their own available readings. Missing or stale cost data must not be interpreted as zero spend.
- **Large logs.** The page reads the logs on each request. That is fine for tens of thousands of lines, but a very large or hosted deployment would load them into a database instead, the Postgres store of [option-b-runner.md](option-b-runner.md#stage-2-hosted-design-notes-only).

Every console page shows "As of HH:MM:SS (local) · Reload to update" under the top bar: the time its data was read on the server, and a plain link to the same URL with its query. With a project picked in the rail, Home shows that project's own counts, spend, merges and agents; what stays factory-wide (plan usage, the weekly cap, the boss and the planner, machines, the top bar's count) says "all projects". All factories and the rail never wait for another factory: they show each factory's last answer with its age (fresh, stale, failed, or refreshing while one background ask per factory runs, cut off after 3 s), and a stale or failed factory's old numbers are left out of the totals, which say so.

### Investigate a task

Choose **Investigate run** on a task to inspect its recorded stages, steps and prompts beside the timeline. The task-local Investigate tab preserves the current theme. Missing evidence is explicit; session costs are model-priced estimates with coverage counts, not billed spend or inferred per-step cost. The full history and decision forms remain one link away. See [the investigation design](design/obs-investigation.md) for phase semantics and the deferred branching plan.

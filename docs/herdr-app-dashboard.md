# Hivemill dashboard in the Herdr app

If you use the [Herdr app](https://herdr.dev) (the desktop client of herdr-core), Hivemill can live inside it. The dashboard shows every factory you run. A factory is one hivemill runner with its own `hivemill obs` server.

- **A status bar** with one segment per factory. “Task runs” counts runs in dispatch, gate or judgment; CI, merge and owner holds are waiting. This is separate from Herdr’s global Agents sidebar, which counts sessions across machines. The spend figure is an API-price estimate and says when it is partial.
- **Home** puts questions and held work first, followed by task activity. Attention is bounded to five groups with a disclosure for the rest. Results opens completed tasks and their evidence.
- **Work** contains Board and Tasks. Board omits empty lanes and adapts from six columns to one as its pane narrows. Tasks retains the phases, prompt disclosures, action history, outcome, PR and full web evidence link. A task row opens its terminal only when exactly one matching terminal belongs to the factory; otherwise it opens the trace.
- **Insights** contains Spend and Machines. Spend distinguishes known zero from unavailable or partial readings, labels API-price and polling estimates, and uses neutral colors for amounts. Hardware readings describe the whole machine, even when a project is selected.
- **Settings** opens the selected factory’s existing web editors by category. The browser handles factory sign-in, validation and confirmation. A project is return context, not a settings ownership boundary. A factory with no browser-reachable `web_url` explains that requirement instead of showing buttons that do nothing.

The persistent scope control chooses All factories, a factory, and one of its projects. Changing destination retains the selection. Changing factory clears a project it does not have. Work requires an explicit factory when several are available; it never silently opens the busiest factory. The collector filters task lists and reads the selected project’s Spend and Flow endpoints. Missing project readings stay unknown; old replies cannot replace a newer selection. An older peer that ignores a project filter reports an unavailable reading instead of presenting factory totals as project totals.

The native look follows [design/obs-ui.md](design/obs-ui.md): warm graphite or light surfaces, 16px panels, compact controls, blue links, honey attention and red trouble. Herdr’s theme chooses the variant. The outer shell and native font remain Herdr’s; the mod uses native keyboard-focusable buttons rather than reproducing the web sidebar inside the app. Narrow panes stack rows and task details instead of squeezing fixed-width tables.

The dashboard shows the oldest relevant source reading, including failed, incomplete and pending data. Each factory is polled independently. Refresh asks for new readings without replacing the selected scope or task disclosure state.

This is a Herdr app mod: JavaScript rendered natively, not a web view. The mod reads each factory’s obs API and opens existing web actions; it does not introduce another write or authentication path. Board and Tasks use `/api/obs/v1/board` and `/api/obs/v1/task`, falling back to plain trace steps on older peers. Existing props `{view: "board"|"traces"|"spend", task: KEY}` remain supported; `factory` and `project` can specify scope. A task deep link across several factories requires a factory selection. API documentation: [hivemill-observability.md](hivemill-observability.md).

## Install

Run this on the machine where you use the Herdr app. That can be your laptop rather than a factory's box. Open the app once first.

In a source checkout, `install.sh` builds and runs the current Go installer (Go must be on PATH). In a packaged plugin, it downloads and verifies the pinned release installer. Both forms accept the same flags:

```sh
plugins/hivemill/scripts/install.sh --herdr-app --dry-run
plugins/hivemill/scripts/install.sh --herdr-app --yes --factory Workshop=http://HOST:7461 --factory Pilot=http://HOST2:7461
```

It changes three things and nothing else:

| Path | What |
|---|---|
| `~/.config/herdr-app/mods/hivemill/` | the mod (`main.js`, `data.js`, `mod.json`), copied from `plugins/hivemill/herdr-app/mods/hivemill/` |
| `~/.config/herdr-app/layouts/hivemill.json` | a copy of the app's `main` layout, with its status bar replaced by the Hivemill bar |
| `~/.config/hivemill/dashboard.json` | the settings below. A re-run keeps them; `--factory` replaces the list of factories. |

`--factory [LABEL=]URL` names one factory's obs address; repeat it per factory. Without it, the list in the settings stays, and a new settings file gets `http://127.0.0.1:7461`. Settings of the older dashboard (`factory`, `teams`, `orgs`) are removed with a note: they named a server that no longer runs.

When the app is running, the installer then switches it to the Hivemill layout. `--no-sidebar` hides the sidebar in that layout, for a machine kept for screenshots. `ctrl-shift-l` switches layouts, so you can go back to Herdr's own at any time. To uninstall, delete the first two paths.

Exit codes:

- `0`: done, with a last line of `RESULT PASS herdr-app ...`.
- `2`: a usage error.
- `3`: the Herdr app is not set up on this machine.
- `1`: a step failed, with a last line of `RESULT FAIL step=herdr-app-<step>`.

## Where a factory is

Each factory runs `hivemill obs`, on port 7461 and on `127.0.0.1` unless its config key `obs_listen` says otherwise ([hivemill-observability.md](hivemill-observability.md)). Pick one of these per factory:

| Your setup | Settings entry |
|---|---|
| The app runs on the factory's box | `{ "url": "http://127.0.0.1:7461" }` |
| The factory's obs listens on your network (`obs_listen`) | `{ "url": "http://HOST:7461" }` |
| The factory's box is an `hc` machine in the app, and its obs stays on loopback | `{ "url": "http://127.0.0.1:7461", "machine": "NAME" }`. The dashboard asks from that machine, so no port is opened. Add `web_url` if your browser can reach the pages. |

## Settings: `~/.config/hivemill/dashboard.json`

The dashboard rereads this file every minute. A file it cannot parse shows up as an alert. The full example is in [`plugins/hivemill/herdr-app/dashboard.example.json`](../plugins/hivemill/herdr-app/dashboard.example.json).

| Key | Default | Meaning |
|---|---|---|
| `factories` | one entry, `http://127.0.0.1:7461` | one entry per factory, see below |
| `projects` | `[]` | spaces whose agents' screens are read for a wait on a person, see below |
| `usage_file` | `null` | a JSON file with `five_hour_pct`, `seven_day_pct`, `seven_day_resets_at` and `updated_at`: this machine's Claude usage. Without it the Claude meters are not shown. A file over an hour old is shown as old and raises no alert. |
| `alerts.usage_warn_pct` / `usage_danger_pct` | `80` / `90` | Claude weekly usage alerts |
| `alerts.factory_down_minutes` | `5` | alert when a factory has not answered for this long |
| `alerts.stale_minutes` | `3` | a factory's last answer older than this is marked as last known, and raises no alert of its own |
| `alerts.context_below_pct` | `10` | alert when a scanned agent's context left is under this |
| `machines` | `"auto"` | the machines in the Machines card: `"auto"` (this computer and every `hc machine ls` machine), or a list of names with `"local"` for this computer |
| `machine_labels` | `{}` | display names, by `hc machine ls` name, by the machine name a factory reports, and `"local"` for this computer |
| `context_pattern` | `ctx (\d+)% left` | a regex with one group: the context percent, as your agents' status line prints it |
| `demo` | off | screens for docs, see below |

### Factories

```json
"factories": [
  { "label": "Workshop", "url": "http://HOST:7461", "space": "buildbox/hivemill" },
  { "label": "Pilot", "url": "http://127.0.0.1:7461", "machine": "macmini", "web_url": "http://HOST2:7461" }
]
```

- `url`: where that factory's `hivemill obs` answers, as seen from `machine`, or from here when no machine is set.
- `label`: the factory's name on this computer. Without it: the label of its `machine`, else "Factory N". No name is ever taken from a host name.
- `machine`: an `hc machine ls` name. When set, the requests run there (`curl` on that machine).
- `web_url`: the address the page links use (the factory's page, Spend page, full trace page). It defaults to `url` when no machine is set. Without it a machine-only factory has no page links, and every button works inside the app instead.
- `space`: the Herdr space of the factory's planner, `machine/space` for a space on an `hc` machine. The card's "Planner" button selects it.

### What the numbers mean

| On the card | From the factory |
|---|---|
| task runs | runs in the stages `dispatched`, `gate` or `judge` |
| in CI, to merge | runs waiting for CI (stage `ci`) and runs waiting to merge (stage `merge`). The bar adds these and held as "waiting". |
| held | runs held for the owner. The reason and the PR come from the run's trace. |
| needs you | open owner questions plus held runs |
| planner on / off | the last event of the planner's session: off after `session.ended` |
| over 1h in one stage | the Flow page's "stuck now" list. One alert line per factory, no notification. |
| failed today | runs that ended as `FAIL` since midnight UTC, grouped by the first words of the reason |
| merged per day | merged PRs per UTC day, 14 days |
| spend, per merged PR, time to merge | the factory's totals over all its projects |

### What each button does

No button needs a browser address to act, and none does nothing without saying so.

| Button | What it does |
|---|---|
| Overview, Board, Traces, Spend | Switch the tab. |
| Refresh | Asks every factory again; the header reads "refreshing…" until the next 15 s poll. |
| Show them | Opens the Traces tab on that factory's list (needs a look, or failed today). A down machine has no button: it is named under Resources. |
| All N runs | Opens the Traces tab on the Running list. |
| Spend by day and task | Opens the Spend tab. |
| A run, a Spend row, Open trace | Focuses the task's terminal when one is open, else shows its trace in the tab. |
| The factory's name | Opens its page in the browser when the factory has an address, else its Board. |
| Open PR | Opens the pull request in the browser. The PR address is absolute, so a factory with only `machine` set works. If the browser does not start, a notice names the address. |
| Open (a planner question) | Selects the planner space (`space`); else opens the page when `web_url` is set. With neither, the button is disabled and reads "Open: set space or web_url". |
| Open the Spend page, All of today, Open the full page | Page links in the browser, shown only when the factory has a `web_url` (or no `machine`). |

### No stale numbers

Every factory is asked on its own, so one that is slow or down never blanks another. The view says how old its data is:

- **live:** answered within `alerts.stale_minutes`.
- **last known:** the factory stopped answering. The numbers stay, muted and marked with their age, and they raise no alerts. After `alerts.factory_down_minutes` there is one `<label> unreachable` alert.
- **has not answered:** no numbers at all, only the error.

### Projects: agents that wait on a person

```json
"projects": [{ "name": "My app", "space": "macmini/my-app",
  "wait_patterns": [{ "match": "NEEDS REVIEW", "clear": "REVIEWED", "label": "waits for a review", "after_min": 15 }] }]
```

- `space`: the Herdr space (id or name) whose agents are read. A space on an `hc` machine is written `machine/space`. An unprefixed name means this computer's space; if this computer has none of that name and exactly one remote space has, that one is used.
- `wait_patterns`: text on an agent's screen that means it waits on a person. An idle agent showing `match` (and not `clear`) for `after_min` minutes raises an alert, written with the machine's label: `Mac mini · my-app-w1 waits for a review · 16m`.

The dashboard reads the screens of this computer's agents and of the agents in every space a project names (`hc read <address> --lines 30`). An expired login and a nearly full context window raise alerts too. Agents in other remote spaces are not read.

### Demo mode: screens for docs and films

```json
"demo": { "enabled": true, "hide": ["a private word", "another"], "alerts": true }
```

- Factories are "Factory N" and machines are their `machine_labels` values, else "This computer" and "Machine N". A label that contains a `hide` word falls back to the generic name.
- Task ids, project names and the most expensive tasks are left out.
- Any alert whose text contains a `hide` word is left out. `"alerts": false` shows none.

Turn it off again after the pictures. The Herdr app draws only while its window is on screen, so bring it forward before `herdr-app shot`.

## How it works

- One copy of the mod at a time does the polling, using a short lease in the app's shared state. Every copy reads the same data. The bar and the tab never poll twice.
- The polling intervals: each factory's Now every 30 s, its machines every minute, its Flow every 2 minutes and its spend every 5 minutes; the usage file and the machine probes every minute; agent screens every 2 minutes.
- Only a small part of each answer is kept. The task list of Flow is read for today's failures and dropped.
- The mod's data layer has node tests: `node --test plugins/hivemill/herdr-app/tests/*.test.mjs` (with node 24 the files must be named; a directory does not work). `go/internal/install/herdrapp_shipped_test.go` runs them when node 22 or newer is on PATH (and skips otherwise), and checks the shipped mod and example config files.
- `herdr-app check ~/.config/herdr-app/mods/hivemill` loads the mod once and reports errors.

## Limits

- An open question shows as a count per project. Its text is not in the obs API yet.
- A failed run that the planner already re-filed still counts in "failed today".
- The runner's dollar caps (`weekly_budget_usd`, `project_daily_budget_usd`) are not in the obs API yet, so the card shows spend without a cap.
- A task row shows its title when the factory's API gives one, else the name of its worker tab in the app ("T-1234 · title"). A task with neither shows its id only.
- The status bar replaces Herdr's own status bar in the Hivemill layout. It keeps where you are, the branch and the commands hint, but not the agent count, which the agents list shows.

[design/multi-factory.md](design/multi-factory.md) lists these as the API's next step.

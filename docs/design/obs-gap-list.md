# obs console: feature gaps against a reference team dashboard

December 2026. The obs v2 look was retuned against read-only captures of a team dashboard for coding agents (see "Design system" in `docs/design/obs-ui.md`). This list compares that dashboard's 22 sections and 7 subpages with this console's pages and settings. It is a planning list, not a commitment: nothing here is built by the retune.

Columns:

- **Status**: *have* (we cover it), *partial* (some of it, or read-only, or as a CLI command only), *missing*, or *not planned* (outside what hivemill is for).
- **Audience**: *enterprise* (a team with admins and members), *power* (one person with several machines or factories), *single* (one person on one Mac).
- **Wave**: *W1* uses data hivemill already records and fits the current pages; *W2* needs a new write path, new collection or a new page; *W3* needs multi-user identity (members, roles, sign-in for more than the owner). The constraints in `obs-ui.md` still apply (no script, strict CSP), so a few reference controls become links, GET forms or `<details>` here.

## Overview and personal settings

| Capability | Reference area | Here | Status | Audience | Wave |
|---|---|---|---|---|---|
| Usage against limits | Overview | Home usage meters: rolling 5-hour and weekly percentages with their stops; Spend & tokens | have | all | - |
| Monthly usage against a plan, with the reset date | Overview | No monthly window and no reset time (the meters are rolling) | missing | power | W1 |
| Edit the spend caps from the page | Overview, Billing (monthly limit) | Money caps on Limits, read-only with an owner badge; changed in the boss chat | partial | power | W2 |
| Prepaid credits, balance and automatic top-up | Overview, Billing | Model subscriptions are outside a self-hosted runner | not planned | - | - |
| Setup checklist with a step count and a "done" mark per step (connect chat, connect tracker, invite, set up agents, add plugins, connect the code host) | Overview | `hivemill init` output and the Add a machine checklist on Settings: Machines | missing | single | W1 |
| Team / personal scope switch on overview, usage, insights and settings | Overview, Usage, Insights, Agents prefs | One owner; project scope in the sidebar | missing | enterprise | W3 |
| Metric switcher over one chart (share of committed changes made by agents, agent edits, messages) | Overview, Insights | Flow and Quality charts, one metric each | partial | power | W1 |
| Profile: name, photo, id with a copy button | Personal settings | `hivemill console login` session only | missing | enterprise | W3 |
| Theme: system, light, dark | Personal settings | Theme switch in the top bar, `obs_theme` cookie | have | all | - |
| Active sessions with "sign out everywhere" | Personal settings | `hivemill console logout` revokes every session and unused link, and each settings page has Sign out; no session list in the browser and no revoke-all button | partial | power | W2 |
| Notification sounds and link previews in chat | Personal settings | Notifications choose channels and events only | not planned | - | - |
| Search across settings | Personal settings | `/settings/search`: a GET form on the settings pages finds a setting by key, name or description and links to its row or section | have | power | - |
| Delete account, privacy and data-sharing choices | Personal settings | Not applicable to a self-hosted runner | not planned | - | - |

## Agents, runs and machines

| Capability | Reference area | Here | Status | Audience | Wave |
|---|---|---|---|---|---|
| Runs summary cards and a date-range filter | Cloud agents | Home stat tiles, Machines tiles, the Filters popover (7/30/90 days) | have | all | - |
| Runs history: outcomes per day as a stacked chart plus a runs table | Cloud agents: runs | Flow (throughput), Tasks (table), Changelog | have | all | - |
| Any date range (from/to), not only presets | Cloud agents, Logs, Usage, Insights | Presets only | partial | power | W1 |
| Environments: named setups (image, setup script, secrets) per repository | Cloud agents | Machines & environments shows machines; environment variables are "later" | missing | power | W2 |
| Own machines run agent sessions, with placement | Cloud agents | Machines, session placement, `session_machines` | have | power | - |
| Machine use switched on for the team and opted into per person | Cloud agents | One owner decides placement; no team policy or personal opt-in | missing | enterprise | W3 |
| Default model, repository, base branch and branch prefix for new runs | Cloud agents: preferences | Agents (model and effort per role), Projects (default branch) | partial | power | W2 |
| Always open a pull request; post screenshots or recordings to the PR | Cloud agents: preferences | PRs always open; no artifacts | partial | power | W2 |
| Automatically fix CI failures | Cloud agents: preferences | Gate failures retry in place (Review bot: rounds before a task fails) | have | all | - |
| Automations: runs on a schedule or on an event | Cloud agents: preferences | Planner keeps the queue full; no user-defined schedule or trigger | missing | power | W2 |
| Reply mode in chat threads (follow the thread, or answer only when mentioned) | Cloud agents: preferences | The boss chat answers the owner only | not planned | - | - |
| Follow-up policy (who may continue an agent's work) | Cloud agents: security | Owner answers asks; no follow-up policy | missing | enterprise | W3 |
| Restrict secret and environment editing to admins; no personal secrets | Cloud agents: security | One owner; API keys & secrets page | partial | enterprise | W3 |
| Network access policy (allow all, or defaults plus an allow-list) and a lock on it | Cloud agents: security; chat blocked URLs | Guardrails cover commands and paths, not network | missing | enterprise | W2 |
| Agent summary shown in the dashboard and external channels | Cloud agents: security | Task page states the run in one sentence; notifications carry events | partial | power | W1 |
| Public sharing of artifacts and VM sharing | Cloud agents: security | None | not planned | - | - |

## Code review

| Capability | Reference area | Here | Status | Audience | Wave |
|---|---|---|---|---|---|
| Connected organizations table with a filter and Manage | Code review bot | Projects (repo per project) | partial | enterprise | W2 |
| Trigger mode: every push, once per PR, manual only | Code review bot | Judge runs on every gate pass | partial | power | W2 |
| Review draft PRs, PR summaries, a posted risk score | Code review bot | Tier rules (risk tier) and the judge verdict; no posted summary | partial | power | W2 |
| Autofix mode (new branch or same branch) with a severity threshold | Code review bot | Rounds before a task fails; fixes land on the same PR | partial | power | W2 |
| Incremental review with a team default and a personal override | Code review bot | One factory default | missing | enterprise | W3 |
| Who merges each risk tier, auto-merge | (not in the reference) | Review bot: who merges each tier, merging | have | all | - |
| Add-only merge guards in the console: frozen_repos, required_checks, public_text_repos | (not in the reference) | Read-only under Owner only on Limits; ADR 0010 reserves every factory key, so this needs an owner decision (an ADR 0010 amendment) first | missing | all | W2 |

## Chat assistant and team bot policy

| Capability | Reference area | Here | Status | Audience | Wave |
|---|---|---|---|---|---|
| Feature switches per team (web search, file and image uploads, voice) | Chat features | Not a chat product | not planned | - | - |
| Retention in days for conversations, projects and skills, with audience per kind | Chat sharing and retention | Events log kept on disk; hourly disk cleaner; no retention setting. The captured page showed an organization-membership error, so its defaults are not proof of an effective policy | missing | enterprise | W2 |
| Guardrails list with New guardrail | Chat guardrails | Guardrails: permission modes, deny and allow rules, worker guard, usage stops | have | all | - |
| Onboarding prompts shown to new members | Chat onboarding prompts | None | missing | enterprise | W3 |
| Team bot: capability switches, local-execution policy (always, ask, never), sharing | Team chat bot | Boss chat and the planner; Agents shows each role | partial | power | W2 |
| Team rules for the bot | Team chat bot | Role prompts (read-only) | partial | power | W2 |

## API, models and data

| Capability | Reference area | Here | Status | Audience | Wave |
|---|---|---|---|---|---|
| API keys table: name, type, masked key, owner, last used, create and revoke | API keys | API keys & secrets: names, set / not set, set from this page | partial | power | W2 |
| Request logs per kind with a date filter | Logs | Session transcripts and the events log per task | partial | power | W1 |
| Model catalog with capabilities, prices and rate limits | Models | Model keys per role; prices only inside Spend | partial | power | W1 |
| Voice library, batch jobs, file storage | Voice, Batches, Storage | Not a model API | not planned | - | - |
| Hosted repositories and a review-provider choice | Code hosting | GitHub through `gh` | not planned | - | - |

## Customizations and integrations

| Capability | Reference area | Here | Status | Audience | Wave |
|---|---|---|---|---|---|
| Installed plugins and MCP servers with team / personal scope, Create and Add | Plugins | Skills & plugins (read-only plus install commands), Connectors / MCP (read-only declarations; every session launches with strict empty MCP config, so editing needs an effective allowlist design first) | partial | power | W2 |
| Skills catalog with descriptions and search | Plugins: skills | Third-party skills with version and pin, no descriptions or search | partial | power | W1 |
| Marketplaces: add a source of plugins | Plugins: marketplaces | Kit pin only | missing | power | W2 |
| Where connectors run (anywhere, or members' computers only) | Plugins | Servers per role | partial | enterprise | W2 |
| Integrations grid: code hosts, chat, issue trackers, error trackers, on-call, private networks, each with state and Connect | Integrations | Notifications: channels and integrations; GitHub via `gh` | partial | all | W2 |
| Team rules and commands library with New rule | Rules & commands | Role prompts and allowed commands per role, read-only | partial | power | W2 |
| Shared canvases and pages | Shared resources | None | not planned | - | - |

## Team administration

| Capability | Reference area | Here | Status | Audience | Wave |
|---|---|---|---|---|---|
| Team name, icon, id | Team settings | Factory label (Settings: Machines, `hivemill config`) | partial | enterprise | W3 |
| Members, pending invites and join requests with roles, seats and per-member usage | Members | One owner | missing | enterprise | W3 |
| Invite links with expiry and approval to join | Team settings | None | missing | enterprise | W3 |
| SSO with domain verification; SCIM | Team settings | `hivemill console login` (owner only) | missing | enterprise | W3 |
| Restrict analytics and usage settings to admins | Team settings | One owner | missing | enterprise | W3 |
| Model routing policy (default to auto, lock to auto) | Team settings | Model per role, risky-change model | partial | power | W2 |
| Router priorities (cost, balance, intelligence) and whether the chosen model is shown | Team settings | Models are fixed per role and always shown | missing | power | W2 |
| Privacy mode (no training on team data), zero data retention for API use, output watermarking | Team settings | Set at the model provider's account, not by hivemill; no record of it in the console | missing | enterprise | W3 |
| Remote control from another device | Team settings | `hivemill obs` on a listen address plus console login | have | power | - |
| Data export | Team settings | JSON API per page (`/api/obs/...`); no bulk export | partial | power | W1 |
| Audit log of every change | Team settings (enterprise only) | Settings: Audit lists console changes; changes made with `hivemill config` or in the boss chat are not in it | partial | all | W2 |

## Usage, billing and insights

| Capability | Reference area | Here | Status | Audience | Wave |
|---|---|---|---|---|---|
| Tokens chart with group by (product, model, member) and hour / day / week / month | Usage | Spend & tokens grouped by project, harness, role; days only | partial | power | W1 |
| Usage events table | Usage | Spend tables and the waste table | have | all | - |
| CSV export of every chart and table | Usage, Insights | JSON only | missing | power | W1 |
| Plan, invoices, payment details | Billing | Subscriptions are outside hivemill | not planned | - | - |
| Headline metrics with an activity heatmap (all, interactive, agent) | Insights | Flow and Quality tiles; no heatmap | partial | power | W1 |
| Active members per day; client versions over time | Insights | One owner; hivemill version on the Changelog | partial | enterprise | W3 |
| Invocations of commands, MCP servers, skills and hooks | Insights | Not counted | missing | power | W2 |
| Plans created and questions asked | Insights | Asks answered on Home; Goals | partial | power | W1 |
| Agent runs, merged PRs and lines of code per repository | Insights | Spend by project, Changelog, Quality (first-try merges) | partial | power | W1 |
| Leaderboard by member | Insights | One owner | missing | enterprise | W3 |
| Empty states that tell "no activity" from "failed to load" | Insights | Empty boxes and load-error sections | have | all | - |

## Top gaps by value

1. Setup checklist on Home with a step count (single, W1).
2. CSV export for every table and chart (power, W1).
3. Any date range and an hour / day / week / month interval on Spend and Flow (power, W1).
4. Environments per repository: setup script and secret references (power, W2).
5. Network access policy with an allow-list for agents (enterprise, W2).
6. Review controls: trigger mode, draft PRs, posted summary, autofix mode and severity (power, W2).
7. Integrations page with a state and Connect per provider (all, W2).
8. Insights: activity heatmap, invocations of skills, MCP servers and hooks, per-repository runs (power, W1 and W2).
9. Editable team rules and commands library, and plugins with a scope and Add (power, W2).
10. Members, roles, invites, SSO and a team / personal scope (enterprise, W3).

Also worth a near wave: one audit feed for console, CLI and chat changes (W2), and a monthly window with a reset date beside the rolling usage meters (W1).

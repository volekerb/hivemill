# ADR 0010: obs console, a writable settings area in the read-only dashboard

## Status

Proposed, 2026-12-05. The owner approved the design in chat on 2026-12-05; that approval has no factory message id. The first PR builds the foundation: sign-in, the write guard, the audit trail, and editable Limits and Projects pages.

## Context

`hivemill obs` is read-only by design (docs/design/obs-ui.md): GET and HEAD only, no script, a strict content security policy, html/template and one stylesheet. Each row of the Limits page shows the `hivemill config KEY VALUE` command that changes it, so the owner copies the command into a terminal on the factory's machine, or asks in the boss chat.

That works for one person at a terminal. It does not work for the three audiences hivemill now has:

- **Enterprise.** Several people watch one factory. They need to change a capacity knob from the page they already read, with a record of who changed what. Later they will need single sign-on.
- **Power user.** One owner runs several factories on several machines and reads them through the hub. Opening a shell on the right machine to change `max_concurrent` is the slow part.
- **Single Mac.** One owner on one laptop. They want a settings page like any other app, and no shell for routine knobs.

### Threat model

The dashboard binds to 127.0.0.1 by default. Many owners set `obs_listen` to a LAN address so they can read it from a phone or another machine, and there is no login. Today that is acceptable because nothing on the page writes. A writable page changes the stakes:

- **Anyone on the LAN** can open the page. Read access stays as it is, but a write must need more than reaching the port.
- **Any web page the owner visits** can make the browser send a form POST to the LAN address (cross-site request forgery), and DNS rebinding can make a hostile name resolve to the factory.
- **A prefetcher, proxy log or shoulder** can see a URL. A sign-in link must be worthless after one use and after a few minutes.
- **The repo is public, and agents read config.** A value that is a command, a host or a credential must never reach a page, an event or a log line.
- **Agents act through the CLI and the boss chat.** The page must not become a way around the planner's limits (`PlannerConfigRefused`) or the owner's reserved keys.

## Decision

The dashboard gets a console: a small writable area under `/settings/*`, plus `/act/*` reserved for later actions. Everything else stays exactly as read-only as before.

### Write surface

- Only `POST /settings/*` and `POST /act/*` are accepted. Every other route still answers 405 for any method but GET and HEAD, and `obs_design_test.go` holds that rule.
- The Host check (loopback, or an IP literal when bound wide) and the content security policy are unchanged. There is still no script. The forms are plain HTML and post to `'self'`, which `form-action 'self'` already allows.

### Authentication

- `hivemill console login`, run by the owner on the factory's machine, prints a one-time link. The link carries a random 32-byte token that is valid for 10 minutes and works once. An unknown, used or expired link gets 403 and the same message.
- Opening the link trades the token for a session: another random 32-byte value, set as an HttpOnly, SameSite=Strict cookie for 12 hours, with Secure when the page is served over https. The cookie is scoped to `/settings` and `/act`, so the read-only pages never receive it and keep working without a login.
- Link tokens and sessions are stored only as SHA-256 hashes, in `state/hivemill/console/sessions.json` (directory 0700, file 0600), under a file lock shared by the CLI and the server. They are never in factory.db: a DB backup, restore or standby copy carries no session.
- A second cookie, `hm_console_form` (HttpOnly, SameSite=Strict, `Path=/`, the same lifetime), carries only the session's form token, so Home can show its inbox forms; the session file keeps the token's hash per session, so a revoked session's forms disappear. It is not the session: every POST still needs the session cookie, which only `/settings` and `/act` receive.
- `hivemill console logout` revokes every session and every unused link. The page's Sign out ends its own session.
- `console` is owner-only: an agent (`FACTORY_AGENT` other than `owner`) is refused.

### Cross-site request forgery

- Every form carries a per-session token, an HMAC of the session value, compared in constant time. A wrong or missing token gets 403.
- Every POST must come from this server's own origin. The Origin header must equal the request's scheme and Host; without an Origin, the Referer must start with it. `Origin: null`, a missing pair, another port or scheme, and `Sec-Fetch-Site` other than `same-origin` are refused. This is also why the dashboard's `Referrer-Policy` changes from `no-referrer` to `same-origin`: under `no-referrer` a browser sends `Origin: null` with a form POST. Nothing is sent to another origin either way.
- The order is origin, then session (401), then token (403), so a forged request learns nothing about the session.

### Audit

- Every write emits `console.change` to the event log with `{by: "owner-ui", what, old, new, ip}`. For a secret-like key, only the name is logged.
- A write goes through the same Go function as `hivemill config KEY VALUE` (`Store.SetCfg`, with its checks: no Fable model, the daily usage and workflow checks, and so on). The console adds its own checks on top and never fewer.
- `/settings/audit` lists the newest console changes, for a signed-in owner (the rows name the address each change came from).

### Guardrails only tighten from the UI

- **Owner-reserved keys are read-only on the page,** with the note "change these in the boss chat". They are the usage halt percentages and their override, guard and deny settings, budgets and money caps, every model and effort key, `alert_cmd`, `backup_target`, and every other secret-like or factory key. The server refuses such a key in a POST with 403 and changes nothing in that form, whatever the page showed.
- **Editable keys are an allowlist:** the capacity, patience and housekeeping groups of the Limits page. A key not on it is refused. Every model and effort key is owner-reserved, as the boss chat's reserved list already says.
- **A guardrail among the editable keys may only move to the safe side.** Retries, resumes, judge and CI rounds, gate blocks and the longest working time may only fall (never to "no limit"). The memory floor may only rise. Loosening a guardrail stays a deliberate act in the boss chat or the CLI, where the owner and the planner's rules see it.
- A form is all or nothing: one refused value saves none of the form. The page shows each error under its field and keeps what was entered.

### Secrets

- The page never renders the value of a secret-like key (the planner's `plannerConfigSecret` list plus keys that name a command, host, path or credential). It shows only "set" or "not set".
- When the console learns to set secrets, they will be write-only: a form can replace a value but never read it back. Their values will live outside factory.db, in the macOS keychain on a Mac and in a 0600 file under the factory's state directory on Linux. The DB will hold only a reference, and the audit event only the name. This PR builds no secret form.

### Theme

- `POST /settings/theme` sets the dashboard's one theme cookie, `obs_theme`, the same one `?theme=` sets (light or dark for a year; auto clears it), and needs no login, only the origin check. It is a view preference, so it is not audited. The shell honours it below `?theme=` and falls back to `prefers-color-scheme`.

### Single sign-on later

The console has one identity today, the owner (`by: "owner-ui"`). The session store is the seam for SSO: an OIDC sign-in would create the same session record with a named user, the audit `by` becomes that user, and the reserved-key list becomes a role. Until then a shared factory relies on the one-time link, which only someone with a shell on the factory's machine can make.

## Consequences

- The owner can change routine knobs from any browser that reaches the page, after one `hivemill console login` per 12 hours per browser.
- Reaching the port is still enough to read, as before, and no longer enough to write. The LAN warning of `obs --listen` still holds for reading.
- One more file under `state/hivemill/` holds hashes only. Deleting it signs everyone out, and a damaged file signs everyone out rather than letting anyone in.
- docs/design/obs-ui.md drops "read-only: only GET and HEAD" for the `/settings` and `/act` prefixes and points here.
- Every new console page must follow the same path: an allowlisted key, the CLI's Go function, a `console.change` event, and a test that the non-console routes still answer 405.

## Alternatives

- **Keep the dashboard read-only and improve the copyable commands.** Rejected: it keeps the enterprise and single-Mac audiences in a terminal for routine changes.
- **A password set in config.** Rejected: it would live in factory.db or a dotfile, be reused across browsers, and need its own reset flow. The one-time link uses the trust the owner already has, a shell on the machine.
- **Basic auth or a long-lived API token in the URL.** Rejected: browsers cache basic auth with no logout, and a token in a URL leaks through history and logs. The link here is single-use and short-lived.
- **Script-based forms (fetch with a custom header) instead of CSRF tokens.** Rejected: the dashboard has no script by design, and its content security policy forbids it.
- **Sessions in factory.db.** Rejected: backups, the standby copy and restore would carry live sessions, and the agents' DB access would reach them.

## Amendment, 2026-12-05: the confirm page for owner-reserved changes

The Agents and Review bot settings pages (`/settings/agents`, `/settings/review`) let a signed-in owner make a few owner-reserved changes, each only through a confirm page that restates old -> new and the effect before anything is saved:

- the model and effort keys (`model`, `risk_model`, `effort`, `planner_model`, `planner_effort`, `boss_model`, `boss_effort`), through `Store.SetCfg` with `CheckModel` (never Fable) and an effort check;
- `t3_auto_merge`, only from on to off (a tightening);
- starting the boss or the planner, through the same `BossStart` and `PlannerStart` as the CLI. Stopping needs no confirm page.

Each is audited as `console.change`. Everything else in "Guardrails only tighten from the UI" stands: the usage halt, budgets, guard and deny settings, secret-like keys, `auto_revert`, and any change that loosens a guardrail (such as turning `t3_auto_merge` on) stay read-only on the page. The Limits page still refuses every reserved key with 403.


## Amendment, 2026-12-06: bounded review timing controls

A signed-in owner can edit the six effective Review timing keys through the existing same-origin, session and CSRF guard. The handler validates every submitted field before saving through Store.SetCfg and auditing each changed key. The allowlist is specific to the timing form; the Limits endpoint continues to reject these keys. Directional edits compare against the current stored value on every POST, including stale forms; an unreadable or nonpositive current guard limit is refused.

| Key | Range | UI direction | Reason |
|---|---|---|---|
| local_ci_timeout_s | 60–86400 seconds | decrease only | Tightens the local gate watchdog. |
| ci_poll_s | 30–3600 seconds | either | Read cadence; the floor prevents aggressive API polling. |
| ci_queue_max_min | 1–1440 minutes | decrease only | A slow queue holds refreshes earlier. |
| merge_train | 1–20 | decrease only | Fewer merges may proceed while main CI is pending. |
| merge_refresh_max | 1–100 | decrease only | Fewer refresh attempts before a clean head merges behind main. |
| stale_pr_min | 1–10080 minutes | either | Changes when stale events are reported, without bypassing a merge gate. |

The legacy gate_wait_s key is read-only and labeled unused by the current runner. CI pending timeout links to its existing Notifications editor. Duplicate owner-reserved rows on Limits link to existing Agents, Machines, Review or Guardrails controls; those destinations retain their own confirmation and tightening rules. No other owner-reserved policy or access changes.


### Amendment 2026-12-06: routine numeric settings

The Limits editor exposes local CI resource reservations, planner queue/timers,
cleanup retention/pressure, daemon/health, standby-check and token-tally timers.
They use the existing authenticated, same-origin, CSRF-checked configuration write
and console audit path. Numeric bounds are shown beside each field and checked
before any writes. Unsupported, malformed or reserved values reject the form.

| Setting | UI range | Direction |
|---|---|---|
| local_ci_job_cpus | 1–256 | increase only |
| local_ci_job_mem_gb | 1–1024 GB | increase only |
| local_ci_jobs_max | 1–64 | decrease only |
| planner_queue_min | 0–100 | either; 0 disables the queue target |
| planner_min_gap_s | 60–86400 s | increase only; stored 0 means no delay |
| planner_ack_s | 60–86400 s | either |
| planner_level_quiet_s | 60–604800 s | increase only; stored 0 disables the throttle |
| planner_busy_max_s | 60–86400 s | decrease only; stored 0 is unlimited |
| clean_attic_after_d | 1–3650 d, off | increase only; off retains indefinitely |
| clean_tmp_pressure_pct | 1–100%, 0/off | increase only; 0/off disables deletion |
| pass_interval_s | 10–600 s | either |
| health_max_age_s | 30–86400 s | decrease only |
| standby_check_days | 1–30 d | decrease only; stored 0 disables checks |
| goal_token_tally_s | 60–86400 s, 0 | either; 0 disables local scans |
| spec_defect_grace | 1–720 h, 0, off | either direction; 0/off restores the normal 30-minute failed-PR grace |
| worktree_keep_h | 1–87600 h | increase only |
| transcript_keep_d | 1–3650 d | increase only |
| backup_keep | 1–1000 | increase only |
| disk_trim_pct | 1–100% | increase only |
| go_cache_max_gb | 1–1024 GB, 0/off | increase only; 0/off disables trimming |
| clean_every_min | 1–1440 min, 0/off | either; 0/off disables the schedule |

Resource reservations increase, concurrency caps decrease, and retention/cleanup
thresholds increase. Existing retention controls follow the same policy. Disabled
upper bounds compare as unlimited, so an unlimited watchdog can be enabled but
an active watchdog cannot be disabled. Disabled throttles compare as no delay.
Directional edits with an unreadable current value fail closed. The planner's
legacy `planner_wake_gap_s` value is displayed, audited and compared until the new
key is explicitly stored; a stale form cannot overwrite a stricter current value.

`goal_token_tally_s` is the sole exact-name exception to the token-name rule: it
is a bounded numeric scan interval, never a credential. Other token/secret keys
remain hidden/reserved. Workflow mode, delegation count, goal mode and turn limit
remain read-only with reasons. The morning digest explains that its schedule
belongs to the installed system timer. No runner defaults, live values, credential
handling, money/usage policy or MCP allowlist model change.

### Amendment 2026-12-06: usage tightening, reports group and tighter existing editors

Guardrails adds three owner-reserved usage-hold keys. Each change may only tighten and goes through the existing confirm
step, then Store.SetCfg and console.change; a loosening POST is refused with 403. The Limits endpoint still refuses
these keys.

| Setting | UI range | Direction |
|---|---|---|
| max_day_pct | 1–100 points | set when off, or decrease; clearing or raising stays in the boss chat |
| usage_max_age_s | 300–3600 s | decrease only; the reading refreshes only while an interactive session renders its status line |
| usage_require_5h | on | off to on only |

Limits adds a Display and reports group. waste_alert_usd is an exact numeric-key exception to the reserved words,
like goal_token_tally_s; no other usd or token key is opened (waste_window_usd and usd_per_pct stay read-only).

| Setting | UI range | Direction |
|---|---|---|
| obs_label | one line, at most 40 characters, or empty | either |
| obs_banner_polling_pct, obs_banner_rounds_pct, obs_banner_stage_pct | 1–100% | either |
| waste_every_min | 1–1440 min, 0 | either; 0 turns the report off |
| waste_window_h, waste_held_h | 1–168 h | either |
| waste_alert_usd | $1–1000 | decrease only |
| waste_alert_pct | 1–100% | decrease only |
| herdr_spaces | on, off | either |

Existing editors now only tighten where a raise adds cost or silences alerts:

| Setting | UI range | Direction |
|---|---|---|
| max_concurrent, max_waiting (Limits, Machines) | whole numbers above 0 | decrease only; raising adds cost |
| alert_every_s, blocker_alert_s, ci_timeout_s | 60–86400 s | decrease only |
| ask_alert_h, idle_alert_h | 1–24 h | decrease only |
| idle_alert_min | 1–1440 min | decrease only; 0 (use the hours) compares as the hours and is set in the boss chat |

frozen_repos, required_checks and public_text_repos stay read-only: opening them as add-only needs the owner's decision.

### Amendment 2026-12-07: the remaining runner keys, and settings search

Every config key the runner reads is now shown on a settings page. The keys below were not on any console page. Each now has a class. Each Owner only row also gets a line saying what the key does and why the page does not change it.

| Setting | Class | UI range | Why |
|---|---|---|---|
| obs_stuck_dispatched_min, obs_stuck_gate_min, obs_stuck_ci_min, obs_stuck_judge_min, obs_stuck_merge_min | editable, either way | 1–10080 min | Display only: when the board and the lists call a stage stuck. No runner acts on them. |
| obs_machine_labels | editable, either way | name=Label pairs, at most 64 and 2000 characters, or empty | Display names only. Each name must be a valid machine name and appear once. Each label gets the machine label's one-line, 40-character check. |
| judge_ci_gate | owner only | | Merge gate: `none` merges without the PR checks. It is a factory-table flag with no `hivemill config` setter, so there is no CLI function for the console to reuse. |
| red_main_freeze | owner only | | Merge gate. Turning it on would tighten, but it has no `hivemill config` setter. |
| stale_policy | owner only | | Merge rule. `strict` tightens but restarts CI on each merge, which adds cost. It has no `hivemill config` setter. |
| upstream_goal | owner only, value hidden | | Routes work into another factory. |
| machine_name | owner only | | The machine's identity in events and machine matching. Renaming it re-keys the runner. |
| boss_quote_ttl_s | owner only | | How long an owner quote stays valid for an owner-only approval. |
| obs_port, obs_hub_url, obs_peers, otel_endpoint | owner only, addresses hidden | | Each holds a port, an address, a list of peers or an endpoint. obs_peers joins the secret-like keys by its exact name. |

The three factory-table flags show their effective value: unset reads as `pr`, `0` and `behind_ok`. Opening their tightening direction (`pr`, `1`, `strict`) first needs a checked `hivemill config` setter, then the owner's decision.

`GET /settings/search?q=` searches every settings page's key names, labels and descriptions. The form is a plain GET form in the settings header. The index is built from the definitions the pages render: the Limits groups, Owner only, the Agents, Review bot, Machines, Guardrails and Notifications rows, and each page's sections. Each result links to its page and anchor. Results never show a value, and the query is capped at 100 characters. The route is read-only: a POST to it, even signed in with the form token, is answered 405 and changes nothing. The Models tab, which holds no form, has no search form.

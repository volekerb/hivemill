# Token discipline: what agents cost, and how to keep it down

Even a status-only turn incurs input and cache costs. Large contexts, unproductive turns and repeated session starts can dominate model-priced estimates; output tokens and the actual cache behavior also matter.

This page gives the measurements, the limits Hivemill sets, and the rules agents follow. The `hm-spend` command measures it all on any machine that runs Claude Code. Two skills apply it outside a factory: [`token-spend-audit`](../plugins/kit-spend/skills/token-spend-audit/SKILL.md) and [`agent-context-limits`](../plugins/kit-spend/skills/agent-context-limits/SKILL.md).

## What one day showed

Measured on 2026-11-17 on two machines: a factory box and a Mac running a 21-agent app team. Costs are model-priced API estimates, not invoices or a conversion to subscription quota.

| Driver | Factory box | App team on the Mac |
|---|---|---|
| Spend in one day | $566 | about $700-800 |
| Average context per request | 90k | 356k; some sessions 650k-1.7M |
| Turns that wrote under 300 tokens (acks, status checks, waits) | 51% | 35% |
| Cache writes (start-up context of each new session) | 40% of cost, 607 sessions | 31% of cost |
| Model mix | Opus for judges, reviewers and pms | three agents on Fable, at twice the Opus price |
| Tool output read into the context, median per session | 10k | 154k (build logs, test runs, simulator) |

These estimates do not establish how much subscription quota was consumed. Merge volume alone also does not measure productivity or the value of the work.

## The limits

The native role templates set these context and output limits (`env` in `roles/hivemill/*.json.in`); check the installed settings when diagnosing a running session:

| Setting | Value | Effect |
|---|---|---|
| `CLAUDE_CODE_DISABLE_1M_CONTEXT` | `1` | a 200k context window instead of 1M |
| `CLAUDE_AUTOCOMPACT_PCT_OVERRIDE` | `60` | the conversation is summarized at about 120k |
| `BASH_MAX_OUTPUT_LENGTH` | `20000` | command output kept in the context is cut at 20,000 characters |
| `CLAUDE_CODE_FILE_READ_MAX_OUTPUT_TOKENS` | `15000` | one file read returns at most 15k tokens; read a range for more |
| `MAX_MCP_OUTPUT_TOKENS` | `8000` | an MCP tool result is cut at 8k tokens |
| `CLAUDE_CODE_DISABLE_ADVISOR_TOOL` | `1` | no advisor calls: each one sends the whole transcript to a larger model |

The native boss template also disables the 1M window, compacts at 60%, and uses the 20000/15000/8000 output limits above. It also disables the advisor tool. Cache settings are described separately below.

The legacy `roles/settings/<role>.json.in` files and the standalone spend-kit presets are separate from the native templates. Outside a factory, `hm-spend limits --apply` writes the worker values into `~/.claude/settings.json` and the boss values into a separate file. The boss then starts with `claude --settings <that file>`, which outranks the user file. A setting applies when a session starts; a running agent keeps its old window until it restarts.

### Prompt cache lifetime

Claude Code 2.1.331 has two settings for how long a prompt cache entry lives. Each is `"5m"` or `"1h"`:

- `promptCacheTtl`: the main conversation.
- `subagentPromptCacheTtl`: subagents and helpers.

A cache write costs more than plain input: 1.25x the input price for a 5-minute entry, 2x for a 1-hour entry. Reads cost the same for both. A short session that uses its cache for minutes pays the 2x write price for nothing.

The native templates (`roles/hivemill/*.json.in`) set both JSON fields to `5m`, but also export `CLAUDE_CODE_PROMPT_CACHE_TTL=1h`. Those declarations alone do not prove which setting a particular Claude Code version uses; verify actual cache writes in its transcripts before claiming the shorter TTL is effective. Keep `1h` for a long-lived session that idles more than 5 minutes between turns: there a 5-minute entry expires before the next turn and is written again each time. With `5m` the session pays 1.25x for the first write and 1.25x for each rewrite, 1.25 * (gaps + 1) in total, against 2x once for `1h`. One gap already gives 2.5x, so `1h` wins once a session has even one idle gap longer than 5 minutes within the hour.

## The rules

They are in `roles/_common.md` for factory agents. For any other team, put them where every agent reads them (its `CLAUDE.md` or role prompts).

1. **Wait with one blocking command, not repeated turns.** `gh pr checks N --watch --interval 60`, `hc wait <t> --timeout 1800`, or `until <check>; do sleep 60; done` with a timeout. A command that runs for 20 minutes is one request. Twenty "still waiting?" turns are twenty full context reads.
2. **Logs go to a file.** Show only the exit code and the failing lines, for example: `xcodebuild … > /tmp/build.log 2>&1; echo exit=$?; grep -E "error:|\*\* (BUILD|TEST)" /tmp/build.log | tail -30`. The same applies to test runners, simulators and installers.
3. **Ask for named fields.** Use `gh pr view N --json state,mergeable -q …`, not the whole JSON. Do not paste images or base64 into the conversation unless they are the point of the work.
4. **No acks.** Agents message each other at milestones (PR ready, blocked, done), never "got it" or "still working". To see what an agent is doing, read its screen (`hc read`, which costs no tokens). Do not ask it.
5. **Short sessions for workers.** A worker ends its session when its PR is ready, or when it passes about 200k. It writes a handoff file of about 10 lines, and the next session starts from that file. An agent with nothing to do ends its session; it does not wait idle to be pinged.
6. **Models.** Opus for judgement (the boss, a lead, a high-risk review), Sonnet for building, testing and routine review. Never use Fable for agent work. Change a model by restarting the agent, never with `/model` mid-session: the cache is per model, so the switch rewrites the whole context.
7. **Fewer, longer-lived spawns for small steps.** A rebase without conflicts, a CI wait or a status poll is a script or a tick job, not a new agent. Each new agent pays its start-up context (40-60k tokens) as a cache write before it does anything.

## Measuring

`hm-spend report` reads `~/.claude/projects/**/*.jsonl` for the last 24 hours (`--hours N`). It prints:
- the cost by model;
- the top sessions, with each one's average, peak and start-up context and its share of tiny turns;
- findings with a fix: `fable`, `big-context`, `chatter`, `cache-writes`, `unpriced`;
- a `By role:` table (role, sessions, requests, $, spawn $, polling $, work $, median start-up context).

The role comes from the session's first user message, the factory kickoff "You are `<agent>`, the factory <role>.", matched against the known roles (boss, director, lead, pm, coder, qa, reviewer, judge, cleaner, staff-engineer, researcher, scout, retro, evaluator, task, task-judge); no match gives `other`. A subagent transcript (`<session>/subagents/agent-*.jsonl`) takes its parent session's role, or `other` when the parent is not in the scan.

Every request falls in exactly one cost bucket, and the three add up to the total:
- **spawn**: the cache-write cost of a session's first request, its start-up context;
- **polling**: every later request that wrote fewer than 300 output tokens (the same threshold as the `chatter` finding), at full cost;
- **work**: everything else.

`--merged-prs N` (integer, 0 or more) adds the dollars per merged PR, the total divided by N, and the same per role. Without it, or with 0, the text prints `merged PRs: not given` and no per-PR figure. The command reads no factory DB, so the caller passes N. In `--json` the fields are `by_role` (same fields as the table), `total.spawn_usd`, `total.polling_usd`, `total.work_usd`, `merged_prs` and `per_merged_pr_usd`.

`--json` gives the same data to a script. `--check` exits 3 when a high finding exists, so a scheduled job can alert on it.

Prices come from `go/internal/tokens/prices.go`. The old `web/prices.py` implementation is retired. Pricing estimates depend on that table and the available transcripts; missing usage is not zero spend.

Building it until the kit release ships it (ADR 0007): `cd go && go build -o ~/.local/share/hivemill/bin/hm-spend ./cmd/hm-spend` with Go 1.27, or cross-build with `GOOS=darwin GOARCH=arm64`. The command reads only transcripts and settings files: no factory DB, no network.

### Which tool calls the polling comes from

`hivemill spend polling [--since D] [--top N] [--json]` takes the sessions of the runs that ended in the window (default 24h) and labels every polling request with the first tool call of its response: the tool name, and for Bash the program (`Bash gh`, `Bash git`), or `(no tool)` for a text-only answer. Sessions are those of the whole task, also from earlier runs of it. It prints count, $, share and the 3 most expensive sessions per label (`--top` rows, default 10, 0 = all). The obs Spend page has the same table; it reads transcripts of this machine only.

These are model-priced estimates, not actual billing. A short response is not evidence that the work was wasteful; the first tool label describes the response rather than proving what caused its cost. Requests with unknown prices are counted explicitly and excluded from dollars. Corrupt or unreadable local transcripts produce an error instead of a partial-success report.

The page keeps at most 16 filter results, scans one at a time without a queue, and refreshes after five minutes. Each scan has a five-minute cooperative deadline checked between reads, and each transcript line is bounded while reading. A page waits at most five seconds, then labels any previous result as an earlier read. A blocked filesystem read can outlast the cooperative deadline.

For the `gh` part the runner writes `.hivemill/status.json` in the worktree when it blocks a stop or sends a session back: PR URL and state, head, mergeable, CI verdict, failed checks and gate problems. The message names the file, so one read replaces asking `gh` again. It is a snapshot of that moment, not a live feed. The writer reuses the gate's PR observation (including a failed read) and replaces the file atomically within the clone metadata directory.

## Native cached goal totals

`hivemill config goal_token_tally_s 600` enables a local-transcript scan at most
once per interval during runner passes; the default `0` disables scanning.
`hivemill goal tokens G-001` reads the last successful SQLite snapshot without
opening transcripts. The timestamp is part of the output: a cached value is not
necessarily current. A new goal or an uncomputed snapshot says `no tally yet`.

The advisory tally is input + output + 5-minute and 1-hour cache writes. Cache
reads are shown separately and excluded. Dollar figures are **model-priced
estimates**, not actual billed spend; unpriced requests are reported separately.
Native session-to-task ownership takes precedence over historical agent rows.
Unambiguous historical session/goal links remain usable; conflicting links and
unknown sessions are unattributed. Cursor goals retain their agent-hours notice.

The scan includes locally available parent, subagent, and workflow transcripts.
It does not prove that remote transcripts have synchronized. Missing registered
native sessions, unreadable files, malformed records, cancellation, or ownership
changes prevent replacement of the previous snapshot. Historical agents without
local transcripts are outside this available-log scope. Scans check a two-minute
context deadline between file reads and transcript lines; this is not an OS-level
interrupt for a blocked filesystem read. Failed attempts also consume the interval,
and failure events are emitted at most hourly. Tallying is advisory and does not
stop dispatch. `hivemill goal edit G-001 --token-limit 1000000` sets an advisory limit (owner,
boss, or director only; `0` clears it). After tallying, runner passes warn through
the owner alert feed and configured notification channel when cached usage reaches
80%. Cache reads do not count toward this threshold. Each goal/limit pair is
warned once; a different limit enables a new warning. Cursor and completed goals
are excluded. Delivery errors leave the warning retryable and emit at most one
failure event per hour. A crash after delivery but before recording success may
repeat a notification. Messages include the cache timestamp, never the goal title.
Warnings also read an existing snapshot when scanning is disabled; disabling the
limit suppresses them. Existing native USD caps still govern dispatch and run
budgets; this advisory setting does not recreate the legacy coder/pm spawn gate.

The 19 tests formerly in `tests/test_goal_tokens.py` are replaced by native goal
limit, tally, warning, and CLI tests. Coverage retains the tally definition,
unattributed usage, default-off behavior, cached reads, complete large-file reads,
failure retention and throttling, attempt clock, missing/unknown/Cursor goals,
limit authorization, threshold/deduplication, fixed warning text, and delivery
retry. The old lead/director recipient topology, Python flag registry, and
`web.tokens` rollup implementation assertions retire with that pipeline; native
owner delivery and native config/counter assertions replace them.

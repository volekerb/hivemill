# Backlog audit, part 1: open G-005 tasks (2026-12-08)

Verdicts for the 40 tasks of G-005 that were still open after v0.6.0. This file changes no task: the planner cancels or keeps them after it merges.

## How to read it

- **KEEP**: the gap is still on main. The next step is the smallest useful change.
- **OBSOLETE**: the targeted code is gone, or the goal changed.
- **DONE-ELSEWHERE**: the behaviour is already on main.
- **OWNER**: needs a product decision.

File and line references are to main at `229b21256`. "Probe: allowed" or "probe: refused" is the answer of the Go guard's `Check` function for a form the task describes, run on that commit. The probe only asked for a decision; it ran no probed command.

A KEEP gap must be reachable from a session that hivemill starts: task sessions run the guard as `coder`, the judge as `reviewer` (`docs/worker-guard.md:5`), and the boss chat runs `hivemill boss guard`. The guard is a tripwire against accidents, not a sandbox (`docs/worker-guard.md:7`), and no sandbox stands behind it (`SECURITY.md:32`).

This file does not spell out the command forms that still pass (`SECURITY.md:9`). They are in the task records (`hivemill task show`).

The Python guard and its tests were retired by `fb501e0b9` (#1220), and the Python factory by `96c2bd48e`. A task written against Python code is judged here by what the Go code does today.

## Verdicts

| ID | Title | Status | Verdict | Evidence | Next step |
|---|---|---|---|---|---|
| T-0136 | Quoted heredocs and quoted arguments are data only if nothing can execute them | todo | DONE-ELSEWHERE | `5cc589627` (#728) and the Go guard (`fb501e0b9`, #1220). Probe: allowed for quoted heredocs and quoted messages that name blocked words. | Cancel |
| T-0139 | Boss hardening: service and process control | todo | KEEP | `go/internal/hm/boss.go:627-680` (the live boss hook) has no rule for this, and role sessions run in auto permission mode (`go/internal/hm/session.go:92`). | Add the service-verb and pattern-kill rules to the boss hook |
| T-0143 | Boss hardening: git options that execute or write | todo | KEEP | `roles/hivemill/boss.json.in:60` and `:62` allow `git log` and `git diff`; `go/internal/hm/boss.go:627-680` does not check their options. The planner hook does (`go/internal/hm/plannerhook.go:319`). | Reuse the planner hook check in the boss hook |
| T-0204 | Allow `factory res` for workers and kill of an own background pid | blocked | OBSOLETE | The goal changed: task sessions now have a closed list of `hivemill` commands (`go/internal/guard/hivemilltask.go:14-30`). Killing an own background job is already allowed. | Cancel |
| T-0206 | Git transport and diff options built by shell expansion | in_review | DONE-ELSEWHERE | PR #790 is closed. Shipped by PR #1364 (merged, `7fe856b1d`). | Close |
| T-0317 | PM audit: goal-scoped task list and lesson list | todo | DONE-ELSEWHERE | `5cc589627` (#728). Probe: `hivemill task list --goal` and `hivemill lesson list` allowed for the pm; the broad-read block (`go/internal/guard/factory.go:358`) covers only the retired `factory` name. | Cancel |
| T-0336 | Non-coder roles may not create commits or move refs | in_review | DONE-ELSEWHERE | PR #716 is closed. Shipped by PR #1365 (merged, `cd8bd3aa1`), see `go/internal/guard/refmove.go:7-50`. A follow-up question is under T-1036. | Close |
| T-0337 | Known gaps of the persistence text guard | todo | KEEP | `go/internal/guard/frontend.go:64`. Probe: allowed for some startup-file writes under coder and reviewer. | Complete the file list and check download targets |
| T-0921 | No-push roles: scratch repos and remote archive paths | blocked | OWNER | The remote archive form is refused now. Git on a scratch repo is still allowed to no-push roles. | Question: should no-push roles lose git on scratch repos, which also blocks fixture work? |
| T-0953 | Interpreter and archive-tool option forms | blocked | KEEP | `go/internal/guard/archive.go:259`. Probe: allowed for reviewer for one item; other items are refused or were not probed. | Extend that refusal to the sibling tools; re-check the unprobed items |
| T-0994 | Method detection for `gh api` in inline code | blocked | KEEP | `go/internal/guard/nopush_inline.go:151` and `:245`. Probe: allowed for reviewer. | Tie the method to the same `gh api` call |
| T-0997 | `uv` wrapper handling after an unknown option | blocked | KEEP | `go/internal/guard/uvcheck.go:12`. Probe: allowed for reviewer. | Scan nested shells after an unknown `uv run` option |
| T-1015 | Coder push pin: indirectly defined aliases | blocked | KEEP | `go/internal/guard/git.go:1431`. Probe: allowed for coder. | Refuse aliases whose body the guard cannot see |
| T-1019 | `uv` split only at the `run` subcommand (false positive) | blocked | KEEP | `go/internal/guard/uvcheck.go:12`. Probe: coder and reviewer are still refused a harmless `uv add` form. | Split only when `run` is the uv subcommand |
| T-1022 | Pytest full-suite rule: loose and over-strict forms | blocked | OWNER | `go/internal/guard/commands.go:538`. Probe: two loose forms allowed, `--version` and `--help` refused. | Question: keep and fix this rule for other Python projects, or retire it? |
| T-1032 | Block `factory up/spawn/tick/serve` on a scratch home | blocked | OBSOLETE | The Python commands were removed (`96c2bd48e`), and `hivemill` has no `up`, `spawn`, `tick` or `serve`. | Cancel |
| T-1036 | One git global-option parser, unknown option fails closed | blocked | OWNER | `go/internal/guard/refmove.go:17-29`. Probe: coder and reviewer refuse the form. It affects the judge and cleaner guard roles, which no hivemill session settings call. | Question: retire the judge and cleaner guard roles, or keep hardening them (also decides T-1210, T-1211, T-1212)? |
| T-1041 | Module-launcher extraction for no-push roles | blocked | KEEP | `go/internal/guard/archive.go:81`. Probe: allowed for reviewer. | Treat the launcher form like the direct module form |
| T-1045 | Scratch-folder execution for no-push roles | blocked | OWNER | Probe: a no-push role may run a script it wrote in the scratch folder. One item targeted the removed `bin/factory`. | Question: should the guard bar no-push roles from running their own scripts, or is that beyond a tripwire's job? |
| T-1046 | `guard_diff` runs `allow_loosen` commands under every role | blocked | OBSOLETE | `ci/guard_diff.py` was removed by `fb501e0b9` (#1220). | Cancel |
| T-1047 | Public-text scan can outlast the hook timeout | blocked | DONE-ELSEWHERE | `0c8128a00` (#342): guard hooks use `onFailure: block`, so a timeout refuses the call (`roles/hivemill/task.json.in:180-182`). | Cancel |
| T-1049 | Coder push pin: alias values the guard cannot read | blocked | KEEP | `go/internal/guard/git.go:1431`. Probe: allowed for coder; the plain form is refused. | Refuse alias values that are not literal |
| T-1052 | Stdin code under `uv run` is not scanned | blocked | KEEP | `go/internal/guard/uvcheck.go:26`. Probe: allowed for reviewer. | Pass stdin through to the existing scan |
| T-1072 | Open stdin scan forms | blocked | KEEP | `go/internal/guard/nopush_stdin.go:19-27`. Probe: allowed for reviewer. | Attach stdin to the enclosing group; refuse what cannot be attached |
| T-1074 | `xargs git config` alias push for judge and cleaner | blocked | DONE-ELSEWHERE | `e573b281b` (#432) and `dbdeb2fe1` (#498); refusal at `go/internal/guard/gitconfig.go:224`. Probe: refused for judge, cleaner and coder. | Cancel |
| T-1081 | `git config -zf <file>` misses the file check | blocked | DONE-ELSEWHERE | `e573b281b` (#432) and `dbdeb2fe1` (#498). Probe: refused for coder, judge and cleaner. | Cancel |
| T-1133 | Git config values in shell pattern form | blocked | KEEP | `go/internal/guard/git.go:655`. Probe: allowed for coder; reviewer refuses it. | Count any non-literal value as a write |
| T-1138 | Coder push pin: history-rewrite filters | blocked | KEEP | `go/internal/guard/git.go:963`. Probe: allowed for coder. | Check filter strings like other exec strings |
| T-1143 | Coder push pin: diff tool option parsing | blocked | KEEP | `go/internal/guard/git.go:1012-1013`. Probe: allowed for coder. | Fix which short options take a value |
| T-1161 | `gh` global flags under frozen repos | blocked | KEEP | `go/internal/guard/ptrule.go:808`. Probe: allowed for coder; the common forms are refused. Two other items of the task were not checked. | Skip global flags before reading the repo and verb |
| T-1163 | Private-terms file read forms | blocked | OWNER | One form of the task is refused now; probe: another is still allowed. | Question: accept computed file paths as outside the text guard? |
| T-1210 | Live-checkout push: remote given by option | blocked | OWNER | `go/internal/guard/live_remote.go:319-328`. Probe: coder and reviewer refuse it; only the judge guard role allows it. | Question: see T-1036 |
| T-1211 | Live-checkout push: remote URL from a configuration option | blocked | OWNER | `go/internal/guard/live_remote.go:263-272`. Probe: coder and reviewer refuse it; judge and cleaner allow it. | Question: see T-1036 |
| T-1212 | Live-checkout push: plumbing transport command | blocked | OWNER | `go/internal/guard/live_remote.go:293`. Probe: coder and reviewer refuse it; judge and cleaner allow it. | Question: see T-1036 |
| T-1553 | Tick auto-cleanup of finished and idle agents | blocked | OBSOLETE | The tick in `bin/factory_cli.py` was removed (`96c2bd48e`). The native runner watches idle task sessions and reaps ended runs (`go/internal/hm/run.go:1329`, `reap.go`). | Cancel |
| T-1659 | Drop dead `Write()` and `NotebookEdit()` deny rules | blocked | DONE-ELSEWHERE | PR #772 is closed. No such rule is left in the settings sources on main (`d33bf55e1`, #1125). | Cancel |
| T-1819 | Allowlist the public contact address | blocked | DONE-ELSEWHERE | PR #848 is closed. Shipped by PR #1369 (merged, `8b01316d6`). | Cancel |
| T-2121 | Ship PR #716 | todo | DONE-ELSEWHERE | PR #1365 (merged, `cd8bd3aa1`). | Close |
| T-2122 | Ship PR #790 | todo | DONE-ELSEWHERE | PR #1364 (merged, `7fe856b1d`). | Close |
| T-2127 | Ship PR #848 | todo | DONE-ELSEWHERE | PR #1369 (merged, `8b01316d6`). | Close |

## Summary

| Verdict | Count |
|---|---|
| KEEP | 16 |
| OBSOLETE | 4 |
| DONE-ELSEWHERE | 12 |
| OWNER | 8 |
| Total | 40 |

KEEP ids in the order they should run. Tasks on one line share code and can ship as one change.

1. T-1015, T-1049
2. T-1138, T-1143
3. T-0997, T-1052, T-1019
4. T-1072, T-0994
5. T-1041, T-0953
6. T-1133, T-0337
7. T-1161
8. T-0143, T-0139

The order puts the coder push rules first, then the judge's no-push rules, then the narrower forms and boss hardening. T-1019 is a false positive that runs with the other `uv` work.

# Backlog audit, part 1: open G-005 tasks (2026-12-08)

Verdicts for the 40 tasks of G-005 that were still open after v0.6.0. This file changes no task: the planner cancels or keeps them after it merges.

## How to read it

- **KEEP**: the gap is still on main. The next step is the smallest useful change.
- **OBSOLETE**: the targeted code is gone, or the goal changed.
- **DONE-ELSEWHERE**: the behaviour is already on main.
- **OWNER**: needs a product decision.

File and line references are to main at `229b21256`. "Probe: allowed" or "probe: refused" is the answer of the Go guard's `Check` function for the form the task describes, run on that commit. The probe only asked for a decision; it ran no probed command.

The guard is a tripwire against accidents, not a sandbox (`docs/worker-guard.md:7`). A KEEP row says the tripwire misses a form, not that the form gets past the sandbox or token limits.

The Python guard and its tests were retired by `fb501e0b9` (#1220), and the Python factory by `96c2bd48e`. A task written against Python code is judged here by what the Go code does today.

## Verdicts

| ID | Title | Status | Verdict | Evidence | Next step |
|---|---|---|---|---|---|
| T-0136 | Quoted heredocs and quoted arguments are data only if nothing can execute them | todo | DONE-ELSEWHERE | `5cc589627` (#728) and the Go guard (`fb501e0b9`, #1220). Probe: allowed for quoted heredocs and quoted messages that name blocked words. | Cancel |
| T-0139 | HQ tightening: systemctl verb allowlist, pattern-kill rule in `--hq` | todo | KEEP | `go/internal/guard/commands.go:942` and `:1504`. Probe in HQ mode: allowed for `systemctl --user exit`, `freeze`, `clean`, `pkill -f`, `killall`, `kill -1`. | Allowlist systemctl verbs and apply the pattern-kill rule in HQ mode |
| T-0143 | HQ read-only allow rules and refusal of git options that execute or write | todo | KEEP | `roles/settings/boss.json.in:61-63` allows `git log` and `git diff`. Probe in HQ mode: allowed for `--output=`, `--ext-diff`, `-c core.pager=`. | Add one HQ hook rule that refuses those git option forms |
| T-0204 | Allow `factory res` for workers and kill of an own background pid | blocked | OBSOLETE | The goal changed: task sessions now have a closed command list (`go/internal/guard/hivemilltask.go:14-30`). `kill $!` is already allowed. | Cancel |
| T-0206 | Git transport and diff options built by shell expansion | in_review | DONE-ELSEWHERE | PR #790 is closed. Shipped by PR #1364 (merged, `7fe856b1d`). | Close |
| T-0317 | PM audit: goal-scoped task list and lesson list | todo | DONE-ELSEWHERE | `5cc589627` (#728). Probe: `hivemill task list --goal` and `hivemill lesson list` allowed for the pm; the broad-read block (`go/internal/guard/factory.go:358`) covers only the retired `factory` name. | Cancel |
| T-0336 | Non-coder roles may not create commits or move refs | in_review | DONE-ELSEWHERE | PR #716 is closed. Shipped by PR #1365 (merged, `cd8bd3aa1`), see `go/internal/guard/refmove.go:7-50`. The option-parsing gap in it is T-1036. | Close |
| T-0337 | Known gaps of the persistence text guard | todo | KEEP | `go/internal/guard/frontend.go:64` lists no `.bash_login`, `.zlogin` or `.zlogout`. Probe: those redirects, `curl -o` and `wget -O` onto a shell startup file are allowed. | Add the three names; check download output targets |
| T-0921 | No-push roles and git on a scratch repo; `tar host:path` | blocked | OWNER | The `tar host:path` form is refused now. Git on a scratch repo is still allowed to no-push roles. | Question: should no-push roles lose git on scratch repos, which also blocks fixture work? |
| T-0953 | Interpreter options before stdin code, `gcc-ar`/`llvm-ar @file`, script before extraction | blocked | KEEP | `go/internal/guard/archive.go:259` covers only `ar`. Probe: `gcc-ar @file` and `llvm-ar @file` allowed; the stdin-option and script-before-extraction forms are refused. Inline `-e` and `pypy3 -c` items were not probed. | Apply the `ar @file` refusal to both names; re-check the unprobed items |
| T-0994 | Later GET text exempts a `gh api` body write in inline code | blocked | KEEP | `go/internal/guard/nopush_inline.go:151` and `:245`. Probe: a body write followed by `-X GET` text is allowed for qa. | Tie the method to the same `gh api` call |
| T-0997 | `uv run <unknown option> sh -c` with a push inside | blocked | KEEP | `go/internal/guard/uvcheck.go:12`. Probe: allowed; without the shell wrapper it is refused. | Scan shell wrappers after an unknown `uv run` option |
| T-1015 | Coder push pin: alias fed on stdin and environment-defined aliases | blocked | KEEP | `go/internal/guard/git.go:1431`. Probe: both forms allowed for coder. | Refuse shell aliases fed on stdin and `GIT_CONFIG_*` aliases |
| T-1019 | `uv` split only at the `run` subcommand (false positive) | blocked | KEEP | `go/internal/guard/uvcheck.go:12`. Probe: `uv add run <word>` is still read as running `<word>`. | Split only when `run` is the uv subcommand |
| T-1022 | Pytest full-suite rule: `.py` next to a directory, `-k ''`, `--help` | blocked | OWNER | `go/internal/guard/commands.go:538`. Probe: the two loose forms allowed, `--version` and `--help` refused. | Question: keep and fix this rule for other Python projects, or retire it? |
| T-1032 | Block `factory up/spawn/tick/serve` on a scratch home | blocked | OBSOLETE | The Python commands were removed (`96c2bd48e`), and `hivemill` has no `up`, `spawn`, `tick` or `serve`. | Cancel |
| T-1036 | One git global-option parser, unknown option fails closed | blocked | KEEP | `go/internal/guard/refmove.go:17-29` reads the value of an unlisted option as the subcommand. Probe: with `--attr-source` first, judge and cleaner skip the ref-move and branch-delete rules, and the cleaner the push rule. Coder and qa refuse the option. | One shared option parser; judge and cleaner fail closed on unknown options |
| T-1041 | `python3 -m runpy zipfile` extraction for no-push roles | blocked | KEEP | `go/internal/guard/archive.go:81`. Probe: allowed; `-m zipfile` is refused. | Treat `-m runpy <module>` as `-m <module>` |
| T-1045 | Scratch symlink child, scratch script, `PYTHONUSERBASE` | blocked | OWNER | Probe: a no-push role may run a script it wrote in the scratch folder, also with `PYTHONUSERBASE`. The third item targeted the removed `bin/factory`. | Question: should the guard bar no-push roles from running their own scripts, or is that the sandbox's job? |
| T-1046 | `guard_diff` runs `allow_loosen` commands under every role | blocked | OBSOLETE | `ci/guard_diff.py` was removed by `fb501e0b9` (#1220). | Cancel |
| T-1047 | Public-text scan can outlast the hook timeout | blocked | DONE-ELSEWHERE | `0c8128a00` (#342): guard hooks use `onFailure: block`, so a timeout refuses the call (`roles/settings/coder.json.in:161-162`). | Cancel |
| T-1049 | Coder push pin: alias values with newline, ANSI-C quoting, variables | blocked | KEEP | `go/internal/guard/git.go:1431`. Probe: all three allowed for coder; a plain push alias is refused. | Refuse alias values the guard cannot read literally |
| T-1052 | `uv run python3` stdin code is not scanned | blocked | KEEP | `go/internal/guard/uvcheck.go:26`. Probe: the `python3 -` heredoc form under `uv run` is allowed; without `uv run`, a here-string and a pipe are refused. | Pass the heredoc through to the stdin scan |
| T-1072 | Open stdin scan forms | blocked | KEEP | `go/internal/guard/nopush_stdin.go:19-27`. Probe: process substitution, brace heredoc, loop heredoc, arithmetic shift and piped subshell all allowed. | Attach stdin to the enclosing group; refuse what cannot be attached |
| T-1074 | `xargs git config` alias push for judge and cleaner | blocked | DONE-ELSEWHERE | `e573b281b` (#432) and `dbdeb2fe1` (#498); refusal at `go/internal/guard/gitconfig.go:224`. Probe: refused for judge, cleaner and coder. | Cancel |
| T-1081 | `git config -zf <file>` misses the file check | blocked | DONE-ELSEWHERE | `e573b281b` (#432) and `dbdeb2fe1` (#498). Probe: refused for coder, judge and cleaner. | Cancel |
| T-1133 | Git config key followed by a zsh value form | blocked | KEEP | `go/internal/guard/git.go:655`. Probe: the glob, numeric-range and process-substitution value forms are allowed; a literal value is refused. | Count any zsh value form as a write |
| T-1138 | Coder push pin: `git filter-branch` filters | blocked | KEEP | `go/internal/guard/git.go:963` (runner list has no `filter-branch`). Probe: a push inside a tree filter is allowed. | Check filter strings like `rebase --exec` |
| T-1143 | `difftool -O -x` and `-G -x` | blocked | KEEP | `go/internal/guard/git.go:1012-1013`. Probe: both allowed; `-x` alone and `--config-env` are refused. | Fix which short options take a value |
| T-1161 | `gh` global flags before `-R` under frozen repos | blocked | KEEP | `go/internal/guard/ptrule.go:808`. Probe: `--hostname h -R <frozen> pr create` allowed; other forms refused. The task's other two items were not checked. | Skip `gh` global flags before reading `-R` and the verb |
| T-1163 | Private-terms file read forms that pass | blocked | OWNER | The brace forms are refused now. Probe: a Python read with a path built by string concatenation is allowed. | Question: accept string-built paths as outside the text guard? |
| T-1210 | `git push --repo <url>` from the live checkout | blocked | KEEP | `go/internal/guard/live_remote.go:319` skips the space form; `:323-328` checks `--repo=`. Probe: allowed for judge. | Check the space form too |
| T-1211 | `--config-env` remote URL on push from the live checkout | blocked | KEEP | `go/internal/guard/live_remote.go:263-272` reads only `-c`. Probe: allowed for judge and cleaner. | Read `--config-env` remote keys too |
| T-1212 | `git http-push` from the live checkout | blocked | KEEP | `go/internal/guard/live_remote.go:293` handles only `push`, `send-pack` and aliases. Probe: allowed for judge and cleaner. | Add `http-push` |
| T-1553 | Tick auto-cleanup of finished and idle agents | blocked | OBSOLETE | The tick in `bin/factory_cli.py` was removed (`96c2bd48e`). The native runner watches idle task sessions and reaps ended runs (`go/internal/hm/run.go:1329`, `reap.go`). | Cancel |
| T-1659 | Drop dead `Write()` and `NotebookEdit()` deny rules | blocked | DONE-ELSEWHERE | PR #772 is closed. No such rule is left in the settings sources on main (`d33bf55e1`, #1125). | Cancel |
| T-1819 | Allowlist the public contact address | blocked | DONE-ELSEWHERE | PR #848 is closed. Shipped by PR #1369 (merged, `8b01316d6`). | Cancel |
| T-2121 | Ship PR #716 | todo | DONE-ELSEWHERE | PR #1365 (merged, `cd8bd3aa1`). | Close |
| T-2122 | Ship PR #790 | todo | DONE-ELSEWHERE | PR #1364 (merged, `7fe856b1d`). | Close |
| T-2127 | Ship PR #848 | todo | DONE-ELSEWHERE | PR #1369 (merged, `8b01316d6`). | Close |

## Summary

| Verdict | Count |
|---|---|
| KEEP | 20 |
| OBSOLETE | 4 |
| DONE-ELSEWHERE | 12 |
| OWNER | 4 |
| Total | 40 |

KEEP ids in the order they should run. Tasks on one line share code and can ship as one change.

1. T-1036
2. T-1210, T-1211, T-1212
3. T-1015, T-1049
4. T-1138, T-1143
5. T-0997, T-1052, T-1019
6. T-1072, T-0994
7. T-1041, T-0953
8. T-1133, T-0337
9. T-1161
10. T-0143, T-0139

The order puts rules that a role skips entirely first, then the push rules, then the narrower forms and HQ hardening. T-1019 is a false positive that runs with the other `uv` work.

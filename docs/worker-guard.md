# Worker guard

A `PreToolUse` hook on the Bash tool and on the file tools (`Read`, `Grep`, `Edit`, `Write`, `MultiEdit`, `NotebookEdit`). Prefix-matched deny rules such as `Bash(sudo:*)` are defeated by an env prefix (`HOME=x sudo id`), so the guard parses the command instead. It is written in Go (`go/cmd/worker-guard`, rules in `go/internal/guard`); how it is built and wired: [worker-guard-go.md](worker-guard-go.md).

The hivemill session settings (`roles/hivemill/*.json.in`) call it as `sh <home>/roles/hooks/worker-guard --role coder` for task sessions and `--role reviewer` for the judge. It reads the tool-call JSON on stdin and exits 2 with a reason on stderr to block. An unreadable command, bad JSON or an internal error blocks.

The guard is aimed at accidental misuse by a well-meaning agent, not at an adversary. It is a tripwire, not a sandbox.

## What it checks

A command word is the first word of a simple command, after env assignments, redirections and shell keywords. Commands are split on `; & && || | ( ) { }` and newlines, and searched inside `$( )`, backticks, `sh/bash/zsh -c` payloads, `eval`, heredocs fed to a shell, and shell scripts read from disk.

- **herdr and Claude.** A command word `herdr` or `claude` (any path with that basename, package launchers included) is blocked, as is a dynamic command word that may expand to one. The word as plain data (`grep herdr README.md`) stays allowed.
- **Privilege escalation.** `sudo`, `su`, `doas`, `pkexec` and `docker`, through wrappers, nested shells and interpreter code that names them.
- **Processes and units.** `pkill`, `killall`, and `kill` of anything but the session's own background job (`%1`, `$!`). Mutating `systemctl` commands on factory or herdr units.
- **herdr socket and binary.** Re-pointing `HERDR_SOCKET_PATH` or copying the herdr binary. Session settings also point `HERDR_SOCKET_PATH` at a path that cannot exist.
- **Git and GitHub.** Ref changes, branch deletion, pushes and `gh` writes outside what the role may do; writes to shared git config; changes to the shared checkout.
- **Public text.** Text bound for the public repository is checked as described in [public-text-guard.md](public-text-guard.md).

A denied command prints the rule and the reason. The rules, with their allowed and blocked examples, are the tests in `go/internal/guard`; recorded corpus checks are described in [guard-diff.md](guard-diff.md).

## Known gaps

Writer and launcher spellings are endless, and a text guard cannot end them. Accepted gaps:

- Other command-running sinks: `trap`, `at`/`batch`, interpreter code on stdin, `make -f -`, `BASH_ENV`, `GIT_PAGER`, `GIT_SSH_COMMAND`, `LESSOPEN`.
- Interpreter string-building, a script that runs the command itself, a script written and run in the same command, and `pgrep`-based kills.
- Writes into protected trees by forms the parser does not model (for example `gunzip`, `clang -MF`, `git -C <tree> checkout`, `find -delete`).
- A session can re-parent out of its process tree (`setsid -f`), scrub its identity variables and claim another name. The guard blocks the usual spellings only.

## Known false positives

A wrapper with a guarded word as a later argument (`timeout 5 grep herdr f`) is blocked. So is command text containing a dollar-paren sequence even inside quotes: pass long PR or commit text with `--body-file <file>` or `git commit -F <file>`.

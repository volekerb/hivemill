# Native fresh-box validation

`go/cmd/ci-freshbox` checks a fresh native installation in a disposable Linux
account. It requires root through `sudo`, a terminal, an unused account name,
and a free loopback port. It never uses the invoking account's Claude, GitHub,
or core environment. Do not use an existing account as the test user.

Build as your normal user, then inspect the plan:

```sh
cd go
go build -o /tmp/hivemill-freshbox ./cmd/ci-freshbox
/tmp/hivemill-freshbox --dry-run --go-bin /opt/go/bin/go
```

Supply the absolute path to a Go installation readable/executable by the new
account. The tool does not change permissions on your Go installation. Before
it creates the account, a preflight follows `--go-bin` through any symlinks
and checks that every directory it passes grants `o+x` and the final file is
regular with `o+rx`,
since the disposable account is neither owner nor group member. Otherwise it
stops with `fresh-box refused: --go-bin PATH is not usable by the disposable
account: BLOCKER is not searchable by other users (needs o+x); install Go under
a world-readable prefix such as /usr/local/go, or pass --go-bin pointing to
one`, naming the first blocking directory or file. The
following command creates and later removes the named account; run it only on a
Linux test machine where that account and its home do not exist:

```sh
sudo /tmp/hivemill-freshbox --user fbtest --go-bin /opt/go/bin/go --ref main
```

The default repository is this project's public repository. Use `--repo` and
`--ref` to validate a particular checkout source and revision. The installer
runs as the disposable user, installs missing verified dependencies, then stops
at its authentication boundary. The tool then prints every interactive prompt
and its answer before the first login, and each step label as it begins.
Prompt, then answer, in order:

1. Claude theme: Choose the text style that looks best with your terminal → any
   theme, then Enter
2. Claude login: Select login method → choose your account type, open the link
   and paste the code back (if Claude starts without asking, type /login)
3. Claude security notes: Security notes → press Enter to continue
4. Claude folder trust: Do you trust the files in this folder? → yes, trust this
   folder (the disposable account's home)
5. Leave Claude: /exit → type /exit after login succeeds
6. GitHub host: Where do you use GitHub? → GitHub.com
7. GitHub protocol: What is your preferred protocol for Git operations on this
   host? → HTTPS
8. GitHub Git credentials: Authenticate Git with your GitHub credentials? → yes
9. GitHub authentication: How would you like to authenticate GitHub CLI? → Login
   with a web browser
10. GitHub device code: First copy your one-time code → open
    https://github.com/login/device and enter the one-time device code
11. GitHub browser: Press Enter to open → press Enter; if no browser opens, open
    https://github.com/login/device on any device yourself
12. Login deadline: each login must finish within --login-timeout (default 900
    seconds) → on timeout the trial stops, reports FAIL and cleans up the
    disposable account

With `--gh-token-file`, steps 6-11 are skipped. Interactive login output is not
saved.

For a short-lived GitHub token, use `--gh-token-file PATH` or
`--gh-token-file -` for hidden terminal input. The token goes to GitHub CLI on
stdin, never in command arguments. Logs redact its exact value and common
credential patterns. No credentials are copied from your own home.

After installation, the test initializes the native database without services,
starts the isolated core, daemon, observability process and planner, and checks:

- The owned daemon and observability processes are still running.
- The planner reports a live terminal.
- The daemon health command reports a recent successful pass.
- `/`, `/flow`, and `/api/obs/now` respond successfully; the API has the native
  response fields. Probes bypass proxies and refuse redirects.

Every exit attempts logout, owned process/core shutdown, account removal and
verification that no process still has the recorded test UID. Cleanup errors
make the test fail. A concurrently created or replaced account is not deleted.
The results file is newly created with mode 0600, owned by the invoking user;
existing files and final-component symlinks are refused. Only that results file
is written under the invoking user's home. Use `--out` to choose another new
results path outside the disposable home.

## Identify the installed binary

Run `hivemill --version` before initializing a factory or after installing a
replacement binary. It reads embedded Go build metadata without opening the
factory database or invoking Git, Python, or Go. Checkout builds report `dev`
and the first twelve characters of the embedded Git revision; modified source
builds also report `modified`. Module builds report their embedded module
version. A build without a Git revision reports `(git unknown)`:
`hivemill dev (git unknown)` identifies no release, while
`hivemill v1.2.3 (git unknown)` still names its module version. Build from
the `go/` directory of a checkout (`cd go && go build ./cmd/hivemill`) to
embed a revision. The revision comes only from the executable's build info
(as `go version -m` shows it), never from the current checkout's HEAD or
`VERSION` file, which may differ from the installed binary. On a worker,
`--version` never forwards to the coordinator: it reports the local
executable. To see the coordinator's build, run `hivemill --version` there.

## Validation limits

A successful result proves native installation, startup and cleanup. It does
not prove that Claude completed a planning round or that a task passed review,
GitHub checks and merge. Those require a separate controlled live task.

During development, Mac and Linux tests cover refusal paths and orchestration
with fixtures. A disposable Debian run installed real dependencies, deliberately
timed out login, and verified account, process, home and scratch cleanup. An
interactive authenticated success run has not yet been recorded. The old
Python fresh-box tool is retired.

## Migration contract review

The new flow also creates a local demo repository/project, runs six installed
planner-hook allow/deny probes, and requires the generated planner settings
file. Probe payloads are passed to the hook; their commands are never executed.
The demo project is not added to the enabled project configuration, and the
probe does not create GitHub work.

| Legacy contract | Native implementation and evidence |
| --- | --- |
| Root, TTY, absent user/home/mailbox, distinct invoker, free port, reachable `--go-bin` | `Preflight` and `CheckGoBinary`; table-driven refusal tests. Lookup failures refuse rather than imply absence. |
| Results outside disposable home; no owner-home scratch | Resolved path checks, exclusive results creation, fixed isolated scratch root; path/symlink tests. |
| Useradd race, timeout, and account identity | Started-command evidence, preserved exit 9, numeric UID plus home checks before cleanup; orchestration and identity tests. |
| Cleanup after failure, panic, closed terminal, signal | Deferred cleanup, context cancellation, SIGPIPE handling, retained startup handles; fake failure tests plus actual timed-out-login container cleanup. Authenticated signal paths still need integration evidence. |
| Logout before process removal, retry account deletion, verify process absence | Cleanup adapter checks identity before each command; final account lookup and UID process count determine success. |
| Size/hash checks and HTTPS downloads | Reuses the native installer and its verified-download tests. Real Debian dependency download succeeded. No second downloader is introduced. |
| Token stdin, hidden prompt, redaction, private file | Native token reader, runuser clean environment, exact/generic redaction and results-file tests. Interactive output is not captured. |
| Legacy role probe and live boss/director | Installed native planner-hook probes and planner/daemon/obs checks replace the removed roles. A live terminal is not evidence of a completed planning round. |
| Legacy host-busy cap/load classification | Not copied: the native planner startup path does not use the legacy spawn gate. Native startup failures remain failures; they are not relabeled inconclusive. |
| Existing legacy binary override | Not ported; the new account installs verified official dependencies through the native installer. |
| Legacy Python syntax and placeholder repository | Obsolete for the native executable; the default is the project's public repository. |

Keep live task-to-merge verification separate: this tool does not cover it.

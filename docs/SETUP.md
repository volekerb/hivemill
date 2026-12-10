# Setup

How to install hivemill, add a project and check a fresh install. How the runner works: [option-b-runner.md](option-b-runner.md).

## Prerequisites

- Claude Code, installed and logged in.
- `hc` (herdr-core, below). The runner starts every session in an hc terminal.
- herdr (below).
- `gh`, authenticated (`gh auth login`), and `git`.
- Go 1.27 or newer to build the binaries ([go-toolchain.md](go-toolchain.md)). The installer uses `$HIVEMILL_GO` if set, else `go` on `~/.local/bin` and `PATH`, else the usual install paths.
- Linux: a systemd user session, with linger if the runner has to run while you are logged out.
- `sqlite3` is optional, for looking at the database.

Supported: Linux amd64 and arm64, macOS arm64 ([adr/0003-macos-support.md](adr/0003-macos-support.md)).

## Install herdr-core

The installer installs herdr-core when `hc` is missing. For a source build on Linux, install it yourself:

```
mkdir -p ~/.local/bin
CA=$(mktemp)
CD=$(mktemp -d)
curl -fsSL -o "$CA" https://releases.herdr.dev/core/0.1.23/herdr-core-linux-x86_64.tar.gz &&
echo "c2779a183d8dae5183e08a3492b7fcb24e95d5da26386428365a884a9c02066d  $CA" | sha256sum -c - &&
tar -xzf "$CA" -C "$CD" herdr-core &&
install -m 755 "$CD/herdr-core" ~/.local/bin/herdr-core &&
ln -sf herdr-core ~/.local/bin/hc
```

On ARM, download `herdr-core-linux-aarch64.tar.gz` instead; its sha256 is `7ea2d4a3ed1d5b8b93331f72666aabf6e219dc73c1791a84ab4ff4a6ef93483d`. On macOS, herdr-core is a signed app bundle ([herdr.dev](https://herdr.dev)).

## Install herdr

The installer expects herdr 0.9.5 from the [official repository](https://github.com/herdrdev/herdr/releases/tag/v0.9.5). Check the sum before you install the binary:

```
mkdir -p ~/.local/bin
HB=$(mktemp)
curl -fsSL -o "$HB" https://github.com/herdrdev/herdr/releases/download/v0.9.5/herdr-linux-x86_64 &&
echo "14d9e8bc8b4a9e0118d77c32266f76d461f09b40342eb23752960bd89f59929d  $HB" | sha256sum -c - &&
install -m 755 "$HB" ~/.local/bin/herdr
```

Do not install the binary unless `sha256sum` prints `OK`. On ARM, download `herdr-linux-aarch64` instead; its sha256 is `17d7536f2da50859523680ef279dffcac8e4a235f4e46fe8da6c2ec44141897c`.

## Install hivemill

**[v0.6.0](https://github.com/volekerb/hivemill/releases/tag/v0.6.0) is the Go-only runner pre-release.** The plugin and script below install the newest release. You can also build from the `v0.6.0` tag and use any empty directory as its home, as in the [README quickstart](../README.md#quickstart). That works on Linux and macOS and needs no installer. Upgrading from the v0.5.0 chat-agent pipeline requires a new factory home; keep the old home for rollback and follow the release upgrade notes.

To have the installer set up a checkout and the services from unreleased source, build it from a checkout and give it `--ref main` (see below).

From the repository root, use `plugins/hivemill/scripts/install.sh --dry-run --ref main` to review that source-install plan, then `plugins/hivemill/scripts/install.sh --yes --ref main` to apply it.

Install the release from Claude Code:

```
/plugin marketplace add volekerb/hivemill
/plugin install hivemill
/hivemill:setup
```

Without Claude Code, clone the repository and run the same script the plugin runs:

```
plugins/hivemill/scripts/install --check      # read-only report
plugins/hivemill/scripts/install --dry-run    # the ordered plan
plugins/hivemill/scripts/install --yes        # do the work
```

The script downloads the release's `hivemill-install`, checks its sha256 and caches it under `${XDG_CACHE_HOME:-~/.cache}/hivemill-install/<version>/`. In a source checkout, `install.sh` instead builds and runs the current Go installer; outside a checkout it falls back to the release verifier. From a development checkout, build the installer yourself (`go -C go build -o /tmp/hivemill-install ./cmd/hivemill-install`) and run it from the repository root with `HIVEMILL_PLUGIN_ROOT="$PWD/plugins/hivemill"`.

The installer runs the steps prereqs, tools, auth, clone, link, services and smoke. It refuses to run as root or inside an agent session. It clones into `FACTORY_HOME` (default `~/factory`) at the newest `vX.Y.Z` tag, builds `hivemill` and `worker-guard` into `<home>/bin`, links them into `~/.local/bin`, installs the skills listed in `kit/skills.json`, and finishes with `hivemill health`.

A home that is a checkout of this repository, as the installer makes, runs the worker guard through a shim, and the installer does not build the binary it runs. Until you do, the hook blocks every tool call of a session. On Linux, build it from your own shell, and again after every update of the checkout (the builder has no macOS support, so sessions in an installer home do not work on macOS yet: use the source build there, as in the [README quickstart](../README.md#quickstart)):

```
cd ~/factory
bash ci/build_guard.sh . ~/.local/lib/factory "$(command -v go)"
```

Details: [worker-guard-go.md](worker-guard-go.md#build).

Options worth knowing (`hivemill-install --help` lists all of them):

- `--ref`, `--repo-url`: what to install and from where.
- `--port N`: the `hivemill obs` port (default 7461).
- `--obs-listen ADDR`: the address `hivemill obs` listens on (default loopback). A LAN address makes the read-only page readable by anyone on that network.
- `--no-boot-units`: start nothing; you run `hivemill daemon` and `hivemill obs` yourself.
- `--linger`: also run `loginctl enable-linger`.
- `--resume`: continue after a login it asked for.
- `--herdr-app`: install the dashboard in the Herdr app ([herdr-app-dashboard.md](herdr-app-dashboard.md)).

The project options (`--project-id` and related), `--max-agents` and `--no-scout` are accepted but no step uses them. Register a project after the install.

Exit codes: 0 done, 1 a step failed or was refused, 2 usage, 3 you have to do something (the command is printed), 4 already installed. The last line is `RESULT PASS url=... version=...` or `RESULT FAIL step=...`.

To upgrade an existing install, do not rerun the installer (it exits 4): follow [Drain and upgrade](option-b-runner.md#drain-and-upgrade).

## Services

On Linux the installer copies `hivemill.service`, `hivemill-obs.service` and the digest and health timers into `${XDG_CONFIG_HOME:-~/.config}/systemd/user`, then enables and starts them. On macOS it installs launchd agents. For an existing checkout, `systemd/install.sh [--dry-run]` links the runner, digest and health units and enables them for the next boot without starting anything. Day-to-day operation: [option-b-runner.md](option-b-runner.md#running-unattended).

## First project

```
export FACTORY_HOME=~/factory   # the installer's home; after a source build, use the home you initialized
hivemill init --home "$FACTORY_HOME" --no-service --noreply-email YOU@users.noreply.github.com   # creates the database and sets the commit identity
hivemill project add www --repo OWNER/NAME --path ~/src/www --gate 'make test'
hivemill goal new --project www --title '...'
hivemill config projects www
hivemill planner start
```

The planner files tasks for the goal ([hivemill-planner.md](hivemill-planner.md)), and the daemon runs them. On an installer home, restart the daemon after `init` (Linux: `systemctl --user restart hivemill.service`). After a source build, run `hivemill daemon` in a terminal of your own with the same `FACTORY_HOME`; after `systemd/install.sh`, start it with `systemctl --user start hivemill.service`. To file a task by hand, see [Standalone install](option-b-runner.md#standalone-install), which also covers `hivemill init` for a home without a repository checkout.

## Test a fresh install

Use the native `ci-freshbox` command for installation changes. It verifies native
installation, planner/daemon/observability startup and cleanup under a disposable
Linux account. **It does not prove that a task can reach merge.** This interactive
owner test is not run in CI; a dry run is only a plan, not installation evidence.

From the repository root:

```sh
mkdir -p run
go -C go build -o ../run/ci-freshbox ./cmd/ci-freshbox
./run/ci-freshbox --dry-run --go-bin "$(command -v go)"
sudo ./run/ci-freshbox --go-bin "$(command -v go)" --repo https://github.com/volekerb/hivemill.git --ref main
```

Run the last command in your own Linux terminal. The selected Go binary and its
parent directories must be accessible to the disposable account; pass a different
absolute `--go-bin` path if your own home is private. Test the intended branch or
commit with `--ref`, and your fork with `--repo`.

1. Preflight requires Linux, root through sudo, a TTY, a free loopback port and an
   absent disposable account, home and mailbox. Existing accounts are refused.
2. The tool creates its account and private results file, stages its native
   executable, and installs dependencies through the native installer.
3. Complete the isolated Claude login, then the GitHub login. The tool prints
   this list before the first login and each step label as it begins. Prompt,
   then answer:
   1. Claude theme: Choose the text style that looks best with your terminal →
      any theme, then Enter
   2. Claude login: Select login method → choose your account type, open the
      link and paste the code back (if Claude starts without asking, type
      /login)
   3. Claude security notes: Security notes → press Enter to continue
   4. Claude folder trust: Do you trust the files in this folder? → yes, trust
      this folder (the disposable account's home)
   5. Leave Claude: /exit → type /exit after login succeeds
   6. GitHub host: Where do you use GitHub? → GitHub.com
   7. GitHub protocol: What is your preferred protocol for Git operations on
      this host? → HTTPS
   8. GitHub Git credentials: Authenticate Git with your GitHub credentials? →
      yes
   9. GitHub authentication: How would you like to authenticate GitHub CLI? →
      Login with a web browser
   10. GitHub device code: First copy your one-time code → open
       https://github.com/login/device and enter the one-time device code
   11. GitHub browser: Press Enter to open → press Enter; if no browser opens,
       open https://github.com/login/device on any device yourself
   12. Login deadline: each login must finish within --login-timeout (default
       900 seconds) → on timeout the trial stops, reports FAIL and cleans up the
       disposable account

   Interactive login output is not recorded. `--gh-token-file PATH` supplies the
   GitHub token on stdin and skips steps 6-11; `-` requests hidden terminal input.
4. The installer clones/builds the requested ref. Startup checks require live
   owned processes, a planner terminal, daemon health, `/`, `/flow` and native
   `/api/obs/now` data. Installed planner-hook probes check allowed and denied input.
5. Cleanup logs out, stops owned processes/core, removes only the account created
   by this run, verifies no processes remain for its UID, and removes owned scratch.
   Failure or interruption still runs cleanup; cleanup failure prevents PASS.

This starts real software and a planner session, so it consumes account usage.
Do not revoke the shared GitHub CLI OAuth app afterward; the tool logs out its
isolated account. The report defaults to `~/hivemill-freshbox-<UTC timestamp>.log`,
mode 600 and owned by the invoking user. Share only reviewed, scrubbed evidence.

A successful real run ends with `RESULT PASS native startup and cleanup`; failure
ends with `RESULT FAIL native fresh-box test`. Exit 0 means success (or a plan when
`--dry-run` was requested), 1 means trial failure, and 2 means usage/preflight
refusal. Cancellation, including an interrupt arriving with the final successful
probe, prevents PASS and still cleans up owned resources. The legacy
`INCONCLUSIVE` result and legacy process-cap flags do not apply.

| Flag | Default | Meaning |
|---|---|---|
| `--repo URL` | public Hivemill repository | Repository for native installation. |
| `--ref REF` | `main` | Branch, tag or commit to install. |
| `--user NAME` | `fbtest` | New disposable account. |
| `--port N` | `8799` | Loopback observability port. |
| `--out PATH` | invoking user's timestamped log | New private results file outside the disposable home. |
| `--go-bin PATH` | `go` on PATH | Absolute Go executable accessible to the test account. |
| `--gh-token-file PATH` | interactive login | Token file, or `-` for hidden terminal input. |
| `--login-timeout N` | `900` | Seconds allowed for each interactive login. |
| `--dry-run` | off | Print a plan without account creation, installs or logins. |

The native lifecycle uses an isolated environment and the disposable factory home.
The legacy Python fresh-box utility is retired; use this native command for
installation acceptance.

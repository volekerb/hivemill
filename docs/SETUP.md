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

**No release ships `hivemill` yet.** The newest release, 0.5.0, holds the old chat-agent pipeline, and the plugin and the script below install the newest release. To run `hivemill` today, build it from source and use any empty directory as its home, as in the [README quickstart](../README.md#quickstart). That works on Linux and macOS and needs no installer.

To have the installer set up a checkout and the services from unreleased source, build it from a checkout and give it `--ref main` (see below).

The plugin and script commands, for when a release ships `hivemill`. From Claude Code:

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

The script downloads the release's `hivemill-install`, checks its sha256 and caches it under `${XDG_CACHE_HOME:-~/.cache}/hivemill-install/<version>/`. `install.sh` runs it with the same arguments. From a development checkout, build the installer yourself (`go -C go build -o /tmp/hivemill-install ./cmd/hivemill-install`) and run it from the repository root with `HIVEMILL_PLUGIN_ROOT="$PWD/plugins/hivemill"`.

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

The native `ci-freshbox` command tests the installer from a new Linux account. It creates a temporary user and home and runs the installer there with `--no-systemd`; what it checks and what it leaves out is in [native-freshbox.md](native-freshbox.md). Build the harness from the repository you trust:

```sh
mkdir -p run
go -C go build -o ../run/ci-freshbox ./cmd/ci-freshbox
./run/ci-freshbox --dry-run --go-bin "$(command -v go)"
```

The dry run prints the plan and changes nothing. A real run needs `sudo` for the temporary account, working systemd lingering, and an interactive Claude login. Run it only on a disposable test host or with explicit permission for those account changes:

```sh
sudo ./run/ci-freshbox \
  --go-bin "$(command -v go)" \
  --repo https://github.com/volekerb/hivemill.git \
  --ref main
```

Options are:

- `--repo URL_OR_PATH`: a public HTTPS repository or an accessible local path.
- `--ref REF`: the branch, tag or commit to test (default `main`).
- `--user NAME`: a free account name beginning `fbtest` (default `fbtest`).
- `--port N`: the temporary observability port (default 8799).
- `--out PATH`: where to preserve the transcript and bounded failure diagnostics.
- `--go-bin PATH`: the absolute Go compiler to copy into the temporary home.
- `--gh-token-file PATH`: optionally provide a GitHub token through stdin.
- `--login-timeout N`: seconds allowed for the interactive login (default 900).
- `--dry-run`: print the plan without checking the host or changing it.

The command prints `RESULT PASS native startup and cleanup` or
`RESULT FAIL native fresh-box test`. A failure preserves redacted installer and
service diagnostics in the output file. Exit 0 means startup and cleanup passed,
1 means a safety check, test or cleanup failed, and 2 means invalid usage.

It does not test a reboot, model-backed task execution or the macOS installation.
The temporary account, user systemd session and unprivileged staging files are
removed after success, failure or interruption. If cleanup fails, follow the
reported condition before reusing that account name.

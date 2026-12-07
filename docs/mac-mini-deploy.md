# Deploying hivemill on the mac mini, with the iOS app project (T-2054, G-075)

The owner runs these steps. Replace `<coordinator>`, `<mac-mini>`, `<source-clone>`, `<project>`, `<owner>/<repo>`,
`<checkout>`, `<ios-dir>`, `<workspace>`, `<scheme>` and `<noreply-email>` with your own values. The project id,
repository and checkout of the app are private, so task T-2054 holds them, not this page.

## Choose one of two setups first

`hivemill machine add NAME --mode clone` and a standalone `~/hivemill` with its own database exclude each other:

| | A. standalone home | B. clone session machine |
|---|---|---|
| factory DB | `~/hivemill/db/factory.db` on the mac mini | on the coordinator only |
| `health`, `project add`, `project list` on the mac mini | act on the mac mini home | forwarded over ssh to the coordinator |
| the `proofs touched` gate command | runs in the task's worktree | **does not work yet** (see B) |

`machine add --mode clone` refuses a machine that already has a factory DB ([machines.md](machines.md)). For a
mac mini that runs `hivemill health` on its own home and holds the app project, use **A**.

## Both: prerequisites on the mac mini

- `claude`, `git`, `gh`, `sqlite3` and, only to build from source, the Go toolchain required by `go/go.mod` (currently Go 1.27). The built daemon and the launchd jobs need no Go. With `brew install go` it is `/opt/homebrew/bin/go`; put `/opt/homebrew/bin` on PATH; the builds below use `GOTOOLCHAIN=local`, so they use the installed Go and download none. Run `claude` once and log in; run `gh auth login` and
  `gh auth setup-git`.
- Xcode with its command line tools and the project's Node/package-manager, Ruby/CocoaPods and app dependencies, as required by its own setup instructions. Check the selected Xcode with `xcode-select -p`; run the project's build once interactively before using it as a gate.
- For A, `hc` too: the runner starts task sessions as hc terminals. Run `hc server start` and `hc server status`.
- LaunchAgents run in the logged-in user's GUI session. Keep that user logged in and choose sleep settings suitable for unattended builds; a sleeping or logged-out machine is not an available worker.

## A. Standalone home

### 1. Build for darwin/arm64 from main

On the mac mini, from a source clone of the hivemill repo:

```
cd "<source-clone>"
test -z "$(git status --porcelain)" || exit 1
git switch main
git pull --ff-only
mkdir -p "$HOME/.local/bin"
cd go
GOTOOLCHAIN=local GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -o "$HOME/.local/bin/hivemill.next" ./cmd/hivemill
mv "$HOME/.local/bin/hivemill.next" "$HOME/.local/bin/hivemill"
```

`~/.local/bin` must be on your PATH.

### 2. Create the home and start the services

If `~/.config/hivemill/coordinator` exists, the mac mini was set up as in B and every command is forwarded. Follow
"Moving from B to A" first.

```
export FACTORY_HOME=~/hivemill
hivemill init --home ~/hivemill --noreply-email "<noreply-email>" --no-service
hivemill drain
mkdir -p ~/Library/LaunchAgents
for s in daemon obs; do
  hivemill launchd $s --home ~/hivemill --out ~/Library/LaunchAgents/hivemill.$s.plist
  launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/hivemill.$s.plist
done
```

This fresh-home sequence leaves dispatch drained while configuration is checked. `--no-service` keeps init from
reconciling an existing obs service while these agents are installed explicitly. If a plist is already loaded, inspect
`launchctl print gui/$(id -u)/hivemill.daemon` and use the upgrade procedure instead of bootstrapping it again.

The default LaunchAgent PATH includes `~/.local/bin`, Homebrew and system directories, not shell-initialized
version managers. If Go, Node or Ruby live elsewhere, pass an explicit `--path "..."` when rendering each plist.
Do not assume the daemon inherits an interactive shell's PATH.

Follow the trust notes printed by `init`: accept Claude's trust prompt for this home and its worktree area from an
interactive session. The task settings invoke `~/.claude/statusline-usage.sh`; provide this usage-writing status-line script as part of
the machine setup and check `test -x "$HOME/.claude/statusline-usage.sh"`. The source build and `hivemill init` do not
install that external script. Configure it for interactive Claude too, as described under
[usage caps](option-b-runner.md#config-keys), and verify a fresh `~/.claude/usage-limits.json` reading. Missing/stale readings hold dispatch; do not disable the
usage limits to make setup appear healthy.

Keep `FACTORY_HOME` set in every shell that runs the commands below (without it, `hivemill` uses `~/factory`).

### 3. Check health

```
hivemill health
```

It must exit 0: the daemon has made a good pass in the last 5 minutes and the dashboard answers. Right after the first
start, wait for one pass (about a minute). Logs are in `~/hivemill/logs`. Health while drained proves the daemon and obs endpoint respond, not that an
authenticated agent can complete a task. After the first good pass, render and bootstrap `health` as above. Render
and bootstrap `digest` too if daily delivery is wanted; this runbook leaves it uninstalled by default.

### 4. Add the app project

CI is local: the gate command is the CI, and the judge does not wait for PR checks (project `ci_gate=none`).

```
hivemill project add "<project>" --repo "<owner>/<repo>" --path "<checkout>" \
  --gate 'hivemill proofs touched --base origin/main --ios-dir "<ios-dir>" --xcode-workspace "<workspace>" --xcode-scheme "<scheme>"'
sqlite3 ~/hivemill/db/factory.db "UPDATE projects SET ci_gate='none' WHERE id='<project>'"
hivemill config projects "<project>"
```

`<checkout>` is an existing checkout on the mac mini. `config projects` replaces the whole list: if it already names
projects, give them all, comma separated. None of these steps changes the app repository.

### 5. Verify

```
hivemill project list
sqlite3 ~/hivemill/db/factory.db "SELECT id, ci_gate FROM projects WHERE id='<project>'"
```

The first command shows the project with the `proofs touched` gate command. `project list` does not print the CI gate,
so the second must print `<project>|none`. `ci_gate=none` selects the local gate; it does not skip it. The SQL uses
only the project id accepted by `project add` (lower-case letters, digits, dot, underscore or hyphen).

Before enabling dispatch, run the exact gate in a disposable app checkout using the LaunchAgent PATH. Confirm that
the project dependencies and Xcode workspace resolve there. Then, if this factory should run, use `hivemill resume`
and follow one deliberately small task through session startup, gate, judge and merged PR. Record its task/PR and
actual results. A healthy service or a project-list row alone does not establish that lifecycle.

### Upgrade

The same steps as on the Linux machine ([option-b-runner.md](option-b-runner.md#drain-and-upgrade)):

```
was_drained=$(hivemill drain --status | head -n 1)
hivemill drain
hivemill drain --status    # wait until no run is active
hivemill backup
# step 1 again: pull main and build
hivemill init --no-service
launchctl kickstart -k gui/$(id -u)/hivemill.daemon
launchctl kickstart -k gui/$(id -u)/hivemill.obs
if [ "$was_drained" = "drain false" ]; then hivemill resume; fi
hivemill health
```

## B. Clone session machine of a coordinator

Use this only to run task sessions of another factory on the mac mini. Set up the ssh login in both directions and the
other points of [machines.md](machines.md), then on the coordinator (which needs Go 1.27 or newer for this build), from an
up-to-date main:

```
cd "<source-clone>/go"
artifact_dir=$(mktemp -d)
GOTOOLCHAIN=local GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -o "$artifact_dir/hivemill-darwin" ./cmd/hivemill
hivemill machine add "<mac-mini>" --mode clone --coordinator "<coordinator>" --binary "$artifact_dir/hivemill-darwin"
hivemill config session_machines "local,<mac-mini>"
```

`config session_machines` replaces the whole list; preserve any existing machines in the value.

This installs `~/.local/bin/hivemill` and the `~/hivemill` home on the mac mini. `hivemill health` there reports the
coordinator, not the mac mini, and `project add --path` is checked on the coordinator.

**Known gap:** a clone machine runs only `guard`, `check` and `affected` itself and forwards every other subcommand,
`proofs` included. So the `hivemill proofs touched` gate command would run on the coordinator, not in the mac mini
worktree. Do not give a project that gate command on a clone setup until this is fixed.

## Moving from B to A

1. On the coordinator, remove only this worker from `session_machines`, preserve the other entries, and let its runs end. Save any unmerged clone work and record the machine configuration before changing ownership.
2. On the mac mini, save the coordinator file, then remove that forwarding file and the **empty marker directory only**. `rmdir ~/hivemill/db/factory.db` must succeed; if this is a real database file or a nonempty directory, stop and inspect it rather than deleting it. Unset `HIVEMILL_COORDINATOR` in shells that inherited it, and remove this worker from the coordinator's clone-mode configuration before reusing its identity. See [machines.md](machines.md) for the placement settings.
3. Follow A from step 1.

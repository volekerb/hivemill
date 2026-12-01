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

- `claude`, `git`, `gh` and `go` installed. Run `claude` once and log in; run `gh auth login` and
  `gh auth setup-git`.
- Xcode with its command line tools, for the iOS proofs.
- For A, `hc` too: the runner starts task sessions as hc terminals.

## A. Standalone home

### 1. Build for darwin/arm64 from main

On the mac mini, from a source clone of the hivemill repo:

```
cd <source-clone> && git switch main && git pull
cd go && GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -o ~/.local/bin/hivemill ./cmd/hivemill
```

`~/.local/bin` must be on your PATH.

### 2. Create the home and start the services

If `~/.config/hivemill/coordinator` exists, the mac mini was set up as in B and every command is forwarded. Follow
"Moving from B to A" first.

```
export FACTORY_HOME=~/hivemill
hivemill init --home ~/hivemill --noreply-email <noreply-email>
mkdir -p ~/Library/LaunchAgents
for s in daemon health obs; do
  hivemill launchd $s --home ~/hivemill --out ~/Library/LaunchAgents/hivemill.$s.plist
  launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/hivemill.$s.plist
done
```

Keep `FACTORY_HOME` set in every shell that runs the commands below (without it, `hivemill` uses `~/factory`).

### 3. Check health

```
hivemill health
```

It must exit 0: the daemon has made a good pass in the last 5 minutes and the dashboard answers. Right after the first
start, wait for one pass (about a minute). Logs are in `~/hivemill/logs`.

### 4. Add the app project

CI is local: the gate command is the CI, and the judge does not wait for PR checks (`judge_ci_gate` `none`).

```
hivemill project add <project> --repo <owner>/<repo> --path <checkout> \
  --gate 'hivemill proofs touched --base origin/main --ios-dir <ios-dir> --xcode-workspace <workspace> --xcode-scheme <scheme>'
sqlite3 ~/hivemill/db/factory.db "UPDATE projects SET ci_gate='none' WHERE id='<project>'"
hivemill config projects <project>
```

`<checkout>` is an existing checkout on the mac mini. `config projects` replaces the whole list: if it already names
projects, give them all, comma separated. None of these steps changes the app repository.

### 5. Verify

```
hivemill project list
sqlite3 ~/hivemill/db/factory.db "SELECT id, ci_gate FROM projects WHERE id='<project>'"
```

The first command shows the project with the `proofs touched` gate command. `project list` does not print the CI gate,
so the second must print `<project>|none`.

### Upgrade

The same steps as on the Linux machine ([option-b-runner.md](option-b-runner.md#drain-and-upgrade)):

```
hivemill drain && hivemill drain --status    # wait until no run is active
hivemill backup
# step 1 again: pull main and build
hivemill init
launchctl kickstart -k gui/$(id -u)/hivemill.daemon
launchctl kickstart -k gui/$(id -u)/hivemill.obs
hivemill resume
hivemill health
```

## B. Clone session machine of a coordinator

Use this only to run task sessions of another factory on the mac mini. Set up the ssh login in both directions and the
other points of [machines.md](machines.md), then on the coordinator, from an up-to-date main:

```
cd <source-clone>/go && GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -o /tmp/hivemill-darwin ./cmd/hivemill
hivemill machine add <mac-mini> --mode clone --coordinator <coordinator> --binary /tmp/hivemill-darwin
hivemill config session_machines local,<mac-mini>
```

This installs `~/.local/bin/hivemill` and the `~/hivemill` home on the mac mini. `hivemill health` there reports the
coordinator, not the mac mini, and `project add --path` is checked on the coordinator.

**Known gap:** a clone machine runs only `guard`, `check` and `affected` itself and forwards every other subcommand,
`proofs` included. So the `hivemill proofs touched` gate command would run on the coordinator, not in the mac mini
worktree. Do not give a project that gate command on a clone setup until this is fixed.

## Moving from B to A

1. On the coordinator, remove the mac mini from `session_machines`, and let its runs end.
2. On the mac mini, remove the coordinator file and the empty marker directory:
   `rm ~/.config/hivemill/coordinator && rmdir ~/hivemill/db/factory.db`.
3. Follow A from step 1.

# Security

The active worker guard is Go-only. See [the Go corpus checks](docs/guard-diff.md).

This document says what hivemill protects, what it does not, and how to report a problem. It is a tripwire-and-guardrails design, not a sandbox. Read the [Known limits](#known-limits) before you run it on a machine you care about.

## Reporting

Report vulnerabilities privately through GitHub: on the repository, open the **Security** tab and choose **Report a vulnerability** (GitHub private vulnerability reporting / security advisories). Do not open a public issue or pull request for a vulnerability, and do not post exploit details publicly. Private vulnerability reporting must be enabled in the repository settings when the repository is published, or the button above does not exist.

The maintainer is the GitHub user `volekerb`. There is no security email address. This is a small project: expect a reply when the maintainer next looks, not on a fixed schedule.

## What is protected

- Your repositories and the `gh` token.
- Your Claude credentials.
- The hivemill database: goals, tasks, runs, verdicts and events.
- The machine itself.

Who it is protected from: agents that make mistakes or are steered by text they read (prompt injection), authors of outside pull requests, and anyone who can reach the `hivemill obs` port.

## Controls

- **Deny-lists** per role in the session settings (`roles/hivemill/*.json.in`). They are prefix-matched.
- **Worker guard**, a `PreToolUse` hook on the Bash and file tool calls of a task session and of the judge ([docs/worker-guard.md](docs/worker-guard.md)).
- **Session callers are limited.** Task and judge sessions may run only a few read and report commands of `hivemill`; a task session may also open and update its own PR. The director, boss and planner sessions may do more ([docs/option-b-runner.md](docs/option-b-runner.md), [docs/hivemill-planner.md](docs/hivemill-planner.md)). This rests on the session environment, so a session that hides its identity defeats it.
- **Merge gate.** A Stop hook re-runs the task's proofs, a separate read-only judge reads the PR, and the merger merges exactly the judged head (`--match-head-commit`, never `--admin` or `--auto`). Changes over the hard limits wait for the owner. Branch protection on GitHub is yours to set.
- **Public-text guard** for public repositories ([docs/public-text-guard.md](docs/public-text-guard.md)).

## Known limits

- **There is no sandbox.** Agents run as your user.
- **Agents can read anything that account can read**, including other repositories, dotfiles and credentials in the home directory.
- **Network egress is not restricted.** Anything an agent can read it can send out.
- **The deny-lists are prefix-matched** and bypassable by forms that are not listed.
- **The worker guard is a tripwire, not a sandbox.** Its gaps are listed in [docs/worker-guard.md](docs/worker-guard.md#known-gaps).
- **`--permission-mode auto`** means agents act without per-call human approval.
- **Reading the console needs no sign-in.** Anyone who can reach the `hivemill obs` port can read it, task text included. Only the signed-in owner (`hivemill console login`) can change settings or act. It listens on loopback by default; widen `obs_listen` only on a trusted network ([ADR 0010](docs/adr/0010-obs-console-writes.md)).
- **Backups hold the full database.** Keep `hivemill backup` files as private as the database.

## Supported versions

Fixes land on `main`.

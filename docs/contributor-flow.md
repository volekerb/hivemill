# Contributor flow: external pull requests

How a pull request from a fork gets from "opened" to "merged" without running untrusted code on a maintainer's machine and without exposing secrets. Contributors only need the first section.

## What a contributor sees

Fork, branch, open a normal pull request against `main` ([CONTRIBUTING.md](../CONTRIBUTING.md)). A maintainer reads it first. It is merged as you wrote it only if it passes that read and its checks are green.

## 1. Read before anything runs

A local gate ([local-gate.md](local-gate.md)) executes PR code on the maintainers' machine, so nothing from a fork may reach it before a maintainer has read the diff. The runner has no step for external PRs: do not point a task at one before that read. A new head resets the read: read it again before anything runs it.

## 2. Fork safety

- Workflows use the `pull_request` trigger. `pull_request_target` and `workflow_run` are forbidden: they run with the base repository's token and secrets against fork-controlled input.
- The `GITHUB_TOKEN` is read-only and workflows reference no secrets, so a fork run has nothing to leak.
- The owner sets GitHub > Settings > Actions > General > fork pull request workflows to "Require approval for all outside collaborators".
- `go/internal/citools/cipolicy` enforces the trigger, permission and secret rules on every workflow file; see [ci-cost.md](ci-cost.md).

## 3. Public text

Everything an agent writes on an external PR is public.

- Every reply, comment, review and PR edit passes the public text guard ([public-text-guard.md](public-text-guard.md)) before it is posted.
- Agents never quote private data to contributors: no database contents, local paths, hostnames or addresses.
- Task and goal ids (`T-`, `G-`) are fine to mention.

## 4. Credit

An external PR that passes is squash-merged as is, with the contributor as author. It is never re-authored, rewritten or re-opened under another identity. If it needs changes, the contributor makes them.

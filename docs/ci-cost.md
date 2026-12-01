# CI cost and fork safety

## Policy

- GitHub Actions runs on **free standard hosted runners only** (`ubuntu-latest`, `ubuntu-24.04`, `ubuntu-22.04`). No self-hosted, larger or paid runners, no paid features. The paid Actions budget is **$0**.
- The **local gate** (`factory gate run`) is the factory's merge gate. GitHub required checks are used only while they are free; they are never the only thing standing between a change and `main`.
- Fork pull requests never get secrets or a write token: workflows run on `pull_request` (not `pull_request_target`), with read-only permissions and no secrets other than the built-in `GITHUB_TOKEN`.

## Owner steps (GitHub UI)

Do these once; the factory cannot change GitHub settings.

1. **Budget.** Billing and plans > Budgets and alerts: set the Actions budget to `$0` and tick "Stop usage when budget limit is reached".
2. **Fork PR approval.** Settings > Actions > General > Fork pull request workflows from outside collaborators: choose "Require approval for all outside collaborators".
3. **Token default.** Settings > Actions > General > Workflow permissions: choose "Read repository contents" (read-only).
4. **Private repo before first push.** While the repo is private, disable Actions (Settings > Actions > General > Actions permissions > "Disable actions") before the first push, so no minutes are spent. Enable them after the repo is public.

## Kill switch

This is the kill switch. If CI costs money or misbehaves: remove the required checks in Settings > Branches (branch protection rule for `main`), then disable Actions (Settings > Actions > General > "Disable actions"). The factory keeps merging on the local gate; nothing else changes.

## What `go/internal/citools/cipolicy` enforces

`ci-hygiene` runs this Go checker alongside repository hygiene. The ordinary Go test suite also checks the repository and 54 frozen fixtures from all 32 legacy fixture tests. No Python interpreter is needed.

It scans `.github/workflows/*.yml|*.yaml`, `ci/public-overlay/.github/workflows/` if present, and `.github/dependabot.yml`. Each failure names `file:line`.

| Rule | Check |
|---|---|
| a | every `runs-on:` is `ubuntu-latest`, `ubuntu-24.04` or `ubuntu-22.04` (no `self-hosted`, no matrix-expanded value) |
| b | no `pull_request_target`, `workflow_run` or `schedule` trigger |
| c | a top-level `permissions:` block that grants only `read`; a job-level `contents: write` is allowed only when the workflow triggers on `push: tags` and/or `workflow_dispatch` |
| d | no `secrets.` reference except `secrets.GITHUB_TOKEN` (`github.token` is fine); no `secrets: inherit` |
| e | no `github.event.pull_request.*`, `github.event.issue.*` or `github.head_ref` expression inside a `run:` block (use `env:`), in dot or bracket notation (`github['head_ref']`) and inside `format()` |
| f | `dependabot.yml` has only the `github-actions` ecosystem on a `weekly` interval |
| g | every step and job-level (reusable workflow) `uses:` is `OWNER/REPO[/path]@ref`, owner `actions`, `github` or `volekerb`, ref a version tag (`v4`) or a 40-char sha; `./` local paths are fine |

The parser intentionally preserves the existing line-based rules; it is not a full YAML validator. This migration does not authorize or change runner routing. The proposed self-hosted CI designs need a separate trust-boundary review before activation. Missing primary workflows or Dependabot input fails the check; an absent public overlay is optional.

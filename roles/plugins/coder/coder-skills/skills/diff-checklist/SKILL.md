---
name: diff-checklist
description: Runs matching reliability-checklist items and records evidence in the PR body. Use when preparing a Hivemill PR for review or updating it after a fix.
---

Use the checklist from `origin/main`, never a modified worktree list. Never edit `ci/diff-checklist.json` to change what runs for your own PR.

1. Fetch `origin` once, then from the repository's `go/` directory run `go run ./cmd/diff-checklist run`. Defaults select this repository and `origin/main`; do not override the items ref to your branch. The tool selects checks; it does not execute them. Commit the changes being assessed first: it compares committed HEAD, not uncommitted edits.
2. Perform each matching check. Replace its TODO with `PASS <command -> key output>`, `FAIL <evidence>` or `N/A <reason>`. Fix a failure before claiming readiness. Reuse relevant evidence from the current head; do not repeat an unchanged test just to fill this block.
3. Paste the generated details block after the Acceptance walk in the PR body. Keep `## Diff checklist`, the items revision, item text and results. An actual zero-match block may say `- none matched`. If the tool says the base has no items file, record that message under `## Diff checklist` in a details block; it means no checklist is configured, not that checks passed.
4. From `go/`, run `go run ./cmd/diff-checklist body --pr <PR-url>`. Resolve MISSING, TODO and FAIL lines even if observe mode exits zero. Exit 2, a missing tool or a guard denial is not a pass: record `- not run: <reason>` and report it. Never retry a denied command in another spelling.
5. Reassess after a changed head or base changes the matching items. Native task sessions then push and stop: the runner owns CI watching and merging. This skill does not add a separate CI watcher or authorize a merge.

The command needs this repository's Go module. In another project, use that project's configured checks instead; do not copy this tool or manufacture an empty result. Format and exit semantics: `docs/diff-checklist.md`.

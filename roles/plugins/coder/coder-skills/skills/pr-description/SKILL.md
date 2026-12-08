---
name: pr-description
description: Write a concrete, short PR body in the factory template (Summary, Why, Changes, Test evidence, Risk / rollback). Use when opening or updating a PR, running hivemill pr create or gh pr edit, or writing or rewriting a PR body.
---

Purpose: a reviewer should grasp the change in one minute. Write like a professional engineer: concrete, terse, checkable. Template: `.github/pull_request_template.md`. Owner request M2502.

Follow these steps in order.

1. Start from the template. Keep the template's five sections in this order: `## Summary`, `## Why`, `## Changes`, `## Test evidence`, `## Risk / rollback`. Add no other section before them.
2. Summary: 1-2 lines, what changed and the effect for the user of the code.
3. Why: the task id (T-xxxx) and one line of motivation.
4. Changes: 3-6 bullets that say what the code now does. Do not restate the diff or list files; the diff already shows them.
5. Test evidence: list only commands actually run, their exact arguments, and key output. For Go, report the affected package tests and actual gate results; follow `docs/testing.md`. State native test counts for merged and base checkout directories using `go run ./cmd/ci-test-count-gate count <checkout-directory>` from the Go module. Never pass a Git ref as the directory or claim a missing count is zero. Explain intentional removals and replacement coverage. For a bug fix or new guard, report the failing-before/passing-after evidence, or why it was not feasible. Timeouts, load refusals, skipped runs and missing required checks are incomplete evidence, never green. The native runner owns full-gate scheduling and CI watching; do not start a duplicate loop to obtain a PR-body number. Other projects retain their configured validation commands.
6. Risk / rollback: what could break, "rollback = revert this PR", and "applies after relaunch" when role files, plugins or settings change.
7. Keep the five sections to 150-250 words target, 300 hard limit. The Acceptance walk is the last section of the body and sits inside the template's `<details>` block: after Risk, add that block holding the line `## Acceptance walk` (pre-pr-check) and one line per acceptance item; other long evidence (an audit table) goes in its own `<details>` block. Text inside `<details>` is outside the word count.
8. No marketing tone ("robust", "seamless", "comprehensive"), no narration of your process, no restating the task spec.
9. Add no "Generated with Claude Code" footer (owner M11175). The `Co-Authored-By` trailer belongs in the commit message, not the body.
10. Do not add a `## Gates` block. Gates belong in QA and reviewer verdicts, not in PR bodies (verdicts are not supported in hivemill: the judge reads the PR).
11. Open a new PR with `hivemill pr create --title 'T-1234: what the change does' --body -` and the full real body in a quoted heredoc, in one Bash call. The title is your task id, a colon, and a description of the change. `T-1: name` in coder.md step 5 is the shape, not a string to copy. Passing only the task id uses the database task title. Update an open PR with `gh pr edit <n> --body-file <file>`: write the file in one Bash call, then run `gh pr edit` alone in the next call (coder.md C9). Re-check the body after every push that changes the story.

Examples: docs/pr-descriptions.md.

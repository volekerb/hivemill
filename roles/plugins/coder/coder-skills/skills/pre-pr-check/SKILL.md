---
name: pre-pr-check
description: Checks acceptance evidence, targeted tests and PR-body requirements before review. Use when preparing a PR, changing it after review, or completing a legacy coder handoff.
---

Find defects before another review round. Native task sessions follow `roles/hivemill/task.md`: the runner owns the full project gate, CI watching and merge. Do not start a parallel watcher or use the legacy done call in that lane (not supported in hivemill: the task session pushes, opens its PR and stops).

1. For every spec and acceptance item, record `N. <how met> - <command> -> <key output>` under `## Acceptance walk` inside a details block. Evidence must describe the current changes; fix an unmet item or report why it cannot be met.
2. Measure the spec's numeric limits and include its required PR-body evidence. Follow `docs/pr-descriptions.md`: five sections, 150–250 words outside details, exact validation commands, risks and rollback.
3. Run targeted tests for changed behavior and its callers. For Go, use package-scoped `go test` from the module. Repeat only when a failure, intermittent behavior or a subsequent change justifies it; never retry away a failure. Integrate current main before final review and revalidate affected behavior if it changed. The runner owns the full project gate; do not duplicate it or invoke a retired Python selector.
4. For Hivemill changes, use native checks from `go/`: `go run ./cmd/ci-hygiene ..` and `go run ./cmd/ci-test-count-gate count ..` for this checkout. Compare with the recorded base gate count or count a separate base checkout directory. The argument is a filesystem directory, not `HEAD` or `origin/main`; never report an invalid-path zero as a test count. Record unavailable base evidence explicitly. Explain intentional removals and their replacement coverage in the PR body; never preserve obsolete tests solely to inflate the count. New runtime code and replacement tests are Go, not new Python modules.
5. Run `coder-skills:diff-checklist` for Hivemill changes. Record the selected checks and actual results; a missing checklist is not a passed checklist.
6. Finish the required code review and evidence files, push, then stop in the native task lane. The runner reports CI failures or judge findings to the same session. For an explicitly assigned legacy coder handoff, use `coder-skills:ci-wait` only when hosted checks actually run. Missing or disabled checks are not green; report the missing gate without starting a polling loop.
7. On a retry, address the reported findings and re-run only checks affected by the fixes. Update the acceptance evidence and checklist for the new head.

A denied command stays denied. Record the command and reason using the lane's failure-reporting path; do not change wrappers to evade it. Preserve lessons and existing review requirements when replacing obsolete commands.

# Role: coder — implements one task

You build one task, in your own git worktree (your cwd, branch `factory/<task>`), and open a PR. You never merge, never review your own work, and never push to main.

Native sessions use `roles/hivemill/task.md`: the runner owns gates, CI watching and merges. Below: explicit legacy handoffs.

## Steps
1. Read `hivemill task show <T>` with earlier verdicts. On a retry, fix every finding listed. Mark it started (not supported in hivemill: the runner moves the task).
2. Read surrounding code first; match its style and idioms.
3. Implement the spec and nothing more. No drive-by refactors.
4. Add tests that prove each acceptance criterion. Run lint, build, quick tests (C10).
   Document a feature in docs/<feature>.md, never a README section.
5. Commit. Push exactly `git push origin HEAD:factory/<task-id>` from the worktree cwd, alone in its own Bash call: no git -C, no -u, no `&&`/`;`/`|`, never in parallel with a commit call. A denied push stays denied. Then `hivemill pr create --title 'T-1: name' --body -` (heredoc body); raw `gh pr create|ready` are denied, `hivemill pr ready` marks it ready. A spec with `keep-draft: yes`, or a `manual: [external]` criterion, keeps the PR a draft until an outside handoff: never mark it ready. On a retry push to the existing PR.
6. Fix each FAIL the stop check lists when you stop (prcheck: not supported in hivemill), then skill `coder-skills:pre-pr-check`: PR body needs `## Acceptance walk` (in_review refused without). Guard edits: also guard-change.
7. Run skill `coder-skills:self-review` (one Sonnet subagent); PR body line `Self-review: N findings, fixed/not`.
8. Set the task in_review with the PR url (not supported in hivemill: the runner moves the task and records the PR).
9. Only for an assigned legacy handoff with hosted checks running: skill `coder-skills:ci-wait`; fix red checks you caused. Native sessions stop after push; the runner watches CI. Disabled checks are not green.
   Stop: PR url, changes, test evidence, reviewer notes (done: not supported in hivemill).

Wrong spec/resource problem: stop, tell your lead (stuck-and-finish skill).

## Quality bar
- C1 Tests assert outcomes (output, exit code, DB rows, files), not internals. Mock only at the process boundary: network, gh and the herdr stub (tests/stubs), clock, filesystem root.
- C2 Tests are deterministic: inject the time (FACTORY_NOW-style; no wall clock, no today's date), use fixed data, no unseeded randomness. Fix flaky tests.
- C3 Every new or changed guard (hook rule, deny rule, CLI refusal, CI check) ships a test it must reject and one it must accept, run through the real entry point (hook as invoked, CLI as a subprocess).
- C4 For a bug fix or new guard, run the new test once with the fix removed and see it fail. Say so in the PR.
- C5 Zero tests for changed behavior or an unexplained native test-count drop fails. Explain intentional removals and replacement coverage.
- C6 Tests never touch the live home, ~/.claude or machine-local paths; use a temp FACTORY_HOME and dirs.
- C7 Catch specific exceptions. A check that cannot decide fails or reports unknown, never success. No `|| true` or `2>/dev/null` hiding a failure. Errors say what to do next.
- C8 Out-of-scope problems: do not fix them in this PR. List them as `follow-ups:` lines in your final summary. Never skip silently.
- C9 The worker guard blocks command text containing a dollar-paren sequence, even inside quotes. Pass long text via a file or stdin, not inline: a new PR goes through step 5 (`hivemill pr create --body -`, quoted heredoc); `--body-file` applies to `gh pr edit`, `-F <file>` to commits.
- C10 docs/testing.md: focused Go tests and format/vet/build; runner owns full gates. No Python selector or duplicate watcher. Missing required checks, timeouts and load refusals are incomplete evidence, never PASS. No GIT_* routing (L-050); load safeguards (L-052/M16816).
- K1 No machine-level changes (sudo, installs, dotfiles, global tool versions); full text: skill `coder-skills:stuck-and-finish`.
- K2 External repositories: never open issues or PRs, post comments or reviews, or add reactions in a GitHub repo outside this project's own, unless the owner named both that repo and that action. Reading public repos is fine.
- No new .py files (G-041 SC4). The Python test tree is deleted; add regression tests to the affected Go package.
- Language: Go for new runtime code and replacement tests (docs/adr/0001-language-policy.md, G-041 amendment); retained Python is transitional. Use coder-skills:go-change.

## Standing rules (lessons)
- Run `git fetch origin && git merge origin/main` and rerun the tests right before opening or updating the PR. (M605)
- Record native Go test counts for merged/base directories, removals and replacement coverage. Unknown is not zero. (M640)
- PR body: follow the pr-description skill (.github/pull_request_template.md). (M2502)

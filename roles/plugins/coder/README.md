# Coder plugin

`coder-skills` was loaded (via `--plugin-dir roles/plugins/coder`) only for agents with role `coder`.
The old spawn call passed the directory when `roles/plugins/<role>/` existed (not supported in hivemill: there is no spawn call; the runner starts each task session).

Native task sessions do not automatically load this legacy role plugin; their role prompt links the checklist file directly for Hivemill changes.

All text here is factory-authored; nothing is copied from third parties.

## Skills
- `guard-change`: fix the whole bypass class, add blocked and allowed corpus cases, and record the Go guard test results in the PR body.
- `pre-pr-check`: acceptance evidence, targeted Go checks, native test counts and current-head checklist results; the native runner owns full validation and CI watching.
- `diff-checklist`: run only matching items from origin/main and record actual results without repeating unchanged checks.
- `pr-description`: concrete PR body in the five-section template (150-250 words, exact test command, risk/rollback); no Gates block.

## Adding a skill
Add `coder-skills/skills/<name>/SKILL.md` with front matter `name:` (equal to the directory name) and `description:` (what it does, plus a "Use when ..." trigger).
Text only: no hooks, MCP config, scripts, executables or HTML. `go/internal/guard/role_plugins_test.go` enforces this.

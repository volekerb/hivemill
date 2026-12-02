# Coder plugin

`coder-skills` is loaded (via `--plugin-dir roles/plugins/coder`) only for agents with role `coder`.
`factory spawn` passes the directory when `roles/plugins/<role>/` exists.

All text here is factory-authored; nothing is copied from third parties.

## Skills
- `guard-change`: fix the whole bypass class, add blocked and allowed corpus cases, and record the Go guard test results in the PR body.
- `pre-pr-check`: before in_review, `factory done` or a retry push: evidence every spec and acceptance item in the PR body, measure numeric limits, 3x test runs plus the affected-tests run (ci/affected.py) on the merged tree, CI green, no duplicate defs.
- `pr-description`: concrete PR body in the five-section template (150-250 words, exact test command, risk/rollback); no Gates block.

## Adding a skill
Add `coder-skills/skills/<name>/SKILL.md` with front matter `name:` (equal to the directory name) and `description:` (what it does, plus a "Use when ..." trigger).
Text only: no hooks, MCP config, scripts, executables or HTML. `go/internal/guard/role_plugins_test.go` enforces this.

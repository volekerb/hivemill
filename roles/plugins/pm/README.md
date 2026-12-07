# PM plugin

`pm-skills` was loaded (via `--plugin-dir roles/plugins/pm`) only for agents with role `pm`.
The old spawn call passed the directory when `roles/plugins/<role>/` existed (not supported in hivemill: the pm role is not spawned).

All text here is factory-authored; nothing is copied from third parties.

## Skills
- `audit-scope`: what the goal audit must not redo (moved out of `roles/pm.md`).
- `plan-quality`: shared-contract consumers, two-way guard acceptance and shared-file ordering in plans and specs.

## Adding a skill
Add `pm-skills/skills/<name>/SKILL.md` with front matter `name:` (equal to the directory name) and `description:` (what it does, plus a "Use when ..." trigger).
Text only: no hooks, MCP config, scripts, executables or HTML. `go/internal/guard/role_plugins_test.go` enforces this.

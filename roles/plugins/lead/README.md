# Lead plugin

`factory-lead` is loaded (via `--plugin-dir roles/plugins/lead`) only for agents with role `lead`.
The old spawn passed the directory when `roles/plugins/<role>/` exists, so persistent leads picked it up when they were relaunched. The lead role is not spawned now (not supported in hivemill: there are no leads and no teams).

All text here is factory-authored; nothing is copied from third parties.

## Skills
- `spec-change`: change a running worker's spec, acceptance or scope.
- `worker-brief`: checklist before every spawn.
- `pr-triage`: what to check before blaming CI for a stuck or red PR.
- `fix-loop`: retries, no-work stalls, nit-only findings and diagnosis before the third attempt.
- `blocked-worker`: answering a worker stuck on a permission dialog (L-021).
- `park`: hand the pane back by parking (not supported in hivemill: there are no leads and no panes to hand back) when the next step is queued or the goal waits; what to check first and what to write.

## Adding a skill
Add `factory-lead/skills/<name>/SKILL.md` with front matter `name:` (equal to the directory name) and `description:` (what it does, plus a "Use when ..." trigger).
Keep it imperative with exact commands, under about 60 lines.
Text only: no hooks, MCP config, scripts, executables or HTML. `go/internal/guard/role_plugins_test.go` enforces this.

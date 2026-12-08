# Per-role plugins

> Describes the old chat-agent roles, kept to try and unsupported ([roles.md](roles.md)). It is not part of `hivemill`; commands and pages it names may no longer exist.

`factory spawn` passes `--plugin-dir roles/plugins/<role>` to an agent when that directory exists, so a role loads only its own text-only skills (today `coder`, `director`, `lead`, `pm`, `researcher`, `reviewer` and `staff-engineer`). Plugins contain no hooks, MCP config, scripts or HTML; `go/internal/guard/role_plugins_test.go` enforces this. Persistent agents pick up a new plugin when they are relaunched. To add a skill, follow `roles/plugins/AUTHORING.md`; `go/internal/guard/skill_authoring_test.go` lints every SKILL.md front matter.

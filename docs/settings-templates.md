# Role settings templates (G-012 T-B2)

Claude Code permission rules are prefix strings with no `~` or env expansion, so the per-role settings need absolute paths. They are no longer tracked with the owner's paths: `roles/settings/<role>.json.in` are templates, and `factory` renders them.

## Tokens

| Token | Rendered as |
|---|---|
| `@FACTORY_LIVE_HOME@` | the live factory home (`LIVE_HOME`, derived from the passwd entry, see `docs/worker-guard.md`) |
| `@FACTORY_HOME_DIR@` | the passwd home directory of the user running factory |
| `@FACTORY_USER_CONFIG@` | `<home dir>/.config`; `<user config>/factory/live_home` is the file `factory init --live-home` writes |

The values are absolute, so an Edit/Write/Read rule is written `Edit(/@FACTORY_LIVE_HOME@/db/**)`: one leading slash plus the absolute path gives the `//abs/path` form Claude Code wants. A Bash rule uses the token without the extra slash.

## Rendering

`render_settings(role)` in `bin/factory` substitutes the tokens, checks that the result is valid JSON with no `@FACTORY_` token left (otherwise it exits 3 and nothing starts), and writes `<run>/settings/<role>.json` atomically (tmp file, rename, mode 0644). It runs on every spawn and relaunch, in `factory up` and in `factory init`, so a tampered rendered file is overwritten at the next launch. The `--settings` value of every agent is that path. It still ends in `/settings/<role>.json`, which is what the `/proc` role detection (`_ancestry_worker`) and the flagless check match on.

Every template denies Edit/Write on `<live home>/run/settings/**`, so no agent can edit the rendered files. Every worker role also denies Edit/Write on `<user config>/factory`, `<user config>/factory/**` and `<user config>/factory/live_home`.

The worker-guard hook command is an absolute path inside the live checkout: `sh <live home>/roles/hooks/worker-guard ...` (the shim) for the 10 worker templates, `python3 <live home>/roles/hooks/worker-guard.py --hq` for boss, director and lead: the hook trusts the root it was started from, so it is never a worktree or a relative path.

T-0356 (M22079): the 10 worker templates (cleaner, coder, evaluator, judge, pm, qa, researcher, reviewer, scout, staff-engineer) call the `sh` shim, so the `guard_impl` flag takes effect without a relaunch. The 3 HQ templates (boss, director, lead) keep the direct Python hook. Old -> new, worker lines only (27 lines, `--role <role>` and the matchers unchanged):

```
old: python3 <live home>/roles/hooks/worker-guard.py --role <role>
new: sh <live home>/roles/hooks/worker-guard --role <role>
HQ (unchanged): python3 <live home>/roles/hooks/worker-guard.py --hq
```

Agents pick the new settings up on their next spawn or relaunch (docs/updating-persistent-agents.md); with the flag at its default (`python`) the behaviour is the same. The planned SETTINGS-LOOSENED lines (a replaced hook command reads as "hook removed") are listed in `ci/allow_loosen_g016_shim.json`. Why HQ stays on python3: see docs/worker-guard-go.md.

## Legacy path (compat)

Panes started before this change run `claude --settings <live>/roles/settings/<role>.json`. The sync pull deletes those tracked files, so the tick (every run) and the sync pull also render each role to that legacy path. The files are gitignored. This is marked `# compat: legacy --settings path (G-012 T-B2)` in `bin/factory` and goes in a later cleanup task.

## Reviewing a settings change

Since T-2255 (owner 2026-12-01) CI runs no Python tests and no guard comparison jobs: the `SETTINGS-LOOSENED` report below is not produced on pull requests, so read the template diff itself.

Edit the `.json.in` file. The PR CI `guard-diff` job's real-corpus step runs `ci/guard_diff.py` against the base and prints `SETTINGS-LOOSENED <role> deny removed: <rule>` for a removed deny rule, an added allow rule or a removed hook, and `SETTINGS-TIGHTENED` for the reverse (see `docs/guard-diff.md`). Native retained-template tests use the test renderer in `go/internal/guard/settings_render_test.go`; `go/internal/guard/template_contracts_test.go` covers template permissions, hook arguments, and the Go-only shim.

Every worker-guard hook entry in the ten worker templates (all but boss, director, lead) sets `"timeout": 120` and `"onFailure": "block"`, so a hook that hangs or crashes denies the tool call instead of letting it through (Claude Code >= 2.1.295). The guard-diff compare reports that change as `SETTINGS-LOOSENED ... hook-timeout removed` (the timeout line goes from empty to 120), so the PR lists those lines in `ci/allow_loosen_t0960.json`.

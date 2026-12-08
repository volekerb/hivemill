# Old-chain deletion map

Historical: describes a removed part; kept for reference.

**Status: done.** All steps are complete; step 7 (removing the roles and settings templates) was dropped by owner decision on 2026-12-01, so they are kept. The text below is the plan as written before the deletion.

What depends on the old chain, and the order in which it can be deleted. This is a map, not a change: nothing here deletes a file. It answers one question for each unit of the old chain: what imports it, executes it or tests it, and which part of the kept set needs it.

**Old chain** (to delete): the Python `bin/factory` CLI and tick, the Python web UI (`web/`), `scout/`, `skilleval/`, `retro/`, the Go port of the CLI (`go/cmd/factory`, `go/internal/cli`, `go/internal/tick`, `go/internal/factorytest/*` and the packages only they use), the `factory-*` systemd units, and the chat-agent files in `roles/`.

**Kept set**: `hivemill` (`go/cmd/hivemill`, `go/internal/hm`), `hivemill-install` (`go/internal/install`), `worker-guard` and its hook (`go/internal/guard`, `roles/hooks/worker-guard*`), the `ci-*` commands (`go/internal/citools/*`) and the remaining `ci/*.py`.

Counts come from `git ls-files` at the commit this page was written. Line estimates count lines changed that are not whole-file deletions.

## How the kept set reaches the old chain

Go imports: `go list -deps` over every kept `go/cmd/*` shows **no** import of `cmd/factory`, `cli`, `tick`, `factorytest`, `spawn`, `web`, `scout`, `skilleval`, `retro`, `factorydb` or `store`. The Go side of the kept set cannot be broken at build time by deleting those packages, with one exception (a test import, below).

The kept set still reaches the old chain by seven other routes. These are the edits the steps below have to make:

| # | Kept part | Reaches the old chain by | Needed edit |
|---|---|---|---|
| 1 | `hivemill-install` (`go/internal/install/install.go`, `plugins/hivemill/scripts/install.py`) | Symlinks `bin/factory` into `~/.local/bin`; runs `factory init`, `config`, `project`, `serve`, `up`, `agents`, `--version`; starts the `herdr-server`, `factory-tick`, `factory-serve` and `factory-up` units | Rewrite (about 250 lines; may be two steps) |
| 2 | `go/internal/macbox/envlist_test.go` | Imports `go/internal/sandbox` for `WorkerEnvPass`, `WorkerKeepEnv` | About 25 lines: inline the constants |
| 3 | `ci/release_check.py`, `go/internal/citools/releasecheck` and `tests/test_release_check.py` | Import or list `scout/agent_runtime.py`, `scout/cursor_harness.py`, `roles/hooks/cursor-guard-adapter.py`; `pythonRuleDirs` names `bin/`, `web/`, `scout/`, `retro/`; the smoke test runs `bin/factory` | About 60 lines |
| 4 | `ci/affected.py`, `ci/ci_tier.py`, `ci/tier_rules.json` (and its copies `go/internal/hm/assets/tier_rules.json`, `go/internal/citools/risktier/testdata/tier_rules.json`), `go/internal/citools/{affected,tier,risktier}` | Constants `bin/factory`, `bin/factory_cli.py`; tier globs for `scout/`, `systemd/*`, `roles/hooks/*`, `roles/*settings*` | About 40 lines plus matching tests |
| 5 | `.github/workflows/tests.yml`, `ci/remote_gate.sh`, `ci/remote_gate_driver.sh` | `py_compile bin/factory bin/factory_cli.py` and `bin/factory --help`; `tests.yml` archives `systemd/install.sh`; `install.yml` triggers on `systemd/**` | Under 30 lines; **T3** (workflow files) |
| 6 | `ci/guard_diff.py` and `tests/test_guard_diff.py` | Diff the allow, deny and hook rules in `roles/settings/*.json.in` and derive `--roles all` from them | About 150 lines; `roles/settings` cannot go first |
| 7 | `go/internal/tokens`, `go/internal/kit/spend/findings.go` | strings and comments name `web/prices.py`, `web/tokens.py`, `web/dbpath.py` | About 30 lines |

Also coupled (done: the launchd templates of the `serve`, `herdr-server`, `tick` and `up` jobs, which started old-chain commands, are deleted): the `hivemill launchd` command (`go/cmd/hivemill/admin.go`) is kept; `go/internal/launchd` is dead code (only its own test imports it). `go/internal/install/bootunits_test.go` reads the `launchd/` templates. `tests/harness.py` runs `bin/factory` as a subprocess and copies `scout/__init__.py`; 44 kept-code test files name `bin/factory`, `factory_cli` or `systemd` (list under "Tests" below).

### Literal strings: kept, or a one-line edit

These name the old chain only as text. They do not import or run it.

| Where | Status |
|---|---|
| `ci/guard_corpus.json` (34 `bin/factory` command strings), `ci/allow_loosen_t0331.json` (`systemd/install.sh --dry-run`) | **Kept**: fixtures for guard rules |
| `go/internal/guard/testdata/commands_cases.json`, `frontend_golden.json`; `guard/commands.go:21` (`-mfactory_cli`), `guard/frontend.go:62` (`FactoryNames`), `guard/factory.go`, `guardexport.go` | **Kept**: the rules still block those spellings on old checkouts |
| `roles/hooks/worker-guard.py` (`FACTORY_NAMES`, lines 34, 36, 121, 348, 924, 1879, 1943, 1989, 2030) | **Kept**: guard rule text |
| `go/internal/hm`: `factorykeys.go`, `prcreate.go`, `scope.go`, `init.go` (comments), `prbody.go` (runner allowlist has `factory`), `risk.go` (project name), `config.go` (`~/factory` home) | **Kept**: names of the project and its checkout, not the CLI |
| `go/internal/tokens/index.go:149` (`~/.local/state/factory/workers`) | **Kept**: data path |
| `ci/risk_tier.py`, `ci/fresh_export.py`, `ci/state_load.py` | **One-line edit**: comments and docstrings only |
| `ci/shard_timings.json`, `ci/scrub_allowlist.txt`, `ci/scrub_history_allowlist.txt` | **Mechanical**: remove the entries of deleted tests |
| `go/internal/tokens` (`prices.go`, `attribute.go`, `tokens_test.go`), `kit/spend/findings.go:26` | **One-line edit** each: drop the `web/…` pointers |

## Units

### `bin/` (4 files)

`bin/factory`, `bin/factory_cli.py` (about 25,000 lines), `bin/flags.json` and `bin/cursor-commit-msg-strip.sh`.

- Imported or executed by: `go/cmd/factory` (Go port, same commands), `tests/harness.py` (subprocess), about 110 Python tests, `ci/demo_seed.py`, `ci/screenshots.py`, `ci/freshbox_test.py`, `ci/install_container_test.py`, `ci/release_check.py`, `ci/remote_gate*.sh`, `tests.yml`, and `hivemill-install` (route 1).
- Kept set depends on it: routes 1, 4, 5. Kept guard code only names it (literal strings).
- Delete after: routes 1, 4, 5 are cut, and the tests that run it are gone.

### `web/` (33 files) and `go/internal/web` (215 files)

- Imports or executes: `web/` is imported by `bin/factory_cli.py` (serve, home) and `ci/web_render_bench.py`; the Go `internal/web` is imported only by `factorytest/scout`.
- Tested by: 35 Python tests (`test_web_*`, `test_adoption`, `test_goal_tokens`, `test_runtime_display`, `test_utilization`, `test_db_layout` and others), 28 files under `tests/fixtures` for the web, and the Go tests inside `internal/web`.
- Kept set depends on it: only the string pointers in route 7. `ci/affected.py` mentions `web.views` in a docstring.
- Related CI tools that go with it (10 files): `ci/web_render_bench.py`, `visual_qa.py`, `screenshots.py`, `demo_cdp.py`, `demo_record.py`, `demo_scrub.py`, `demo_seed.py`, `demo_stills.py`, `demo_tour.py`, `demo_video.py`.

### `scout/` (19 files), `go/internal/scout` (27 files)

- Imported by: `bin/factory_cli.py`, `web/`, `tests/harness.py`, `ci/release_check.py`; in Go `cli`, `cursorharness`, `retro`, `skilleval`, `factorytest/cursor`, `factorytest/s2cli/msgs`, `factorytest/scout`, `factorytest/skilleval1` and `skilleval2`.
- Tested by: no tests of its own since step 6b (see "Deletion steps"). Some kept tests still reach it through `bin/factory` or `tests/harness.py`.
- Kept set depends on it: route 3 (`release_check`, `releasecheck.go`, `test_release_check`) and `tests/harness.py`.

### `skilleval/` (27 files), `go/internal/skilleval` (9 files)

- Imported by: `bin/factory_cli.py`; in Go `cli` and `factorytest/skilleval1`, `skilleval2`.
- Tested by: no Python tests since step 6b.
- Kept set depends on it: nothing.

### `retro/` (3 files), `go/internal/retro` (5 files)

- Imported by: `bin/factory_cli.py`, `go/internal/cli`, `go/internal/tick`.
- Tested by: no tests of its own since step 6b; `roles/retro.md` and `roles/hooks/worker-guard.py` mirror tests (`test_worker_guard_retro_mirror`) stay.
- Kept set depends on it: `pythonRuleDirs` (route 3); the mirror test is a kept-edit.

### `go/cmd/factory` (3 files) and `go/internal/cli` (4,365 files, mostly testdata)

- Imported by: `factorytest/s2cli`, `cli/pydefaults`, `store`. Built by `factorytest/build.go:137` as the harness binary.
- Tested by: its own tests, and every test in `factorytest/*`.
- Kept set depends on it: nothing at build time. `tests.yml` runs `go build ./...` and `go test ./...`, so it needs no edit. `tests/test_guard_build.py` asserts `CLI_GO_CMDS_KNOWN` against it (kept-edit).

### `go/cmd/factory-forward` (2 files), `go/internal/forward` (5), `go/cmd/factory-go-version` (1), `go/internal/buildinfo` (2)

Self-contained leaves. `factory-forward` is named only in `bin/factory_cli.py`, `tests/test_spawn_precheck.py`, `tests/test_worker_gate.py` and `factorytest/s2cli/worker_gate_test.go`. `factory-go-version` and `buildinfo` use only each other. The kept set does not use them.

### `go/internal/tick` (123 files) and the packages only the old chain uses

- `tick` is imported by `cli` and itself.
- Old-only packages (files): `spawn` 112, `factorydb` 4, `store` 10, `digest` 7, `schedule` 6, `herdr` 4, `holdexpiry` 4, `identity` 3, `stuckpr` 3, `spendalert` 2, `agentruntime` 2, `cursorharness` 2, `launchd` 2, `sandbox` 26, `kit/clean` 24 (`fsx` 9, `procx` 15).
- Kept set depends on them: only `macbox` through `sandbox` (route 2). `go/internal/launchd` is unused by the kept set.
- Kept internal packages that stay: `blockcond`, `cdp`, `checklist`, `citools/*`, `freshdarwin`, `gate`, `ghx`, `gitx`, `gowrap`, `guard`, `hm`, `install`, `kit/spend`, `lanecheck`, `langshare`, `macbox`, `macfacts`, `machinesync`, `nonewpy`, `prflow`, `shlex`, `tokens`.

### `go/internal/factorytest/*` (221 files)

Root files (`build.go`, `doc.go`, `env.go`, `ported.go`, `ported_*.txt`, `testdata`) plus these subpackages (files): `cursor` 11, `guard1` 42, `guard2` 10, `guardtools` 4, `installer` 11, `s2cli` 50 with `msgs` 14, `restier` 4 and `tasks` 17, `sandbox1` 12, `sandbox2` 10, `scout` 12, `skilleval1` 19, `skilleval2` 11, `stub` 4.

- They import `cli`, `tick`, `spawn`, `web` and `scout`. `cli`, `tick`, `holdexpiry` and `spendalert` tests import them back, which makes a test-import cycle: these packages go in one step.
- Kept set depends on it: **coverage only**. `guard1`, `guard2`, `guardtools` and `installer` are Go ports of Python tests for `internal/guard` and `internal/install`, run through the `cmd/factory` harness. Deleting them removes that coverage for the kept guard and installer. Their useful cases must be moved into `go/internal/guard` and `go/internal/install` tests first, or accepted as lost. This is the largest judgement call in the plan.

### `systemd/` (15 files) and `launchd/` (4 files)

- Delete: `factory-serve.service`, `factory-tests.service`, `factory-tests.slice`, `factory-tick.service`, `factory-tick.timer`, `factory-up.service`, `herdr-server.service` (7 files). The `serve`, `herdr-server`, `tick` and `up` templates in `launchd/` are already deleted.
- Keep: `hivemill.service`, `hivemill-digest.service` and `.timer`, `hivemill-health.service` and `.timer`, `hivemill-litestream.service`, `litestream.yml.in`, `install.sh`.
- `install.sh` stays as a file but loses the factory unit lines. Its kept consumers: the guard `install_dry_run` rule (T-0331), `ci/guard_diff.py`, `ci/remote_gate_driver.sh`, `tests.yml`, `install.yml`, `test_install`, `test_hivemill_install`, `test_worker_guard`.

### `roles/` (156 files)

- Delete: the role prompts `roles/{boss,cleaner,coder,_common,director,evaluator,judge,lead,pm,qa,researcher,retro,reviewer,scout,staff-engineer}.md` (15), `roles/plugins/*` (114), `roles/settings/*.json.in` (14), `roles/cursor/coder.md` (1), `roles/workflows/*.js` (2), `roles/hooks/boss-inbox.py` and `cursor-guard-adapter.py` (2).
- Keep: `roles/hivemill/*` (6), `roles/hooks/worker-guard` and `worker-guard.py`.
- Kept set depends on it: `roles/settings` (route 6), tier globs (route 4), and the guard Go package, which holds ports of `cursor-guard-adapter.py` and `boss-inbox.py` and lists `roles/settings` in its protected trees. Those Go ports must be checked before the Python files go.

### Tests (`tests/`, 407 Python files)

150 files named an old unit before step 6b, which deleted the scout, skilleval and retro groups. By group: about 35 web, 21 scout, 10 skilleval, 2 retro, 38 other old-chain (`test_cli_*`, `test_serve_*`, `test_gate*`, `test_task_*`, `test_judge_*`, `test_hc_*`, `test_tick_phase_timers` and others), and 44 kept-code tests that need a small edit rather than deletion: `harness.py`, `_slot.py`, `test_guard_impl`, `test_guard_build`, `test_guard_diff`, `test_guard_factory_cli`, `test_worker_guard*`, `test_affected`, `test_ci_tier`, `test_risk_tier`, `test_release_check`, `test_publish_repo`, `test_install`, `test_hivemill_install`, `test_shard`, `test_scrub_scan`, `test_public_repo_safety`, `test_no_duplicate_defs`, `test_git_env_hermetic`, `test_live_checkout_deny`, `test_settings_templates`, `test_role_settings`, `test_gate_shards`, `test_slots`, `test_workflow_by_name`, `test_prcheck`, `test_priv_guard`, `test_flags`, `test_version`. Stubs for `gh`, `hc`, `herdr` and `ssh` are 4 files under `tests/stubs`. Confirm the groups with `git grep` before each step; they are by name.

**Step 6c is done** (the CLI-test part of step 6, split off ahead of steps 2 to 5 to cut CI time early): 152 test files whose only subject was `bin/factory`, `bin/factory_cli.py` or the old tick are gone, with 2 herdr fixtures. The counts and test names elsewhere on this page date from before that. Some of them used `web/` or `scout/` as setup for the CLI. The web, scout, skilleval and retro suites were retired in steps 6a and 6b. This step retained files that also asserted something else (`tests/harness.py`, files under `roles/`) or that a kept test imported or listed; step 6d (T-2274) deleted the rest of `tests/`. The smoke-set default (`ci/affected.py`, `affected.go`, `bin/factory_cli.py`, `bin/flags.json`, `defaults_gen.go`) and `ci/scrub_*allowlist.txt` still name some deleted files; the smoke run skips a missing file.

## Deletion steps

Each step leaves `main` green: it deletes a layer only after everything that imports or runs it is gone or edited. "Edits" is the estimate of changed lines that are not whole-file deletions. Steps 2 and 3 touch `.github/workflows` (**T3**). The Python trees go last because `bin/factory_cli.py` imports `web` at the top (`from web import dbpath`) and `scout`, `skilleval`, `retro` lazily, and about 110 tests run `bin/factory`. The Go packages `scout`, `skilleval`, `retro` go after `go/internal/cli`, which imports them.

1. **Leaves.** Delete `go/cmd/factory-forward`, `go/internal/forward`, `go/cmd/factory-go-version`, `go/internal/buildinfo`. Files: 10. Edits: about 20 (drop the forward cases from `test_spawn_precheck`, `test_worker_gate`, `worker_gate_test.go`). Workflows: no.
2. **Cut the kept set from `bin/factory` and `scout/`.** Remove `bin/factory` from `tests.yml` (py-compile, `--help`), `remote_gate.sh` and `remote_gate_driver.sh`; replace the `BIN` constants in `ci/affected.py`, `ci/ci_tier.py`, `tier.go`, `affected.go`, `risktier` and the three `tier_rules.json` copies; cut `scout` out of `ci/release_check.py`, `releasecheck.go` and its tests, `tests/harness.py` and `test_release_check`; edit `tests/harness.py`'s `FACTORY_IMPL` switch. Files: about 20 edited, 0 deleted. Edits: about 220. Workflows: **yes, T3** (`.github/workflows/tests.yml`).
3. **Rewrite `hivemill-install`.** Remove the `factory` symlink, the `factory init|config|project|serve|up|agents` calls and the old unit starts from `go/internal/install/install.go` and `plugins/hivemill/scripts/install.py`; remove the factory unit lines from `systemd/install.sh`; fix `install.yml` triggers; adjust `test_install`, `test_hivemill_install`, `ci/freshbox_test.py`, `ci/install_container_test.py`, and `go/internal/install/bootunits_test.go`. Files: about 10 edited. Edits: about 280. Split in two if it passes 300: (3a) Go install and its tests, (3b) the shell, Python shim and CI scripts. Workflows: **yes, T3** (`install.yml`).
4. **Go outer layer.** Delete `go/cmd/factory` (3), `go/internal/cli` (4,365), `go/internal/factorytest` (221) and `go/internal/web` (215, imported only by `factorytest/scout`). Before this step, move or drop the `guard1`, `guard2`, `guardtools` and `installer` coverage as decided above. Files: 4,804. Edits: about 40 (`test_guard_build`'s `CLI_GO_CMDS_KNOWN`, `tests/test_tmp_leftover_sweep.py`). Workflows: no (`go build ./...` and `go test ./...` need no edit).
5. **Go inner packages.** Delete `go/internal/tick` (123), `spawn` (112), `scout` (27), `skilleval` (9), `retro` (5), `factorydb` (4), `store` (10), `digest` (7), `schedule` (6), `herdr` (4), `holdexpiry` (4), `identity` (3), `stuckpr` (3), `spendalert` (2), `agentruntime` (2), `cursorharness` (2), `sandbox` (26), `kit/clean` (24) and `launchd` (2; dead code, only its own test imports it). Keep the `hivemill launchd` command (`go/cmd/hivemill/admin.go`) and the `launchd/` daemon, digest, health and obs plist templates (the serve, herdr-server, tick and up templates are already deleted). Files: about 375. Edits: about 30 (`macbox/envlist_test.go`). Workflows: no.
6. **Python chain, role files, units.** Delete `bin/` (4; check users of `bin/cursor-commit-msg-strip.sh` first), `web/` (33), `scout/` (19), `skilleval/` (27), `retro/` (3), the remaining old-chain tests (steps 6a and 6b retired the web, scout, skilleval and retro tests and fixtures), the old CI tools (`demo_*`, `web_render_bench.py`, `visual_qa.py`, `screenshots.py`, `profile_baseline.py`; 14), the 7 `factory-*` and `herdr-server` units, roles files (`roles/*.md` 15, `roles/plugins` 114, `roles/cursor` 1, `roles/workflows` 2, `roles/hooks/boss-inbox.py`, `cursor-guard-adapter.py`) and `tests/stubs` if unused. Files: about 390. Edits: about 150 (`tokens` and `kit/spend` strings, `ci/affected.py` docstring, `test_guard_factory_cli.py`, `test_worker_guard*`, scrub allowlists, `ci/shard_timings.json`). Workflows: no.
   - **6a, retired web tests and their obsolete visual-QA tool.** Deleted: the tests whose only subject is `web/` or `ci/{screenshots,visual_qa,web_render_bench,demo_seed,profile_baseline}.py` (36 files) and the web fixtures `tests/fixtures/{web,web_tokens,adoption,context}` (28 files); edited 10 kept tests that imported `web`. The obsolete `ci/visual_qa.py` tool is also removed because it imported a deleted test module; other sources stay for step 6. Some deleted files also tested old-chain code in `bin/` that still ships until step 6: `test_utilization.py` (`factory res` utilization lines, tick sampling), `test_web_server.py` (the `factory serve` bind refusal) and the `web/tokens.py` tests (goal token tallies). Until then `web/` and these tools have no tests of their own, `ci/affected.py` (`QUICK_SKIP`) and the scrub allowlists still name deleted files.
   **6b (done early, T-2247).** The Python tests whose only subject was `scout/`, `skilleval/` or `retro/`, their fixtures, and their `ci/shard_timings.json`, scrub allowlist and lint-list entries are gone, so CI is shorter before the source goes. The source trees stay until step 6. Shared sandbox test setup moved to `tests/sandbox_prep.py`.
   **6d (done early, T-2274; owner 2026-12-07: "remove tests on python -- we don't need to run them for the deletion").** The whole Python `tests/` tree (52 files) is deleted without porting and without a final run. The only files a kept Go test read moved to `go/internal/guard/testdata/` (`public_text_corpus.json` and `claude_prompts/`). `ci/shard_timings.json` is `{}`; `ci/scrub_allowlist.txt` lost its `tests/` entries. `ci/scrub_history_allowlist.txt` keeps them, because the history scan still reads those blobs in old commits. `tests/` paths in `ci/guard_corpus.json` and the guard tests are command-text fixtures, not readers, and stay. The `ci/*.py` tools that read `tests/` (`shard.py`, `affected.py`) stay for their own tasks.
   **6e (done, T-2250).** `bin/`, `web/`, `scout/`, `skilleval/`, `retro/` and the 7 old units (`systemd/factory-*`, `herdr-server.service`) are deleted. No tracked file ran `bin/cursor-commit-msg-strip.sh`, so it went too; a cursor task clone made by the old spawn still has a `.git/hooks/commit-msg` that runs it, so delete such a clone (or its hook) rather than commit in it. `systemd/install.sh` now removes the retired units' links and `.wants` links when they point into its checkout, and warns about any of them still running without stopping it (stop it by hand with `systemctl --user stop <unit>`, which works after the unit file is gone, unlike `disable`; `docs/operations.md` and `SETUP.md` still describe these units, `plugins/hivemill/skills/web` still names `factory` commands and the guard's block messages still advise `factory msg`, all left for a later task; the Go installer does not do this cleanup, and installed copies of `hivemill.service` keep their old `After=` line until it runs again); a `~/.local/bin/factory` link to the deleted `bin/factory` is left for the owner to remove. `roles/hooks/boss-inbox.py`, `cursor-guard-adapter.py` and `tests/stubs` were already gone; the `roles/hooks/boss-inbox` and `cursor-guard-adapter` sh shims call the Go guard and stay. Owner 2026-12-01: `roles/*.md`, `roles/plugins`, `roles/cursor`, `roles/workflows`, `roles/settings` and all skills stay for people who want to try the old roles. Path patterns in tier rules, size-class and release-check tests and guard command fixtures are text, not readers, and stay. Left for later tasks (outside this step's files): `SECURITY.md` and `THIRD_PARTY.md` entries for `bin/factory`, `scout/nsbox.py` and `web/static`, the `scout/nsbox.py` line in `ci/scrub_allowlist.txt`, the `web.views` example in the `ci/affected.py` docstring, the scout bullet of the setup skill, the unused `--no-scout` installer flag, the `factory tick` advice in `docs/worker-guard-go.md`, the step-6 comment in `legacy_contract_test.go`, and a `/bin/` line in `.gitignore` for the binaries the installer builds there.
7. **Settings templates.** Delete `roles/settings/*.json.in` (14) after replacing the `--roles all` derivation in `ci/guard_diff.py` and its tests (route 6). Files: 14 deleted, about 4 edited. Edits: about 150. Workflows: no (check the `tests.yml` guard jobs that call `guard_diff`; if one lists a `roles/settings` path, mark this step **T3**).
8. **Docs.** Delete or archive the pages under "Legacy pipeline (paused)" in `docs/README.md` and fix the index. A separate pass; it does not change code.

Order is forced by: delete a layer only after its importers; delete `factorytest` as one unit (test-import cycle); do steps 2 and 3 before `bin/` and the units go (step 6); step 4 before step 5. Step 1 is independent.

## Step 5b completion

The unused `go/internal/spawn` and `go/internal/sandbox` packages are removed.
The guard suite still renders every retained role settings template using a test-only
renderer in `go/internal/guard/settings_render_test.go`, including JSON escaping,
invalid-JSON refusal and unknown-token refusal. No role templates or guard rules
were removed. The current runner owns session launch and isolation.

## Retained validation callers (T-2249)

The release checker now builds and tests the Go runner and Go public-text guard.
The old demo seeder, screenshot/video tools, web renderer benchmark and Python release
checker are retired with their dedicated tests. Current observability screenshots use
`ci/obs_screens.sh`; the browser release pin remains independently recorded under
`go/internal/cdp/testdata/`. The retained environment helper still has its own tests.
The Go inbox-hook tests use explicit outcomes rather than the Python reference.

T-2249 continuation: `hivemill affected --run` now executes Go tests directly;
its runtime no longer imports the Python load gate or unittest runner. The
optional legacy tier smoke configuration is read through the Go SQLite driver.
Legacy source-selection helpers and their parity coverage remain until their
classification consumers migrate. This does not yet complete T-2249.

T-2249 continuation: the Go test-count command no longer imports Python unittest
modules. Its count/check tests use native fixtures and explicit expected verdicts;
the legacy Python script remains until the old gate harness callers are removed.

T-2249 continuation: removed `go/cmd/ci-shard` and its private implementation and
Python-parity tests. No current source, workflow, installer, or runtime caller
remained; only the historical changelog named the command. Current CI and remote
gates run Go packages directly. The Python shard harness is a separate remaining
cleanup item, not an active dependency of a Go executable.

T-2249 continuation: CI planning no longer reads Python test names, source
mentions, imports, or smoke configuration. Removed the unreferenced Python
module selector and its obsolete tests. The CI classifier uses native Go plans
and expected-outcome tests, including its trusted-base build. Shared Python
source parsing remains only for the separate risk classifier and must still be
addressed before declaring the migration complete.

T-2249 continuation: default risk rules now explicitly protect native gate,
merge, judge, configuration, state, installer, and CI-tool paths. Go and plugin
Markdown cannot take the docs-only tier. All existing sensitive paths,
definitions, thresholds, and test rules remain intact; removing obsolete
source-level rules is still a separate migration step. Repository, embedded,
and test-fixture rule copies are checked together.

T-2249 continuation: retired the Python PR gate and its five dedicated tests.
Neither live factory project configuration nor repository runtime/workflow code
called it. Native validation tests include a dependency change whose consumer
test fails; full-package execution replaces the old selective algorithm. The
local-gate guide now points to native validation and the owner-installed gate.

### Legacy gate-run test retirement

The retained `test_gate_run.py` suite has been removed. Its 38 cases exercised
`factory gate run/show/list`, director-role project updates, `gate_runs`, legacy
slot acquisition and Python fast-gate selection. These are legacy command and
storage contracts, not the current `hivemill gate` interface. No other test
imported its `GateBase` helper.

Current gate behavior remains covered by Go runner tests in `localjob_test.go`
and `cigate_test.go`: background execution, restart adoption, concurrency limits,
command/head changes, exit codes, bounded timeout retries, infrastructure holds
and owner escalation. The native affected-runner and baseline-helper suites
cover the current validation commands. This retirement does not claim one-to-one
compatibility with the old gate database or CLI. The remaining Python harness
and its callers still need retirement before deleting the legacy runtime.

### Legacy hierarchy and spawn tests

Retired `test_orgs.py` (36 collected cases), `test_lead_visibility.py` (7),
`test_model_routing.py` (11), and `test_cursor_pane_limits.py` (3). These exercised
legacy org-prefixed role spawning, hierarchy message routing, parked leads,
role-specific spawn/relaunch configuration and tick-to-director pane alerts.
No kept tests import their helper classes or functions. Roles, settings, skills
and their separate tests remain available for experimentation.

This does not remove current model or resource protections: Go runner tests
retain model/Fable refusal, planner settings, usage caps and multi-machine usage
selection. `go/internal/tokens/cursorlimits_test.go` retains the native pane-limit
parser cases. These native contracts replace the old orchestration path; they
do not promise compatibility with its org commands or team tables.

### Changelog CLI retirement

`ci/changelog.py` and its dedicated 16-test suite are retired. Native changelog
contracts retain CLI outputs and Unicode behavior; `release_test.go` covers
version/notes/upgrade/header rejection, range selection, modified/missing output,
private-path filtering, release-note links and release-workflow ordering. Ten
Python version/workflow tests moved to those native cases; the six legacy
`factory --version`/VERSION tests remain until that runtime is retired.
The unittest import probe now uses the retained scrub test module, and the
hermetic-Git probe no longer tries to import the deleted changelog module.
Historical risk-classification filenames are fixtures, not executable callers.

### State loader retirement

`ci/state_load.py` and its 14-test Python suite are retired. Native stateload
tests retain load/output, malformed input, live-home/line-ending and Unicode
contracts without Python subprocesses or skips. Additional checks preserve
existing modern/legacy DB bytes, refuse a live-home symlink, verify actual
event row counts including empty exports, and reject SQL-shaped column keys
without leaving a database. QA instructions and their prompt fixture now name
the native loader. The macOS fixture resolves its temporary-directory symlink
to match the loader's existing canonical-path output.
The loader now shares the exporter's dangling-link-aware resolver and refuses
resolution errors; a regression covers symlink loops as well.

### Publishing helper retirement

`ci/publish_repo.py` and its 25-test Python suite are retired. Native publishing
contracts retain all six request bodies/order and reference refusals. Additional
Go tests cover pre-call refusals, malformed frozen configuration/corrupt DB,
masked scrub errors, idempotent application, failure after the first write,
dry-run isolation and required-context names matching actual workflow jobs.
The optional docs-only check is not required protection metadata; a renamed
required Go job is detected. No metadata or live branch protection is changed.
Owner publishing instructions and the guard's diagnostic name the native tool.

### Fresh exporter retirement

`ci/fresh_export.py` and its 61-test Python suite are retired. Native coverage
now includes recorded output/commit/tree contracts; committed-ref/source
isolation; structure checks; published leak surfaces; unsafe names/gitlinks;
symlink containment; overlay collision; private-origin parsing and masking;
slug boundaries; exact history allowlists and owner-term precedence; identity
masking; Git working-tree encoding; usage and post-extraction cleanup.
Python-specific monkeypatch tests are replaced by actual refusal/cleanup cases
and direct structure mutations, not claimed as one-to-one implementation parity.
The full-source export check is an integration acceptance command: clone HEAD
locally, give that clone a synthetic private origin, then run `ci-fresh-export`
with a synthetic public slug and the committed history allowlist. It must report
zero unallowlisted hits; never publish the temporary result. This runs separately
from package tests so source-only release archives do not silently skip coverage.
Historical scanner allowlist entries remain for historical commits; no scanner
rule or protection is relaxed. Owner docs now use the native command.

### Retained mailbox reader

`hivemill inbox` reads an existing `messages` table without initializing either
runner or recreating legacy tables. It supports `--all`, `--peek`, `--full`,
`--limit`, `--show M123`, and privileged `--agent` inspection. Displayed messages
are acknowledged only for the caller's own mailbox; peek, show and another
recipient's mailbox never acknowledge. Stale STOP orders retain their earlier-pane
warning and acknowledgement audit in one transaction. Invalid timestamps remain
current orders. Missing identity is silent, ambiguous panes are not owners, and
registered panes cannot claim owner identity. Unlike the legacy command, reading
another recipient's mailbox explicitly requires owner, boss or director access.

This is preservation of existing mail, not a restored message-routing or agent
hierarchy. Fresh databases have no messages table and return an empty inbox;
missing databases are not created. The boss hook now uses this command through the source-validated Go guard.

### Boss inbox hook retirement

The Python boss hook and six dedicated Python hook/settings tests are retired.
The retained role template invokes a small shell wrapper around the Go hook.
Native outcome cases preserve empty/failure/Unicode/truncation/bad-input behavior;
wrapper tests cover missing/stale/crashing binaries and preserve the independent
permission shim's fail-closed behavior. A real Go hook-to-CLI-to-SQLite test checks
message injection, acknowledgement and a silent subsequent empty read. The four
legacy tick badge/nudge tests remain until their old orchestration is retired.

### Cursor adapter retirement

The Python Cursor adapter and its four dedicated suites (27 test methods) are
retired. The retained shell wrapper invokes the source-validated Go adapter;
legacy pilot/provisioning callers now generate `sh` commands to that wrapper.
Missing, stale, crashed, malformed-output or partial-allow failures produce a
Cursor denial and exit 2. Valid native decisions retain their event-specific
status and explanation. Permissions and source-stamp checks are unchanged.

The native 40-case corpus preserves payload/decision behavior. Additional tests
cover wrapper failures and real-binary dispatch; allow/deny/early-deny logs
without command content; absent/unwritable log invariance; boss-only MCP and
one forwarding call carrying role/HQ/path; and StrReplace/EditNotebook decoy
paths. This replaces Python subprocess and monkeypatch tests with native
protocol and integration checks. Role prompts and skills remain retained.

### Native lesson reads (lifecycle transition in progress)

`hivemill lesson list [--status open|applied|verified] [--role ROLE] [--json]`
and `hivemill lesson show L-001 [--json]` read the existing lessons, links and
history. Summaries retain link and recurrence counts; details include rules,
sources, application and verification metadata, evidence and ordered history.
Reads neither create legacy lesson tables nor change lesson state. A fresh
runner returns an empty list; malformed existing tables report an error.
Workers and the planner may list/show; this grants no lesson mutation commands.

This completes only the read path. Native add/edit/link/apply/verify/reopen and
post-merge lifecycle integration remain required before deleting the legacy
lesson implementation or its lifecycle tests. The historical schema fixture
records the source revision so migration tests can validate existing data.

### Native lesson creation and state changes

The native CLI now supports `lesson add --title TEXT --roles LIST --rule TEXT`,
`edit ID` with explicit title/roles/what/rule/source fields, `verify ID --evidence
TEXT`, and `reopen ID --reason TEXT [--source LIST]`. Rule, what, evidence and
reason also accept their corresponding `--*-file PATH` option (`-` reads stdin;
only one field may use stdin). Sources are validated and deduplicated; editing
appends sources and refuses no-op updates. Existing IDs and records are retained.

Owner, boss and director identities can mutate lessons; leads can add/edit/reopen
but cannot verify. Planner/task identities remain read-only, and unidentified
agent sessions or sessions claiming owner are refused. Each mutation and its
audit event commit together; an audit failure rolls back the state change.
Verification requires an applied lesson and evidence. Reopening increments
recurrences, clears verification fields and retains the prior application date.
Only a valid authorized add initializes missing lesson tables.

Link/apply and automatic post-merge application are still pending. There is no
native command to mark a lesson applied without the forthcoming merged-link
checks. Legacy lesson lifecycle tests remain until that integration is complete.

### Native lesson links and application

`hivemill lesson link ID (--task TASK|--pr URL) [--via METHOD]` and `lesson apply
ID [--note TEXT]` now validate application evidence. A task's done flag is not
proof: a successful non-evaluation native merged run supplies its PR and merge
time; only tasks with no native run may use a historical judge merge verdict.
Direct PR links query GitHub and require a matching canonical URL plus a valid
merge timestamp. Every link must be merged before application.

Application checks the lesson and link snapshot again inside its transaction,
then commits link stamps, applied state and audit together. Failures leave state
unchanged. Duplicate links are refused; adding new work to an applied or verified
lesson requires reopening first (stricter than the legacy CLI). Worker and planner
mutation restrictions remain; lead access includes link/apply but not verify.
Automatic post-merge application is still pending. Legacy lifecycle coverage is
retained until that integration and its failure/retry behavior are validated.

### Automatic post-merge lessons

Confirmed native merges stamp matching pending task or PR links and apply an
open lesson only when all its links have valid merge timestamps. Stamping,
application and the lesson audit event share a transaction. An error rolls back
the lesson update, logs `lesson.merge_failed`, and leaves the confirmed PR merge
unchanged. A subsequent runner pass finds pending links and persisted merged
runs, locks the task, rereads its current state and retries without GitHub calls
or new agents. Interrupted processes need no in-memory retry marker.

Replay is idempotent: only newly stamped links can trigger auto-application, so
an owner reopening a lesson is not undone by replaying the old merge. Multiple
links wait for the final confirmed merge; mismatched PRs and evaluation runs
cannot provide automatic proof. Existing completed links are not processed again.
Fresh databases without lessons remain untouched. Remaining legacy lesson tests
still cover old orchestration and should be audited before retirement.

### Native lesson digest

The native daily digest now includes new, applied and verified lessons, linked
PRs, verification evidence and current open/awaiting-verification counts. Both
Markdown and JSON expose this section. Unlike the old rolling-window digest,
changes use the native digest's selected local calendar day (inclusive start,
exclusive next midnight); backlog counts describe current state. Application
and verification dates are retained record fields, not a reconstruction of every
historical recurrence. Missing or empty lesson storage omits the section without
creating tables; malformed storage returns an error rather than hiding lessons.
Native tests cover date boundaries with timezone conversion, evidence formatting,
PR links, JSON counts, read-only behavior, empty storage and schema errors.
Legacy role-relaunch notifications are separate old-orchestration behavior; this
change does not recreate persistent-role dispatch or remove role templates.

The two old `DigestTests` methods and their date helper are removed in favor of
`TestDigestLessonsDayAndBacklog` and `TestDigestLessonsAbsentEmptyAndMalformed`.
The old `--goal` digest exclusion is not recreated: native digest has no goal
filter. The lifecycle, merge-hook and role-notification tests remain for their
separate coverage audit.

### Legacy lesson harness retirement

Removed the remaining 29 methods in `tests/test_lessons_flow.py` and its timing
entry after native lifecycle, merge reconciliation and digest coverage landed.
No kept tests import this file's helpers. Coverage mapping:

| Retired group | Native coverage or retirement reason |
| --- | --- |
| LifecycleTests (8) | `lesson_change_test.go`, `lesson_links_test.go`, and CLI `lesson_test.go`: help/usage, historical records, links/merge evidence, apply/verify/reopen, validation and permissions. |
| JudgeHookTests lesson cases (5) | `lesson_merge_test.go`: multi-link application, unrelated merges, output stability, rollback, preserved merge outcome and restart retry. Native failure tests inject audit failure, not the retired role-files query failure. |
| JudgeHookTests role notices (8) | Retired old judge-to-director/boss persistent-role relaunch notifications, including hook-versus-prompt file classification. Native runner does not run that hierarchy. |
| CollapseTests (8) | Retired old mailbox notice coalescing, unread/read distinction, relaunch-line preservation and notification helper failure. No equivalent hierarchy messaging is recreated. |

New native permission matrices exercise six mutation actions across 13 worker
and planner roles, both through the CLI and directly through Runner. Denials
leave lesson data unchanged and make no GitHub calls. Successful unrelated merges
leave a fully linked but unapplied lesson open. CLI help succeeds through the
global help handler; invalid arguments still fail. Current safety differences
remain intentional: task `done` alone is not merge evidence, native failed/eval
runs block historical fallback, apply updates are atomic, and linking applied
lessons requires reopening. Roles, settings, skills and native inbox remain;
retiring hierarchy notification tests does not delete those retained assets.

### Retired tick mailbox and serve-reaper tests

Removed `test_boss_mail.py` (4 tick-only cases) and `test_serve_reap.py` (20
cases), plus timing entries. No remaining test imports their fixtures. The
mailbox tests checked tick-driven pane badges and boss/director/lead nudges;
native inbox reading and acknowledgement remain covered by `internal/inbox`
and the native boss hook tests. Role templates and settings are retained.

The serve tests exercised the old Python `factory serve` TTL, stray-server
attribution, termination/escalation, live-home/MainPID/cgroup exclusions, PID
reuse and scan throttling. Native runner has neither that server nor the tick
reaper, so these are retired behavior, not claimed native parity. Current cleanup
protections remain in `hm/clean_test.go` (live or uninspectable processes, dirty
worktrees, unsaved commits and dry-run) and `hm/localjob_test.go` (owned job groups,
restart adoption, leftovers, unreaped wrapper and reused PID safety). These suites
are validated for this retirement. `docs/demo-data.md` is explicitly historical;
it must not direct operators to removed seed tools or old tick cleanup.

### Researcher role contracts without the legacy harness

`guard/researcher_role_test.go` preserves all three prompt/settings tests from
`test_researcher_role.py`: exact-once safety/source instructions, byte budgets,
and rendered settings for repository write/merge/spawn restrictions, web access,
research-directory editing and the researcher hook identity. The original three
Python checks passed before replacement; native tests use the existing Go
settings-template test renderer. Role and settings files are unchanged.

The seven old spawn/relaunch cases are retired with that hierarchy: per-task
research-directory allocation, spawn-time directory validation, explicit cwd,
relaunch and task requirements. This does not claim that native runner recreates
that role-specific allocation workflow. Retained native researcher guard cases
in `g2b_test.go` continue to exercise public clones, path confinement, symlink
escapes, write/secret restrictions and other-role isolation. The obsolete test
file and timing entry are removed; `sandbox_prep` stays because other tests still
import it. Researcher prompts, settings and research skills remain available.

### Staff-engineer role contracts without on-demand spawning

Retired `test_staff_engineer.py` (23 methods) and its timing entry. Four retained
settings/prompt methods passed in Python before replacement. Native
`guard/staff_role_test.go` preserves deny permissions, role identity, socket
matching, hook equivalence with reviewer except the role argument, no PR-comment
instructions, report/message guidance, prompt length and common escalation rules.
The old common-rule test also inspected `ON_DEMAND_CALLERS`; that source assertion
is retired with the old dispatcher, while the prompt restriction is retained.

Native `cmd/hivemill/staff_role_test.go` replaces the command-refusal safety check
with owner-operation denials and unchanged-data assertions. The other eighteen
methods cover retired spawn/model selection, on-demand messages, pane reuse,
queue claims, tick retries, persistence classification and claim-window timing.
Those mechanisms are not recreated. Current native role authorization applies
before command dispatch, including refusals of old spawn/judge/verdict commands.
No kept tests import this file's helpers. Retained role/settings/skill files and
production code are unchanged; native guard and CLI suites validate this change.

### Scout/evaluator native assets and guard contracts

Native `guard/scout_evaluator_role_test.go` preserves prompt existence/budgets,
common role-table entries, settings deny/allow baselines, role identity, socket
isolation and hook binding. The four original asset tests passed before their
replacement. The native hook cases preserve all five old guard-test groups:
agent-control refusal, scout command permissions, evaluator temporary-home
requirements, all 22 environment-token denial spellings and allowed temporary
home overrides, plus other-role isolation. These test guard decisions only;
allowing a historical command does not claim that its old runtime still exists.
No production guard rule, role, setting or skill changes.

Eleven methods are removed from `test_roles_scout_evaluator.py`: four asset and
five guard methods have native coverage; two old role/model-table and persistent
classification methods are retired with the old dispatcher. The eight remaining
spawn, command-refusal and evaluator runtime-home tests are deliberately retained
for a separate audit. In particular, guard coverage does not replace the runtime's
pre-database-access evaluator-home restriction. The Python helper's direct hook
invocation is no longer needed; native cases invoke HookMain with isolated
account/home fixtures and restore the environment after each call.

### Native evaluator home tripwire

The native CLI now checks `FACTORY_ROLE=evaluator` before command dispatch or
opening a database, including the early inbox path. It refuses unset/blank
`FACTORY_HOME`, default or trusted configured live homes and their resolved
aliases, and path-resolution errors. Live homes come from the account record,
not caller-controlled `HOME`. This is the old runtime's second-layer tripwire;
it is not a substitute for sandboxing or trusted role identity.

Evaluator calls never forward to a coordinator, because clone forwarding can
replace the temporary home with the live coordinator home. They run locally
through the same check. Evaluators also cannot use init, machine, launchd or
local entry points that bypass normal database-backed role checks or select a
different destination. Explicit non-live homes remain usable for permitted reads;
other roles retain their existing behavior.

Native tests cover default/configured live homes, dangling aliases, trailing
slashes, dot segments, loops, spoofed HOME, early inbox/init/local refusal,
no destination creation, no forwarding, temporary-home reads, and scout/evaluator
owner-operation refusals. The remaining eight Python role methods and timing
entry are removed: three runtime-home cases and one refusal matrix have native
coverage; three old spawn cases and scout completion-to-director messaging are
retired. Role assets and guard policies remain unchanged.

### Retained prompt assets without the old renderer

Removed `test_cursor_workspace.py` (5 methods), `test_cursor_harness.py` (1)
and their timing entries. All six original tests passed before replacement.
Native `guard/role_prompt_contract_test.go` checks the same Cursor coder required
and forbidden strings, relative length and ordered steps; shared roles exclude
Cursor-layer references, required roles exist and role/golden filename sets match.
Every retained common-plus-role byte is compared to its existing golden section.
No role or golden fixture changes are included.

Old `cursor_prompt` v1/v2 renderer selection, kickoff construction and its mocked
mutation case are retired with the old spawn path. Golden kickoff prefixes and
org suffixes remain historical context, not native runtime promises. The updated
Cursor document labels the old workflow historical and gives native checks for
intentional asset edits. Removing these tests eliminates one `AlertCase` consumer;
`test_goal_tokens.py` still imports that helper and needs its own budget audit.

### Native goal token-limit administration

`hivemill goal edit G-001 --token-limit N` edits the existing advisory token limit;
zero stores NULL and clears it. `goal show` displays a positive limit as advisory.
Owner outside an agent session, boss and director identities may edit; leads,
workers, planner and unknown agent sessions may not. Limit changes and their
audit event commit together. Negative/missing/malformed values are refused.
Older databases without `goals.token_limit` gain that nullable column; existing
limits are preserved. Native tests cover permissions, migration idempotence,
validation, display/clear and rollback on audit failure.

This completes administration only: per-goal token accounting and the 80% warning
still require native integration. No legacy goal-token tests are removed yet.
Task, project-day and weekly USD caps are separate existing controls; a displayed
token limit is not a new hard stop or a claim that its warning is already active.


### Native risk-tier classifier contracts

Removed `tests/test_risk_tier.py` (27 methods) and its timing entry after all
27 original methods passed. This removes one direct `tests/harness.py` consumer.
The Python runtime classifier remains for its remaining callers; this change
does not retire it or alter tier rules.

Coverage mapping:

- Nine path/size methods, role exclusions, nested CI paths, and Go path methods:
  `TestClassifierBoundaryContracts` plus existing fixed pure/range expectations.
  Exact 150/151 and 600/601 boundaries and full sensitive-path reasons are checked.
- Sensitive edits/additions/removals, schema changes, malformed Python, all merge
  and train/verdict function names, and harmless definitions:
  `TestClassifierSensitiveDefinitionContracts` plus existing range expectations.
  Historical source spellings are synthetic fixtures, never executed.
- Escalation and missing rules: existing `TestMaxTier` and
  `TestLoadRulesFailsClosed`, with the empty/empty case added to boundary contracts.
- Real Git ranges: binary and small changes remain in `TestRiskRangeExpectations`;
  `TestClassifierUnicodeAndRefContracts` adds Unicode-sensitive paths and rejects
  option-like refs in both positions.

No runtime code, rules, role assets, or guard policies change.


### Native researcher skill contracts

Removed `test_research_skills.py` (11 methods) and its timing entry after the
original suite passed. No role, skill, plugin metadata, or golden asset changed.
The three native tests in `guard/research_skills_test.go` retain every contract:

- `TestResearchSkillStructure`: exact skill entries, six front-matter names and
  triggers, ordered-step instruction, 60-line budget, evidence-review placement.
- `TestResearchSkillSafetyAndRigor`: exact untrusted-content and no-install rules,
  one occurrence of each rigor phrase, forbidden actions in all Markdown, and
  Markdown/JSON-only plugin files.
- `TestResearchSkillMethodsAndReport`: all delivery and benchmarking phrases,
  comparison choices, authoring-guide reference, exact report-heading order,
  and matching researcher prompt headings.

Historical command phrases are checked as retained asset text, not executed or
claimed as native commands. This removes one direct legacy harness import.


### Native skill-authoring validation

Removed `test_skill_authoring.py` (17 methods) after its original suite passed.
`guard/skill_authoring_test.go` preserves its scalar front-matter parser, quoted
and block descriptions, name/directory/length rules, trigger rules, and vendored
trigger exception. `TestSkillAuthoringFixtures` covers all fifteen former fixture
methods plus a Unicode character-count case. `TestSkillAuthoringRepository` scans
every role skill and requires at least one authored skill. `TestSkillAuthoringGuide`
preserves the guide-content checks with the new native test reference.

The remaining setup/iOS plugin tests import the same unchanged Python linter
from `_skill_lint.py`; it has no harness import. That helper must remain until
those callers migrate. Only test-command references in the authoring guide and
goal-plugin README change; no SKILL.md, role prompt, or vendored content changes.


### Native setup and iOS plugin contracts

Removed `test_hivemill_plugin.py` (27 methods), its timing entry, and the temporary
`_skill_lint.py` helper after migrating the remaining caller. The original suite
passed all 27 methods before this migration (including its Node integration run).
Four native tests in `guard/hivemill_plugin_test.go` retain the behavior:

- Manifests: marketplace/plugin identity, authors, description, commit tracking,
  installer presence, no hooks/MCP/root skills, and secret-prefix exclusions.
- Setup: native skill lint, exact safety text, forbidden text and detector case,
  installer flags, line budget, allowed tools, login instructions, fresh-machine
  guidance, scout defaults, and package-report wording.
- iOS skill/docs: native lint, exact safety rules, allowed tools, model invocation,
  line budget, secret exclusions, all ten exit codes, every actual help flag,
  required operational guidance, and every example configuration key.
- Node integration: actual Node >=20 `--test` run over every release test file;
  five-minute bound and TAP zero-failure check. Missing tools fail under CI;
  local missing-tool skips retain the previous policy. Bash help is bounded too.

The native authoring helper is reused. No SKILL.md, manifest, release script,
Node test, or role content changes; only the README test command changes.


### Native goal-plugin content contracts

Removed `test_goal_plugin_content.py` (12 methods) and its timing entry after
all twelve original methods passed. Four native guard tests retain its checks:

- `TestGoalPluginContentTree`: required plugin, child manifests and names, no
  hooks/MCP, allowed text/data extensions, forbidden script extensions even for
  LICENSE names, no executable bits, manifest-only metadata directories, license
  presence/length, and CDN/script scans across text assets.
- `TestGoalPluginContentProvenance`: source-comment SHA uniqueness and README
  correspondence, plus required license/modification/update wording.
- `TestGoalPluginContentData`: typography/stacks row counts, exact stack inventory,
  and empty external-font/import/documentation URL columns.
- `TestGoalPluginContentScanners`: positive CDN/script detections and safe-text
  negative case.

Only README test references change. Vendored text/data, skill content, licenses,
source commits, and role prompts remain unchanged.


### Native retained-role permission contracts

Removed `test_role_settings.py` (11 methods) and its timing entry after the
original eleven methods passed. Four native tests render every retained settings
template using the existing escaping/refusal-tested Go renderer:

- `TestRoleSettingsPermissionNames`: at least twelve settings, valid allow/deny
  tool names, MCP exception, and invalid/valid detector fixtures. Ask entries stay
  separate and do not alter allow/deny validation.
- `TestRoleSettingsRequiredPermissions`: every director/judge/cleaner required
  allow, auto-mode default entries, and director host-steering ask patterns.
- `TestRoleSettingsOwnerCaps`: no rm or blanket config allow, and all eleven
  historical owner-cap keys prohibited. The copied list was checked against the
  old CLI before removing that dependency; it is a compatibility fixture, not
  a new inventory of native runtime configuration.
- `TestRoleSettingsPushBoundaries`: sole coder refspec, no mutating PR allow or
  git-C bypass, exact main/force/additional-refspec denials, and no push/PR-create
  permission for the other six worker roles.

No settings template, role prompt, runtime permission, or guard policy changes.


### Separate external-runtime integration package

The Node release suite now lives in `go/internal/pluginintegration`, separate
from `internal/guard`. All test assertions, Node >=20/CI requirements, five-minute
timeout, and TAP zero-failure check remain. Focused guard runs no longer launch
Node; full `go test ./...` and the local gate's `go list ./...` still include the
integration package. The release README command names both packages. Static
plugin safety checks and the bounded Bash help check remain in the guard package.
No test is removed or gated behind an opt-in environment variable.


### Native standing-rule and director-skill contracts

Removed `test_role_rules.py` (6 methods) and its timing entry after all six
original methods passed. Three native tests preserve the retained assets:

- `TestRoleStandingRules`: all six role phrase maps, exactly one standing-rules
  section, final-section bullet/source requirements, nonempty rules, and titles.
- `TestRoleDirectorDeliveryContract`: every exact delivery-ownership statement
  and exclusion of the superseded open-question wording.
- `TestRoleDirectorSkillContracts`: manifest/README presence, exact seven-skill
  inventory, front matter/triggers/line limits, all owner-decision/delivery/
  restriction/lane/hold phrases, resource thresholds, forbidden shortcut, byte
  budget, and exactly one cycle-procedure reference.

Expected phrase lists were copied from the old test source, not generated from
the assets being tested. No role, lesson reference, skill, or permission changes.
Historical command text remains an asset contract rather than a runtime claim.


### Native retained-role plugin contracts

Removed `test_plugins.py` and its timing entry. All eight original static tests
passed before removal; four native `TestRolePlugin` tests preserve their exact
plugin inventories, front matter, lead instructions, text-only restrictions,
resolved workflow exceptions, executable-bit checks, manifest prohibitions,
staff output constraints, provenance, and licenses. Live test references now
point to the native checks. Role assets and settings are unchanged.

The ninth test exercised the old `factory spawn` per-role `--plugin-dir` matrix
and is retired, not counted as ported. The native runner launches task/planner
roles through `internal/hm/session.go`; these retained-asset tests do not claim
that it loads every historical role plugin. This removes one legacy harness
consumer, not the remaining runtime or the whole migration task.


### Native namespaced-workflow contracts

Removed `test_workflow_by_name.py` (seven methods) and its timing entry after
all seven original tests passed. Four native tests preserve six retained-asset
contracts: exact single-role allow rules, no bare/wildcard/probe permission,
plugin names, one script plus three tracked symlinks, no tracked project
workflows, and namespaced caller instructions without host-specific paths.
The link-target check now runs even in extracted trees; only the index check
skips without `.git`. Linux validation initializes an index for full coverage.

The old CLI source-text check for `ROLES_DIR` and `--plugin-dir` is retired,
not ported: native task/planner sessions have a different launch path. This
does not claim that retained historical workflows are loaded by that runner.
No role settings, skill contents, or workflow script is changed.


### Retired Python/Go dual-runtime build tests

Removed `test_guard_build.py` (63 methods) and its timing entry. This is
retirement of obsolete behavior, not a 63-test native port:

- `GuardBuildTests` (14): old Python tick build stamps and `guard_impl` DB/flag
  dispatch, including default/fallback-to-Python behavior.
- `GuardBuildHardeningTests` (18): the old tick's build path, source hashes,
  flags, offline environment, timeout/backoff, and Python/shadow mode matrix.
- `CliImplTests` (24): `bin/factory` dispatch, `cli_impl`/`tick_impl`, schedule
  handback, old schema version, and shadow comparison without duplicate writes.
- `CliGoDepsTests` (7): six old Python dependency-fetch/build and test-helper
  cases retired; worker-guard's no-external-dependency invariant already lives
  in `TestGTGuardBuildWorkerGuardHasNoDependencyOutsideThisModule`.

The native runner and installer do not consume those dispatch keys, stamps, or
Python build functions. The current installer downloads a pinned release asset
and checks its checksum before execution, including cached downloads; native
`TestShim*` tests cover that separate path. These are not claimed as equivalents
of every old tick-build hardening assertion. Legacy runtime sources still ship
until their remaining consumers are removed; this deletion ends coverage for
that obsolete build/dispatch implementation.

No test imports this module. The name in `test_shard.py` is synthetic input for
shard classification, not a module import or runtime dependency. No role, skill,
settings, live factory configuration, or release pin changes. This intentionally
exceeds the usual small-diff size because the removed module is one unit.

The metadata audit also repairs a trailing comma left by the workflow-test
retirement and removes an already-stale installer-container timing entry.
`TestLegacyShardTimingMetadata` now checks JSON syntax, nonempty timing data,
valid module names/durations, and existing regular test files in native guard
validation. This remains a compatibility check until the legacy suite is gone.


### Native live-checkout editing contracts

Removed `test_live_checkout_deny.py` (eight methods) and its timing entry after
all eight original methods passed. Four native `TestLiveCheckout` functions
preserve HEAD plus optional origin/main top-level protection, explicit `.git`
protection, all ten planned entries, all runtime entries and child paths, exact
and subtree literal rules for coder/QA and the native task template, and coder
worktree writability. Unknown top-level paths still expose missing protection.

The native tests render retained settings with a fixed synthetic live path and
use the original editing-rule matcher semantics. They do not substitute Bash
guard behavior for Edit/Write/NotebookEdit rules. Only Git-history inspection
skips in archives; Linux validation commits the extracted tree so that check
runs. Settings and task templates are unchanged.


### Native legacy-command and advisor-setting contracts

Removed `test_guard_factory_cli.py` and `test_advisor_deny.py` (three methods
each) after all six original methods passed. `TestLegacyCLIGuardCommands`
preserves all twelve blocked and five allowed command vectors, copied from the
old test source and executed through native `HookMain`, including exit codes.
The old CLI module's no-direct-entry check is retired, not ported. Guard rules
for legacy command spellings remain active until their runtime is removed.

`TestRetainedRoleAdvisorDisabled` preserves the full fourteen-role inventory,
minimum settings count (via the shared renderer), advisor-disable environment
setting for every template, and the negative missing-setting detector case.
The native settings fixture now decodes that environment map; no template,
permission, skill, or runtime behavior changes. Both stale timing entries are
removed and checked by the native metadata validator.


### Native settings-template contracts and legacy render retirement

Removed `test_settings_templates.py` (31 methods) and its timing entry. The
retained baseline ran 17 methods: 14 passed, three failed on obsolete assumptions
(one HQ assertion both required and forbade the same shell prefix; two expected
a missing Go binary to fall back to Python). Four new native template tests plus
`TestSettingsRendererPreservesEscapingAndRefusals` preserve their useful contracts:

- Exact fourteen-role filesystem/index inventory, token substitution/JSON
  equivalence, attribution, protected rendered settings and user config paths.
- Exact Bash/edit hook counts, absolute paths and role/HQ flags, worker timeout
  blocking, and no timeout/onFailure additions to HQ hooks. Coder/lead commands
  run through the real shell shim with a stamped Go binary: sudo blocked, ls
  allowed. No obsolete Python fallback assertion remains.
- All nine plain/prefixed Go tool shapes, seven forbidden substrings, and the
  four other roles without toolchain permissions.
- Byte-identical embedded templates, nonempty pinned paths and effective literal
  Edit denials, with no no-op Write/MultiEdit/NotebookEdit/Advisor entries.

Fourteen methods about the old Python live-home renderer pin (5), persistent
role stale detection (1), and old spawn/init/tick/sync rendering (8) are retired,
not ported or claimed as native runtime equivalence. Native task/planner settings
use `hm.RenderSettings`; existing `TestSettingsDenyRulesEffective` checks both
on-disk and embedded templates. No templates, permissions or runtime settings
are changed. Historical ADR references remain historical.


### Native guard-probe contracts

Removed `test_guard_probe.py` (nine methods) and its timing entry after all
nine original tests passed. Three native tests preserve the workflow metadata,
single-agent/no-parallel limits, exact probe command, return shape, sole QA
symlink and tracked mode, absence from role allows and review skills, and the
native hook's refusal for QA/reviewer/coder plus the allowed QA control. The QA
refusal reason remains asserted. Probe commands are parsed, never executed.

Symlink target checks now run in archives too; only Git-index inspection skips.
No workflow, permission, skill, or runtime policy changes.


### Native review-workflow contracts

Removed `test_review_workflow.py` (23 methods) and its timing entry. All 22
retained methods passed before removal; the one old reviewer-spawn/plugin-dir
method is retired, not ported. Two static guard tests preserve metadata, model
and parallel limits, read-only prompt rules, return shape, skill/brief wording,
object argument instructions, pointer byte budget, and documented limits.

`TestReviewWorkflowNodeContracts` in `internal/pluginintegration` preserves the
Node syntax check, all three review/verifier outcomes, and every argument
acceptance/refusal case (including zero calls before rejection and three calls
on success). It uses stub agents, never real sessions or GitHub operations.
Commands have a thirty-second deadline; Node is required in CI, while a missing
local Node skips explicitly. Full `go test ./...` includes the integration;
focused guard runs do not launch Node. No workflow or skill content changes.


### Retired legacy remote-branch cleanup tests

Removed `test_clean_remote_branch.py` (29 methods) and its timing entry. The
retained hook-permission method passed against the Go guard and is preserved
by `TestLegacyRemoteCleanGuardPermissions` (HQ/cleaner allowed, coder refused).
The other 28 methods exercise the old Python `clean --remote-branch` mode:
branch-name checks, PR/head/pull-ref evidence, in-use checks, lease deletion,
stray ancestry, roles, dry runs, events, and local branch outcomes. They are
retired, not claimed as native equivalents, and were not rerun as a baseline.

Native `hivemill clean` accepts only `--dry-run`; it does not delete remote
branches. `TestCleanPreservesRemoteRefs` verifies both dry-run and actual local
worktree cleanup for origin-saved and merged-run cases using a temporary bare
origin. Every remote ref is unchanged, including a newer branch tip and PR
head. Existing native cleanup safety tests remain. No cleanup implementation,
permissions, or live repository changes. The legacy runtime and its remaining
credential tests stay until their separate consumers are audited.


### Retired CLI parity dispatch

The temporary Python test harness no longer selects a second CLI or runs two
implementations for comparison. The former Go compatibility CLI has already
been deleted; native runner tests exercise `go/internal/hm` directly. Removed
its binary staging, Python fallback symlink, database snapshots, timing masks,
and seven tests of the obsolete dispatch/comparison interface. These tests are
retired, not claimed as ports of native runner behavior.

The remaining harness callers still use the legacy Python CLI until their own
contracts are migrated. Its subprocess/in-process execution, temporary homes,
Git isolation, cleanup and restoration checks remain in place. Historical
release notes retain the description of the former parity feature.


### Retired Python affected-test selection suite

Removed the 38-method `test_affected.py` suite after reviewing its contracts
against `go/internal/citools/affected`. Twenty-eight methods describe retired
Python-specific behavior: module/import selection, smoke sets, shard selection,
40-percent FULL thresholds, one process per module, and quick-mode deferred or
skipped modules. Those policies are not ported: native validation runs all Go
packages and incomplete execution does not pass.

The ten remaining general contracts are covered by native validation tests:
checkout preservation (now refusal before execution for dirty trees), recovery
hints for missing refs, successful test counts, test failures, full-package
execution, deadlines, zero verified tests, and positive budgets. New tests
check staged, unstaged and untracked bytes plus the index before/after refusal
and read-only listing, and the missing-base hint. Existing tests execute real
Go tests including a failing dependent package and a zero-test package.

The legacy Git-environment injection suite still exercises `test_scrub_clean`;
its reference to the removed selector suite is dropped. The old Python selector
itself remains temporarily because the legacy CLI and risk classifier still
call it. Removing those consumers is required before deleting that tool.

T-2249 continuation: run-root selection and sandbox availability diagnostics now
run as native Go contracts against the trusted shell driver, replacing two Python
methods in `test_gate_shards.py`. Filesystem and namespace probes are stubbed;
these checks do not claim a live Linux sandbox or transport acceptance. Twelve
remote-transport methods and six old shard/report methods remain in that file.

T-2249 continuation: native transport tests now execute the real gate shell with
a local SSH stand-in and an inspecting driver. Five Python methods are replaced:
success cleanup, exact tracked-file shipping despite export attributes, checkout
changes after preflight, matching-host routing and remote-host routing. Seven
transport/driver methods remain, including real-driver environment isolation,
rebuilt Git diffs, cancellation and lock behavior; six old shard/report methods
also remain. The inspecting driver does not prove those remaining contracts.

T-2249 continuation: the trusted driver now exposes its production Git-history
reconstruction as `--rebuild-tree`. A native test verifies ignored tracked files
remain in the base-to-head diff, alongside additions, modifications, deletions,
a clean reconstructed checkout, the base reference and unchanged base contents.
This replaces the Python rebuilt-diff method; six transport/driver methods and
six obsolete shard/report methods remain in `test_gate_shards.py`.

T-2249 continuation: run-root environment validation now has a native transport
contract. Invalid shell characters are rejected before SSH; a missing configured
root is forwarded to the real driver and refused before directory creation or
shipping. This replaces `test_run_roots_come_from_the_env`; five legacy
transport/driver methods and six shard/report methods remain. SSH is a local
stand-in, so this is not live Linux acceptance.

T-2249 continuation: a native Linux test now runs the actual trusted driver and
supervisor through local and SSH-stand-in transport. It checks per-run HOME and
temporary paths, disk-root preference, socket limits, traversal modes, capped
jobs, credential exclusion, tracked-tree isolation, failure propagation and
cleanup. This replaces three Python driver environment methods. Only two
transport lifetime/lock methods and six old shard/report methods remain. Project
Go commands are probes; this does not claim a real project build or factory run.

T-2249 transport retirement is complete: native Linux contracts now send TERM
to a running gate process group and verify run-directory cleanup, and hold the
real lock until the supervisor is running, verify no project step starts, then
release it and verify work, stable lock identity and cleanup. The last two
Python RemoteGate methods and their obsolete SSH/Python-step fixture are removed.
Six shard/report tests remain for the separately retained legacy shard runner.

T-2249: retire `tests/gate_shards.py`, its six remaining shard/report tests and
timing entry. No repository executable calls the wrapper; native CI and the
trusted remote driver run Go directly. The six tests describe retired Python
module aggregation, zero-test handling and slowest-report formatting, not native
Go execution contracts. Native gate coverage remains in `remotegate` and
`gate-supervisor`. Old saved project commands must be migrated before use; see
`docs/local-gate.md`. Keep `ci/shard.py`, `_slot.py` and the harness until their
separate consumers are retired.

T-2249: retire the mixed `test_unblock.py` harness consumer (29 methods). Five
retained role/skill policy checks move to native `blocked_policy_assets_test.go`:
permission-dialog guidance under standing rules, the single L-023 denial rule,
PM audit scope, blocked-worker skill text and the worker-brief denial rule.
No role, skill or lesson asset changes. The other 24 tests cover retired Python
boss/director/lead alert routing, `factory unblock` dialog keystrokes and old
Claude process-audit messages; these are not claimed as native CLI parity.
Current runner recovery remains covered by `guardblock_test.go`,
`guardblock_identity_test.go` and the guard-block hook tests, including no
bypass guidance, repeat-observation deduplication and failed delivery handling.

T-2249: retire `test_pr_wrapper.py` (20 Python methods). Native PR contract
tests add role/recorded-branch boundaries, environment-target isolation, public
title/body checks with case-insensitive repository matching, missing repository
and unreadable term refusal before GitHub, private-repository behavior and
CLI passthrough rejection. Existing `TestPRCreateOpensTheOwnTasksPR` and
`TestPRTitle` retain exact create/ready argv, stdin, clean public text and title
normalization coverage. The retained coder settings allow/deny assertion moves
to `TestRoleSettingsPRWrapperBoundary`; no settings assets change. The native
runner additionally supports task-role sessions and verified continued branches.


## Native pre-push integration contracts

The 12 methods in `tests/test_pre_push_public_text.py` are retired. Native
`TestPrePushHookOfAStandaloneHome` retains real Git pushes to a local bare remote:
clean pushes, older-commit and ref-name findings, non-public remotes and missing
terms. `TestPrePushHookRemoteAndConfigContracts` runs the installed hook for
userless and malformed URLs, private remotes, deletion, empty configuration,
missing merge base and unreadable database. Neither test runs Python or reaches
GitHub. `TestPrepareCloneRestoresPrePushHook` checks executable native hook
installation and restoration after deletion. The hook protocol and scanner also
retain the standalone checker tests. This removes one legacy harness consumer;
it does not retire the remaining Python harness or its runtime callers.


## Native image push contracts

The 11 `ImageBlobTests` methods in `tests/test_public_text_guard.py` are replaced
by 25 native cases in `TestImagePushContracts`. Each commits real blobs and
scans the pushed range. Coverage includes PNG pixel exclusion, text/compressed
text/EXIF/palette payloads, corrupt CRC and compressed text, unknown chunks,
trailing data, disguised text and unknown binary files; GIF extensions; JPEG
comments, APP1 and metadata after entropy-coded data; WebP pixels, EXIF and ICCP.
Commit messages, author identity, paths and adjacent text remain scanned even
when images are clean. Findings must not expose the synthetic owner term.
Native JPEG finding labels now include the marker, matching the old diagnostic.
The remaining text, ref and history Python tests stay until separately migrated.


## Native public-text corpus

`TestNativePublicTextCorpus` checks all 54 shared allow/block cases against the
native scanner API and command entry point, including exit status, finding
pattern/location, clean output and owner-term masking. Corpus validation requires
unique case IDs, valid expectations, and allow/block coverage for every registered
scanner pattern. The three Python `CorpusTests` methods and their template
expander are retired; command subprocess tests still exercise the built native
binary. Remaining Python text, ref, robustness and history tests are retained.

### Public text and ref command contracts

The 12 `TextModeTests` and three `RefModeTests` Python methods are replaced by
`TestNativeTextAndRefContracts` and `TestNativeTextLargeInput`. Native tests cover
command exit codes, stdin and file line numbers, masked findings and ref locations,
term loading through environment and explicit options, and fail-closed missing,
empty, or unreadable inputs. The 200 KB clean-input scan uses a five-second ceiling
to accommodate race instrumentation rather than the old interpreter timing limit.
Python robustness and Git history tests remain until separately accounted for.

### Published Git history exclusion

The five `PushSkipsPublicMainTests` methods are replaced by native
`TestPushSkipsPublishedHistory`, exercising both worker and command scanners and
the command entrypoint on real repositories. Remote default history is excluded;
new branch messages/authors, merge messages, and conflict-resolution content remain
scanned. Missing or dangling remote refs scan the complete range. A symbolic
`origin/HEAD` supports a non-main default but cannot exclude a local branch.
The exclusion resolves to a commit ID before invoking Git log. This closes a
native behavior gap rather than deleting the old contracts without replacement.

### Final public-text Python test retirement

`TestNativePushCommandContracts` replaces the remaining 16 `PushModeTests` methods
with 19 real-repository scenarios. It checks clean/error exits, commit identities
and messages, paths and line numbers, intermediate additions later removed,
allowlist scope, merge-base exclusions, branch additions, merge-only additions,
and API pattern order. The token fixture is first blocked, then explicitly
allowlisted; private IP and owner-term cases remain blocked.

`TestNativeTextDottedRuns` replaces both robustness methods, covering three 200 KB
dotted runs and a zero-padded IP. Its fifteen-second ceiling accommodates race
instrumentation (the initial five-second race ceiling failed; all three scans
together completed in 0.77 seconds without instrumentation on the validation
host). This is a bounded regression check, not a proof of asymptotic complexity.
The full Python test module and its shard-timing entry are removed. Earlier
image, corpus, text/ref and published-history replacements are recorded above.
The Python runtime guard remains for its existing callers and required push check.

### Native public-text scanner assets

The Go public-text guard no longer requires readable Python scanner sources as
a proxy for checker availability. Its scanner is compiled into the binary. The
executable tests now omit both source files while checking clean/blocked commits,
GitHub writes, pushes, missing/unreadable terms, and missing/invalid allowlists.
The trusted hook-root allowlist and term-loading rules remain enforced. Python
runtime files remain for legacy callers; this removes only their false dependency
from the native guard.

### Cursor session audit

`ci/cursor_session_audit.py` and its 17 Python tests are replaced by
`go/cmd/ci-cursor-session-audit` and `go/internal/citools/cursoraudit`. Before
retirement, all 17 legacy contracts passed against the built Go executable using
a temporary adapter; the source-scope assertion inspected the Go implementation.
Native tests retain hook-window/reset/deny outcomes, malformed input handling,
helper classification, transcript-only records, first-user agent names, privacy,
UTC date filtering, text escaping, JSON fields and summary ordering. They also
cover output-write failures. The old shard-timing entry is removed; no other
repository runtime callers were found. No live logs were read during migration.

### Native fresh-box interruption and cleanup contracts

The 18 methods in `tests/test_freshbox_test.py::Cleanup` are retired in favor of
native coverage. Account commands remain mocked; no test creates a system user.

- `TestTrialAlwaysCleansOwnedAccount` covers success, install/login failure, panic,
  creation failure/race/timeout and cleanup failure. Native failure exit is 1;
  the legacy interrupt exit 130 and boss/director result labels are not retained.
- `TestSignalsCancelTrialAndVerifyCleanup` sends real SIGINT, SIGTERM and SIGHUP
  in isolated subprocesses through the same `RunInterruptible` entry point used
  by `ci-freshbox`. Each verifies account, scratch and process cleanup, including
  a surviving-UID failure. Signal registration is released after the trial.
- `TestTrialCancellationNeverPassesAndCleansOwnedResources` covers cancellation
  at eight setup/probe boundaries; the final response cannot produce false PASS.
- `TestCleanupRetriesAndVerifies`, `TestCleanupIdleCommandsAreNotFailures`,
  `TestCleanupLeftoversFail` and `TestCleanupUnownedAndAbsent` cover retries,
  closed output, idle commands, remaining accounts/processes and ownership.
  `TestCleanupRefusesReplacement` additionally protects replacement accounts.
- `TestClosedOutputDoesNotTerminateBeforeCleanup` covers the command's SIGPIPE
  handling; private results-file tests separately verify durable output errors.

The remaining legacy fresh-box tests and utility stay until their login,
preflight, download and reporting contracts are mapped. These synthetic tests do
not constitute a real authenticated installation or task-to-merge acceptance run.

### Native fresh-box preflight, plan and redaction

Retired 24 more methods from `tests/test_freshbox_test.py`: `DryRun` (3),
`FactoryUp` (9), `Preflight` (9), `CleanupSkipped` (2) and `Redaction` (1).

- `TestCLIPlanNeedsNoPrivilegesAndDoesNotRun` checks native step order, does not
  read a missing token input or create the requested report, and distinguishes
  PLAN from PASS. CLI validation refuses removed legacy flags.
- `TestPreflight` covers root/TTY/invoker requirements, existing accounts,
  occupied ports, leftover homes/mailboxes, report boundaries and lookup errors.
  The preflight host interface is read-only; it cannot start account commands.
- `TestCleanupRetriesAndVerifies` checks core stop after startup;
  `TestCleanupContinuesAfterLogoutFailure` checks no stop before core startup.
- `TestRedactsLegacyPatternsAndExactToken` covers all legacy GitHub token types,
  Anthropic tokens, authorization headers and URL credentials, while preserving
  ordinary text. Exact supplied tokens are additionally redacted.
- The boss/director process-count cap, `--herdr-bin`, `--max-total-claude`, and
  INCONCLUSIVE status belong to the retired startup model, not native startup.
  `TestRuntimeRequiresPlannerHealthAndNativeAPI` instead requires a live planner,
  healthy daemon, owned processes and native observability data; unhealthy startup
  fails. `TestTrialAlwaysCleansOwnedAccount` prevents cleanup failure from passing.

The legacy Python dry-run `/proc` dependency is not carried into the native plan.
Remaining login, download and report tests still exercise the legacy utility
until their replacement coverage is established. This retirement does not remove
factory workload limits or alter live factory configuration.

### Native fresh-box login contracts

The 17 `GhLoginAndLogout` methods are retired. Native coverage is:

- `TestTrialLoginPrivacyTimeoutAndCleanup`: interactive Claude/GitHub streams,
  token-only stdin, custom deadlines, timeout failure, owned cleanup, waiting
  guidance and discarded private login output. Token values never enter argv.
- `TestHiddenTokenRestoresTerminalAfterInputOrCancellation`: a real Linux
  pseudo-terminal has echo disabled while reading, then its exact settings are
  restored after input or cancellation. The prompt never contains the token.
- `TestTokenFileRejectsBlockingAndOversizedInputs` and
  `TestRedactsLegacyPatternsAndExactToken`: missing/empty/short/oversized inputs,
  nonregular files, supplied-token redaction and whitespace validation.
- `TestCleanupRetriesAndVerifies`, `TestCleanupContinuesAfterLogoutFailure` and
  `TestCleanupUnownedAndAbsent`: logout precedes account termination, failures
  cannot stop cleanup, and unowned accounts are untouched.
- `TestCapturedCommandTimeoutAndInteractiveSeparation`: command timeout and
  interactive output separation; the CLI default remains 900 seconds.

Native `gh auth setup-git` is noninteractive, with the normal setup-command
budget, rather than a third interactive login. Native PLAN describes the login
and cleanup phases without reading a token; its wording does not duplicate the
old Python command transcript. Login trials use synthetic accounts and no
external authentication. Actual owner login remains an installation acceptance
step, not evidence supplied by these tests.

### Native fresh-box download contracts

The 11 legacy `Download` and `RealDownload` tests are retired. Fresh-box delegates
installation to the native installer under its isolated disposable account:

- `TestFetchVerifiedRefusesWrongSizeAndHash`,
  `TestToolsAreInstalledOnlyWhenVerified`, `TestPinnedTablesMatchTheReference`
  and `TestCoreLinuxVerifiedInstallAndRefusal` cover verified assets and pins.
- `TestMissingNativeToolPinRefusesBeforeDownload` refuses an unavailable pin
  before fetching anything. The old arbitrary `--herdr-bin` bypass is retired;
  the native CLI explicitly refuses that flag.
- `TestClaudeInstallerUsesDownloadedFileAndReportsDigest` proves the script is
  downloaded before invoking `bash` with a file argument, records its digest,
  and fails on download or script failure. The digest is an audit record, not
  an independently trusted pin for the upstream installer script.
- Native `TestDownloadWritesTheBody` checks the installer User-Agent;
  `TestDownloadRefusesPlainHTTP` and redirect tests enforce HTTPS.
  HTTP-status, connection-error and timeout tests preserve failure context.
- Existing fresh-box trial, isolated-command and cleanup tests cover execution
  as the disposable account and cleanup after failed installation.

Legacy User-Agent and step-label strings are replaced by native installer
labels. No external downloads or scripts are run by these regression tests;
network tests use local TLS fixtures. Private-report tests and the legacy pin
comparison in `test_hivemill_install.py` still block deletion of the Python
utility until their native coverage is checked.

### Python fresh-box utility retired

`ci/freshbox_test.py` and its last ten-test module are removed, together with the
module timing entry and unused current-tree sentinel allowlist. The historical
scrub digest remains because it validates historical commits.

Final report coverage is native: `TestResultsExclusivePrivateAndSurviveClosedTerminal`
checks mode 0600, invoking UID/GID, exclusive creation, symlink refusal, redaction
and persistent cleanup output. `TestDefaultResultsPathUsesInvokerHomeAndUTC`
checks the default path without filesystem mutation. Existing log-error tests
prevent false success. `TestTrialCommandsStayInsideDisposableAccount` inspects
installation, interactive login, runtime start and cleanup commands for isolated
identity/environment and absence of invoking-home writes. Login privacy and
runtime environment tests retain the other report contracts.

The former Python source checks for Python 3.8 syntax and a placeholder repository
are obsolete: the native command uses the Go toolchain and public repository.
Privileged-command allowlisting and the native installer file-execution test
preserve the no-arbitrary-root-shell and no-download-pipe safety boundaries.

The pin-comparison method in `test_hivemill_install.py` was the last executable
caller of the Python utility. `TestPinnedTablesMatchTheReference` now also checks
both documented release hashes and the release URL version in `docs/SETUP.md`.
The three unrelated shell-wrapper tests remain. Historical architecture notes
and scrub records are references, not executable dependencies. Release guidance
and setup instructions use native `ci-freshbox`.

This completes migration of the fresh-box utility, not the entire factory:
real owner authentication, deployment and task-to-merge acceptance remain
separate operational checks.

Native installer pin checks also support the merged-tree proof containing only
`go/`: compiled pin assertions always run, while setup-document assertions run
when that document is present. If the source installer wrapper is present, a
missing setup document fails instead of being treated as a Go-only proof.

### Native installer-wrapper tests

`tests/test_hivemill_install.py` is removed after migrating its last three
shell-wrapper contracts. `TestInstallerWrapperRoutesArgumentsAndFailures` runs
the shipped wrapper against fake tools in temporary directories, checking:

- Packaged installs invoke the adjacent non-executable verifier through `/bin/sh`.
- Both packaged and source routes preserve spaces, empty arguments, literal
  globs, stdout/stderr and installer exit codes 0 through 4.
- Source installs build in `go/` with cleared `GOFLAGS`, `GOWORK=off`, private
  umask and the expected build arguments; the plugin root reaches the installer.
- Missing Go and build failures do not run the installer. Owned build scratch is
  removed on success, installer failure and build failure.

The fixture `go/internal/install/testdata/install-wrapper` is checked byte for
byte against `plugins/hivemill/scripts/install.sh` whenever the repository source
is available; the shipped wrapper's executable mode is checked then too. This
supports Go-only proofs without requiring Python or downloading release assets.
The preceding native pin test migration retains the removed module's earlier
pin/documentation contract.

### Native scrub tree and owner-term contracts

The nine `TreeTests` and six `OwnerTermTests` methods in
`tests/test_scrub_scan.py` are retired. Native command tests now verify:

- Eight generic pattern counts, line attribution and masked output, plus clean
  text and short-token exemptions.
- Uppercase environment files, tracked-only scanning, default working directory,
  non-repository refusal and five leading-zero network-address forms.
- A roughly 200 KB token line under the existing two-second scan ceiling; this
  is a bounded regression check, not an asymptotic complexity proof.
- Owner terms from flags/environment, missing-file refusal, generic-only warning,
  Unicode case folding and masking in both content and paths.

`go/cmd/ci-scrub-scan/tree_contracts_test.go` invokes the built Go binary with
real temporary Git repositories and an explicit fixture allowlist. It requires
no Python. The explicit allowlist is necessary because a relocated binary must
not discover a looser policy from its working directory. History and remaining
allowlist/scanner contracts stay until their native coverage is mapped; runtime
Python scanner callers are not removed by this test migration.

### Native scrub allowlist behavioral contracts

Fifteen behavioral methods from `AllowlistTests` in `tests/test_scrub_scan.py`
are replaced by `TestScrubAllowlistScopeAndDiagnostics` in the native command
suite. Its sixteen cases invoke the built scanner against disposable Git
repositories, covering path and regex scope, history ignoring exceptions,
absolute-path scanning, required reasons, deprecated entries, unused-entry
attribution, modern-entry diagnostics, pattern-specific suppression, exact
secret-token pattern IDs, and unsuppressible owner terms. Mixed findings retain
both the reported and suppressed counts; allowing an email cannot hide a token
on the same line, even with a legacy entry.

The two repository-specific shipped-allowlist checks remain in Python until
native asset coverage is mapped. This leaves 87 tests in that module (102 before
this batch). Runtime Python callers and the trusted default-allowlist lookup
are unchanged; native tests explicitly supply their isolated fixture policy.

### Native scrub basic-history contracts

The eleven `HistoryTests` methods in `tests/test_scrub_scan.py` are replaced by
three native command tests in `go/cmd/ci-scrub-scan/history_contracts_test.go`.
They create real Git histories and check deleted secrets despite a clean current
tree, masked author identities and owner names, commit messages, added and removed
SQL-comment lines, clean histories, side-branch exclusion, rejection of exclusions
outside history mode, and refusal of non-repositories. Raw commit objects exercise
encoding, signature and merge-tag headers as well as a sensitive header name;
assertions check the introducing commit and ensure values never appear in output.

This reduces the Python scanner module from 87 to 76 tests. History-allowlist,
repository-asset and other scanner contracts remain pending native mapping.
Runtime Python callers and scanning policy are unchanged.

### Native history-allowlist boundaries

Ten `HistoryAllowlistTests` methods (h1, h2–h6, h12 and h15–h17) are
replaced by the three command tests in
`go/cmd/ci-scrub-scan/history_allowlist_contracts_test.go`. They establish:

- Exceptions match the exact path, pattern and raw line digest. A changed byte,
  copied path or different finding on the same line remains reportable.
- Content exceptions cannot hide messages, author names, file names or owner
  terms; owner-term exceptions and malformed/duplicate entries are refused.
- Added and removed occurrences share the reviewed digest. Unused exceptions
  warn without making a clean scan fail.
- Digests cover raw LF-split bytes, including invalid UTF-8, CR and embedded
  vertical-tab/form-feed bytes. Removing CR invalidates the corresponding
  exception. Hash output requires its history-only flag.

The retained scanner Python suite falls from 76 to 66 tests. Remaining history
surface and committed-policy-file tests are not retired by this change. Runtime
scanner code, policy lookup and legacy callers remain unchanged.

### Native Git history surfaces

Eight more `HistoryAllowlistTests` methods (h10–h11, both h13 methods, h14 and
h18–h20) move to four native tests in
`go/cmd/ci-scrub-scan/history_git_contracts_test.go`. The built scanner must:

- Produce identical findings under global and repository-local presentation
  settings, including mailmap, color, prefixes and output encoding. Replacement
  refs cannot hide an original commit.
- Scan blobs despite binary markers, `-diff` attributes and textconv configuration,
  and scan a symlink target without following it.
- Report and mask branch names, annotated tag messages and tagger identities.
  Control bytes in commit/tag messages cannot hide their findings.
- Attribute content introduced only by a merge resolution to that merge commit.

The retained Python scanner suite falls from 66 to 58 tests. The committed-policy
file exemption, unusual-path attribution and remaining scanner contracts stay
until their native mapping is complete. Runtime behavior and factory state are
unchanged.

### Final native history policy and path contracts

The remaining six `HistoryAllowlistTests` methods (h1b–h1d, h7–h9), their
fixtures and their digest helper are retired. Three native tests in
`go/cmd/ci-scrub-scan/history_path_contracts_test.go` cover the narrow exemption
for committed history-policy entries, continued scanning of secrets in reasons
or malformed prefixes, stable plain output, masked directory/file findings, and
exact attribution of unusual paths. An identical policy-looking line outside
the designated policy file remains reportable.

Spaces, tabs, quotes, backslashes and newline filenames run on both macOS and
Linux. Linux additionally creates an invalid-UTF-8 filename and verifies its
byte-exact allowlist match; macOS cannot create that filename. Newline paths
remain escaped in reports and cannot be suppressed by a line-oriented entry.
Linux validation is required for the invalid-byte case.

The retained Python scanner suite falls from 58 to 52 tests. All basic history
and history-allowlist methods now have native coverage; other scanner classes
and repository-specific asset checks remain. No scanner runtime code changes.

### Native email and high-entropy boundaries

Six `EmailTests` and eight `HighEntropyIdTests` methods in
`tests/test_scrub_scan.py` move to three native command tests in
`go/cmd/ci-scrub-scan/pattern_boundaries_test.go`. Coverage includes GitHub
noreply identities in tree/history scans, lookalike domains, systemd units versus
real email addresses, keyword lookback, minimum length/digits, placeholders,
hex digests and the stricter direct-assignment rule for slash-containing tokens.
Reported token values must remain masked.

The native binary is built before timing. The roughly 80 KB email-local-part
input retains the half-second limit (now including native process startup), and
both roughly 400 KB slash-token inputs retain the one-second limit. These are
bounded regression checks, not a proof of asymptotic complexity. Remaining
pattern, file, usage and repository-asset tests stay in Python; the scanner
module drops from 52 to 38 tests. Runtime scanner code is unchanged.

### Native scanner I/O and usage failures

The eight methods in `HistoryPipeTests`, `PathTests` and `UsageTests` are retired.
`go/cmd/ci-scrub-scan/io_contracts_test.go` runs a fake Git executable that emits
300 KB to stderr before failing; the native scanner must report `git log failed`
and exit 2 within a 30-second deadline. File contracts cover clean and leaking
HTML, mixed path lists, missing files and the explicit binary-skip diagnostic.

The existing `TestScrubParityErrors` already covers absent modes, unknown flags
and missing path arguments; it now also checks simultaneous tree/history modes.
Those existing assertions are reused rather than duplicated. The retained Python
scanner suite falls from 38 to 30 tests. Runtime scanner code is unchanged;
remaining pattern and repository-asset checks stay in Python.

### Native indexed owner-term masking

Nine `NewPatternTests` methods move to native coverage. The command tests in
`go/cmd/ci-scrub-scan/masking_contracts_test.go` verify stable sorted term indexes,
masked path/content locations, overlapping email findings, history paths, short
whole-word versus long substring matching, and suppression of full values and
eight-character prefixes across mixed secret findings. For positive owner-term
cases, stdout and stderr must not expose the tested term prefixes.

`TestCIMaskAndHide` also exercises an owner term whose span exactly equals an
email finding, preserving the direct masking regression without adding another
command fixture. The Python scanner suite falls from 30 to 21 tests; other
patterns and repository-specific asset contracts remain. Scanner runtime code
and policy are unchanged.

### Native environment-file and help contracts

The four environment-file methods and help-output method in `NewPatternTests`
move to `go/cmd/ci-scrub-scan/env_contracts_test.go`. Native command coverage
checks environment filename forms and template exemptions, separate path/content
findings without exposing the secret value, added and removed history entries
after the working tree becomes clean, and an exact `env-file` exception. A wrong
pattern ID must not suppress the environment-file finding. Help output retains
its documented network and secret pattern identifiers.

The now-unused Python allowlist helper is removed. The retained Python scanner
suite falls from 21 to 16 tests; remaining pattern and repository-asset checks
stay until native coverage is mapped. Scanner runtime behavior is unchanged.

### Final native network and credential pattern contracts

The twelve remaining `NewPatternTests` methods move to three core tests in
`go/internal/guard/scanner_patterns_test.go`. They cover private-network and
CGNAT boundaries, invalid octets/version-like strings, GitHub OAuth tokens,
Railway assignments and contextual UUIDs, OAuth key names and minimum lengths,
generic secret keys, placeholder/code-reference exemptions and long key prefixes.
Expected pattern IDs and counts are independent assertions; positive findings
must mask their credential values. Existing command contracts exercise the
scanner's CLI integration.

The 20,000-character word input retains its two-second scan ceiling with scanner
construction outside the timer. This is a bounded regression check, not a proof
of linear complexity. Removed Python helpers and token fixtures no longer have
callers. Only four repository-specific tests remain in `tests/test_scrub_scan.py`
(16 before this batch): shipped-allowlist parsing/form and legacy scanner source
checks. Runtime Python callers remain pending migration.

### Native shipped scrub policy validation

The two remaining `AllowlistTests` asset checks move to
`TestShippedScrubPolicyParsesWithoutLegacyEntries`. It loads the actual shipped
policy, rejects parser warnings, and runs an empty committed tree through the
native scanner with that policy. Ten entries for already-deleted scanner test
fixtures are removed from the tree allowlist; historical digest exceptions are
unchanged.

A Go-only source tree has no shipped policy to validate, so this asset-specific
test explicitly skips when `ci/` and full-checkout markers are absent. A full
checkout missing `ci/`, or any checkout with `ci/` but no policy file, fails.
Synthetic parsing and suppression contracts continue to run without root assets.
Only two Python source checks remain (four before): the legacy scanner's allowed
imports and its own source cleanliness. Its runtime callers are not yet retired.

### Native required-check workflow contracts

The four `WorkflowTest` methods in `tests/test_shard.py` are retired. Three fail
on the current workflow because they require the removed Python shard matrix,
old dependency list or old job timeouts. `TestWorkflowNativeRequiredCheckWiring`
now verifies the surviving contract: the `unittest` check name, native dependency
list, unconditional fan-in, its five-minute timeout, classifier/docs/Go input
bindings, local toolchain constraint, and PR triggers excluding `edited`.
It also rejects restoration of the retired Python shard job/configuration.

`TestWorkflowRequiredCheckResults` already executes the actual shell gate against
success, failure, skipped and cancelled job results. The obsolete matrix shape
and timeouts for deleted jobs are intentionally not recreated. All 34 retained
Python shard tests pass (38 before); native macOS inventory increases by one.
This changes tests only, not the workflow or its remotely disabled state.

### Native local validation policy

Retired the four methods in `tests/test_local_fast_policy.py` and its timing entry.
`TestNativeLocalValidationPolicy` retains the role/plugin prohibition on unscoped
Python suites and the Git-routing/load-lesson safeguards, while asserting native
focused validation and runner-owned full gates and CI watching.
`TestCIWaitSkillContract` now also checks failure-log inspection and Git-routing
protection for explicitly assigned legacy handoffs. Existing
`TestRoleStandingRules` preserves lesson references and replacement-coverage rules.
The old positive requirements for the Python selector, role-owned watchers and
retired gate setting are intentionally replaced, not restored. The testing guide
now has native-command, deadline, missing-check and external-project gate contracts.
No role, skill, lesson or runtime setting is changed by this test migration.

### Native workflow concurrency contracts

`TestWorkflowConcurrencyPolicy` replaces all four methods of
`tests/test_ci_concurrency.py`; the module and its timing entry are removed.
Both tests and install workflow files must retain stable shared main groups,
per-PR groups, cancellation of superseded PR runs but not running main checks,
and push triggers restricted to main. Exact group expressions also exclude
per-SHA and per-run identifiers. No workflow configuration or activation state
is changed; these assertions do not prove hosted execution.

### Native documentation structure contracts

The eleven methods in `test_docs_index.py` and `test_readme_sections.py` are
replaced by `TestDocumentationIndexContracts`, `TestReadmeSectionContracts` and
`TestDocumentationStartsWithHeading` in the native tier suite. Both Python
modules and timing entries are removed. Tests retain exactly-once index links,
dangling-link detection, the four index groups, README section ordering,
approved section reasons, fenced-heading exclusion and top-level doc headings.
Mutation checks still exercise missing/duplicate links and extra/missing README
sections. Section reasons are explicit nonempty data rather than Python source
comments. The migration also restores three missing index links found by the
unchanged Python tests; it does not relax the index requirement.

### Native PR-template and role-pointer contracts

The twelve methods in `test_pr_template.py` and three in
`test_prompt_pointers.py` move to four native guard tests in
`pr_role_contracts_test.go`; both modules and timing entries are removed.
Coverage preserves ordered template sections, details placement, word guidance,
real evidence and no footer, skill metadata/size/standard, role enforcement,
12,000-byte role-pair budgets, provenance/examples and six skill pointers.
Missing/extra template sections are still rejected. Moved procedures must live
in their skill rather than being duplicated in the role. The stale exact phrase
“Never leave a placeholder” is replaced with the skill's current requirement to
list only actually run commands with exact arguments and output; the template's
explicit placeholder prohibition remains checked. No role or skill is edited.

### Native planning, review, drift and staleness guidance

Fourteen methods from `test_prompt_rules_{planning,review,drift,staleness}.py`
move to four native guard tests in `prompt_guidance_contracts_test.go`.
The four modules and timing entries are removed. Planning markers, lead steps,
request channel/spec-change pointers, review/QA/judge rules and commands, ephemeral
QA ports, drift-rule byte limits/placement and staleness guidance are retained.
The acceptance check executes the actual documented deletion-filter pipeline
against deleted bullets, empty lines, ordinary lines and an additions-only diff.
The stale QA marker “0 tests ran” becomes the current no-tests/fewer-than-claimed
failure rule. No role, skill, lesson, setting or runtime command is changed.

### Native test-count briefing rule

`TestNativeCountGuidance` and `TestMergedEvidenceRecipe` replace the five
methods in `test_prompt_rules_testcount.py`; its module and timing entry are
removed. The lead and worker-brief skill no longer instruct agents to count
Python definitions or pass tree ids to a counter. They require native counts
from merged/base checkout directories, explicit unavailable evidence and explained
removals with replacement coverage. The Cursor coder and acceptance-template
pointer use the same policy. The lead's pinned role fixture changes only for this
intentional rule update; lesson references are retained.

The native tests preserve the QA/judge merged-tree recipe and prohibit an actual
merge or worktree creation in those instructions. They reject retired Python
count rules throughout role Markdown. The former requirement that every count
reference repeat one Python sentence is retired; existing native counter tests
cover count failures and unexplained drops. Updated instructions apply to newly
loaded/reinstalled prompts; this change does not restart running sessions.

### Native coder and self-review contracts

The sixteen methods in `test_prompt_rules_coder.py` are replaced by three
native tests in `coder_guidance_contracts_test.go`, reusing the existing
`TestReviewWorkflowSourceContracts` for default model/agent/parallel counts.
Coder rules, permission boundaries, push form, step order, self-review metadata,
read-only bars, gated workflow criteria, fallback errors and reviewer hand-review
instructions stay covered. Stale C5/C10 assertions use the current native
count and focused-Go validation rules; no prompt content changes.

The Go suite executes the shipped JavaScript with a Node harness whose agent
function returns fixtures, verifying coder and default workflow modes, three
review calls, model selection, acceptance text and failed-angle handling.
It makes no real agent calls. As before, execution is explicitly skipped when
Node is unavailable; source contracts still run. The Python module and timing
entry are removed.

### Legacy spawn admission and resource tests

Retired `tests/test_gate.py` and its timing entry: 99 collected cases target
`factory spawn`, queued legacy agents, tick dequeue, `factory res`, old usage
reopen latches, host-wide Claude process counting, legacy Darwin reapers and
`worker_machines` placement. No retained test imports this module. This is not
the native gate suite and its removal does not disable a current merge check.

Current resource and dispatch contracts remain in the Go runner:
`TestUsageAndDispatchCaps`, `TestUsageProbe`, `TestUsageNewestAcrossMachines`,
`TestDailyUsageCapNativeLifecycle`, the dispatch/waiting tests in
`runcap_test.go`, and the placement/probe tests in `placement_test.go`.
The current cleanup suite checks busy/unknown process state and preservation of
protected work. These tests cover the native policies, not one-to-one emulation
of the old pane-count scheduler, reopen counters, reaper functions, resource
output or role-specific SSH placement. Those old orchestration contracts are
intentionally retired. Roles, settings, skills, runtime configuration and the
still-referenced legacy CLI/harness are unchanged; their deletion remains a
separate dependency boundary. Native test inventory is unchanged.

### Native PR evidence output distinction

The retained PR-check audit found that native `BodyProblems` accepted prose such
as “2 failed attempts” as a test-output marker. The Go parser now preserves the
documented failed-count suffix rule, accepting result lines and durations while
rejecting lowercase prose continuations. `TestBodyEvidenceOutputMarkers` covers
sixteen examples, including multiple matches and unrelated output markers.
Five of those cases failed before the fix. The mixed legacy `test_prcheck.py`
suite remains until its other contracts are mapped; this fix does not retire it.

### Native PR evidence format fixtures

Thirty-four evidence-format methods move out of `test_prcheck.py` into
`TestBodyEvidenceLegacyCases`. Its 39 explicit fixtures retain the original
bodies and expected outcomes, including five historical PR evidence sections,
command/output requirements, chained commands, environment prefixes, details
exclusion, real versus quoted headings, CRLF, indentation, tilde/backtick fences,
closer length and mixed-character refusal. Required refusal categories remain
checked; legacy CLI rendering and example hints are not part of this parser test.

The fixture expectations were copied from the original assertions, not computed
by `BodyProblems`. Existing output-marker tests separately cover prose versus
results. The remaining 60 Python CLI cases and their helpers are unchanged;
the module and its timing entry remain. This replaces expensive legacy CLI
setup for parser contracts without claiming retirement of the entire PR-check
or judge path.

## Native effective branch-rule coverage

The eight `StaleBehindOkRulesetTests` methods are retired from
`tests/test_judge_refresh.py`; its 82 legacy refresh tests remain unchanged.
`TestEffectiveBranchRules` covers strict and non-strict classic protection,
strict rulesets, later-page strict rules, unavailable and malformed rules. Its
request assertions require both pagination and slurping. Native policy checks
rulesets even when classic protection is non-strict, rather than inheriting the
old classic-only shortcut.

`TestEffectiveRulesClassicAbsenceIsNotAccessFailure` distinguishes confirmed
unprotected branches from ambiguous 404 and access errors, and asserts no
rules query on those errors. `TestEffectiveRulesPolledBaseAndCache` verifies
cache reuse, rejects the obsolete classic-only cache, and prevents cached rules
from overriding fresh strict protection. `TestEffectiveRulesReadFailureDoesNotCache`
adds explicit no-cache and successful-retry checks for unavailable and malformed
rules after confirmed classic absence. No runtime policy changes in this step;
the legacy runtime and the rest of its refresh suite are still present.

## Retired tick remote-alert test consumer

`tests/test_remote_url_check.py` and its timing entry are removed. Its seven
methods exercised only the old `remote_url_alert` tick hook: director messages,
deduplication/rearming, the legacy `factory_remote_url` setting, and URL masking
in that message. The native runner has no such director/tick alert lifecycle;
these messaging contracts are retired, not presented as a one-to-one Go port.

Native `TestReusedCloneOriginBeforeFetch` and `TestRemoteReusedCloneOrigin`
continue to verify refusal before fetching a changed, missing, multiple, or
push-overridden clone origin, and that refusal messages do not leak credentials.
The Python test-harness network guard remains: its explicit inert-remote user
list drops only the deleted module, retaining the guard and other URL suites.
The legacy CLI source and remaining harness consumers are not removed here.

## Retired tick schema and database relocation contracts

The 15 `SchemaVersionTests`, `SchedulesTableTests`, and `MigrationTests` methods
are removed from `tests/test_db_layout.py`, together with their private setup
helpers and schema-source hashes. They tested the Python tick's full schema
version, scheduler table, automatic relocation from `factory.db` to
`db/factory.db`, late-writer triggers, director failure messages, and rollback
of that relocation. Those old tick contracts are retired, not ported into the
native initializer. The ten legacy path-isolation and role-settings tests remain
unchanged, with the module's timing entry retained.

Native `TestInitHomeIsIdempotent` checks the runner's required tables and does not
claim the full legacy schema version. `TestInitHomeOnAnExistingFactoryDBChangesNothing`
checks preservation of existing columns, a project row, schema version, and file
mode. `TestFreshHomeIdlesAndIsHealthy` covers a fresh runner home. These are the
native initialization contract, not evidence that an arbitrary old-layout
database can be relocated automatically. No live database migration or recovery
is performed by this test retirement.

## Native worker credential protocol foundation

`go/internal/workercred` now implements token-file reads and the repository-scoped
Git credential request protocol formerly supplied by `scout/ghcred.py`.
Files must be regular, owned by the process user, mode 0600, and not a final-path
symlink. Reads use the checked descriptor, are bounded to 16 KiB, and reject
empty, non-printable, invalid UTF-8, or whitespace-containing tokens. The
explicit sandbox `GH_TOKEN` takes precedence; an invalid explicit token never
falls back to the file. Tokens are read at call time for rotation.

The Git helper answers only HTTPS requests for exactly `github.com` and an
allowlisted repository path, with optional `.git`. Store/erase write nothing;
refusal errors contain no request or token values. Requests are bounded to
64 KiB. Tests use synthetic tokens and disposable files only.

This package is not yet wired into native sessions. The command adapter, secure
per-agent configuration/shim creation, role selection, remote-session placement,
and launch preflight remain required before deleting `scout/ghcred.py` or its
worker-spawn tests. No authentication behavior changes in this foundation step.

### Native credential command adapter

The database-free `hivemill worker-credential` command now exposes
`git-credential REPOS get|store|erase` and `gh-shim GH CONFIG_DIR [args...]`.
It stays on the session machine even when ordinary commands forward to a
coordinator. The evaluator home restriction still runs before this command.
Arguments for the real `gh`, including `--help`, pass through unchanged.

The shim requires absolute executable/config paths and a valid worker token,
replaces `GH_CONFIG_DIR`, sets `GH_PROMPT_DISABLED=1`, and removes alternate
GitHub token variables before replacing itself with the executable. Missing or
invalid tokens prevent execution; exec failure reports no underlying diagnostic
or arguments. A successful exec preserves the child exit status and signals.
No database is opened. Tests use synthetic credentials only.

Secure per-agent shim/config creation and session launch integration are still
pending. This command adapter alone does not make native sessions honor legacy
`worker_gh_roles` or permit deleting the Python credential helper.

### Native per-session credential setup

`workercred.Prepare` creates private per-agent Git configuration and a `gh`
wrapper under the selected account's state directory. Directory traversal uses
owned, no-follow directory descriptors. Config and wrapper files are written
atomically relative to those descriptors; an existing file symlink is replaced,
not followed. Modes are 0700 for private directories/wrappers and 0600 for Git
configuration. Only paths and commands are written, never token contents.

Setup requires a valid token directly under the account's resolved
`.config/factory` directory, absolute executable paths, an allowlist, a valid
agent name, and absolute nonempty PATH entries. Returned environment values clear
inherited token/askpass/config overrides and point to the worker files. Caller
supplied identity values are quoted as Git configuration, and the wrapper uses
shell-quoted command arguments. Tests parse the configuration with Git and run
the wrapper against a harmless fake binary, including paths containing spaces.

Role selection, identity lookup, local/remote setup invocation, launch preflight,
and enforcing this environment in actual sessions remain to be integrated.
The Python helper remains until that is done. Main removed the legacy Python
test tree in T-2274; the native setup tests cover this primitive, not session
launch integration.

### Research flow, lead goals, herdr dashboard, load gate, project remote tests (T-2267)

None of these ran in CI after G-048 (main is Go only). Removing their timing
entries, and those of T-2268, left the biggest modules alone on shards above the
15% bound, so `test_shard` now peels off, biggest first, each module over the
bound of the shards left, requires it alone, and bounds the shards left.
Removed five Python modules and their timing and scrub allowlist entries:

- `test_research_flow.py` (7 methods): exact text in the old `factory msg` /
  `factory task reopen` research relay assets (lead `research-flow`, pm
  `research-plan`, director `delivery` skills, `roles/boss.md`,
  `roles/_common.md`). Old roles runtime; no Go port. `guard/research_skills_test.go`
  covers only `roles/plugins/researcher`, not these relay assets.
  Follow-up: port the relay text checks if those assets move to the native runtime.
- `test_cursor_lead_goals.py` (16 methods): the lead/coder `factory goal show`
  scope through the guard hook. Mostly covered by `guard/lead_goals_test.go`
  (shell wrappers, local scripts, fail-closed membership).
  Follow-up: add a non-HQ lead `trap 'factory goal show G-001' EXIT` case, and
  assert `broad factory reads` on the coder sibling-goal denial there.
- `test_herdr_app_dashboard.py` (2 methods): the shipped-file check is ported to
  `install/herdrapp_shipped_test.go`, which also runs the mod's node suite
  (`plugins/hivemill/herdr-app/tests`) when node 22 or newer is on PATH and skips otherwise.
- `test_load_gate.py` (11 methods): the Python test-slot load gate
  (`tests/_slot.py` `load_state`/`acquire`/`local_run_gate`, `ci/affected.py --run`).
  Python CI tooling that the Go gate does not use; no Go port. The code stays
  until those Python tools are retired.
- `test_project_remote.py` (22 methods): the per-project remote rule in
  `git_config_refusal`, used by `cmd_refresh`, `prepare_worktree` and the merge
  paths in `bin/factory`. Old chain; no Go port.
  Follow-up: if the native refresh/spawn path gains a per-project remote check,
  port the registered-clone, worktree, qa-clone, symlink, NUL byte, dot
  component, trailing newline, relative path, duplicate row and factory-row cases with it.
  Follow-up: its two `email` lines in `ci/scrub_history_allowlist.txt` were removed
  as the task asked, but the published history still holds those lines. If the
  fresh_export history scan flags them, re-add the two hashes (the scan prints
  them with `--show-line-hash`).

### Hermetic git and git hardening tests (T-2268)

`tests/test_git_hardening.py`, `tests/test_git_env_hermetic.py` and `tests/test_hermetic_spawn.py` are deleted. The
runner's git goes through `gitx` (`RealTools`, `gitAs`). New tests are in `go/internal/hm/git_hardening_test.go`.
Methods whose only subject is old-chain code are retired: the Python tick, `export`, `prepare_worktree`, `clean`,
`factory_remote_url` TOFU and `git_config_refusal`, the Python test harness, and `_gitenv`.

`test_git_hardening.py` (class `TickGitHardeningTests`):

| Method | Go test, or retired and why |
|---|---|
| `test_reference_transaction_hook_not_run_by_tick` | `hm.TestRunnerGitSkipsPlantedHookAndFsmonitor` |
| `test_fsmonitor_config_is_refused_and_overridden` | `hm.TestRunnerGitSkipsPlantedHookAndFsmonitor` (override); the refusal event is old-chain tick |
| `test_hook_runs_without_the_override` | control step in `hm.TestRunnerGitSkipsPlantedHookAndFsmonitor` |
| `test_git_protocol_and_proxy_not_executed` | `hm.TestRunnerGitRefusesNonHTTPSTransports`; argv and env values in `gitx.TestArgvGolden`, `ghx.TestGitEnv` |
| `test_commit_gpgsign_is_forced_off` | `hm.TestRunnerCommitForcesSigningOff`; values in `gitx.TestArgvGolden`, `ghx.TestGitEnv` |
| `test_tick_refuses_and_takes_no_git_action` | retired: Python tick config allow-list (`git_config_refusal`), no Go port |
| `test_export_alone_refuses_state_commit` | retired: Python `export` and state branch |
| `test_global_config_is_out_of_scope_xdg_attributes_refuse` | retired: Python tick allow-list |
| `test_live_like_config_passes` | retired: Python `git_config_refusal` |
| `test_remote_url_shape_rejects_dot_segments` | retired: Python `_FACTORY_URL_SHAPE`; the guard copy has `guard.TestFactoryURLShapeOK` |
| `test_remote_url_tofu_ignores_a_dot_segment_origin` | retired: Python `factory_remote_url` TOFU |
| `test_config_set_factory_remote_url_validates_the_shape` | retired: Python `config` command |
| `test_remote_url_tofu_stores_the_live_origin_and_records_an_event` | retired: Python TOFU |
| `test_remote_url_configured_wins_over_the_live_checkout` | retired: Python TOFU |
| `test_remote_url_malformed_or_missing_live_origin_fails_closed` | retired: Python TOFU and `git_config_refusal` |
| `test_remote_guard_refuses_changed_origin_through_the_tick` | retired: Python tick; worker pushes have `guard.TestG1LiveRemotePushCRemoteUrlRefusedForWorkers` |
| `test_spawn_worktree_refuses_planted_config_before_fetch` | retired: Python `prepare_worktree` |
| `test_worktree_add_does_not_run_includeif_smudge_filter` | retired: Python `prepare_worktree`. Gap, not a lost Go test: Go `gitx` forces off hooks, fsmonitor, transports and signing but not smudge filters, merge drivers or `includeIf`, so the Go runner's `worktree add`, checkout and merge still run a planted filter. Follow-up for `gitx` |
| `test_worktree_checkout_still_runs_after_guard` | retired: Python `prepare_worktree` |
| `test_retry_switch_is_guarded` | retired: Python `prepare_worktree` |
| `test_retry_switch_control_marker_appears_when_guard_bypassed` | retired: Python `prepare_worktree` |
| `test_guard_refusal_leaves_no_worktree_or_branch` | retired: Python `prepare_worktree` |
| `test_failed_checkout_removes_half_made_worktree_and_branch` | retired: Python `prepare_worktree` |
| `test_failed_checkout_keeps_preexisting_branch_and_other_worktree` | retired: Python `prepare_worktree` |
| `test_clean_refuses_fetch_on_planted_config` | retired: Python `clean` |
| `test_clean_repo_no_refusal_event` | retired: Python tick refusal event |

`test_git_env_hermetic.py`:

| Method | Go test, or retired and why |
|---|---|
| `ScrubTest.test_drops_repo_pointing_vars_keeps_identity` | partly: `gitx.TestEnvScrub`, `gitx.TestEnvExplicitEnvIsScrubbedToo` and `hm.TestRunnerGitIgnoresInheritedGitDir` cover `GIT_DIR`, `GIT_WORK_TREE` and `GIT_COMMON_DIR`. Go `gitx` does not drop `GIT_INDEX_FILE` or `GIT_ALLOW_PROTOCOL`: a follow-up for `gitx`, not a lost Go test |
| `InheritedGitDirTest.test_modules_refuse_inherited_git_dir_and_leave_scratch_repo_untouched` | partly: `hm.TestRunnerGitIgnoresInheritedGitDir` covers the runner's git; the new hm tests clear inherited `GIT_DIR` before their plain-git setup, but no lint checks every Go test helper does |
| `InheritedGitDirTest.test_unscrubbed_git_does_write_to_inherited_git_dir` | retired: control for the Python test modules |
| Other `ScrubTest` methods (7) | retired: Python `_gitenv` scrub, leak check and import check |
| `RemoteGuardTest` (7) | retired: Python harness remote guard and `set_gh` |
| `NoRoutableIdentityTest` (2) | retired: lint over Python test files |
| `EveryGitModuleUsesTheHelperTest` (1) | retired: lint over Python test files |
| `RawGitRemoteGuardTest` (7) | retired: AST lint over Python test files |
| `RemoteUrlsPassthroughTest` (4) | retired: Python harness git wrapper |

The Python lints and harness guards above (`_gitenv`, `assert_hermetic`, the harness git wrapper) protect only the
remaining Python test modules. Those no longer run in CI (G-048), so the tests of their guards retire with them. The
Python tick code (`git_config_refusal`, `prepare_worktree`, `factory_remote_url`) is old-chain code that native Go does
not run, so its tests retire too.

`test_hermetic_spawn.py` (class `HermeticSpawnCase`, 7 methods): retired. All seven test the Python harness:
`assert_hermetic`, `load_factory` and an in-process Python `spawn`.

`ci/shard_timings.json` and `ci/scrub_allowlist.txt` lose their entries for these files. The
`ci/scrub_history_allowlist.txt` entry for `tests/test_git_hardening.py` stays: the history scan reads removed lines too,
and the published history still holds that line.

## Step 6 kept-set cut, ci/ and Go part (T-2249)

The risk-tier and release-check tests under `go/internal/citools` use neutral
fixture paths; the classifier's definition matching is tested with a fixture
rules file. `ci/affected.py` drops its old-CLI rule (rule 3), and the three
`tier_rules.json` copies drop the old-CLI `sensitive_defs` entries, so the
shipped `sensitive_defs` is empty and a change to the paused old chain under
`bin/` is tiered by size until `bin/` is deleted (a `bin/**` path rule would
also hold every managed project's own `bin/` changes). `docs/risk-tiers.md`
still describes the old entries; it goes with the step 6 doc pass. The `scout/` sandbox paths stay in
`sensitive_paths` while those files ship and go with `scout/`. The web-only CI
tools (`ci/screenshots.py` and the like) were already gone, and T-2274
deleted `tests/`. The guard corpus, guard tests and the role
prompt goldens keep their old-CLI strings (guard and `roles/` scope).

## Python in ci/ shell scripts (T-2288)

`ci/local_go_gate.sh` no longer byte-compiles changed Python files. The two obs screenshot
scripts seed their throwaway factory and pick a port with `go/cmd/obs-fixture`.
`docs/design/g-019/capture.py` is deleted; its screenshots stay as a design record.

## Retired Python public-text and scrub tools (T-2266)

T-2266 deleted `ci/pre_push_public_text.py`, `ci/public_text_guard.py` and
`ci/scrub_scan.py`. The Go commands `ci-public-text-guard`,
`ci-pre-push-public-text` (and `hivemill check public-text`) and `ci-scrub-scan`
are now the only tools; their native tests and `go/internal/guard` cover the
behavior. Docs, allowlist comments and Go help text now name the Go commands.

Left to other tasks: the Python tests under `tests/` (T-2274 deletes `tests/`),
the old `bin/` chain, which still names the Python tools, and the
`tier_rules.json` copies, `ci/affected.py` and `ci/shard.py` (T-2249). The
history allowlist keeps its entries for `tests/test_scrub_scan.py`, because
history scans still read those old blobs.

## Retired Python risk tier, sharder and shlex golden tools (T-2269)

T-2269 deleted `ci/risk_tier.py`, `ci/shard.py` and `ci/shlex_golden.py`.
Their tests under `tests/` were already gone (T-2274). The Go `ci-risk-tier`
replaces the tier module; nothing replaces the sharder, because CI runs native
Go tests and the Go `ci-shard` wrapper was already retired. No kept `ci/*.sh`,
`.githooks`, workflow, `go/internal/hm` or `go/internal/citools` file ran them;
the edits are text and rules:

- The three `tier_rules.json` copies and the merge guard's T3 "tier
  classification" list drop `ci/risk_tier.py`; the merge guard test uses
  `ci/tier_rules.json` instead.
- `go/internal/shlex/testdata/golden.json` stays as the checked-in CPython 3.13
  record; only its generator is gone.
- The risk tier testdata README names the deleted module in words and keeps its
  provenance commit.
- The paused `bin/factory_cli.py` loads no Python tier module. A manual
  `factory task tier T up TX` still works; `factory task tier --classify`, the
  mechanical merger's tier (`mech_tier`) and the fix carry-over
  (`judge_fix_carry_walk`) fail closed with "classifier unavailable", so with
  `risk_tiers` on, mechanical merges block and fix pushes are reviewed again.
- `ci/affected.py` names the retired sharder in words in its docstrings; its
  code is unchanged.

Left: `ci/affected.py` and `ci/shard_timings.json` stay until the guard tests
stop pinning them: `TestG2UvWrapperRealFilesExist` in
`go/internal/guard/g2b_test.go` stats `ci/affected.py`, and
`TestLegacyShardTimingMetadata` reads `ci/shard_timings.json`. Changing those
tests is guard scope, an owner edit.

## Retired `ci/affected.py` and `ci/shard_timings.json` (T-2327)

T-2327 deleted both files. `hivemill affected` (`go/cmd/hivemill/standalone.go`,
`go/internal/citools/affected`) replaces `ci/affected.py`. With the owner's
consent, the guard tests that pinned them were swapped one for one:

- `TestG2UvWrapperRealFilesExist` stats `go/cmd/hivemill/standalone.go` in
  place of `ci/affected.py`.
- `TestG2UvWrapperCoderRealFileArgumentsAllowed` runs the same `uv run python3
  <file> --help` case on a `.py` file the test writes into a temporary directory
  outside the repository (the spec forbids adding a tracked `.py` file).
- `TestLegacyShardTimingMetadata` now requires that `ci/shard_timings.json` does
  not exist, where it used to require `{}`.

Command strings that name `ci/affected.py` in guard tests, the guard corpus and
`go/internal/citools` tests are classifier input, not file reads, and stay. The
paused `bin/factory_cli.py` still names `ci/affected.py`: its pre-check reports
n/a when `origin/main` has no such file, and its fast gate command
(`gate_fast_projects`) compiles the file by path, so that mode fails until
`bin/` is deleted.

## No Python left outside `roles/` (T-2289, G-048 final)

Owner 2026-12-07: "all python code gone and moved to go". After the deletion
chain, `git ls-files` finds no tracked `*.py` file and no file whose first line
is a Python shebang anywhere in the repository, `ci/` and `docs/` included.
`roles/` holds none either; the owner keeps that tree as it is, so the rule
does not cover it.

`TestNoPythonInRepo` in `go/internal/citools/langshare` keeps it so: it lists
the tracked files at the repository root and fails on any Python extension (`.py`, `.pyi`, `.pyw`, `.pyx`, the same set `internal/nonewpy` uses) or
Python-shebang first line outside `roles/`. A new Python tool must be written
in Go instead.

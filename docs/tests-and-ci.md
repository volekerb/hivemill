# Tests & CI

The active worker guard is Go-only. The Python implementation and comparison tools are retired; see [the Go corpus checks](guard-diff.md).

**Since T-2255 the tests workflow and remote gate invoke Go checks instead of Python unittest shards.**
Go guard tests remain mandatory. Repository conflict-marker and role-budget checks run through `ci-hygiene`;
generic secret/public-text scanning runs through `ci-scrub-scan` with the committed allowlist, including docs-only changes.
The Python docs-index and legacy runner-policy tests are no longer gates in this workflow. The separate install workflow
still contains legacy Python smoke tooling until the installer migration lands. Some Go parity tests still invoke Python
reference scripts when available; removing those references is a separate G-048 deletion step.

`.github/workflows/tests.yml` has these jobs:

| job | what it does |
|---|---|
| `ci-tier` | classifies the diff (`ci-tier classify`, built from the base commit) |
| `docs-check` | on a docs-tier pull request: `ci-tier docs-check` (links and fences of the changed markdown) |
| `go` | gofmt, `go vet`, `go test` (`-race` in the deep run), `go build`; skipped steps on a docs pull request |
| `unittest` | fan-in: `go` succeeded (docs lane: `docs-check` succeeded), then the test-count gate |
| `guard-unittest`, `guard-equiv` | compatibility names that fail unless the Go job succeeded |

These jobs are gone: `unittest-shard (1)` to `(10)`, `guard-unittest-shard (1)` to `(3)`, `guard-equiv-shard (1)` to `(4)`,
`guard-diff`, `guard-self-compare`, `guard-evaluator-home-loosen` and `guard-equiv-rest`. A branch protection rule that
still requires one of them waits forever: the owner removes them from the required checks. `ci/publish_metadata.json`
`required_checks` now lists only existing aggregate checks. Changing that file does not itself change live GitHub protection.

The Python `tests/` tree is deleted (T-2274, owner 2026-12-07): its tests were removed without porting, and nothing runs them. `ci/shard_timings.json` is `{}`; The Python sharder was deleted in T-2269. `ci/affected.py` remains only while guard tests reference it; it cannot run without `tests/`. The two fixtures Go tests read moved to `go/internal/guard/testdata/` (`public_text_corpus.json`, `claude_prompts/`).

The judge only treats a missing CI report as green until `required_checks` is set. After this workflow has merged, the director enables the gate with `factory config required_checks unittest`; from then on `factory judge --merge` refuses with "required check unittest missing" until that check is present and green.

### Repo hygiene (`ci-hygiene`)

`go/cmd/ci-hygiene` (`go/internal/citools/hygiene`) runs in the "Repository safety scans" step over tracked files. It flags any line that starts with a seven-character conflict marker (`=======` is allowed: it is a markdown underline). It also checks that `roles/_common.md` plus any one `roles/<role>.md` stays within 11412 bytes. Raising that target is its own PR; prefer moving detail into a per-role skill under `roles/plugins/<role>/`. Token-shaped secrets are scanned by `ci-scrub-scan` below, with its own rule set: it has no Slack-token rule, and its Anthropic-key pattern is narrower than the one the deleted Python hygiene test used.

### CI test-count gate

Inside the `unittest` aggregator job, the lines matching `^func Test` in the tracked `go/**/*_test.go` files of the PR tree and of its base commit are counted, and `ci-test-count-gate check` prints `base=<X> pr=<Y>`. The job fails if the PR has fewer Go tests than base (before T-2255 it counted Python unittest tests with `ci/test_count_gate.py`). To drop tests on purpose, put a line `tests-removed: <reason>` (non-empty reason, line start, case-insensitive) in the PR body; the job then passes and logs the drop. The workflow does not trigger on `pull_request` `edited`: an edit-only run would put a second `unittest` check (a skipped job counts as passing for a required check) on a head SHA whose full run is pending or red, and its concurrency group would cancel that run. So editing the body alone re-runs nothing: after adding `tests-removed:`, re-run the failed `unittest` job (the gate reads the live body via `gh`, not the stale event payload) or push a commit.

Config `max_total_claude` (default `10`, see `factory config`): the spawn gate also closes when the host runs that many claude processes in total, the owner's own panes included (top-level ones only; a spawn with no process yet still counts).

### Generic scrub check (T-0392)

The native scrub step in `.github/workflows/tests.yml` runs `ci-scrub-scan --tree .. --allowlist ../ci/scrub_allowlist.txt` from `go/` with `SCRUB_TERMS_FILE` unset (generic patterns only: home paths, LAN addresses, non-example emails, token shapes) and fails on any hit, printing it. A new hit is fixed by rewriting the line to a neutral placeholder (`/home/user`, `example.com`) or, when the literal is the point (vendored attribution, guard-test data), by adding an exact `path:pattern-id:regex  # reason` line to `ci/scrub_allowlist.txt` (format in `docs/scrub-scan.md`; write `hom[e]` instead of `home` in the regex so the allowlist is not a hit itself). Owner terms are never in CI: they live only in the owner's local terms file and are never allowlisted.

### Running tests locally

Run the Go tests of the packages your change touches from `go/`, e.g. `go test ./internal/hm/`. There is no Python suite to run (T-2274). The Python sharder is retired (T-2269). The remaining `ci/affected.py` selects Python test modules only and fails with `tests/` gone; do not use it as a native Go gate.

### CI tiers: native Go classifier

CI uses `go/cmd/ci-tier`; there is no Python classifier or Python module selection. The classifier is built from the **base commit** using `git archive` of `go/cmd/ci-tier`, `go/internal/citools/tier`, `go/internal/citools/affected`, `go/go.mod` and `go/go.sum`. A PR therefore cannot change its own classification. A failed classifier archive, build or execution falls back to the full suite. In the docs-check job, a failed build fails the step.

| tier | when | what runs |
|---|---|---|
| docs | only Markdown under `docs/`, or root `README.md`, `CHANGELOG.md`, `CONTRIBUTING.md`, `SECURITY.md`, `CODE_OF_CONDUCT.md` | docs-check; Go steps skip on PRs; required `unittest` fan-in verifies the result |
| normal | other changes below the risk thresholds, including role prose, embedded prompts and scripts under docs | Go checks |
| risky | CI, guard, citools, hook, settings, systemd, workflow or bin paths; a new top-level entry; more than 600 changed lines; binary/non-text diffs | Go checks |

The authoritative rules live in `go/internal/citools/tier/tier.go`. Non-docs changes always select full Go mode, even when no test names the changed file. `workflow_dispatch` runs the full suite; a push to main is classified against the previous main head, with a full fallback when it is unknown. The Go test-count gate remains enabled in every tier. The workflow definitions are separate from whether hosted workflows are currently enabled.

Run `(cd go && go run ./cmd/ci-tier classify --root .. --base origin/main --head HEAD)` to inspect a branch locally.

### Go

The `go` job in `tests.yml` (`actions/setup-go@v7`, `go-version-file: go/go.mod`, `GOTOOLCHAIN=local`) runs in `go/`: a gofmt check (lists the unformatted files on failure), `go vet ./...`, `go test -count=1 ./...` (`-race` only in the deep run), `go build ./...`. The `unittest` aggregator has `needs: [ci-tier, docs-check, go]`: outside the docs lane it fails unless `go` succeeded, so a red `go` job turns the required `unittest` check red. Run locally (toolchain: `docs/go-toolchain.md`):

```
cd go && test -z "$(gofmt -l .)" && go vet ./... && go test -race -count=1 ./... && go build ./...
```

Before T-2255 the `guard-equiv` jobs compared the Go and Python guards here; now `guard-equiv` succeeds without running anything. Measured hook latency: `docs/worker-guard-go.md` ("Latency").

Cost and fork-safety policy for these workflows (free runners only, `go/internal/citools/cipolicy`): [ci-cost.md](ci-cost.md).

### Run budget: deep run (owner 2026-11-17, T-2255)

`gh workflow run tests` (`workflow_dispatch`, at most weekly; no `schedule` trigger, `ci/ci_policy` forbids it) is the deep run: `go test -race`. Pull requests and pushes run `go test` without `-race`. Before T-2255 the deep run also ran the Python suite and the Python-vs-Go guard comparisons.

## Retired utilization harness

The 18 methods in the former `tests/test_util_alerts.py` exercised the old tick,
`util_samples`, worker targets, lead/director/boss escalation, and
`max_live_agents` / `max_total_claude` breach notifications. Those mechanisms and
their sample-age/gap rules are retired, not reproduced in the native runner.
The shared fixture has no remaining test consumers.

Native idle alerts use active goals, available run slots, and time since dispatch
(`idle_alert_min`), with owner delivery, rate limiting, recovery closure, and
rearming. `TestStarvationAlert`, `TestIdleAlertMinutes`, and the blocker tests cover
these controls. This is not parity with the old per-priority escalation schedule.
Native resource/usage caps and session-idle recovery have their own Go tests; the
old cap-breach tests do not establish native config permission policy.

The retained behavior from the three old waiting-goal tests is covered by
`idle_wait_test.go`: an entirely waiting workload (review, owner decision, CI,
merge, or held runs) does not produce a generic idle alert. Native run state takes
precedence over a stale task status. Ready work or an active goal needing planning
still makes starvation observable. Specific CI, held-question, and queue-blocker
alerts remain responsible for why waiting work has not progressed; their timing
and delivery are unchanged. No roles, settings, skills, or resource caps change.

## Native config coverage

The 15 legacy `test_flags.py` methods are retired with the old `factory flags`
command and its duplicated `DEFAULT_CONFIG` / `bin/flags.json` registry. Native
`config_contract_test.go` checks current override/default values, read-only config
listing and reads, unknown-setting rejection without mutation, and the existing
worker/planner/lead versus owner/director/boss mutation boundary. Existing config
model-validation and factory-key tests remain. This is not parity with legacy
flags JSON, promotion metadata, or the old any-role flags-read permission; those
interfaces are not part of `hivemill config`. This retirement does not remove or
change role, settings, skill, or legacy registry assets.

## Retired Python daemon gate cases

Thirteen methods in `test_gate.py` tested the old mechanical-merge subprocess
launcher (two), Python web-server PID file (four), a source-text assertion about
`nice` (one), and hidden tick-phase deadline flags (six). These implementations
are retired. The rest of the mixed gate module remains, including memory, usage,
process identity, temporary-filesystem floors, and placement checks.

Native daemon exclusion and takeover are covered by `TestDaemonRefusesSecondWriter`
and `TestDaemonTakeOver`; native service rendering by
`TestDaemonPlistRendersForAStandaloneHome`, `TestLaunchdDaemonPlist`, and
`TestObsServiceNextToTheDaemon`. Background-job survival and PID reuse have native
local-CI tests. These are native lifecycle contracts, not assertions that the old
serve PID-file protocol, hidden tick deadline, or detached merge launcher survive.
No runtime code, resource limits, process-identity checks, roles, or settings change.

CI policy migration: the 35 methods in `tests/test_ci_policy.py` are retired. Native `cipolicy` preserves 54 frozen workflow/Dependabot cases from the 32 fixture methods and replaces the three repository/good-fixture checks with native repository checks plus the same clean fixture. The checker now also runs through `ci-hygiene`; runner routing and the hosted-only allowlist are unchanged.

The native affected-source reader uses 36 fixed Python-AST contracts in
`go/internal/citools/affected/testdata/pysrc.json`, replacing its optional live
Python comparison across remaining repository sources. These contracts retain
exact unit spans/text and bare-call counts while old source trees disappear.
They do not require Python or silently skip without it; lexer-error and fuzz
checks remain. This is representative syntax coverage, not exhaustive grammar
validation. The legacy `ci/affected.py` stays until its own task, but its Python
tests went with the rest of `tests/` (T-2274).

Archive guard replays no longer depend on `python3` being on PATH: member listing
is native Go. The obsolete replay skip and its per-case flag are removed. Clean
and `.git/config` bzip2 fixtures are stored as base64 in
`go/internal/guard/testdata/archive_bzip2.json` (GNU tar entries compressed with
Python's bz2 during migration); tests decode them in Go and always execute both
allow/block cases. No extraction-policy checks or expected replay results change.

Guard allowlist and text-scanner tests compare the unchanged corpus against
recorded reference results without launching Python: 350 Unicode allowlist cases,
seven invalid-UTF-8 errors, the existing text corpus and 2,500 deterministic mixes.
Input digests bind every record to the exact cases. The real-Git push-range test also uses recorded results: seven original ranges
and one isolated identity range, with deterministic commit dates. It still
creates real commits, merges and image metadata and compares complete hit/error
results; only temporary paths and commit IDs are normalized. No push assertions
are removed.

The guard suite no longer runs the old `bin/factory init` smoke case
`TestG2ScratchInitRealFactoryInitCreatesTheDBUnderTheTempFactoryHome`. That case
executed the legacy CLI directly and asserted only that a DB file appeared; it
did not call the guard. Native initialization is covered by
`hm.TestInitHomeIsIdempotent` (DB location, schema, directories and repeat init),
`hm.TestInitHomeOnAnExistingFactoryDBChangesNothing` (preserved schema, rows and
permissions), `hm.TestFreshHomeIdlesAndIsHealthy`, and CLI tests
`TestInitThenProjectGoalTask` and `TestInitGivesTheHomeItsFilesAndTheNoreplyIdentity`.
The scratch-init guard allow/deny tests remain; no legacy command spelling is
removed from the guard's protections.

The pre-push command tests run the native executable without a Python reference
process or availability skip. They retain ten push scenarios, four argument-error
cases, two unreadable-config homes, missing-base refusal and 21 URL contracts.
The ref-name refusal now uses a valid clean commit in the same repository and
requires the owner-term hit, rather than accidentally passing on a missing base.

The public-text and scrub command tests retain all 45 original differential
invocations as native executable contracts (24 public-text, 21 scrub), plus their
existing direct error assertions. Real files, trees, Git histories, image metadata,
Unicode cases and allowlists remain exercised. Temporary roots and known synthetic
history IDs (resolved independently from Git) are normalized;
complete outputs and the original stderr comparison policy remain checked. Input
digests and per-test invocation counts reject missing or stale contracts. Neither
package skips when Python is absent.

`TestGenericTreeRejectsNewHomePath` runs the clean-to-blocked Git-tree regression
without Python or owner terms. The Python scanner is retired (T-2266), and the
Python tests went with the rest of `tests/` (T-2274); `ci-scrub-scan` is the only
scanner. Workflow activation is separate from this
migration; a disabled workflow is not evidence that the repository scan passed.

The migration-only `ci/guard_port_check.py` and its embedded self-test are retired
now that `go/internal/factorytest` is gone. No workflow or runtime caller remained.
Historical case maps and the native guard tests are retained, as is
`ci/guard_mutation_check.sh`; see [the migration record](guard-port.md).

Installer container smoke is now `go run ./cmd/ci-install-smoke --mode head`
(or `latest`, with `--workspace` pointing at the checkout), run from `go/` as
root **only inside a disposable Debian/Ubuntu container**. It installs packages
and creates a plain test user. The workflow bootstrap no longer installs Python.
The 21 legacy installer-smoke test methods are replaced by native acceptance,
tag selection, user-environment, toolchain lookup, staged verifier, and CLI
usage tests. The real container run still checks root refusal, verified downloads,
installed executables, health, and rerun refusal without touching the clone.

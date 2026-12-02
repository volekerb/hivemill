# Testing policy: local = fast, CI = full

Owner decision 2026-10-29 (T-0642): agents run only fast checks locally and take the rest from CI. Full local suites held the load gate for hours.

## Locally (coder, reviewer, QA)

- Lint: `python3 -m py_compile` on the touched Python files.
- `python3 ci/affected.py --base origin/main --quick --run`: the smoke set (config key `affected_smoke`) plus the modules the diff can affect, in one process, under 2 minutes. It prints the elapsed time. When the diff needs the whole suite it prints `FULL needed: rely on CI` and runs nothing; stop there.
- Load gate (owner M16816): while load1 >= `gate_max_load_ratio` x CPUs, only one local suite runs box-wide. `ci/affected.py --run` and `ci/guard_diff.py` run locally (CI unset) refuse with `load1 X >= cap Y: one local suite box-wide (M16816); rely on PR CI` and exit 5 when another suite holds a test slot, and take the one slot otherwise. Selection mode (`--list`) is never gated; `tests/_slot.acquire` and `factory prcheck` refuse at once too. Exit 5 is not a FAIL: use the PR CI result (L-052).
- A failing test: rerun only that module, `python3 -m unittest discover -s tests -p test_X.py` (or `python3 -m unittest tests.test_X`).
- Never `python3 -m unittest discover` over the whole tree, a wildcard `-p`, or `python3 -m unittest` with no module. The worker guard (`roles/hooks/worker-guard.py`, `unittest_full`) refuses these for the coder, qa and reviewer roles with a message pointing to `--quick`.
- The same holds for `pytest` / `python3 -m pytest` with no path and no `-k`, or with `tests/` or `.` as the only path (`pytest_full`, T-0435). Only a `.py` file or node id counts as a target (no glob characters); a directory is not a target; name a file or use -k. Allowed: a file or node id (`pytest tests/test_x.py`), `-k name`, `python3 -m unittest -k name`. There is no flag or env override: QA whose acceptance needs a merged-tree full run asks its lead.
- Never export `GIT_DIR`, `GIT_WORK_TREE` or other `GIT_*` variables for a test run (lesson L-050): the harness git calls would hit the real repo. Before a run, `env | grep ^GIT_ | grep -v ^GIT_EDITOR=true` must print nothing.

## In CI

Since T-2255 (owner 2026-12-01) CI runs Go checks only: gofmt, vet, `go test`, build, the docs check and the Go test-count gate. No Python tests run in CI or in the remote gate (`docs/tests-and-ci.md`). Agents wait with `gh pr checks <pr> --watch` (coders: skill `coder-skills:ci-wait`) and read a red check with `gh run view <run> --log-failed`. Reviewers and QA judge the diff and the CI result; QA runs targeted checks for its acceptance criteria, not the suite.

## The merge gate

For projects listed in config `gate_fast_projects` (default `factory`), `factory gate run` runs fast mode: `py_compile` + `ci/affected.py --quick --budget 600 --run` against the verified main. The judge still needs the GitHub checks green, so CI is the full gate. Rollback: `factory config gate_fast_projects ''` restores the project's `gate_cmd`.

### Native affected-test command

`hivemill affected --base origin/main --run` validates the checked-out Go module
(at the repository root or under `go/`). It currently runs all Go packages with
`-p 2`, `-count=1`, and read-only module dependencies. Selection-only mode prints
`./...`; it does not mean tests passed. Non-Go projects must configure `gate_cmd`.

The default deadline is 1,200 seconds; `--quick` uses 120 seconds unless
`--budget SECONDS` is specified. A deadline kills the test process group on Unix
and returns a nonzero result. The runner no longer accepts a budget exhaustion,
load refusal, or legacy “FULL needed” message as successful validation.

Run mode requires the requested head to be checked out and committed. Untracked
`.hivemill/` gate evidence is allowed; other untracked or modified tracked files
are refused. An unchanged tree is reported explicitly. A changed tree with no
completed Go tests fails rather than receiving a green result. Scheduling of
factory CI jobs remains the runner's responsibility via `local_ci_jobs`.

`go run ./cmd/ci-test-count-gate count <directory>` (from `go/`) prints one integer.
Use `..` for this checkout or the path to a separate base checkout; this argument
is a filesystem directory, not a Git ref such as `HEAD` or `origin/main`:
the number of Go tests and fuzz targets discovered in the root or nested `go/`
module. Missing or invalid checkout paths and unreadable module files fail without
printing a count. An existing directory with no root or nested Go module counts
zero. It never imports Python tests. The retired `--python-only` flag is an
error. `check --base N --pr M --body-file F` still rejects an unexplained count
drop; negative counts are invalid. The optional paired `--base-go` / `--pr-go`
flags remain available for existing callers.

CI planning uses native Go coverage, not Python module selection. Documentation
mode is limited to Markdown under `docs/` and the root README, changelog,
contribution, security, and code-of-conduct documents. Large or binary changes
still take the full path. Role instructions, embedded prompts, CI scripts, and
other non-documentation changes always request Go validation. The classifier is
built from the trusted base commit; undecidable diffs still request the full
suite. Compatibility output fields for Python module lists are empty.

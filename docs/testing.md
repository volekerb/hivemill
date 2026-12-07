# Testing policy: native Go validation

> Describes the old chat-agent roles, kept to try and unsupported ([roles.md](roles.md)). It is not part of `hivemill`; commands and pages it names may no longer exist.

The active tests workflow and remote gate run Go checks. The earlier local-fast,
Python-full policy is historical; it is not the native runner's validation contract.
Legacy Python helpers remain only while their remaining callers are migrated.

## Local development

- Run focused Go tests for the changed behavior and its direct dependencies. From
  `go/`, use `go test ./internal/<package>` with an appropriate `-run` filter while
  developing, then check the affected packages before pushing.
- Format changed Go files and run scoped vet checks. Use the supported toolchain
  described in [go-toolchain.md](go-toolchain.md).
- For a committed PR checkout, use the native affected-test command below. It
  currently tests all Go packages; `--quick` limits time, not package selection.
- Do not interpret a deadline, load refusal, skipped suite, or selection-only
  output as a successful test run. Report exactly what ran and what remains.
- Do not export `GIT_DIR`, `GIT_WORK_TREE`, or other repository-routing variables
  into tests: subprocess Git commands must stay inside their test repositories.
- If changing a retained Python helper, run its focused regression tests. Do not
  add Python shards or Python selection back into native CI as a prerequisite.

Role handoffs and the PR-description skill follow this native validation policy.
Their legacy role protocols do not override `roles/hivemill/task.md`: native task
sessions leave full-gate scheduling and CI watching to the runner. Preserve
acceptance evidence and lesson references when replacing old command examples;
intentional test retirement needs explained replacement coverage, not an inflated
Python method count or a claim that an unavailable hosted job passed.

## CI and the merge gate

The workflow definition runs formatting, vet, Go tests, build, documentation and
Go test-count checks; see [tests-and-ci.md](tests-and-ci.md). Workflow definitions
do not prove that hosted workflows are enabled or that a check ran. Missing or
pending checks are not green results. Inspect a failed run's actual log before
retrying; changing documentation does not clear a required GitHub check.

The native runner owns task CI scheduling and merge progression. A coder supplies
the reviewed commit and local evidence, rather than starting competing CI loops.
For factory merge decisions, use the owner-installed `ci/local_go_gate.sh` outside
of the PR checkout, as described in
[local-gate.md](local-gate.md#native-pr-validation). That gate checks formatting,
vet and Go tests, distinguishing baseline or infrastructure failures from
regressions. Other projects retain their explicitly configured validation command.
Retired `gate_fast_projects`, Python compile and Python shard instructions are
not the native merge-gate contract.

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

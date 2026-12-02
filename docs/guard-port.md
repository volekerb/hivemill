# Guard port: case maps

The G-048 move from `go/internal/factorytest` into `go/internal/guard` is complete.
The old package tree is gone; the case maps below remain as migration evidence.
The migration-only Python checker has been retired: it compared old tests at a
port's merge base against newly added tests, so it was not an ongoing guard
regression gate.

For historical audits, use the [checker and its self-tests at the last retained
revision](https://github.com/volekerb/hivemill/blob/940319e2564fa0cbf5f0b28f725e64675650ed94/ci/guard_port_check.py)
with the relevant port's base and head. Its checks covered map completeness,
new and duplicate target existence, and test-count changes. They did not prove
the behavior of individual table rows or fuzz inputs.

Current validation runs `cd go && go test ./internal/guard/...`; the mutation
checker described below remains available to prove that a targeted regression
is caught. Retiring the migration checker removes no native guard test or rule.

## Map format

One line per old test:

```
# comment lines and blank lines are skipped
OldTestName -> NewTestName
OldTestName -> duplicate-of ExistingTestName
```

- `OldTestName -> NewTestName`: the old case now lives in a new `func NewTestName` in `go/internal/guard/*_test.go`.
- `OldTestName -> duplicate-of ExistingTestName`: the old case is already covered by `ExistingTestName`, which exists in `go/internal/guard/*_test.go` on the base, so no new test is added for it.

## New-name convention

The new name is the old name without its `Test` prefix, behind a package tag:

| Old package | New name | Example |
|---|---|---|
| `factorytest/guard1` | `TestG1<old name without Test>` | `TestFlagsReadHqUnchanged` -> `TestG1FlagsReadHqUnchanged` |
| `factorytest/guard2` | `TestG2<old name without Test>` | |
| `factorytest/guardtools` | `TestGT<old name without Test>` | |

## Where the maps live

One map per port batch: `go/internal/guard/testdata/portmap/<batch>.txt`.

## Mutation check

```
bash ci/guard_mutation_check.sh PATCH TESTREGEX
bash ci/guard_mutation_check.sh --self-test
```

PATCH is a git-style diff (`a/` `b/` paths, repo-relative) that breaks a guard rule, such as `go/internal/guard/testdata/portmap/<batch>.mutation.patch`. The guard tests matching TESTREGEX must pass before the patch and fail with it applied. The patch is applied in place and undone on exit.

- exit 0: the mutation was caught: the tests pass on the tree and a test fails with the patch.
- exit 1: not caught or not checked: the patch file is missing or does not apply, the baseline tests fail or none match, the tests still pass with the patch, or the patch breaks the build.
- exit 2: usage error (wrong arguments) or not in a git work tree.
- exit 3: the undo failed; restore the files the patch names.

`--self-test` builds a small module in a temporary directory and runs the check twice: a patch that breaks `Allow()` must be caught, and a comment-only patch must not be. It prints `self-test ok` and exits 0, else exits 1.

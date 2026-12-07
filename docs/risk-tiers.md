# Risk tiers (G-022 #1)

A change gets a risk tier T0 to T3. The classifier is Go (`go/internal/citools/risktier`, command `go/cmd/ci-risk-tier`) with rules in `ci/tier_rules.json`. Run it with `cd go && go run ./cmd/ci-risk-tier --root .. --base origin/main`. What the runner does with a tier: [option-b-runner.md](option-b-runner.md).

| tier | rule |
|---|---|
| T3 | any sensitive path or sensitive top-level def, or more than 600 changed lines |
| T0 | docs only: `docs/**` or `*.md`, none under `roles/`, `ci/`, `.github/`, `bin/`, `go/`, `plugins/` |
| T1 | tests only (`tests/test_*.py`, `tests/fixtures/**`), or at most 150 changed lines |
| T2 | everything else |

Rules are checked in the order T3, T0, T1, T2. The lists (sensitive paths, globs, line limits) are in `ci/tier_rules.json`; the code is `go/internal/citools/risktier`. What the runner does with a tier, and the T3 hard limits that hold a merge for the owner: [option-b-runner.md](option-b-runner.md).

Classifier tests: `cd go && go test ./internal/citools/risktier`.

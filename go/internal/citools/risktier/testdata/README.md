# Risk classification expectations

`classifications.json` records the tiers and complete reason strings from
`ci/risk_tier.py` at commit `790742bc4a3967c17b9bdeaf8c67e745831bf3fc`.
Both original parity suites passed before capture: 17 git-range scenarios and
15 pure-classifier cases. The native tests retain every scenario and compare
against these fixed outputs without executing Python or skipping for a missing
interpreter. The git-range tests also check the expected tier independently and
verify the CLI's printed tier and reasons.

The fixture is a regression oracle, not the production rules. Intentional rule
changes require reviewing changed expectations. Do not regenerate it from the
implementation under test merely to make a failure pass. `tier_rules.json`
remains synchronized with repository and embedded production rules by tests.

T-2249 edited the fixture by hand, not from Python: old-CLI fixture paths
became `lib/merge_policy.py` (tests set a fixture `sensitive_defs` entry for it),
the "top-level statement in bin" scenario became "top-level statement in def
file", and the pure case `scout/nsbox.py` became `ci/tier_rules.json` (another
literal sensitive path, so the tier is unchanged; its reason string was
written by hand, not captured from Python).

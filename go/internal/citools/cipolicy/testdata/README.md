# CI policy contracts

`legacy.json` records inputs and exact diagnostics from all 32 non-repository fixture tests in `tests/test_ci_policy.py` at commit da32399b82a84834ea27e041c190813339c6b255. The legacy tests passed during extraction; repeated inputs are intentional. The 54 cases cover runner labels, triggers, permissions, secrets, shell-expression injection (including brackets and format), action pins and Dependabot. Native tests compare diagnostics, including line numbers, without executing Python.

The three legacy repository/good-fixture tests are covered by `TestRepositoryPolicy` and the clean fixture cases. `TestMissingPolicyInputsFail` additionally covers missing required inputs. These are policy contracts, not evidence that the line-based checker understands all YAML syntax.

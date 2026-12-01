# Publishing reference contracts

Captured from `ci/publish_repo.py` at `e42ea17c5e84b08acd7f1efc7c1b8f2bb115cf2c2dab` on 2026-12-01 while the original Go/Python parity suite passed. The 14 records retain arguments, stdout, stderr and exit codes; the apply record also retains all six stubbed API calls and stdin bodies. No real GitHub calls were made.

Temporary checkout paths are normalized to `<ROOT>`. Records are selected by test name and invocation order, with arguments checked to detect mismatched fixtures. Missing fixtures fail instead of skipping. Existing independent refusal, scrub, private/fork, call-order and failure assertions remain. The legacy publishing script is retired after migrating the remaining safety checks to native tests.

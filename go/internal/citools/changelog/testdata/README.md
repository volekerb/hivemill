# Changelog reference outputs

Captured from `ci/changelog.py` at `ad30d685fbe434d83a747ff24e68dc840bfe580d` on 2026-12-01, while the original Go/Python parity suite passed. These are reference outputs, not generated from the Go implementation.

`cli.json` preserves stdout, stderr and exit status for ten CLI modes, followed by check and version validation after writing the changelog. Temporary checkout paths are normalized to `<ROOT>`. The fixture git history is created by the native test.

`unicode.json` preserves classification and cleaned subjects for all 27 original Unicode cases. Missing fixtures fail instead of skipping. Existing independent content/scrub assertions, fixed Unicode expectations and fuzz seeds remain.

The retirement of the Python CLI updates only repair-command diagnostics to the native Go command; other captured outputs remain unchanged. Update expectations only for an intentional, reviewed behavior change.

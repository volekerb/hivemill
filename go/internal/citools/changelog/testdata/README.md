# Changelog reference outputs

Captured from `ci/changelog.py` at `ad30d685fbe434d83a747ff24e68dc840bfe580d` on 2026-12-01, while the original Go/Python parity suite passed. These are reference outputs, not generated from the Go implementation.

`cli.json` preserves stdout, stderr and exit status for ten CLI modes, followed by check and version validation after writing the changelog. Temporary checkout paths are normalized to `<ROOT>`. The fixture git history is created by the native test.

`unicode.json` preserves classification and cleaned subjects for all 27 original Unicode cases. Missing fixtures fail instead of skipping. Existing independent content/scrub assertions, fixed Unicode expectations and fuzz seeds remain.

These contracts preserve legacy diagnostics mentioning Python; migrating those diagnostics and retiring the legacy CLI are separate work. Update expectations only for an intentional, reviewed behavior change.

# Export reference contracts

The seven records in `export-contracts.json` were captured from `ci/fresh_export.py` at `fd2aac4a31ac40363ef14e19c4b788b89ad65b27` on 2026-12-01 while the original Go/Python parity suite passed. Source history is created in the test; export author/date/message are fixed. The successful export includes the exact commit ID and recursive tree (blob hashes and modes), so executable bits, symlinks, overlay contents and history shape remain independently checked.

Only temporary paths are normalized (`<ROOT>` and `<OUT>`). Missing records fail instead of skipping. Success and scrub-hit stdout/status comparisons and refusal status checks retain their original scope; independent content/path/refusal assertions and fuzz tests remain. No export was published. The Python exporter was retired after native integrity, origin, allowlist, identity and encoding cases were added.

Scanner-warning stderr was never compared by the original tests and is omitted. Fixture paths resolve the macOS temporary-directory symlink before normalization.

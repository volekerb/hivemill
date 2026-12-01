# Token cache reference

Captured from the unchanged `web.tokens` implementation at commit
`7b2b3739e5dcc9d393e9ca108db3d3f421913bc4` on Linux. Copy the `projects`
and `workers` fixtures to a temporary directory, set file modification times
to 2036-12-01 UTC, then call `TokenIndex(projects, workers_root=workers)`,
`refresh()`, `snapshot()`, and `rollup(snapshot, {})["total"]`.
Only `last_scan` is normalized to null. All file counts, bytes, errors,
rows, sessions, and totals are retained.

Linux is required to generate the reference: the legacy confined-file reader
uses `/proc/self/fd`, which rejects worker files on macOS. Go supports both.
The captured Linux snapshot equals the full Go fixture snapshot; the original
runtime parity test passed on Linux before replacement. The test also checks
Go cache serialization and reload against this independent reference.

Totals are model-priced estimates, not evidence of billed spend.

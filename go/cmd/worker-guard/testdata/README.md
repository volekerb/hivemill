# Guard regression snapshots

`publictext_verdicts.json` records the ordered 231 public-text cases in
`TestPublicTextRecordedVerdicts`. Verdicts were captured from the Python reference
at commit f6dab7d4 before its retirement and matched the Go binary. New cases must
have explicit reviewed expectations; do not regenerate this file from the code
under test.

`archive_bytes.json` preserves the 20 exact archive inputs from that same baseline,
including malformed tar headers, ZIP path metadata, GNU/PAX headers and compressed
archives. Values are base64-encoded gzip streams containing the original bytes.
This replaces Python fixture generation without changing the archive contents.
The 26 command verdicts are recorded directly in `TestArchiveRecordedVerdicts`.

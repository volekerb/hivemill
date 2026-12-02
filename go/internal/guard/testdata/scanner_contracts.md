# Recorded scanner contracts

The JSON files `allowlist_contracts.json` and `scanner_contracts.json` record
results of the Python reference at commit
5d6aa120019f4a1570132ca570dc9d47723bd8b0. All original differential assertions
passed while recording. No test inputs, corpus generators, seeds or expected
verdicts were changed.

The allowlist records cover all 350 path/value combinations and the seven
invalid-UTF-8 inputs, including exact error text. Scanner records cover the full
existing text corpus plus all 2,500 fixed-seed mixes, preserving ordered hit IDs.
The map key is SHA-256 of Go JSON encoding of the input struct (raw allowlist
bytes plus cases, or raw term-file bytes plus texts). This binds results to all
inputs without storing generated sensitive-looking test strings in fixture files.

Native tests fail if a record is absent or unreadable; they never regenerate
expectations or skip when Python is missing. Changing an input requires deliberate
review and replacement evidence. The separate real-Git push-range differential
test still uses its live Python oracle; that dependency has not been retired here.

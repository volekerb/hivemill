# Go guard corpus

The worker guard is Go-only. The Python guard, differential runner and comparison jobs are retired.

Run `go test -count=1 ./internal/guard/... ./cmd/worker-guard/...` from `go/`.
`TestGuardCorpusMustBlock` and `TestGuardCorpusMustAllow` exercise every entry in
`ci/guard_corpus.json`, including configuration, environment, role and filesystem fixtures.
Commands are analyzed without execution. Add expected allow and block cases for policy changes;
retain the replay and frontend golden data as regression evidence.

Some retained legacy Python tests temporarily use `tests/go_guard.py`, which builds and
runs only the Go binary. There is no Python fallback or comparison mode.

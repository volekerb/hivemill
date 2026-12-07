# worker-guard: build and wiring

The guard is Go-only. What it blocks: [worker-guard.md](worker-guard.md). Recorded corpus checks: [guard-diff.md](guard-diff.md).

## I/O contract

`--role ROLE` or `--hq` in argv, a PreToolUse JSON object on stdin, exit 0 = allow, exit 2 = block with the reason on stderr. Bad JSON, a non-object, a non-string command, invalid UTF-8 and a payload over 1 MiB all exit 2. A panic is recovered, printed as `worker-guard(go): internal error: <msg>` and exits 2.

## Shim

Settings call `sh <home>/roles/hooks/worker-guard <args>`. The shim runs `~/.local/lib/factory/worker-guard` and fails closed: every exit status other than 0 and 2 becomes 2. The binary runs only when it is executable and `worker-guard.stamp` beside it equals the source hash (the tree hash of `HEAD:go`) recorded as the second field of `<home>/run/guard_impl`. A missing or stale binary blocks every call with one line saying to build it.

## Build

On Linux, `bash ci/build_guard.sh SOURCE [LIBRARY [TOOLCHAIN]]` builds and stamps the binary. Defaults are the owner's `~/.local/lib/factory` and `~/.local/go/bin/go`. Run it from the source root, from an owner-controlled shell or supervisor, never from task sessions.

The builder serializes on `.build.lock`, archives a pinned committed tree, publishes `go HASH` in `run/guard_impl` before building, uses an isolated offline Go environment with a 120-second timeout, and installs the binary before its stamp. An unchanged executable is a no-op. A build failure keeps the previous binary and backs off for 30 minutes for that source hash. A concurrent checkout update prevents installation; exit 75 means retry later. Do not treat a failed or deferred build as success or copy its stamp to another machine.

The runner refreshes the guard's data export itself.

## Package layout (`go/internal/guard`)

- `frontend.go`: preprocessing, heredocs, substitutions, quote masking and segmentation (uses `go/internal/shlex`).
- `lookaround.go`: hand-written matchers for patterns that need a lookaround, which RE2 lacks.
- `testdata/`: recorded results the tests compare against.

Tests: `cd go && go test ./internal/guard/...`.

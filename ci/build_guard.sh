#!/bin/bash
# Owner-side Linux maintenance. Build committed source, never a worker's dirty tree.
set -euo pipefail
export PATH=/usr/bin:/bin
src=${1:?usage: build_guard.sh SOURCE [LIBRARY [TOOLCHAIN]]}
lib=${2:-"$HOME/.local/lib/factory"}
go=${3:-"$HOME/.local/go/bin/go"}
src=$(cd "$src" && pwd)
mkdir -p "$lib"
lib=$(cd "$lib" && pwd)
exec 9>"$lib/.build.lock"
flock -n 9 || exit 75
rev=$(git -C "$src" rev-parse --verify HEAD)
hash=$(git -C "$src" rev-parse "$rev:go")
[[ $hash =~ ^[0-9a-f]{40,64}$ ]] || exit 1
stamp=$(cat "$lib/worker-guard.stamp" 2>/dev/null || true)
work=$(mktemp -d "$lib/.guard-build.XXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM
mkdir -p "$src/run"
flag=$(mktemp "$src/run/.guard_impl.XXXXXX")
trap 'rm -rf "$work"; rm -f "$flag"' EXIT
# Publish the expected hash before building: a stale guard must not masquerade as current.
printf 'go %s\n' "$hash" > "$flag"
chmod 644 "$flag"
mv -f "$flag" "$src/run/guard_impl"
if [[ $stamp == "$hash" && -x "$lib/worker-guard" ]]; then
    echo current
    exit 0
fi
failed=$(cat "$lib/worker-guard.failed" 2>/dev/null || true)
if [[ $failed == "$hash" ]] && [[ $(find "$lib/worker-guard.failed" -mmin -30 -print) ]]; then
    echo 'guard build: previous failure; retry after 30 minutes' >&2
    exit 75
fi
# Archive a pinned commit so a concurrent pull cannot mix source versions.
mkdir "$work/src"
git -C "$src" archive "$rev" | tar -x -C "$work/src"
mkdir -p "$lib/go/"{cache,mod,path,tmp}
if ! (cd "$work/src/go" && timeout --kill-after=5s 120s env -i \
    PATH=/usr/bin:/bin HOME="$HOME" GOTOOLCHAIN=local GOENV=off GOFLAGS= \
    GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 \
    GOCACHE="$lib/go/cache" GOMODCACHE="$lib/go/mod" GOPATH="$lib/go/path" GOTMPDIR="$lib/go/tmp" \
    "$go" build -buildvcs=false -trimpath -o "$work/worker-guard" ./cmd/worker-guard); then
    printf '%s\n' "$hash" > "$work/failed"
    mv -f "$work/failed" "$lib/worker-guard.failed"
    echo 'guard build failed; previous binary retained' >&2
    exit 1
fi
# Do not install an obsolete build if the checkout advanced while compiling.
[[ $(git -C "$src" rev-parse HEAD:go) == "$hash" ]] || exit 75
chmod 755 "$work/worker-guard"
printf '%s\n' "$hash" > "$work/stamp"
chmod 644 "$work/stamp"
# Invalidate the old stamp before replacing the binary; interruption fails closed.
rm -f "$lib/worker-guard.stamp"
mv -f "$work/worker-guard" "$lib/worker-guard"
mv -f "$work/stamp" "$lib/worker-guard.stamp"
rm -f "$lib/worker-guard.failed"
echo built

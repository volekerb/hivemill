#!/bin/sh
# In a source checkout, build the current Go installer. Packaged plugins use the
# adjacent release verifier, which checks the published binary before running it.
set -eu
scripts=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
root=$(CDPATH= cd -- "$scripts/../../.." && pwd)
if [ -f "$root/go/cmd/hivemill-install/main.go" ] && [ -f "$root/go/go.mod" ]; then
    command -v go >/dev/null 2>&1 || { echo "install: a source checkout needs Go on PATH" >&2; exit 1; }
    umask 077
    tmp=$(mktemp -d "${TMPDIR:-/tmp}/hivemill-install.XXXXXX")
    trap 'rm -rf "$tmp"' EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    (cd "$root/go" && GOWORK=off GOFLAGS= go build -buildvcs=false -o "$tmp/installer" ./cmd/hivemill-install)
    HIVEMILL_PLUGIN_ROOT="$scripts/.." "$tmp/installer" "$@"
else
    exec /bin/sh "$scripts/install" "$@"
fi

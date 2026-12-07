#!/bin/sh
# In a source checkout, build the current Go installer. Packaged plugins use the
# adjacent release verifier, which checks the published binary before running it.
set -eu
scripts=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
root=$(CDPATH= cd -- "$scripts/../../.." && pwd)
if [ -f "$root/go/cmd/hivemill-install/main.go" ] && [ -f "$root/go/go.mod" ]; then
    # Pick go as the installer does: HIVEMILL_GO, PATH, Homebrew, the go.dev tarball, ~/.local/go.
    if [ -n "${HIVEMILL_GO:-}" ]; then
        gobin=$HIVEMILL_GO
        [ -f "$gobin" ] && [ -x "$gobin" ] || { echo "install: HIVEMILL_GO=$gobin is not an executable file; point it at a go binary or unset it" >&2; exit 1; }
    else
        gobin=$(command -v go 2>/dev/null) || gobin=
        case $gobin in /*) ;; *) gobin= ;; esac
        if [ -z "$gobin" ]; then
            for c in /opt/homebrew/bin/go /usr/local/bin/go /usr/local/go/bin/go "${HOME:-/nonexistent}/.local/go/bin/go"; do
                if [ -f "$c" ] && [ -x "$c" ]; then gobin=$c; break; fi
            done
        fi
        [ -n "$gobin" ] || { echo "install: go not found: install Go 1.27 or newer (brew install go, or https://go.dev/dl) or set HIVEMILL_GO=/path/to/go" >&2; exit 1; }
    fi
    umask 077
    tmp=$(mktemp -d "${TMPDIR:-/tmp}/hivemill-install.XXXXXX")
    trap 'rm -rf "$tmp"' EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    (cd "$root/go" && GOWORK=off GOFLAGS= GOTOOLCHAIN=local "$gobin" build -buildvcs=false -o "$tmp/installer" ./cmd/hivemill-install)
    HIVEMILL_PLUGIN_ROOT="$scripts/.." "$tmp/installer" "$@"
else
    exec /bin/sh "$scripts/install" "$@"
fi

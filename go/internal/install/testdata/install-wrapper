#!/bin/sh
# In a source checkout, build the current Go installer. Packaged plugins use the
# adjacent release verifier, which checks the published binary before running it.
set -eu
scripts=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
root=$(CDPATH= cd -- "$scripts/../../.." && pwd)

# go_ok GO: true when GO is an executable file whose `go version` runs and is go1.27 or newer (or a devel build),
# as the Go installer's pickGo requires: the build runs with GOTOOLCHAIN=local, so an older go cannot build.
go_ok() {
    [ -f "$1" ] && [ -x "$1" ] || return 1
    v=$(unset GOROOT; GOTOOLCHAIN=local GOWORK=off GOFLAGS= "$1" version 2>/dev/null) || return 1
    case $v in *"go version devel"*) return 0 ;; esac
    rest=${v#*go version go1.}
    [ "$rest" != "$v" ] || return 1
    minor=${rest%%[!0-9]*}
    [ -n "$minor" ] || return 1
    [ "$minor" -gt 27 ] && return 0
    [ "$minor" -eq 27 ] || return 1
    case ${rest#"$minor"} in rc* | beta*) return 1 ;; esac
    return 0
}

if [ -f "$root/go/cmd/hivemill-install/main.go" ] && [ -f "$root/go/go.mod" ]; then
    # Pick go as the installer does: HIVEMILL_GO alone when set; else ~/.local/bin, PATH, Homebrew on Apple
    # silicon, the go.dev tarball, Homebrew on Intel, ~/.local/go; the first that runs and is new enough.
    gobin=
    # Match FindGoAll: trim surrounding whitespace, preserving spaces inside the path.
    HIVEMILL_GO=${HIVEMILL_GO:-}
    HIVEMILL_GO=${HIVEMILL_GO#"${HIVEMILL_GO%%[![:space:]]*}"}
    HIVEMILL_GO=${HIVEMILL_GO%"${HIVEMILL_GO##*[![:space:]]}"}
    if [ -n "$HIVEMILL_GO" ]; then
        c=$HIVEMILL_GO
        case $c in /*) ;; *) c=$PWD/$c ;; esac
        [ -f "$c" ] && [ -x "$c" ] || { echo "install: HIVEMILL_GO=$HIVEMILL_GO is not an executable file; point it at a go binary or unset it" >&2; exit 1; }
        go_ok "$c" || { echo "install: HIVEMILL_GO=$HIVEMILL_GO does not run as Go 1.27 or newer; point it at a newer go or unset it" >&2; exit 1; }
        gobin=$c
    else
        home=${HOME:-/nonexistent}
        cands=$home/.local/bin
        oldifs=$IFS
        IFS=:
        set -f
        for d in ${PATH-:/bin:/usr/bin}; do
            case $d in /*) cands="$cands:$d" ;; esac
        done
        set +f
        IFS=$oldifs
        found=
        foundv=
        IFS=:
        set -f
        for d in $cands; do
            IFS=$oldifs
            c=$d/go
            [ -n "$found" ] || { [ -f "$c" ] && [ -x "$c" ] && found=$c; }
            if go_ok "$c"; then gobin=$c; break; fi
            [ "$c" != "$found" ] || [ -n "$foundv" ] || foundv=${v:-no version output}
        done
        set +f
        IFS=$oldifs
        if [ -z "$gobin" ]; then
            for c in /opt/homebrew/bin/go /usr/local/go/bin/go /usr/local/bin/go "$home/.local/go/bin/go"; do
                [ -n "$found" ] || { [ -f "$c" ] && [ -x "$c" ] && found=$c; }
                if go_ok "$c"; then gobin=$c; break; fi
                [ "$c" != "$found" ] || [ -n "$foundv" ] || foundv=${v:-no version output}
            done
        fi
        if [ -z "$gobin" ]; then
            if [ -n "$found" ]; then
                echo "install: $found is not a working Go 1.27 or newer (${foundv##*
}): install Go 1.27 or newer (brew upgrade go) or set HIVEMILL_GO=/path/to/go" >&2
            else
                echo "install: go not found: install Go 1.27 or newer (brew install go, or https://go.dev/dl) or set HIVEMILL_GO=/path/to/go" >&2
            fi
            exit 1
        fi
    fi
    umask 077
    tmp=$(mktemp -d "${TMPDIR:-/tmp}/hivemill-install.XXXXXX")
    trap 'rm -rf "$tmp"' EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    (cd "$root/go" && unset GOROOT && GOWORK=off GOFLAGS= GOTOOLCHAIN=local "$gobin" build -buildvcs=false -o "$tmp/installer" ./cmd/hivemill-install)
    HIVEMILL_PLUGIN_ROOT="$scripts/.." "$tmp/installer" "$@"
else
    exec /bin/sh "$scripts/install" "$@"
fi

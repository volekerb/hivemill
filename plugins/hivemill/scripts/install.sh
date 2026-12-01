#!/bin/sh
# The Hivemill installer under its documented name. It runs the verifier shim next to it, which downloads the
# hivemill-install release build, checks its pinned sha256 and passes it every argument. The flags, the output and
# the exit codes are that build's; the shim itself exits 1 when it cannot verify or run it.
set -eu
exec /bin/sh "$(dirname "$0")/install" "$@"

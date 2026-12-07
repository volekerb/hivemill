#!/usr/bin/env bash
# Light and dark screenshots of the `hivemill obs` Now, Spend and Flow pages, from the synthetic fixture in
# go/internal/hm/testdata/obs_fixture/. Nothing of a real factory is read: the server gets a throwaway home and a
# clean environment.
#
#   ci/obs_screens.sh --out DIR      writes now-, spend- and flow-light.png and -dark.png
#
# CHROME (default ~/.local/bin/chrome-headless-shell) is the headless browser, GO the go binary.
set -euo pipefail

die() { echo "obs_screens: $*" >&2; exit 1; }

[ $# -eq 2 ] && [ "$1" = --out ] && [ -n "$2" ] || die "usage: ci/obs_screens.sh --out DIR"
mkdir -p "$2"
out=$(cd "$2" && pwd)
root=$(cd "$(dirname "$0")/.." && pwd)
fixture=$root/go/internal/hm/testdata/obs_fixture
chrome=${CHROME:-$HOME/.local/bin/chrome-headless-shell}
[ -x "$chrome" ] || die "no headless browser at $chrome (set CHROME)"
[ "$(basename "$chrome")" = chrome-headless-shell ] || die "CHROME must name a chrome-headless-shell binary: $chrome"
go=${GO:-$(command -v go || echo "$HOME/.local/go/bin/go")}

tmp=$(mktemp -d)
server=
cleanup() {
  if [ -n "$server" ]; then
    kill %1 2>/dev/null || true
    wait 2>/dev/null || true
  fi
  rm -rf "$tmp"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# Every command below is called by its plain name: go, chrome-headless-shell, and the fresh hivemill and obs-fixture
# in $tmp/bin.
mkdir -p "$tmp/bin"
chrome_dir=$(dirname "$chrome")
go_dir=$(dirname "$go")
export PATH="$tmp/bin:$chrome_dir:$go_dir:$PATH"

(cd "$root/go" && GOTOOLCHAIN=local go build -o "$tmp/bin/hivemill" ./cmd/hivemill)
(cd "$root/go" && GOTOOLCHAIN=local go build -o "$tmp/bin/obs-fixture" ./cmd/obs-fixture)

# The throwaway factory home: an empty DB, box-a's log and the log "pulled" from box-b.
home=$tmp/factory
mkdir -p "$tmp/user" "$home/db"
: >"$home/db/factory.db"
# The page shows the last 30 days: the helper moves the fixture's dates so its newest day is yesterday (UTC).
obs-fixture seed --src "$fixture" --home "$home"

# env -i: no FACTORY_*, coordinator or HOME of the caller reaches the server.
hm() { exec env -i PATH="$PATH" HOME="$tmp/user" FACTORY_HOME="$home" hivemill "$@"; }
# Without machine_name the page would show this machine's hostname.
(hm config machine_name box-a) >"$tmp/config.log" 2>&1 || { cat "$tmp/config.log" >&2; die "config failed"; }

port=$(obs-fixture port)
url=http://127.0.0.1:$port
hm obs --port "$port" >"$tmp/obs.log" 2>&1 &
server=$!
# The server is the only background job of this script: it is %1 below.
ready=
for _ in $(seq 100); do
  kill -0 %1 2>/dev/null || break
  if curl -fsS -o /dev/null "$url/spend" 2>/dev/null; then ready=1; break; fi
  sleep 0.1
done
[ -n "$ready" ] && kill -0 %1 2>/dev/null || { cat "$tmp/obs.log" >&2; die "hivemill obs did not start"; }

# Blink's preferred colour scheme: 0 is dark, 1 is light. The pages follow prefers-color-scheme.
# Now is served at /, the other pages at /<page>.
for page in now spend flow; do
  path=/$page
  [ "$page" = now ] && path=/
  curl -fsS -o /dev/null "$url$path" || die "GET $path failed"
  for theme in light:1 dark:0; do
    png=$out/$page-${theme%:*}.png
    rm -f "$png"
    chrome-headless-shell --headless --hide-scrollbars --window-size=1280,900 --user-data-dir="$tmp/chrome" \
      --blink-settings=preferredColorScheme="${theme#*:}" --screenshot="$png" "$url$path" \
      >"$tmp/chrome.log" 2>&1 || { cat "$tmp/chrome.log" >&2; die "screenshot of $path failed"; }
    [ -s "$png" ] || { cat "$tmp/chrome.log" >&2; die "no screenshot written: $png"; }
  done
  ! cmp -s "$out/$page-light.png" "$out/$page-dark.png" || die "$path: light and dark screenshots are identical"
done
echo "obs_screens: wrote now-light.png now-dark.png spend-light.png spend-dark.png flow-light.png flow-dark.png to $out"

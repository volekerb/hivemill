#!/usr/bin/env bash
# Light, dark and phone screenshots of the obs Work pages (/tasks, /goals, /goal?g=G-002): the synthetic fixture in
# go/internal/hm/testdata/obs_fixture plus made-up open tasks, goals and a question in a throwaway factory DB.
#   ci/obs_work_screens.sh REPO OUTDIR
set -euo pipefail
root=$1; out=$2; mkdir -p "$out"
fixture=$root/go/internal/hm/testdata/obs_fixture
export PATH=$HOME/.local/bin:$HOME/.local/go/bin:$PATH
tmp=$(mktemp -d); trap 'kill %1 2>/dev/null || true; rm -rf "$tmp"' EXIT
mkdir -p "$tmp/bin" "$tmp/user"
(cd "$root/go" && GOTOOLCHAIN=local go build -o "$tmp/bin/hivemill" ./cmd/hivemill)
(cd "$root/go" && GOTOOLCHAIN=local go build -o "$tmp/bin/obs-fixture" ./cmd/obs-fixture)
home=$tmp/factory
mkdir -p "$home/db"
: >"$home/db/factory.db"
hm() { env -i PATH="$tmp/bin:$PATH" HOME="$tmp/user" FACTORY_HOME="$home" hivemill "$@"; }
hm init >"$tmp/init.log" 2>&1 || { cat "$tmp/init.log"; }
hm config machine_name box-a >/dev/null
"$tmp/bin/obs-fixture" seed --work --src "$fixture" --home "$home"
port=$("$tmp/bin/obs-fixture" port)
url=http://127.0.0.1:$port
hm obs --port "$port" >"$tmp/obs.log" 2>&1 &
for _ in $(seq 100); do curl -fsS -o /dev/null "$url/tasks" 2>/dev/null && break; sleep 0.1; done
shoot() { # name path width height scheme
  chrome-headless-shell --headless --hide-scrollbars --window-size="$3,$4" --user-data-dir="$tmp/chrome" \
    --blink-settings=preferredColorScheme="$5" --screenshot="$out/$1.png" "$url$2" >/dev/null 2>&1
}
for pg in "tasks:/tasks" "goals:/goals" "goal:/goal?g=G-002"; do
  n=${pg%%:*}; p=${pg#*:}
  curl -fsS -o "$tmp/$n.html" "$url$p"
  shoot "$n-light-desktop" "$p" 1440 1500 1
  shoot "$n-dark-desktop" "$p" 1440 1500 0
  shoot "$n-light-phone" "$p" 390 1600 1
done
cp "$tmp"/*.html "$out/" 2>/dev/null || true
ls "$out"

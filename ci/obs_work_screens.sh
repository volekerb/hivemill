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
home=$tmp/factory
mkdir -p "$home/db" "$home/state/hivemill/obs/box-b"
: >"$home/db/factory.db"
hm() { env -i PATH="$tmp/bin:$PATH" HOME="$tmp/user" FACTORY_HOME="$home" hivemill "$@"; }
hm init >"$tmp/init.log" 2>&1 || { cat "$tmp/init.log"; }
hm config machine_name box-a >/dev/null
python3 -I - "$fixture" "$home" <<'EOF'
import datetime, json, pathlib, re, sqlite3, sys
src, home = map(pathlib.Path, sys.argv[1:])
st = home / "state/hivemill"
logs = {"events.jsonl": "events.jsonl", "box-b/events.jsonl": "obs/box-b/events.jsonl"}
texts = {n: (src / n).read_text() for n in logs}
day = re.compile(r'("ts":")(\d{4}-\d\d-\d\d)')
newest = max(datetime.date.fromisoformat(m[2]) for t in texts.values() for m in day.finditer(t))
shift = datetime.datetime.now(datetime.timezone.utc).date() - datetime.timedelta(days=1) - newest
for n, t in texts.items():
    (st / logs[n]).write_text(day.sub(lambda m: m[1] + str(datetime.date.fromisoformat(m[2]) + shift), t))
now = datetime.datetime.now(datetime.timezone.utc)
ts = lambda h: (now - datetime.timedelta(hours=h)).strftime("%Y-%m-%dT%H:%M:%SZ")
def e(h, ev, task, goal, **kw):
    d = {"ts": ts(h), "event": ev, "task_id": task, "goal_id": goal, "project": "demo-app", "harness": "claude-code", "machine": "box-a"}
    d.update(kw); return d
extra = [
    e(5, "task.dispatched", "T-107", "G-002"), e(4.9, "session.started", "T-107", "G-002", session_id="s-107", role="task"),
    e(9, "task.dispatched", "T-108", "G-002"), e(8.5, "gate.passed", "T-108", "G-002"),
    e(8, "judge.verdict", "T-108", "G-002", data={"verdict": "MERGE"}),
    e(3, "run.held", "T-108", "G-002", data={"why": "tier T3 is above T2; the owner merges", "pr": "https://github.com/demo-org/demo-app/pull/58"}),
    e(2, "task.dispatched", "T-109", "G-003"), e(1, "gate.passed", "T-109", "G-003"),
    e(20, "task.dispatched", "T-110", "G-003"), e(19.9, "session.started", "T-110", "G-003", session_id="s-110", role="task"),
    dict(e(15, "session.ended", "T-110", "G-003", session_id="s-110", role="task"), cost_usd=2.4,
         data={"input_tokens": 52000, "output_tokens": 9100, "cache_read_tokens": 610000, "cache_write_tokens": 41000}),
    e(15, "task.failed", "T-110", "G-003", data={"reason": "gate: the e2e suite timed out"}),
]
with open(st / "events.jsonl", "a") as f:
    for x in extra: f.write(json.dumps(x) + "\n")
db = sqlite3.connect(home / "db/factory.db")
c = ts(72)
db.execute("INSERT OR IGNORE INTO projects(id,name,created) VALUES('demo-app','demo-app',?)", (c,))
for gid, title, intent, crit, status, prio in [
    ("G-001", "Onboarding checklist", "New users finish setup without help.", "1. Every step has a check\n2. The checklist survives a reload", "done", 1),
    ("G-002", "Faster search", "Search answers in under 200 ms for a project of 10k items.\n\nThe index is rebuilt in the background, never on a request.",
     "1. p95 search latency under 200 ms\n2. The index rebuilds in the background\n3. The docs explain the index", "active", 1),
    ("G-003", "Export to CSV", "People take their data with them.", "1. Every table exports\n2. Exports stream", "active", 2),
    ("G-004", "Dark mode for the editor", "", "", "proposed", 3)]:
    db.execute("INSERT INTO goals(id,project_id,title,intent,success_criteria,status,priority,created,updated) VALUES(?,?,?,?,?,?,?,?,?)",
               (gid, "demo-app", title, intent, crit, status, prio, c, c))
for tid, gid, title, status in [("T-101", "G-001", "[SC1] Checklist steps", "done"), ("T-102", "G-001", "[SC2] Keep progress", "done"),
    ("T-103", "G-002", "[SC1] Search index", "done"), ("T-104", "G-002", "[SC1] Query cache", "done"), ("T-105", "G-001", "Step copy", "done"),
    ("T-106", "G-002", "Search box", "done"), ("T-107", "G-002", "[SC2] Background rebuild", "in_progress"),
    ("T-108", "G-002", "Ranking by recency", "in_review"), ("T-109", "G-003", "[SC1] CSV writer", "in_review"),
    ("T-110", "G-003", "[SC2] Streaming export", "cancelled"), ("T-111", "G-002", "[SC3] Index docs", "todo"),
    ("T-112", "G-003", "Export button", "blocked")]:
    db.execute("INSERT INTO tasks(id,goal_id,title,spec,status,created,updated) VALUES(?,?,?,?,?,?,?)", (tid, gid, title, "s", status, c, c))
db.execute("INSERT INTO hm_asks(ref,project,goal,task,question,asked_by,asked) VALUES('','demo-app','G-002','T-107','Keep the old ranking as a fallback?','planner',?)", (ts(1),))
db.commit()
EOF
port=$(python3 -I -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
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

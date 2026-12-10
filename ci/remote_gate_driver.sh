#!/usr/bin/env bash
# Remote half of ci/remote_gate.sh (T-1633). Runs ON the remote host under `env -i`, shipped from the main checkout.
#   remote_gate_driver.sh <run dir> <head sha> <base sha> <shards>
#   remote_gate_driver.sh --plan     print the step plan (no work)
#   remote_gate_driver.sh --jobs <cores> <shards> <meminfo file>   print the job cap (no work)
#   remote_gate_driver.sh --sandbox-note                            print whether the nsbox sandbox exists here (no work)
#   remote_gate_driver.sh --pick-root <socket tail> <dir>...        print the run root (no work; remote_gate.sh pipes this
#                                                                   file into `bash -s` before the run dir exists)
# <run dir> holds head/ (the tracked files of HEAD), base/ (git archive of the base) and trusted/ (this file).
#   remote_gate_driver.sh --rebuild-tree <run dir> <head sha> <base sha>  reconstruct shipped Git history
# Everything the run writes stays under <run dir>, which is removed on every exit path; only the
# shared Go module and build caches live outside it (~/go/pkg/mod, ~/.cache/factory-gate/go-build).
# One run at a time: the native supervisor holds ~/factory-gate/.lock until the gate process group stops.
# At most 8 CPUs: taskset -c 0-7, GOMAXPROCS.
# Job cap (T-1679), for go test -p: min(shards (GATE_SHARDS), cores, MemAvailable / 2048 MiB,
# MemTotal / 2560 MiB), at least 1, read at the start of the run: 4 on an 8-CPU / 12 GB host, so swap does not fill.
set -euo pipefail

# Keep in run order and in step with the step map in ci/remote_gate.sh. No Python tests run here (T-2255).
PLAN="toolchain go-modules go-gofmt go-vet go-test go-build guard-build docs-check hygiene scrub"
if [ "${1-}" = --plan ]; then
  for s in $PLAN; do echo "$s"; done
  exit 0
fi
# sandbox_note: the nsbox-dependent tests skip themselves when user namespaces are absent;
# say so in the step log with the reason, so a skip is never silent (T-1773). Probe: unshare -Ur true.
sandbox_note() {
  local why host
  host=$(hostname)
  if why=$(unshare -Ur true 2>&1); then
    echo "nsbox: user namespaces available on $host: nsbox-dependent tests run"
  else
    echo "nsbox: user namespaces unavailable on $host (${why:-unshare failed}): nsbox-dependent tests skip with 'user namespaces unavailable'"
  fi
}
if [ "${1-}" = --sandbox-note ]; then sandbox_note; exit 0; fi
MEM_PER_JOB_MIB=2048 TOTAL_PER_JOB_MIB=2560
job_cap() {  # job_cap CORES SHARDS MEMINFO: how many jobs run at once
  local cores=$1 shards=$2 avail total n
  avail=$(awk '/^MemAvailable:/{print int($2/1024)}' "$3")
  total=$(awk '/^MemTotal:/{print int($2/1024)}' "$3")
  case "$avail" in ''|*[!0-9]*) echo "remote-gate-driver: cannot read MemAvailable from $3" >&2; return 2 ;; esac
  case "$total" in ''|*[!0-9]*) echo "remote-gate-driver: cannot read MemTotal from $3" >&2; return 2 ;; esac
  n=$cores
  [ "$shards" -lt "$n" ] && n=$shards
  [ $((avail / MEM_PER_JOB_MIB)) -lt "$n" ] && n=$((avail / MEM_PER_JOB_MIB))
  [ $((total / TOTAL_PER_JOB_MIB)) -lt "$n" ] && n=$((total / TOTAL_PER_JOB_MIB))
  [ "$n" -lt 1 ] && n=1
  echo "$n"
}
# pick_root TAIL CANDIDATE...: the run root for <root>/fg-XXXXXX (T-1679). The first candidate that is a writable dir on
# disk (not tmpfs/ramfs: a gate run writes ~1 GB, which on a RAM-backed /tmp starves the box) and short enough that
# <root>/fg-XXXXXX/tmp plus TAIL chars of socket path under TMPDIR fits a unix socket path (107 bytes + NUL).
# No disk-backed candidate: the last usable one, with a warning.
pick_root() {
  local tail=$1 c fs last=
  shift
  for c in "$@"; do
    if [ ! -d "$c" ] || [ ! -w "$c" ] || [ ! -x "$c" ]; then
      echo "remote-gate-driver: run root $c skipped: not a writable dir" >&2; continue
    fi
    if [ $(( ${#c} + ${#RUN_DIR_SUFFIX} + tail )) -gt 107 ]; then
      echo "remote-gate-driver: run root $c skipped: $c$RUN_DIR_SUFFIX + $tail chars exceeds a unix socket path" >&2
      continue
    fi
    if ! fs=$(stat -f -c %T -- "$c"); then
      echo "remote-gate-driver: run root $c skipped: cannot read its file system type" >&2; continue
    fi
    last=$c
    case "$fs" in
      tmpfs|ramfs) echo "remote-gate-driver: run root $c skipped: $fs is RAM-backed" >&2 ;;
      *) echo "$c"; return 0 ;;
    esac
  done
  if [ -n "$last" ]; then
    echo "remote-gate-driver: WARNING: no disk-backed run root among: $*; using $last (RAM-backed)" >&2
    echo "$last"; return 0
  fi
  echo "remote-gate-driver: no usable run root among: $* (need a writable dir whose path fits a unix socket)" >&2
  return 2
}
RUN_DIR_SUFFIX=/fg-XXXXXX/tmp
if [ "${1-}" = --pick-root ]; then
  [ "$#" -ge 3 ] || { echo "remote-gate-driver: usage: --pick-root <socket tail chars> <candidate dir>..." >&2; exit 2; }
  case "$2" in ''|*[!0-9]*) echo "remote-gate-driver: --pick-root socket tail must be an integer" >&2; exit 2 ;; esac
  shift
  pick_root "$@"
  exit
fi
if [ "${1-}" = --jobs ]; then
  [ "$#" -eq 4 ] || { echo "remote-gate-driver: usage: --jobs <cores> <shards> <meminfo file>" >&2; exit 2; }
  case "$2" in ''|*[!0-9]*) echo "remote-gate-driver: --jobs cores must be an integer" >&2; exit 2 ;; esac
  case "$3" in ''|*[!0-9]*) echo "remote-gate-driver: --jobs shards must be an integer" >&2; exit 2 ;; esac
  job_cap "$2" "$3" "$4"
  exit
fi
# Reconstruct the shipped trees without trusting their ignore rules. Kept in
# this trusted driver so transport tests can exercise the exact production path.
rebuild_tree() {
  local git_id=(-c user.name=remote-gate -c user.email=gate@example.invalid -c commit.gpgsign=false)
  ( cd "$1/head"
    git init -q -b main .
    git "${git_id[@]}" --work-tree="$1/base" add -A -f
    git "${git_id[@]}" commit -q --no-verify -m "base $3"
    git tag gate-base
    git "${git_id[@]}" add -A -f
    git "${git_id[@]}" commit -q --no-verify --allow-empty -m "head $2"
    git update-ref refs/remotes/origin/main gate-base
    [ -z "$(git status --porcelain --ignored)" ] || { echo "remote-gate-driver: rebuilt head repo is not clean" >&2; exit 1; } )
}
if [ "${1-}" = --rebuild-tree ]; then
  [ "$#" -eq 4 ] || { echo "remote-gate-driver: usage: --rebuild-tree <run dir> <head sha> <base sha>" >&2; exit 2; }
  [ -d "$2/head" ] && [ -d "$2/base" ] || { echo "remote-gate-driver: shipped trees missing" >&2; exit 2; }
  rebuild_tree "$2" "$3" "$4"
  exit
fi
if [ "$#" -ne 4 ]; then echo "remote-gate-driver: usage: remote_gate_driver.sh <run dir> <head> <base> <shards>" >&2; exit 2; fi
run=$1 head_sha=$2 base_sha=$3 shards=$4
case "$head_sha$base_sha" in *[!0-9a-f]*) echo "remote-gate-driver: head/base must be hex shas" >&2; exit 2 ;; esac
case "$shards" in ''|*[!0-9]*) echo "remote-gate-driver: shards must be an integer" >&2; exit 2 ;; esac
[ -d "$run/head" ] && [ -d "$run/base" ] || { echo "remote-gate-driver: $run/head or $run/base missing" >&2; exit 2; }

ncpu=$(nproc)
cores=8; [ "$ncpu" -lt "$cores" ] && cores=$ncpu
jobs=$(job_cap "$cores" "$shards" /proc/meminfo) || exit 2
shards=$jobs
# The trusted native supervisor owns the lock and the child process group. Build it
# using the host toolchain, never code from the proposed head tree.
if [ "${REMOTE_GATE_SUPERVISED-}" != 1 ]; then
  native_go=
  for g in "$HOME/.local/go/bin/go" /usr/local/go/bin/go /usr/bin/go; do
    if [ -x "$g" ]; then native_go=$g; break; fi
  done
  [ -n "$native_go" ] || { echo "remote-gate-driver: Go toolchain missing" >&2; exit 2; }
  ( cd "$run/trusted/go/cmd/gate-supervisor" && GOMAXPROCS=2 GOTOOLCHAIN=local GO111MODULE=off "$native_go" build -p 2 -o "$run/gate-supervisor" . )
  limit=${REMOTE_GATE_LIMIT_S:-3600}
  case "$limit" in ''|0*|*[!0-9]*) echo "remote-gate-driver: invalid gate timeout" >&2; exit 2 ;; esac
  watch=()
  [ -z "${REMOTE_GATE_SCRIPT_PID-}" ] || watch=(--watch-pid "$REMOTE_GATE_SCRIPT_PID")
  pin=(); command -v taskset >/dev/null && pin=(taskset -c "0-$((cores - 1))")
  export REMOTE_GATE_SUPERVISED=1
  exec "$run/gate-supervisor" --cleanup --run-dir "$run" --lock "$HOME/factory-gate/.lock" --timeout "$limit" "${watch[@]}" -- "${pin[@]}" nice -n 5 bash "$0" "$@"
fi

real_home=$HOME
cleanup() {
  rc=$?
  trap - EXIT
  trap '' INT TERM HUP PIPE
  kill -TERM -- "-$$" 2>/dev/null || :   # every process of this run (watchdog, monitor, jobs, their children)
  sleep 1
  # The supervisor removes the run directory after collecting our exit status.
  # Removing it here races its cancellation check and turns a normal result into 143.
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM HUP PIPE

# Lock acquisition and cancellation are handled by gate-supervisor. Its lock is
# inherited by this process; never replace the lock inode or acquire it again.
# Sweep dirs of runs that died without cleanup (only under the lock, so never a live run's dir; > 12 h old): our own
# <run root>/fg-XXXXXX dirs, and dirs of the old ~/factory-gate/<sha>-<ts>-<pid> layout.
find "$(dirname "$run")" -mindepth 1 -maxdepth 1 -type d -name 'fg-??????' -user "$(id -u)" -mmin +720 ! -path "$run" \
  -exec rm -rf -- {} + || :
find "$real_home/factory-gate" -mindepth 1 -maxdepth 1 -type d -mmin +720 ! -path "$run" -exec rm -rf -- {} + || :

# Sampled machine load for the report, every 5 s: CPU busy % (all CPUs), used RAM MiB (MemTotal-MemAvailable), load1,
# used swap MiB (SwapTotal-SwapFree).
mon="$run/monitor.txt"
swap_used() { awk '/^SwapTotal/{t=$2} /^SwapFree/{f=$2} END{print int((t-f)/1024)}' /proc/meminfo; }
swap_total=$(awk '/^SwapTotal/{print int($2/1024)}' /proc/meminfo)
swap0=$(swap_used)
( read -r _ a b c d e f g _ < /proc/stat; pt=$((a+b+c+d+e+f+g)); pi=$((d+e))
  while sleep 5; do
    read -r _ a b c d e f g _ < /proc/stat; t=$((a+b+c+d+e+f+g)); i=$((d+e))
    mem=$(awk '/^MemTotal/{t=$2} /^MemAvailable/{a=$2} END{print int((t-a)/1024)}' /proc/meminfo)
    dt=$((t - pt)); busy=0; [ "$dt" -gt 0 ] && busy=$(( 100 * (dt - (i - pi)) / dt ))
    echo "$busy $mem $(cut -d' ' -f1 /proc/loadavg) $(swap_used)"
    pt=$t; pi=$i
  done ) > "$mon" &
mon_pid=$!

# Allow-listed env for every step (the caller already used env -i).
go_root=
for g in "$real_home/.local/go" /usr/local/go /usr/lib/go; do
  if [ -x "$g/bin/go" ]; then go_root=$(cd "$g" && pwd -P); break; fi
done
export HOME="$run/home" TMPDIR="$run/tmp" GOTMPDIR="$run/tmp" FACTORY_HOME="$run/factory-home" GATE_REPORT_DIR="$run/reports"
export FACTORY_TEST_SLOT_HELD=1 GATE_SHARDS="$shards" GOMAXPROCS="$cores" GOTOOLCHAIN=local LANG=C.UTF-8
export GOPATH="$real_home/go" GOMODCACHE="$real_home/go/pkg/mod" GOCACHE="$real_home/.cache/factory-gate/go-build"
export PATH="${go_root:+$go_root/bin:}/usr/local/bin:/usr/bin:/bin"
mkdir -p "$HOME/.local" "$TMPDIR" "$FACTORY_HOME" "$GATE_REPORT_DIR" "$GOCACHE" "$run/logs"
# Traverse-only for others (mktemp made the run dir 0700): the subuid sandbox tests run as another host uid that must
# reach their temp dirs under TMPDIR by other-x, as under CI's /tmp (1777).
chmod 0711 "$run" "$TMPDIR"
# Some tests trust only ~/.local/go/bin/go (CI symlinks the setup-go root the same way).
[ -n "$go_root" ] && ln -sfn "$go_root" "$HOME/.local/go"
# Real object identities remain separate from reconstructed local commits.
export GATE_HEAD_SHA="$head_sha" GATE_BASE_SHA="$base_sha"
rebuild_tree "$run" "$head_sha" "$base_sha"
B=gate-base
cd "$run/head"

declare -A RC SECS
order=()
show() {  # show NAME: the result line, the full log on failure, else its last 3 lines
  echo "===== $1: exit ${RC[$1]}, ${SECS[$1]} s ====="
  if [ "${RC[$1]}" -ne 0 ]; then cat "$run/logs/$1.log"; else tail -n 3 "$run/logs/$1.log"; fi
}
# step NAME CMD...: run in the head tree, output to logs/NAME.log, record rc and seconds, never abort the run.
step() {
  local name=$1; shift
  local s=$SECONDS r=0
  # in the background + wait: a trapped TERM interrupts `wait`, but would wait for a foreground command to end
  "$@" >"$run/logs/$name.log" 2>&1 &
  wait "$!" || r=$?
  RC[$name]=$r; SECS[$name]=$((SECONDS - s)); order+=("$name")
  echo "$r" >"$run/logs/$name.rc"  # remote_gate.sh reads the failing steps' logs back by these (T-2442)
  show "$name"
}
echo "remote-gate-driver: $(hostname) cpus $ncpu, using $cores ($(taskset -cp $$ 2>&1 || :)), jobs $jobs" \
  "($(awk '/^MemAvailable/{a=$2} /^MemTotal/{t=$2} END{printf "%d of %d MiB available", a/1024, t/1024}' /proc/meminfo))," \
  "swap used $swap0 of $swap_total MiB, head $head_sha base $base_sha"

toolchain() {
  local want_go
  want_go=$(awk '/^toolchain /{print $2}' go/go.mod)
  echo "go: $(go version 2>&1) (CI: $want_go from go/go.mod)"; echo "zsh: $(zsh --version 2>&1)"
  echo "gcc: $(gcc --version 2>&1 | head -1)"; echo "git: $(git --version)"
  sandbox_note
  [ "$(go env GOVERSION)" = "$want_go" ] || { echo "go is $(go env GOVERSION), go.mod pins $want_go"; return 1; }
  command -v zsh >/dev/null || { echo "zsh missing (CI installs it)"; return 1; }
  command -v gcc >/dev/null || { echo "gcc missing (go test -race needs cgo)"; return 1; }
}
gofmt_check() {
  local u; u=$(cd go && gofmt -l .)
  if [ -n "$u" ]; then echo "gofmt: unformatted files (run gofmt -w):"; echo "$u"; return 1; fi
  echo "gofmt: clean"
}
docs_job() {  # tests.yml docs-check, tool from the base tree
  local src="$run/base/go"
  [ -d "$src/cmd/ci-tier" ] || { echo "base has no go/cmd/ci-tier: using the PR copy"; src="$run/head/go"; }
  ( cd "$src" && go build -o "$TMPDIR/ci-tier" ./cmd/ci-tier ) || return 1
  "$TMPDIR/ci-tier" docs-check --root . --base "$B" --head HEAD
}

# Serial steps, each uses up to $cores: CI's go and docs-check jobs.
step toolchain toolchain
step go-modules bash -c 'cd go && go mod download'
step go-gofmt gofmt_check
step go-vet bash -c 'cd go && go vet ./...'
step go-test bash -c "cd go && go test -race -count=1 -p $jobs -timeout 30m ./..."
step go-build bash -c 'cd go && go build ./...'
export GOFLAGS=-mod=readonly GOPROXY=off
mkdir -p "$TMPDIR/bin"
step guard-build bash -c "cd go && go build -o '$TMPDIR/bin/worker-guard' ./cmd/worker-guard"
unset GOFLAGS GOPROXY
step docs-check docs_job
step hygiene bash -c 'cd go && go run ./cmd/ci-hygiene ..'
step scrub bash -c 'cd go && go run ./cmd/ci-scrub-scan --tree .. --allowlist ../ci/scrub_allowlist.txt'

kill "$mon_pid" 2>/dev/null || :
wait "$mon_pid" 2>/dev/null || :
echo "===== summary (head $head_sha) ====="
fail=0
for n in "${order[@]}"; do
  printf '%-20s %-5s %6s s\n' "$n" "$([ "${RC[$n]}" = 0 ] && echo ok || echo FAIL)" "${SECS[$n]}"
  [ "${RC[$n]}" = 0 ] || fail=1
done
if [ -s "$mon" ]; then
  awk 'BEGIN{c=0;m=0;l=0;s=0} {if($1>c)c=$1; if($2>m)m=$2; if($3>l)l=$3; if($4>s)s=$4} END{printf "peak cpu busy %d%% of %d cpus, peak used ram %d MiB, peak load1 %s, peak swap used %d of %d MiB (at start %d)\n", c, '"$ncpu"', m, l, s, '"$swap_total"', '"$swap0"'}' "$mon"
fi
echo "remote-gate-driver: $([ "$fail" = 0 ] && echo PASS || echo FAIL), wall ${SECONDS} s"
exit "$fail"

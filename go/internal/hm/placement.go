package hm

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"factory/go/internal/gate"
	"factory/go/internal/shlex"
)

// Session placement: a task session may run on another hc machine (session_machines). A worker machine shares the
// factory home, the project checkouts and ~/.claude/projects at the same paths (NFS or similar) and never opens the
// factory DB itself: its `hivemill` forwards every call to the coordinator over ssh (forward.go in cmd/hivemill).
// Nothing is assumed: every pick re-checks that the machine sees this home (a fresh marker), has the same user home,
// has a forwarding hivemill and has enough memory. A machine overloaded on CPU (load.go) takes no new run while
// another one is not. The judge and the planner stay on the local core.

// localMachine names the local core in session_machines, in events and in `run status`.
const localMachine = "local"

// probeScript prints what a pick needs from a machine, in one hc exec: user home, OS, the marker it reads at the
// coordinator's path, the coordinator its hivemill forwards to (asked only when the marker matched: a machine that
// does not share the home may run hivemill against its own DB; under env -i, as sessions start, so only the worker's
// coordinator file counts, not a variable of the hc exec environment), then its load average, CPU count, swap in use
// (macOS: vm.swapusage; Linux has it in /proc/meminfo), disk and memory (/proc/meminfo or vm_stat).
const probeScript = `echo "home=$HOME"
echo "os=$(uname -s)"
printf 'marker='; cat "$1" 2>/dev/null; echo
printf 'coordinator='
if [ "$(cat "$1" 2>/dev/null)" = "$2" ]; then env -i HOME="$HOME" "$HOME/.local/bin/hivemill" local coordinator 2>/dev/null; fi
echo
printf 'load='
if [ "$(uname -s)" = Darwin ]; then sysctl -n vm.loadavg 2>/dev/null; else cat /proc/loadavg 2>/dev/null; fi
echo
echo "cpus=$(getconf _NPROCESSORS_ONLN 2>/dev/null)"
if [ "$(uname -s)" = Darwin ]; then echo "swap=$(sysctl -n vm.swapusage 2>/dev/null)"; fi
printf 'disk='; df -Pk "$HOME" 2>/dev/null | tail -n 1
echo
echo '---mem'
if [ "$(uname -s)" = Darwin ]; then
  echo "pressure=$(sysctl -n kern.memorystatus_vm_pressure_level 2>/dev/null)"
  vm_stat
else
  cat /proc/meminfo
fi`

// Probe is what one machine reported to a pick.
type Probe struct {
	Home, OS, Marker, Coordinator string
	MemMB                         int // -1 = unreadable
	Load                          Load
	DiskPct                       int   // used share of the disk of the user home, -1 = unreadable
	DiskFreeKB                    int64 // available KiB on the disk of the user home, -1 = unreadable
	SwapMB                        int   // swap in use, -1 = unreadable
}

// ParseProbe reads the output of probeScript.
func ParseProbe(out string) Probe {
	p := Probe{MemMB: -1, DiskPct: -1, DiskFreeKB: -1, SwapMB: -1}
	head, mem, _ := strings.Cut(out, "---mem\n")
	avg, cpus, swap := "", 0, ""
	for _, line := range strings.Split(head, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch k {
		case "home":
			p.Home = v
		case "os":
			p.OS = v
		case "marker":
			p.Marker = v
		case "coordinator":
			p.Coordinator = v
		case "load":
			avg = v
		case "cpus":
			cpus, _ = strconv.Atoi(v)
		case "swap":
			swap = v
		case "disk": // the data line of df -Pk: its capacity column is the one that ends in %, after the available KiB
			fs := strings.Fields(v)
			for i, f := range fs {
				if n, err := strconv.Atoi(strings.TrimSuffix(f, "%")); err == nil && strings.HasSuffix(f, "%") {
					p.DiskPct = n
					if i >= 3 { // a filesystem of no size (an automount map) has no free space to read
						total, terr := strconv.ParseInt(fs[i-3], 10, 64)
						if kb, err := strconv.ParseInt(fs[i-1], 10, 64); terr == nil && total > 0 && err == nil && kb >= 0 {
							p.DiskFreeKB = kb
						}
					}
					break
				}
			}
		}
	}
	p.Load = parseLoad(avg, cpus)
	if p.OS == "Darwin" {
		p.MemMB, p.SwapMB = darwinMemMB(mem), darwinSwapMB(swap)
	} else {
		p.MemMB, p.SwapMB = linuxMemMB(mem), linuxSwapMB(mem)
	}
	return p
}

// linuxSwapMB is SwapTotal minus SwapFree of a /proc/meminfo text, in MB (-1 when either is absent).
func linuxSwapMB(meminfo string) int {
	kb := map[string]int{}
	for _, line := range strings.Split(meminfo, "\n") {
		if fs := strings.Fields(line); len(fs) >= 2 && (fs[0] == "SwapTotal:" || fs[0] == "SwapFree:") {
			if n, err := strconv.Atoi(fs[1]); err == nil {
				kb[fs[0]] = n
			}
		}
	}
	if len(kb) != 2 {
		return -1
	}
	return max(0, kb["SwapTotal:"]-kb["SwapFree:"]) / 1024
}

// darwinSwapMB is the used figure of a `sysctl -n vm.swapusage` text, in MB (-1 when unreadable).
func darwinSwapMB(text string) int {
	mb, err := gate.ParseDarwinSwap(text)
	if err != nil {
		return -1
	}
	return int(mb)
}

// linuxMemMB is MemAvailable of a /proc/meminfo text, in MB (-1 when absent).
func linuxMemMB(meminfo string) int {
	for _, line := range strings.Split(meminfo, "\n") {
		if fs := strings.Fields(line); len(fs) >= 2 && fs[0] == "MemAvailable:" {
			if kb, err := strconv.Atoi(fs[1]); err == nil {
				return kb / 1024
			}
		}
	}
	return -1
}

// darwinMemMB is (free + inactive + speculative) pages of a vm_stat text, in MB, the formula of the old pipeline and
// of internal/gate. A "pressure=N" line other than 1 (normal) counts as no memory; an unreadable text is -1.
func darwinMemMB(text string) int {
	if i := strings.Index(text, "pressure="); i >= 0 {
		lvl, _, _ := strings.Cut(text[i+len("pressure="):], "\n")
		if strings.TrimSpace(lvl) != "1" {
			return 0
		}
	}
	mb, err := gate.ParseDarwinVMStat(text)
	if err != nil {
		return -1
	}
	return int(mb)
}

// placementOn reports whether session_machines lists any machine (empty = every session on the local core).
func placementOn(s Store) bool { return len(csv(s.Cfg("session_machines"))) > 0 }

// Placement is the outcome of one pick: Machine "" is the local core; Skipped says why each ineligible entry was passed.
type Placement struct {
	Machine string
	Skipped []string
}

// PickMachine picks the machine of a new task session: among the session_machines entries that are eligible (at least
// machine_mem_floor_mb MemAvailable, the marker probe), the one with the fewest run sessions (activeByMachine); a tie goes to the earlier
// entry. An entry overloaded on CPU is passed over while another eligible one reads below the limit. The local core
// counts when listed. Skipped says why each entry was passed. No eligible entry: the local core.
func (r *Runner) PickMachine() Placement {
	var pl Placement
	floor := cfgInt(r.Store, "machine_mem_floor_mb")
	core, coreRead := "", false
	type cand struct {
		name, key string // the label in Skipped; the machine of a run ("" = local)
		load      Load
	}
	var cands []cand
	spare := false // some eligible entry reads below the CPU limit
	for _, m := range csv(r.Store.Cfg("session_machines")) {
		if m != localMachine && !coreRead {
			core, coreRead = r.coreName(), true
		}
		machine := m
		if m == localMachine || m == core {
			machine = ""
		}
		if why := r.failedClaudeAuth(machine); why != "" {
			pl.Skipped = append(pl.Skipped, why)
			continue
		}
		c := cand{name: m, key: m}
		if m == localMachine || m == core {
			mb := MemAvailableMB()
			if mb < floor {
				pl.Skipped = append(pl.Skipped, fmt.Sprintf("%s: %s MemAvailable < %d MB", localMachine, mbText(mb), floor))
				continue
			}
			c = cand{name: localMachine, load: r.cachedLoad(localMachine, LocalLoad())}
		} else {
			if line := r.failedCredentialCheck(m); line != "" {
				pl.Skipped = append(pl.Skipped, m+": worker credential check failed: "+line)
				continue
			}
			load, why := r.eligibleFor(m, floor)
			if why != "" {
				pl.Skipped = append(pl.Skipped, m+": "+why)
				continue
			}
			c.load = load
		}
		spare = spare || c.load.known() && !c.load.overloaded()
		cands = append(cands, c)
	}
	if len(cands) == 0 {
		return pl
	}
	active := r.activeByMachine(core)
	best, found := 0, false
	for _, c := range cands {
		if spare && c.load.overloaded() {
			pl.Skipped = append(pl.Skipped, fmt.Sprintf("%s: load %.1f > %.1f x %d CPUs", c.name, c.load.Avg, overloadPerCPU, c.load.CPUs))
			continue
		}
		if n := active[c.key]; !found || n < best {
			pl.Machine, best, found = c.key, n, true
		}
	}
	return pl
}

// activeByMachine counts activeRuns per machine.
func (r *Runner) activeByMachine(core string) map[string]int {
	load := map[string]int{}
	for m, tasks := range r.activeRuns(core) {
		load[m] = len(tasks)
	}
	return load
}

// activeRuns is the tasks whose session counts on each machine: every busy run, and every waiting run whose task session
// is still open. "" is the local core (a run on the core's own name counts there).
func (r *Runner) activeRuns(core string) map[string][]string {
	load := map[string][]string{}
	runs, _ := r.openRuns()
	list, listed := Terminals(r.Tools)
	for _, x := range runs {
		// without a listing, an unfinished run counts and a held one (hold closed its session) does not
		open := x.Agent != "" && (listed && alive(list, true, x.Agent) || !listed && Active(x.State))
		if !busy(x.State) && !(waiting(&x) && open) {
			continue
		}
		m := x.Machine
		if m == localMachine || (core != "" && m == core) {
			m = ""
		}
		load[m] = append(load[m], x.Task)
	}
	return load
}

// openRuns is every run that may still hold a session: SQLite.OpenRuns, or all of Store.Runs on another store.
func (r *Runner) openRuns() ([]Run, error) {
	if sq, err := r.sq(); err == nil {
		return sq.OpenRuns()
	}
	return r.Store.Runs()
}

func mbText(mb int) string {
	if mb < 0 {
		return "unknown"
	}
	return strconv.Itoa(mb) + " MB"
}

// eligibleFor is the probe of m's mode: a clone-mode machine shares nothing with this one.
func (r *Runner) eligibleFor(m string, floor int) (Load, string) {
	if r.cloneMode(m) {
		return r.cloneEligible(m, floor)
	}
	return r.eligible(m, floor)
}

// eligible probes machine m and says why it may not take a session ("" = it may), with its CPU load when it may.
func (r *Runner) eligible(m string, floor int) (Load, string) {
	if !validMachine(m) {
		return Load{}, "not a machine name"
	}
	dir := filepath.Join(r.Env.StateDir(), "placement")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Load{}, "cannot write the home marker: " + err.Error()
	}
	marker := filepath.Join(dir, "marker-"+m)
	token := uuid4()
	if err := writeFile(marker, token+"\n", 0o600); err != nil {
		return Load{}, "cannot write the home marker: " + err.Error()
	}
	defer os.Remove(marker)
	rc, out, errs := r.Tools.HC("exec", "--on", m, "sh", "-c", probeScript, "sh", marker, token)
	if rc != 0 {
		return Load{}, fmt.Sprintf("hc exec exit %d: %s", rc, firstLine(errs+out))
	}
	p := ParseProbe(out)
	switch {
	case p.Marker != token:
		return Load{}, "does not share the factory home at " + r.Env.Home
	case p.Home != r.Env.UserHome:
		return Load{}, fmt.Sprintf("user home %q is not %q", p.Home, r.Env.UserHome)
	case p.Coordinator == "":
		return Load{}, "its hivemill does not forward to a coordinator (see docs/hivemill-machines.md)"
	case p.MemMB < floor:
		return Load{}, fmt.Sprintf("%s MemAvailable < %d MB", mbText(p.MemMB), floor)
	}
	return r.cachedLoad(m, p.Load), ""
}

// readRemoteUsage reads the usage file of machine m, over the transport of the placement probe but with a short
// timeout: a slow machine must not stall a pass.
func readRemoteUsage(m string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "hc", "exec", "--on", m, "sh", "-c", `cat "$HOME/.claude/usage-limits.json"`)
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

// remoteUsageFiles is the usage file of every session machine but the local core, read once per pass. A machine whose
// read fails is skipped.
func (r *Runner) remoteUsageFiles() [][]byte {
	if r.RemoteUsage == nil || r.usageRead {
		return r.usageFiles
	}
	r.usageRead = true
	core, coreRead := "", false
	for _, m := range csv(r.Store.Cfg("session_machines")) {
		if m == localMachine || !validMachine(m) {
			continue
		}
		if !coreRead {
			core, coreRead = r.coreName(), true
		}
		if m == core {
			continue
		}
		if b, err := r.RemoteUsage(m); err == nil {
			r.usageFiles = append(r.usageFiles, b)
		}
	}
	return r.usageFiles
}

// validMachine refuses a name hc or ssh could read as an option or a path.
func validMachine(m string) bool {
	if m == "" || strings.HasPrefix(m, "-") {
		return false
	}
	for _, c := range m {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// cloneOn says why machine m does not see the clone wt at the same commit as here ("" = it does). The clone shares
// objects with the project checkout, which the home marker does not prove.
func (r *Runner) cloneOn(m, wt string) string {
	rc, here, _ := r.Tools.Git(wt, "rev-parse", "HEAD")
	if rc != 0 {
		return "cannot read the clone head here"
	}
	rc, there, errs := r.Tools.HC("exec", "--on", m, "git", "-C", wt, "rev-parse", "HEAD")
	if rc != 0 {
		return fmt.Sprintf("git rev-parse there: exit %d: %s", rc, firstLine(errs+there))
	}
	if strings.TrimSpace(here) != strings.TrimSpace(there) {
		return "the clone head differs there"
	}
	return ""
}

// trustOn adds workspace trust for the clone in the worker's own ~/.claude.json (it is not shared), through the
// worker's hivemill (`local trust` never forwards).
func (r *Runner) trustOn(m, wt string) error {
	bin := filepath.Join(r.Env.UserHome, ".local", "bin", "hivemill")
	if rc, out, errs := r.Tools.HC("exec", "--on", m, "env", "FACTORY_HOME="+r.Env.Home, bin, "local", "trust", wt); rc != 0 {
		return fmt.Errorf("exit %d: %s", rc, firstLine(errs+out))
	}
	return nil
}

// machineDown reports whether hc lists machine m as not connected. A session there is not lost: hc keeps it and lists
// it again on reconnect, so reconcile must not resume it meanwhile. A machine hc does not list, or a listing hc cannot
// give, is not "down" (the normal loss rules apply).
func machineDown(t Tools, m string) bool {
	rc, out, _ := t.HC("ls", "--json")
	if rc != 0 {
		return false
	}
	var doc struct {
		Machines []struct{ Name, State string } `json:"machines"`
	}
	if json.Unmarshal([]byte(out), &doc) != nil {
		return false
	}
	for _, x := range doc.Machines {
		if x.Name == m {
			return x.State != "connected"
		}
	}
	return false
}

// machineLabel is the machine of a run or session as events and `run status` show it.
func machineLabel(m string) string {
	if m == "" {
		return localMachine
	}
	return m
}

// machineReapScript ends, on a session machine, the processes whose cwd is in the clone ($wt) and whose run marker names
// the task with a round up to the run's. SIGKILL goes only to a process the first scan found: one that appears during
// the grace may belong to a new attempt in the same clone. It prints the pids it signalled. Without /proc it fails.
const machineReapScript = `[ -d /proc/self ] || { echo 'no /proc here: processes not reaped' >&2; exit 3; }
wt=$(cd "$wt" 2>/dev/null && pwd -P || printf %s "$wt")
scan() {
  for d in /proc/[0-9]*; do
    case "$(readlink "$d/cwd" 2>/dev/null)" in "$wt"|"$wt (deleted)"|"$wt"/*) ;; *) continue ;; esac
    n=$(cat "$d/environ" 2>/dev/null | tr '\000' '\n' | sed -n "s|^$var=$task/\([0-9][0-9]*\)\$|\1|p" | head -n 1)
    if [ -n "$n" ] && [ "$n" -le "$round" ]; then echo "${d#/proc/}"; fi
  done
}
found=$(scan | tr '\n' ' ')
[ -n "$found" ] || exit 0
kill -TERM $found 2>/dev/null
echo $found
end=$(($(date +%s)+grace))
while [ "$(date +%s)" -le "$end" ] && [ -n "$(scan)" ]; do sleep 1; done
rc=0
for p in $(scan); do
  case " $found " in *" $p "*) kill -KILL "$p" || rc=4 ;; esac
done
exit $rc`

// machineReapLimit bounds one remote reap, and for a new attempt also its wait for a reap in flight: hc exec would end
// it after 60 s unasked, and RealTools after 90 s.
const machineReapLimit = 80 * time.Second

// machineExt: <task>.groups.machine says that a session machine still has to be reaped for the task. launchTask writes
// it, so reapEnded finds a run whose reap never ran or died with its process.
const machineExt = ".machine"

// reapOnMachine is reapRun's part for a run whose session was on a session machine: the process table here does not
// show its processes. It is best effort: a reap that ran and failed is logged, is not retried and refuses nothing. One
// reap of a task runs at a time, across processes; it reports false when another one holds the task, after a new
// attempt waited reapWaitMax for it, so an old reap never takes the new attempt's processes.
func (r *Runner) reapOnMachine(run *Run, why string) bool {
	pending := r.procFile(run.Task) + machineExt
	if !path.IsAbs(run.Worktree) || path.Clean(run.Worktree) == "/" {
		_ = os.Remove(pending)
		return true // without a clone of its own the cwd match would take any process
	}
	if os.MkdirAll(r.procDir(), 0o700) != nil {
		return false
	}
	attempt, start := why == reapNewAttempt, time.Now()
	unlock, locked := lockReap(r.procDir(), run.Task+machineExt)
	for ; !locked; unlock, locked = lockReap(r.procDir(), run.Task+machineExt) {
		if !attempt || time.Since(start) > reapWaitMax {
			return false
		}
		time.Sleep(reapPoll)
	}
	_ = touchGroups(pending)
	limit := machineReapLimit - time.Since(start)                  // a new attempt holds the dispatch lock
	grace := min(max(0, cfgInt(r.Store, "proc_reap_grace_s")), 30) // leaves room for the scans in machineReapLimit
	script := fmt.Sprintf("wt=%s var=%s task=%s round=%d grace=%d\n", shlex.Quote(path.Clean(run.Worktree)), runMarkerVar,
		shlex.Quote(run.Task), run.Round, grace) + machineReapScript
	cp := *run // the background reap must not read a Run the pass goes on changing
	reap := func() {
		var rc int
		var out, errs string
		if cp.cloned() {
			rc, out, errs = r.rsh(cp.Machine, "", limit, script)
		} else {
			rc, out, errs = r.Tools.HC("exec", "--on", cp.Machine, "--timeout", strconv.Itoa(int(limit.Seconds())),
				"sh", "-c", script)
		}
		data := map[string]any{"machine": cp.Machine, "why": why, "grace_s": grace}
		var pids []int
		for _, f := range strings.Fields(out) {
			if pid, err := strconv.Atoi(f); err == nil {
				pids = append(pids, pid)
			}
		}
		if len(pids) > 0 {
			data["pids"] = pids
		}
		if rc != 0 {
			data["errors"] = []string{fmt.Sprintf("exit %d: %s", rc, firstLine(errs+out))}
		}
		if len(pids) > 0 || rc != 0 {
			_ = r.Log.Emit("run.reaped", &cp, Event{Data: data})
		}
	}
	finish := func() {
		defer unlock()
		reap()
		_ = os.Remove(pending)
	}
	if r.inDaemon && !attempt {
		r.reapWG.Add(1)
		go func() { defer r.reapWG.Done(); finish() }()
		return true
	}
	finish()
	return true
}

package hm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Process reaping (docs/option-b-runner.md, "Processes a run leaves behind"). Every process the runner starts for a run
// carries HIVEMILL_RUN=<task>/<round>; where the runner execs it, it has its own process group, and that group id is
// appended to state/hivemill/procs/<task>.groups. When the run ends (merged, failed, cancelled; held keeps them until
// the run ends), the runner signals the recorded groups and the processes whose cwd is inside the run's worktree: SIGTERM,
// proc_reap_grace_s, then SIGKILL. A process is signalled only when it carries the exact marker of the run (a recorded
// group: of the run that recorded it), and right before each signal its start time and marker are read again, so a
// reused pid or a foreign process with the same name, cwd or group is left alone, and never the runner itself or its
// ancestors.

const (
	runMarkerVar = "HIVEMILL_RUN"        // <task>/<round> of the run that started the process
	runGroupsVar = "HIVEMILL_RUN_GROUPS" // the file run() appends the group id of a command it starts to
	groupsExt    = ".groups"
)

func runMarker(run *Run) string { return fmt.Sprintf("%s/%d", run.Task, run.Round) }

// judgeEnv is the environment of a judge session: only the run marker, so what the judge starts in the worktree is
// reaped with the run.
func judgeEnv(run *Run) map[string]string { return map[string]string{runMarkerVar: runMarker(run)} }

// parseMarker splits a HIVEMILL_RUN value into its task and round.
func parseMarker(v string) (task string, round int, ok bool) {
	i := strings.LastIndexByte(v, '/')
	if i <= 0 || strings.ContainsAny(v, " \t\n") {
		return "", 0, false
	}
	round, err := strconv.Atoi(v[i+1:])
	if err != nil || round < 0 || strconv.Itoa(round) != v[i+1:] {
		return "", 0, false
	}
	return v[:i], round, true
}

func (r *Runner) procDir() string { return filepath.Join(r.Env.StateDir(), "procs") }

func (r *Runner) procFile(task string) string { return filepath.Join(r.procDir(), task+groupsExt) }

// markEnv returns env with the run's marker and the file its process groups are recorded in, replacing inherited ones;
// for no run it only drops inherited ones, so a command run for no run is not reaped with, or recorded for, another.
func (r *Runner) markEnv(run *Run, env []string) []string {
	out := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		return strings.HasPrefix(kv, runMarkerVar+"=") || strings.HasPrefix(kv, runGroupsVar+"=")
	})
	if run == nil || run.Task == "" {
		return out
	}
	if err := os.MkdirAll(r.procDir(), 0o700); err != nil {
		return append(out, runMarkerVar+"="+runMarker(run))
	}
	return append(out, runMarkerVar+"="+runMarker(run), runGroupsVar+"="+r.procFile(run.Task))
}

// recordGroup appends a started process group to a run's groups file: "<pgid> <leader start> <task>/<round>", the start
// "-" when it could not be read. Each line is one short write, so processes that record at the same time (the daemon and
// a gate hook) do not mix their lines.
func recordGroup(file string, pgid int, marker string) error {
	if _, _, ok := parseMarker(marker); pgid <= 1 || !ok {
		return nil
	}
	start, err := procStart(pgid)
	if err != nil || start == "" {
		start = "-"
	}
	return putBackGroup(file, pgid, groupRec{start: start, marker: marker})
}

// groupRec is one recorded group: its leader's start time ("" = unknown) and the marker of the run that recorded it.
type groupRec struct{ start, marker string }

// readGroups parses groups files. A line from an older binary (the pgid alone) belongs to legacy, the run being reaped.
func readGroups(files []string, legacy string) map[int]groupRec {
	groups := map[int]groupRec{}
	for _, f := range files {
		b, _ := os.ReadFile(f)
		for _, line := range strings.Split(string(b), "\n") {
			fs := strings.Fields(line)
			if len(fs) == 0 {
				continue
			}
			n, err := strconv.Atoi(fs[0])
			if err != nil || n <= 1 {
				continue
			}
			switch len(fs) {
			case 1:
				groups[n] = groupRec{marker: legacy}
			case 3:
				g := groupRec{start: fs[1], marker: fs[2]}
				if g.start == "-" {
					g.start = ""
				}
				groups[n] = g
			}
		}
	}
	return groups
}

// touchGroups creates an empty groups file, or leaves an existing one as it is.
func touchGroups(file string) error {
	f, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	return f.Close()
}

// recordGroupFromEnv records pgid when env names a groups file and a run marker (markEnv). Only a file named
// <task>.groups in a procs directory, for the task of the marker, is written to.
func recordGroupFromEnv(env []string, pgid int) {
	marker, file := "", ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, runMarkerVar+"="); ok {
			marker = v
		} else if v, ok := strings.CutPrefix(kv, runGroupsVar+"="); ok {
			file = v
		}
	}
	task, _, ok := parseMarker(marker)
	if ok && filepath.IsAbs(file) && filepath.Base(file) == task+groupsExt && filepath.Base(filepath.Dir(file)) == "procs" {
		_ = recordGroup(file, pgid, marker)
	}
}

// reapable: the run is over. A held run (or one failed only to wait for the owner's merge) keeps its processes: the
// owner may send it back to work.
func reapable(run *Run) bool { return !Active(run.State) && !heldForOwner(run) }

// reapEnded reaps every run with a groups file that has ended: at daemon start (leftovers of a crash or an older binary)
// and in each pass (a run ended by a path that did not reap it).
func (r *Runner) reapEnded(why string) {
	files, _ := filepath.Glob(filepath.Join(r.procDir(), "*"+groupsExt+"*")) // <task>.groups and <task>.groups.<n>.reaping
	seen := map[string]bool{}
	for _, f := range files {
		task, _, _ := strings.Cut(filepath.Base(f), groupsExt)
		if task == "" || seen[task] {
			continue
		}
		seen[task] = true
		run, err := r.Store.Run(task)
		if err != nil {
			continue // unknown: never reap on a failed read
		}
		if run == nil { // the run row is gone: only the recorded groups, each for the marker it was recorded with
			run = &Run{Task: task, Round: -1, State: Cancelled, Machine: "-"} // round -1: every recorded round is over
		}
		r.reapRun(run, why)
	}
}

// reapRun ends the processes a finished run left behind and forgets its groups. It does nothing for a run that is
// still active or held, or that has no groups file (none was ever started for it). A run on a session machine is also
// reaped there (reapOnMachine), with or without a groups file here.
//
// The groups file is first renamed to <task>.groups.<n>.reaping: a group recorded while the reap runs (a gate hook, a
// CI job starting) lands in a new <task>.groups, which the next pass reaps; a taken file left by a crash is reaped
// with it. Each recorded group is reaped only for the marker it was recorded with: a group of an earlier round of the
// task (that round is over) with that round's marker, a group of a later round is put back, and a line of another task
// is dropped. The worktree scan matches a marker of the run's task with a round up to the run's (runRound). In the daemon the grace runs in the background, so a
// process that ignores SIGTERM never holds up a pass; a command run by hand waits it out. It reports whether the reap is
// over: false when it was left to the next pass (busy, a failed scan) or when its grace still runs in the background.
func (r *Runner) reapRun(run *Run, why string) (over bool) {
	if run == nil || run.Task == "" || !reapable(run) {
		return false
	}
	if !validMachine(run.Machine) { // local, or "-" (the row is gone): no machine to reach
		_ = os.Remove(r.procFile(run.Task) + machineExt)
	} else if !r.reapOnMachine(run, why) && why == reapNewAttempt {
		return false
	}
	file := r.procFile(run.Task)
	wt := ""
	if run.Machine == "" { // a session machine's worktree is not on this machine
		wt = run.Worktree
	}
	if had, _ := filepath.Glob(file + "*"); len(had) == 0 && wt == "" {
		return true // nothing was ever recorded for the task and no worktree here to scan
	}
	if err := os.MkdirAll(r.procDir(), 0o700); err != nil {
		return false
	}
	// a new attempt waits, up to reapWaitMax, for a reap of the task in flight here or in another process
	attempt := why == reapNewAttempt
	var unlock func()
	for wait := time.Now().Add(reapWaitMax); ; time.Sleep(reapPoll) {
		if _, busy := r.reaping.LoadOrStore(run.Task, true); !busy {
			var locked bool
			if unlock, locked = lockReap(r.procDir(), run.Task); locked {
				break
			}
			r.reaping.Delete(run.Task)
		}
		if !attempt || time.Now().After(wait) {
			return false // another reap of the task (this process, a command run by hand, the daemon) runs; the next pass takes what it left
		}
	}
	release := func() { unlock(); r.reaping.Delete(run.Task) }
	_ = os.Rename(file, fmt.Sprintf("%s.%d.reaping", file, time.Now().UnixNano()))
	taken, _ := filepath.Glob(file + ".*.reaping")
	if len(taken) == 0 && wt == "" {
		release()
		return true
	}
	// a record may still land in a taken file: opened by its writer before the rename, written after the read below
	sizes := map[string]int64{}
	for _, f := range taken {
		if fi, err := os.Stat(f); err == nil {
			sizes[f] = fi.Size()
		}
	}
	marker := runMarker(run)
	groups, skipped, later := map[int]groupRec{}, []string{}, map[int]groupRec{}
	for pgid, g := range readGroups(taken, marker) {
		task, round, ok := parseMarker(g.marker)
		switch {
		case !ok || task != run.Task:
			skipped = append(skipped, fmt.Sprintf("group %d: marker %q is not of %s", pgid, g.marker, run.Task))
		case run.Round >= 0 && round > run.Round: // a round after this one: its own end reaps it
			later[pgid] = g
		default:
			groups[pgid] = g
		}
	}
	done := func() {
		for pgid, g := range later {
			_ = putBackGroup(file, pgid, g)
		}
		for _, f := range taken {
			putBackLate(file, f, sizes[f])
			_ = os.Remove(f)
		}
		release()
	}
	if len(groups) == 0 && wt == "" { // nothing recorded and no worktree here: no process table scan, no grace
		done()
		return true
	}
	found, scanSkipped, err := reapTargets(groups, marker, wt)
	if err != nil { // the process table could not be read: keep the taken files, the next pass scans again
		release()
		return false
	}
	skipped = append(skipped, scanSkipped...)
	if len(found) == 0 && len(skipped) == 0 {
		done()
		return true
	}
	grace := time.Duration(min(max(0, cfgInt(r.Store, "proc_reap_grace_s")), 120)) * time.Second
	failed, sigSkipped := signalTargets(found, syscall.SIGTERM)
	skipped = append(skipped, sigSkipped...)
	cp := *run // the background grace must not read a Run the pass goes on changing
	run = &cp
	finish := func() bool {
		if r.reapFinish(run, why, groups, wt, found, failed, skipped, grace) {
			release() // the last scan failed: keep the taken files, the next pass scans again
			return false
		}
		done()
		return true
	}
	if r.inDaemon && len(found) > 0 && !attempt {
		r.reapWG.Add(1)
		go func() { defer r.reapWG.Done(); finish() }()
		return false
	}
	return finish()
}

// reapAttempt reaps every round of the earlier attempt old before a new attempt of the task starts. The new attempt
// starts at round 1 again in the same worktree, so once it runs, its markers and the old attempt's leftovers (a group
// line or process of round 3, or of round 1) could no longer be told apart. A held or owner-blocked old run is over
// too: the new attempt replaces it. It waits for a reap of the task in flight and for the grace, and reports whether
// the old attempt's processes are gone; when they may not be, the new attempt must not start.
func (r *Runner) reapAttempt(old *Run) bool {
	if old == nil || old.Task == "" || Active(old.State) {
		return true
	}
	cp := *old
	cp.State, cp.FailReason = Cancelled, ""
	cp.Round = 1 << 30 // above every recorded round: none is put back, the worktree scan takes every round
	return r.reapRun(&cp, reapNewAttempt)
}

const reapNewAttempt = "new attempt"

// reapWaitMax bounds how long a new attempt waits for a reap of its task in flight, here or in another process, while
// its start holds the dispatch lock: past it the start is refused and the next pass tries again.
var reapWaitMax = 30 * time.Second

// putBackLate records again the lines written to the taken file after its first size bytes were read: their groups
// were not reaped by this take, so the next reap of the task takes them.
func putBackLate(file, taken string, size int64) {
	b, err := os.ReadFile(taken)
	if err != nil || int64(len(b)) <= size {
		return
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(b[size:])
}

// putBackGroup records a taken group again, as it was recorded.
func putBackGroup(file string, pgid int, g groupRec) error {
	start := g.start
	if start == "" {
		start = "-"
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "%d %s %s\n", pgid, start, g.marker)
	return err
}

// reapFinish waits up to grace for the SIGTERMed targets to end, sends SIGTERM to a marked process that appeared
// meanwhile in a recorded group (a child forked on the way out), SIGKILLs what is left and logs run.reaped. A new process
// that matches by cwd alone is left alone: it may belong to a new attempt of the task in the same worktree. It reports
// whether the last scan failed: nothing got SIGKILL then, so the caller keeps the groups for the next pass.
func (r *Runner) reapFinish(run *Run, why string, groups map[int]groupRec, wt string, found map[int]target, failed, skipped []string, grace time.Duration) (lastFailed bool) {
	var left map[int]target
	scanFailed := false
	seen := map[string]bool{}
	for _, s := range skipped {
		seen[s] = true
	}
	note := func(more []string) {
		for _, s := range more {
			if !seen[s] {
				seen[s] = true
				skipped = append(skipped, s)
			}
		}
	}
	for end := time.Now().Add(grace); len(found) > 0; time.Sleep(reapPoll) {
		now, more, err := reapTargets(groups, runMarker(run), wt)
		note(more)
		left = map[int]target{}
		fresh := map[int]target{}
		if err != nil { // nothing is signalled on a failed scan: a listed pid may have been reused
			if !scanFailed {
				failed = append(failed, "scan: "+err.Error())
			}
			scanFailed = true
		}
		for pid, t := range now {
			if f, ok := found[pid]; ok && f.start == t.start && f.marker == t.marker {
				left[pid] = t
			} else if t.how == "group" { // new, or the pid now names another process of the run
				left[pid], fresh[pid], found[pid] = t, t, t
			}
		}
		more, sk := signalTargets(fresh, syscall.SIGTERM)
		failed = append(failed, more...)
		note(sk)
		lastFailed = err != nil
		if (err == nil && len(left) == 0) || !time.Now().Before(end) {
			break
		}
	}
	killed := make([]int, 0, len(left))
	for pid := range left {
		killed = append(killed, pid)
	}
	slices.Sort(killed)
	more, sk := signalTargets(left, syscall.SIGKILL)
	failed = append(failed, more...)
	note(sk)
	pids, matched := make([]int, 0, len(found)), map[string]string{}
	for pid, t := range found {
		pids = append(pids, pid)
		matched[strconv.Itoa(pid)] = t.how
	}
	slices.Sort(pids)
	data := map[string]any{"pids": pids, "matched": matched, "why": why, "grace_s": int(grace / time.Second)}
	if len(killed) > 0 {
		data["killed"] = killed
	}
	if len(failed) > 0 {
		data["errors"] = failed
	}
	if len(skipped) > 0 {
		slices.Sort(skipped)
		data["skipped"] = skipped
	}
	_ = r.Log.Emit("run.reaped", run, Event{Data: data})
	return lastFailed
}

// target is a process a reap signals: what matched (group or cwd), the run marker it carries and its start time when it
// was found.
type target struct{ how, marker, start string }

// signalTargets sends sig to each target whose identity is unchanged: right before the signal, its start time and run
// marker are read again, and a target whose start time or marker differs, or cannot be read, is skipped (fail closed).
// It returns the targets it could not signal (other than already gone) and the ones it skipped, with why.
func signalTargets(targets map[int]target, sig syscall.Signal) (failed, skipped []string) {
	for pid, t := range targets {
		if why := recheck(pid, t); why != "" {
			if why != "gone" {
				skipped = append(skipped, fmt.Sprintf("%d: %s", pid, why))
			}
			continue
		}
		if err := syscall.Kill(pid, sig); err != nil && err != syscall.ESRCH {
			failed = append(failed, fmt.Sprintf("%d: %v", pid, err))
		}
	}
	slices.Sort(failed)
	slices.Sort(skipped)
	return failed, skipped
}

// recheck reads a target's identity again: "" when it is the same process, else why not ("gone" when it has ended).
func recheck(pid int, t target) string {
	start, err := procStart(pid)
	switch {
	case errors.Is(err, errProcGone):
		return "gone"
	case err != nil:
		return "start time unreadable: " + err.Error()
	case t.start == "" || start != t.start:
		return "start time changed (pid reused)"
	case !procMarked(pid, t.marker):
		return "run marker changed or unreadable"
	}
	return ""
}

// reapTargets lists the live processes of a run: in a recorded group and carrying the exact marker that group was
// recorded with, or with a cwd inside wt (wt "" = no cwd scan) and carrying a marker of the run (runRound). A recorded group whose leader is
// alive with another start time than recorded is a reused id: it is skipped and named in the second result. This
// process, its ancestors and its process group are never listed.
func reapTargets(groups map[int]groupRec, marker, wt string) (map[int]target, []string, error) {
	procs, err := listProcs()
	if err != nil {
		return nil, nil, err
	}
	byPID := map[int]procInfo{}
	for _, p := range procs {
		byPID[p.pid] = p
	}
	skip := map[int]bool{}
	for pid := os.Getpid(); pid > 1 && !skip[pid]; pid = byPID[pid].ppid {
		skip[pid] = true
	}
	own := syscall.Getpgrp()
	var skipped []string
	reused := map[int]bool{}
	for pgid, g := range groups {
		if leader, ok := byPID[pgid]; ok && g.start != "" && leader.start != g.start {
			reused[pgid] = true
			skipped = append(skipped, fmt.Sprintf("group %d: leader start time changed (id reused)", pgid))
		}
	}
	var roots []string
	if wt != "" {
		roots = append(roots, filepath.Clean(wt))
		if real, err := filepath.EvalSymlinks(wt); err == nil && real != filepath.Clean(wt) {
			roots = append(roots, real)
		}
	}
	var cwds map[int]string
	if len(roots) > 0 {
		cwds = procCwds(procs)
	}
	out := map[int]target{}
	for _, p := range procs {
		if p.pid <= 1 || skip[p.pid] || p.zombie || p.pgid == own || p.start == "" {
			continue
		}
		if g, ok := groups[p.pgid]; ok && !reused[p.pgid] && procMarked(p.pid, g.marker) {
			out[p.pid] = target{how: "group", marker: g.marker, start: p.start}
			continue
		}
		c := strings.TrimSuffix(cwds[p.pid], " (deleted)")
		if c != "" && slices.ContainsFunc(roots, func(root string) bool { return inside([]string{c}, root) }) {
			if m := procMarker(p.pid); runRound(m, marker) {
				out[p.pid] = target{how: "cwd", marker: m, start: p.start}
			}
		}
	}
	slices.Sort(skipped)
	return out, skipped, nil
}

// reapPoll is how often a reap in its grace checks whether its targets have ended.
const reapPoll = 250 * time.Millisecond

// lockReap takes the task's reap lock (procs/<task>.lock), so two processes never reap one task at once. It returns
// false when another process holds it. The returned func releases it.
func lockReap(dir, task string) (func(), bool) {
	f, err := os.OpenFile(filepath.Join(dir, task+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, false
	}
	return func() { _ = f.Close() }, true // closing releases the lock; the file stays, so every process locks one inode
}

// markedEnv reports whether an environment (one entry per element) carries exactly the run marker <task>/<round>: no
// prefix match, so T-23/1 is neither T-230/1 nor T-23/2.
func markedEnv(env []string, marker string) bool {
	_, _, ok := parseMarker(marker)
	return ok && envMarker(env) == marker
}

// envMarker is the run marker an environment carries: the first HIVEMILL_RUN entry, as getenv reads it; "" for none.
func envMarker(env []string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, runMarkerVar+"="); ok {
			return v
		}
	}
	return ""
}

// runRound reports whether marker m is one of the run whose marker is run: the same task, parsed exactly, and a round
// up to the run's. A task session started in round 1 and resumed for round 2 keeps its round-1 marker, so the worktree
// scan at the run's end takes it; a later round's marker is not the run's (its own end reaps it).
func runRound(m, run string) bool {
	task, round, ok := parseMarker(m)
	rtask, rround, rok := parseMarker(run)
	return ok && rok && task == rtask && round <= rround
}

// errProcGone: the process does not exist (any more).
var errProcGone = errors.New("process gone")

// procInfo is one row of the process table; start is its start time as procStart reads it ("" = unknown).
type procInfo struct {
	pid, ppid, pgid int
	zombie          bool
	start           string
}

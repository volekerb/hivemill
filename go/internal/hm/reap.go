package hm

import (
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
// proc_reap_grace_s, then SIGKILL. A process is signalled only when it carries the run's marker, so a reused pid or a
// foreign process with the same name, cwd or group is left alone, and never the runner itself or its ancestors.

const (
	runMarkerVar = "HIVEMILL_RUN"        // <task>/<round> of the run that started the process
	runGroupsVar = "HIVEMILL_RUN_GROUPS" // the file run() appends the group id of a command it starts to
	groupsExt    = ".groups"
)

func runMarker(run *Run) string { return fmt.Sprintf("%s/%d", run.Task, run.Round) }

func (r *Runner) procDir() string { return filepath.Join(r.Env.StateDir(), "procs") }

func (r *Runner) procFile(task string) string { return filepath.Join(r.procDir(), task+groupsExt) }

// markEnv returns env with the run's marker and the file its process groups are recorded in, replacing inherited ones.
func (r *Runner) markEnv(run *Run, env []string) []string {
	if run == nil || run.Task == "" {
		return env
	}
	out := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		return strings.HasPrefix(kv, runMarkerVar+"=") || strings.HasPrefix(kv, runGroupsVar+"=")
	})
	if err := os.MkdirAll(r.procDir(), 0o700); err != nil {
		return append(out, runMarkerVar+"="+runMarker(run))
	}
	return append(out, runMarkerVar+"="+runMarker(run), runGroupsVar+"="+r.procFile(run.Task))
}

// recordGroup appends a started process group id to a run's groups file. Each line is one short write, so processes
// that record at the same time (the daemon and a gate hook) do not mix their lines.
func recordGroup(file string, pgid int) error {
	if pgid <= 1 {
		return nil
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(strconv.Itoa(pgid) + "\n")
	return err
}

// touchGroups creates an empty groups file, or leaves an existing one as it is.
func touchGroups(file string) error {
	f, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	return f.Close()
}

// recordGroupFromEnv records pgid when env names a groups file (markEnv). Only a file named <task>.groups in a procs
// directory is written to.
func recordGroupFromEnv(env []string, pgid int) {
	for _, kv := range env {
		file, ok := strings.CutPrefix(kv, runGroupsVar+"=")
		if ok && filepath.IsAbs(file) && strings.HasSuffix(file, groupsExt) && filepath.Base(filepath.Dir(file)) == "procs" {
			_ = recordGroup(file, pgid)
		}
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
		if run == nil { // the run row is gone: only the recorded groups, still checked for the marker
			run = &Run{Task: task, State: Cancelled, Machine: "-"}
		}
		r.reapRun(run, why)
	}
}

// reapRun ends the processes a finished run left behind and forgets its groups. It does nothing for a run that is
// still active or held, or that has no groups file (none was ever started for it).
//
// The groups file is first renamed to <task>.groups.<n>.reaping: a group recorded while the reap runs (a gate hook, a
// CI job starting) lands in a new <task>.groups, which the next pass reaps; a taken file left by a crash is reaped
// with it. In the daemon the grace runs in the background, so a process that ignores SIGTERM never holds up a pass;
// a command run by hand waits it out.
func (r *Runner) reapRun(run *Run, why string) {
	if run == nil || run.Task == "" || !reapable(run) {
		return
	}
	file := r.procFile(run.Task)
	wt := ""
	if run.Machine == "" { // a session machine's worktree is not on this machine
		wt = run.Worktree
	}
	if had, _ := filepath.Glob(file + "*"); len(had) == 0 && wt == "" {
		return // nothing was ever recorded for the task and no worktree here to scan
	}
	if err := os.MkdirAll(r.procDir(), 0o700); err != nil {
		return
	}
	if _, busy := r.reaping.LoadOrStore(run.Task, true); busy {
		return // this process reaps the task already; the next pass takes what it left
	}
	unlock, locked := lockReap(r.procDir(), run.Task)
	if !locked {
		r.reaping.Delete(run.Task)
		return // another process (a command run by hand, the daemon) reaps the task; the next pass takes what it left
	}
	release := func() { unlock(); r.reaping.Delete(run.Task) }
	_ = os.Rename(file, fmt.Sprintf("%s.%d.reaping", file, time.Now().UnixNano()))
	taken, _ := filepath.Glob(file + ".*.reaping")
	if len(taken) == 0 && wt == "" {
		release()
		return
	}
	groups := map[int]bool{}
	for _, f := range taken {
		b, _ := os.ReadFile(f)
		for _, line := range strings.Fields(string(b)) {
			if n, err := strconv.Atoi(line); err == nil && n > 1 {
				groups[n] = true
			}
		}
	}
	done := func() {
		for _, f := range taken {
			_ = os.Remove(f)
		}
		release()
	}
	if len(groups) == 0 && wt == "" { // nothing recorded and no worktree here: no process table scan, no grace
		done()
		return
	}
	found, err := reapTargets(run.Task, groups, wt)
	if err != nil { // the process table could not be read: keep the taken files, the next pass scans again
		release()
		return
	}
	if len(found) == 0 {
		done()
		return
	}
	grace := time.Duration(max(0, cfgInt(r.Store, "proc_reap_grace_s"))) * time.Second
	failed := signalTargets(found, syscall.SIGTERM)
	cp := *run // the background grace must not read a Run the pass goes on changing
	run = &cp
	finish := func() {
		if r.reapFinish(run, why, groups, wt, found, failed, grace) {
			release() // the last scan failed: keep the taken files, the next pass scans again
			return
		}
		done()
	}
	if r.inDaemon {
		r.reapWG.Add(1)
		go func() { defer r.reapWG.Done(); finish() }()
		return
	}
	finish()
}

// reapFinish waits up to grace for the SIGTERMed targets to end, sends SIGTERM to a marked process that appeared
// meanwhile in a recorded group (a child forked on the way out), SIGKILLs what is left and logs run.reaped. A new process
// that matches by cwd alone is left alone: it may belong to a new attempt of the task in the same worktree. It reports
// whether the last scan failed: nothing got SIGKILL then, so the caller keeps the groups for the next pass.
func (r *Runner) reapFinish(run *Run, why string, groups map[int]bool, wt string, found map[int]string, failed []string, grace time.Duration) (lastFailed bool) {
	var left map[int]string
	scanFailed := false
	for end := time.Now().Add(grace); ; time.Sleep(reapPoll) {
		now, err := reapTargets(run.Task, groups, wt)
		left = map[int]string{}
		fresh := map[int]string{}
		if err != nil { // nothing is signalled on a failed scan: a listed pid may have been reused
			if !scanFailed {
				failed = append(failed, "scan: "+err.Error())
			}
			scanFailed = true
		}
		for pid, how := range now {
			if _, ok := found[pid]; ok {
				left[pid] = how
			} else if how == "group" {
				left[pid], fresh[pid], found[pid] = how, how, how
			}
		}
		failed = append(failed, signalTargets(fresh, syscall.SIGTERM)...)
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
	failed = append(failed, signalTargets(left, syscall.SIGKILL)...)
	pids, matched := make([]int, 0, len(found)), map[string]string{}
	for pid, how := range found {
		pids = append(pids, pid)
		matched[strconv.Itoa(pid)] = how
	}
	slices.Sort(pids)
	data := map[string]any{"pids": pids, "matched": matched, "why": why, "grace_s": int(grace / time.Second)}
	if len(killed) > 0 {
		data["killed"] = killed
	}
	if len(failed) > 0 {
		data["errors"] = failed
	}
	_ = r.Log.Emit("run.reaped", run, Event{Data: data})
	return lastFailed
}

// signalTargets sends sig to each pid; it returns the pids it could not signal (other than already gone).
func signalTargets(targets map[int]string, sig syscall.Signal) []string {
	var failed []string
	for pid := range targets {
		if err := syscall.Kill(pid, sig); err != nil && err != syscall.ESRCH {
			failed = append(failed, fmt.Sprintf("%d: %v", pid, err))
		}
	}
	slices.Sort(failed)
	return failed
}

// reapTargets lists the live processes of task's run: in a recorded group, or with a cwd inside wt (wt "" = no cwd
// scan), and carrying HIVEMILL_RUN=<task>/. The value says what matched (group or cwd). This process, its ancestors and
// its process group are never listed.
func reapTargets(task string, groups map[int]bool, wt string) (map[int]string, error) {
	procs, err := listProcs()
	if err != nil {
		return nil, err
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
	out := map[int]string{}
	for _, p := range procs {
		if p.pid <= 1 || skip[p.pid] || p.zombie || p.pgid == own {
			continue
		}
		how := ""
		if groups[p.pgid] {
			how = "group"
		} else if c := strings.TrimSuffix(cwds[p.pid], " (deleted)"); c != "" && slices.ContainsFunc(roots, func(root string) bool { return inside([]string{c}, root) }) {
			how = "cwd"
		}
		if how != "" && procMarked(p.pid, task) {
			out[p.pid] = how
		}
	}
	return out, nil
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

// markedEnv reports whether an environment (one entry per element) carries the marker of a run of task.
func markedEnv(env []string, task string) bool {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, runMarkerVar+"="); ok && strings.HasPrefix(v, task+"/") {
			return true
		}
	}
	return false
}

// procInfo is one row of the process table.
type procInfo struct {
	pid, ppid, pgid int
	zombie          bool
}

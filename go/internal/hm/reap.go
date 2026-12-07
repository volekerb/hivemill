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

// reapable: the run is over. A held run keeps its processes: the owner may send it back to work.
func reapable(state string) bool { return !Active(state) && state != Held }

// reapEnded reaps every run with a groups file that has ended: at daemon start (leftovers of a crash or an older binary)
// and in each pass (a run ended by a path that did not reap it).
func (r *Runner) reapEnded(why string) {
	files, _ := filepath.Glob(filepath.Join(r.procDir(), "*"+groupsExt))
	for _, f := range files {
		task := strings.TrimSuffix(filepath.Base(f), groupsExt)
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
func (r *Runner) reapRun(run *Run, why string) {
	if run == nil || run.Task == "" || !reapable(run.State) {
		return
	}
	file := r.procFile(run.Task)
	b, err := os.ReadFile(file)
	if err != nil {
		return
	}
	groups := map[int]bool{}
	for _, line := range strings.Fields(string(b)) {
		if n, err := strconv.Atoi(line); err == nil && n > 1 {
			groups[n] = true
		}
	}
	wt := ""
	if run.Machine == "" { // a session machine's worktree is not on this machine
		wt = run.Worktree
	}
	found := reapTargets(run.Task, groups, wt)
	if len(found) == 0 {
		_ = os.Remove(file)
		return
	}
	grace := time.Duration(max(0, cfgInt(r.Store, "proc_reap_grace_s"))) * time.Second
	failed := signalTargets(found, syscall.SIGTERM)
	var killed []int
	left := found
	for end := time.Now().Add(grace); ; time.Sleep(100 * time.Millisecond) {
		left = reapTargets(run.Task, groups, wt)
		if len(left) == 0 || !time.Now().Before(end) {
			break
		}
	}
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
	_ = os.Remove(file)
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
func reapTargets(task string, groups map[int]bool, wt string) map[int]string {
	procs, err := listProcs()
	if err != nil {
		return nil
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
	return out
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

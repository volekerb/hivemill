package hm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"factory/go/internal/shlex"
)

// Local CI jobs: a ci_gate none gate_cmd runs as a background job, one per (run, head), never inside a daemon pass. The
// job is detached (its own session), so a daemon restart leaves it running; its output and exit code are files, which any
// later process reads. state/hivemill/localci/ holds one record per job; at most local_ci_jobs run per machine.

// errLocalCIRunning: the head has a job without a result yet.
var errLocalCIRunning = errors.New("local CI")

// errLocalCIMachine: the job's machine could not be reached, so nothing is known about it.
var errLocalCIMachine = errors.New("local CI machine unreachable")

type ciJob struct {
	Task, Head string
	// where gate_cmd runs: Machine "" is this machine; Clone and Checkout are paths there
	Machine, RemoteHome string
	Clone, Checkout     string
	// Dir holds gate-cmd.log, result and lock here; RDir holds log and rc on Machine
	Dir, RDir string
	Cmd       string
	LimitS    int
	// the queue (see sortQueuedCIJobs): judged runs first, in the order they were judged, then the others in the order
	// their gate passed; aging overrides rank and dependent counts, but merging runs remain first
	Rank            int
	Order           time.Time
	Queued, Started time.Time
	PID, Restarts   int
	Failed          string `json:",omitempty"`
	// StartFailed: Failed says why the job could not start; the next request reads it and forgets the job
	StartFailed bool `json:",omitempty"`
	// Dropped: no longer wanted, but not yet confirmed ended (its machine was unreachable)
	Dropped bool `json:",omitempty"`
	// TimedOut: killed at its limit; exit 124 is still to be written if the result file is missing
	TimedOut bool `json:",omitempty"`
	// Timeouts: the earlier runs of this job that ended at the limit and were queued again
	Timeouts int `json:",omitempty"`
	// InfraRetries: the earlier runs of this job that exited 75 (the gate could not test) and were queued again
	InfraRetries int `json:",omitempty"`
	// Preparing fences a checkout until the launch intent replaces it. StartLost fences that intent until the
	// receipt is durable. Older records can have StartLost with no Started or PID.
	Preparing bool `json:",omitempty"`
	StartLost bool `json:",omitempty"`
	// Main: the project whose main head this job tests (mainci.go); it has no run
	Main string `json:",omitempty"`
	// Reason: why the last scheduling look did not start this queued job; empty once it starts
	Reason string `json:",omitempty"`
	// Seen: what the last scheduling look found of a started job: "" (running), jobDone or jobUnknown. health reads it
	// instead of asking the job's machine.
	Seen string `json:",omitempty"`
	// Float: the job is not pinned to a machine (its run is not on a clone-mode machine). While it has not started, each
	// scheduling look places it: on a session machine that shares the checkout path, else here (placeCIJob).
	Float bool `json:",omitempty"`
	// Prefer: the run's own machine, tried first
	Prefer string `json:",omitempty"`
	// Avoid: shared machines that lost this job; it is not placed on them again
	Avoid []string `json:",omitempty"`
	// InfraFrom: the machine where gate_cmd first exited 75 at this head; this job is its one retry on another machine
	InfraFrom string `json:",omitempty"`
	// Review: the job is the project's review command of this head (review.go), not gate_cmd: it is never adopted as a
	// gate result and never queued again for a timeout
	Review bool `json:",omitempty"`
}

const (
	jobQueued  = "queued"
	jobRunning = "running"
	jobDone    = "done"
	jobGone    = "gone"
	jobFailed  = "failed"
	// jobUnknown: the job's state could not be read, so it holds its slot
	jobUnknown = "unknown (counted as running)"
)

// ciWrapper runs gate_cmd ($1) and then puts its exit code in $2. The lock on fd 3 is the wrapper's alone: gate_cmd and
// whatever it leaves behind do not hold it.
const ciWrapper = `echo $$ >"${2%/*}/pid"; bash -c "$1" 3>&-; rc=$?; echo "$rc" >"$2.tmp" && mv -f "$2.tmp" "$2"`

// detach starts argv in its own session with its output in logfile. The process holds an flock on lockfile for as long
// as it lives, which is how any later process tells that it still runs (a pid alone may be reused).
func detach(dir, logfile, lockfile string, env []string, argv ...string) (int, error) {
	lock, err := os.OpenFile(lockfile, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return 0, err
	}
	defer lock.Close()
	// a job just killed holds the lock until the kernel has ended it
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			break
		} else if time.Now().After(end) {
			return 0, fmt.Errorf("lock %s: %w", lockfile, err)
		}
	}
	out, err := os.OpenFile(logfile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	defer out.Close()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, env, out, out
	cmd.ExtraFiles = []*os.File{lock}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	go func() { _ = cmd.Wait() }() // reap it when this process outlives it
	return cmd.Process.Pid, nil
}

// lockHeld reports whether a live process holds the flock of file.
func lockHeld(file string) bool {
	f, err := os.OpenFile(file, os.O_RDWR, 0o600)
	if err != nil {
		return false
	}
	defer f.Close()
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil
}

func (j *ciJob) key() string {
	k := j.Task + "-" + fmt.Sprintf("%.12s", j.Head)
	if j.Review {
		k += "-review"
	}
	return k
}

func (r *Runner) ciJobDir() string { return filepath.Join(r.Env.StateDir(), "localci") }

func (r *Runner) saveCIJob(j *ciJob) error {
	_ = os.MkdirAll(r.ciJobDir(), 0o700)
	b, err := json.MarshalIndent(j, "", " ")
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(r.ciJobDir(), j.key()+".json"), string(b), 0o600)
}

func (r *Runner) ciJobs() []*ciJob {
	files, _ := filepath.Glob(filepath.Join(r.ciJobDir(), "*.json"))
	var out []*ciJob
	for _, f := range files {
		b, err := os.ReadFile(f)
		j := &ciJob{}
		if err == nil && json.Unmarshal(b, j) == nil && j.Task != "" {
			out = append(out, j)
		}
	}
	return out
}

func (r *Runner) jobPlace(j *ciJob, lost *bool) place {
	return place{r: r, machine: j.Machine, lost: lost}
}

// Neither absence of a PID nor an old result at a reusable path proves what happened to this launch.
func (j *ciJob) unresolvedStart() bool { return j.StartLost || j.Preparing }

func (j *ciJob) startHold() (state, action string) {
	if j.StartLost {
		return "launch unknown", "verify the original wrapper and result before retry"
	}
	return "preparing", "verify checkout completion before retry"
}

func (j *ciJob) startPending() error {
	state, action := j.startHold()
	return fmt.Errorf("%w %s: %s", errLocalCIRunning, state, action)
}

// ciJobState reads what the job's files and process say.
func (r *Runner) ciJobState(j *ciJob) (string, int, error) {
	switch {
	case j.unresolvedStart():
		return jobUnknown, 0, nil
	case j.Failed != "":
		return jobFailed, 0, nil
	case j.Started.IsZero():
		return jobQueued, 0, nil
	case j.Machine != "":
		return r.remoteJobState(j)
	}
	result := filepath.Join(j.Dir, "result")
	read := func() (int, bool) {
		b, err := os.ReadFile(result)
		if err != nil {
			return 0, false
		}
		rc, err := strconv.Atoi(strings.TrimSpace(string(b)))
		return rc, err == nil
	}
	if rc, ok := read(); ok {
		return jobDone, rc, nil
	}
	if lockHeld(filepath.Join(j.Dir, "lock")) {
		return jobRunning, 0, nil
	}
	if rc, ok := read(); ok { // it ended between the two looks
		return jobDone, rc, nil
	}
	return jobGone, 0, nil
}

func (r *Runner) remoteJobState(j *ciJob) (string, int, error) {
	rc := shlex.Quote(path.Join(j.RDir, "rc"))
	// the pid counts only while its command line still names this job's result file
	pid := strconv.Itoa(j.PID)
	if j.PID <= 1 { // started by a process that died before it recorded the pid
		pid = fmt.Sprintf(`"$(cat %s 2>/dev/null)"`, shlex.Quote(path.Join(j.RDir, "pid")))
	}
	script := fmt.Sprintf(`if [ -f %[1]s ]; then echo "done $(cat %[1]s)"; elif ps -ww -p %[2]s -o args= 2>/dev/null | grep -qF -- %[1]s; `+
		`then echo running; elif [ -f %[1]s ]; then echo "done $(cat %[1]s)"; else echo gone; fi`, rc, pid)
	out, err := r.rshOK(j.Machine, "", 30*time.Second, script)
	if err != nil {
		return "", 0, fmt.Errorf("%w: %w", errLocalCIMachine, err)
	}
	f := strings.Fields(out)
	switch {
	case len(f) == 2 && f[0] == jobDone:
		if n, err := strconv.Atoi(f[1]); err == nil {
			return jobDone, n, nil
		}
	case len(f) == 1 && (f[0] == jobRunning || f[0] == jobGone):
		return f[0], 0, nil
	}
	return "", 0, fmt.Errorf("%w: %s: unreadable job state %q", errLocalCIMachine, j.Machine, firstLine(out))
}

type ciStartOutcome int

const (
	ciPreparationFailed ciStartOutcome = iota
	ciLaunchUnknown
	ciStarted
)

// startCIJob checks out exactly the head in a fresh detached worktree and starts gate_cmd there (docs/local-gate.md):
// nothing uncommitted or untracked in the task clone can make it pass, and the clone itself is never touched.
func (r *Runner) startCIJob(j *ciJob) (ciStartOutcome, error) {
	p := r.jobPlace(j, nil)
	fail := func(err error) (ciStartOutcome, error) {
		j.Preparing, j.StartLost, j.Started = false, false, time.Time{}
		r.removeCICheckout(j)
		return ciPreparationFailed, fmt.Errorf("gate_cmd: %w", err)
	}
	if err := r.removeCICheckout(j); err != nil { // what an earlier attempt left
		return ciPreparationFailed, err
	}
	if j.Float && j.Machine != "" {
		_ = os.MkdirAll(filepath.Join(r.Env.StateDir(), "gate"), 0o700)
	}
	if j.Machine == "" {
		parent := filepath.Join(r.Env.StateDir(), "gate")
		_ = os.MkdirAll(parent, 0o700)
		dir, err := os.MkdirTemp(parent, j.Task+"-")
		if err != nil {
			return fail(err)
		}
		j.Checkout = dir
	}
	// A checkout timeout cannot have launched a wrapper, but the checkout may
	// still be writing. Preserve it until it can be safely reconciled.
	j.Preparing, j.Reason, j.Seen = true, "", ""
	if err := r.saveCIJob(j); err != nil {
		return fail(err)
	}
	checkoutFailure := func(rc int, err error) (ciStartOutcome, error) {
		if j.Machine != "" && (rc == sshFailed || rc == 124) {
			return ciPreparationFailed, fmt.Errorf("%w: %w", errLocalCIMachine, err)
		}
		if rc == 124 {
			return ciPreparationFailed, err // keep Preparing until the interrupted operation is reconciled
		}
		return fail(err) // a definitive error may use the existing bounded fallback
	}
	if rc, _, errs := p.git(j.Clone, "worktree", "add", "-q", "--detach", j.Checkout, j.Head); rc != 0 {
		return checkoutFailure(rc, fmt.Errorf("cannot check out head %.12s: exit %d: %s", j.Head, rc, firstLine(errs)))
	}
	if rc, at, _ := p.git(j.Checkout, "rev-parse", "HEAD"); rc != 0 || at != j.Head {
		return checkoutFailure(rc, fmt.Errorf("cannot verify checkout of %.12s: exit %d, got %.12s", j.Head, rc, at))
	}
	if err := os.MkdirAll(j.Dir, 0o700); err != nil {
		return fail(err)
	}
	result := filepath.Join(j.Dir, "result")
	_ = os.Remove(result)
	_ = os.Remove(filepath.Join(j.Dir, "pid"))
	// recorded as started before the launch: a daemon that dies in between must not start a second copy beside it
	j.Preparing, j.Started, j.PID, j.StartLost = false, time.Now(), 0, true
	if err := r.saveCIJob(j); err != nil {
		return fail(err)
	}
	switch {
	case j.Machine != "":
		rcFile := path.Join(j.RDir, "rc")
		script := fmt.Sprintf("mkdir -p %[1]s && rm -f %[2]s && cd %[3]s || exit 1\n", shlex.Quote(j.RDir), shlex.Quote(rcFile),
			shlex.Quote(j.Checkout)) + remoteCleanEnv + "export " + gateTimeoutValue(time.Duration(j.LimitS)*time.Second) + ";\nnohup $(command -v setsid) bash -c " +
			quoteAll([]string{ciWrapper, "hivemill-localci", j.Cmd, rcFile}) + " >" + shlex.Quote(path.Join(j.RDir, "log")) +
			" 2>&1 </dev/null &\necho $! >" + shlex.Quote(path.Join(j.RDir, "pid")) + "\necho $!"
		rc, out, errs := p.rsh("", 60*time.Second, script)
		pid, err := strconv.Atoi(strings.TrimSpace(out))
		if rc != 0 || err != nil || pid <= 1 {
			return ciLaunchUnknown, fmt.Errorf("%w: no launch receipt from %s: exit %d: %s", errLocalCIMachine, j.Machine, rc, firstLine(errs))
		}
		j.PID = pid
	case r.Tools.Detach == nil: // no background jobs (tests that replace the tools): the job runs here and now
		rc, _, _ := r.execProjectGate(j.Checkout, j.Cmd, time.Duration(j.LimitS)*time.Second, j.Dir)
		if err := writeFile(result, strconv.Itoa(rc), 0o600); err != nil {
			return ciLaunchUnknown, err
		}
	default:
		env, run := jobEnv(), (*Run)(nil)
		if j.Main == "" && j.Task != "" { // a run's job carries its marker; its session (its own group) is reaped when the run ends
			if stored, err := r.Store.Run(j.Task); err == nil && stored != nil && !reapable(stored) {
				run = stored // a job of a run that has ended, or has no row, is not marked: no reap would wait for it
				env = r.markEnv(run, env)
			}
		}
		pid, err := r.Tools.Detach(j.Checkout, filepath.Join(j.Dir, "gate-cmd.log"), filepath.Join(j.Dir, "lock"), gateTimeoutEnv(env, time.Duration(j.LimitS)*time.Second),
			"bash", "-c", ciWrapper, "hivemill-localci", j.Cmd, result)
		if err != nil {
			return fail(err) // detach returns an error only before cmd.Start succeeds
		}
		j.PID = pid
		if run != nil {
			_ = recordGroup(r.procFile(run.Task), pid, runMarker(run))
		}
	}
	j.StartLost = false
	if err := r.saveCIJob(j); err != nil {
		j.StartLost = true // the intent on disk still owns this slot
		return ciLaunchUnknown, err
	}
	return ciStarted, nil
}

// jobPID is the job's process: the recorded one, else (a daemon that died while it started the job) the one the wrapper
// wrote down.
func (r *Runner) jobPID(j *ciJob) int {
	if j.PID > 1 {
		return j.PID
	}
	file := filepath.Join(j.Dir, "pid")
	if j.Machine != "" {
		file = path.Join(j.RDir, "pid")
	}
	b, err := r.jobPlace(j, nil).read(file)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return n
}

// killCIOrphans ends what still runs in the group of a job whose wrapper died alone (gate_cmd would run on beside its
// replacement). Only while no process has the wrapper's pid: a reused pid is someone else's.
func (r *Runner) killCIOrphans(j *ciJob) error {
	pid := r.jobPID(j)
	if pid <= 1 {
		return nil
	}
	if j.Machine != "" {
		if _, err := r.rshOK(j.Machine, "", 30*time.Second,
			fmt.Sprintf("ps -p %[1]d >/dev/null 2>&1 || kill -KILL -%[1]d 2>/dev/null || true", pid)); err != nil {
			return fmt.Errorf("%w: %w", errLocalCIMachine, err)
		}
		return nil
	}
	// the wrapper's lock is free before its pid is: it has yet to exit and be reaped, so wait for that while the group
	// lasts. A process that is exiting or a zombie has no command line; one that names no result file is someone else's.
	cmdline, result := fmt.Sprintf("/proc/%d/cmdline", pid), filepath.Join(j.Dir, "result")
	for end := time.Now().Add(5 * time.Second); syscall.Kill(-pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
		b, _ := os.ReadFile(cmdline)
		if err != nil || time.Now().After(end) || (len(b) > 0 && !strings.Contains(string(b), result)) {
			break
		}
	}
	return nil
}

// jobEnv is cleanEnv without the caller's factory and guard variables (session identity, push task): a queued job is
// started by whichever process looks next, another task's gate included.
func jobEnv() []string {
	return slices.DeleteFunc(cleanEnv(), func(kv string) bool { // a run's marker is set by markEnv only, never inherited
		return strings.HasPrefix(kv, "FACTORY_") || strings.HasPrefix(kv, "WORKER_GUARD_") ||
			strings.HasPrefix(kv, runMarkerVar+"=") || strings.HasPrefix(kv, runGroupsVar+"=")
	})
}

// killCIJob ends a job that still runs. An error means it may still run: its machine could not be reached.
func (r *Runner) killCIJob(j *ciJob) error {
	st, _, err := r.ciJobState(j)
	if st == jobUnknown {
		return j.startPending()
	}
	if err == nil && st == jobGone {
		return r.killCIOrphans(j)
	}
	pid := r.jobPID(j)
	if err != nil || st != jobRunning || pid <= 1 {
		return err
	}
	if j.Machine != "" {
		if _, err := r.rshOK(j.Machine, "", 30*time.Second,
			fmt.Sprintf("kill -KILL -%[1]d 2>/dev/null || kill -KILL %[1]d 2>/dev/null || true", pid)); err != nil {
			return fmt.Errorf("%w: %w", errLocalCIMachine, err)
		}
		return nil
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	return nil
}

// orphanKill is the script that ends the process the pid file on the machine names, while it is still this job's.
func orphanKill(j *ciJob) string {
	return fmt.Sprintf(`p=$(cat %s 2>/dev/null) && ps -ww -p "$p" -o args= 2>/dev/null | grep -qF -- %s && { kill -KILL -"$p" || kill -KILL "$p"; }`,
		shlex.Quote(path.Join(j.RDir, "pid")), shlex.Quote(path.Join(j.RDir, "rc")))
}

func (r *Runner) removeCICheckout(j *ciJob) error {
	if j.unresolvedStart() {
		return j.startPending()
	}
	if j.Checkout == "" {
		return nil
	}
	p := r.jobPlace(j, nil)
	if j.Machine != "" {
		// a start whose answer was lost may have left a process that no record knows: end it before its files go
		_, _, _ = p.rsh("", 60*time.Second, orphanKill(j))
	}
	p.git(j.Clone, "worktree", "remove", "--force", j.Checkout)
	if j.Machine == "" {
		_ = os.RemoveAll(j.Checkout)
	} else {
		if _, err := r.rshOK(j.Machine, "", 60*time.Second, "rm -rf "+shlex.Quote(j.Checkout)+" "+shlex.Quote(j.RDir)); err != nil {
			return fmt.Errorf("%w: %w", errLocalCIMachine, err)
		}
	}
	p.git(j.Clone, "worktree", "prune") // and what an interrupted call left behind
	return nil
}

// dropCIJob ends a job and forgets it. A job that cannot be confirmed ended keeps its record, marked, so it still counts
// against the cap and a later look ends it.
func (r *Runner) dropCIJob(j *ciJob) bool {
	if err := r.killCIJob(j); err != nil {
		if !j.Dropped {
			j.Dropped = true
			_ = r.saveCIJob(j)
		}
		return false
	}
	r.removeCICheckout(j)
	r.forgetCIJob(j)
	return true
}

// writeScrubbedLog keeps gate_cmd's output at file without the key. A log that cannot be rewritten does not stay: lost
// says what became of it, and is "" when the scrubbed log is there.
func writeScrubbedLog(file string, b []byte) (lost string) {
	if os.WriteFile(file, []byte(ScrubSecrets(string(b))), 0o600) == nil {
		return ""
	}
	return removeUnscrubbed(file)
}

func removeUnscrubbed(file string) (lost string) {
	if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "gate log could not be removed: scrub failed"
	}
	return "gate log removed: scrub failed"
}

func (r *Runner) forgetCIJob(j *ciJob) {
	r.scrubJobLog(j)
	_ = os.Remove(filepath.Join(r.ciJobDir(), j.key()+".json"))
}

// scrubJobLog removes the key from the job's own copy of the log, once nothing writes it any more.
func (r *Runner) scrubJobLog(j *ciJob) {
	own, lost := filepath.Join(j.Dir, "gate-cmd.log"), ""
	if b, err := os.ReadFile(own); err == nil {
		lost = writeScrubbedLog(own, b)
	} else if !errors.Is(err, fs.ErrNotExist) {
		lost = removeUnscrubbed(own)
	}
	if lost != "" {
		r.printf("%s: %s\n", j.Task, lost)
	}
}

// scheduleCIJobs moves every job on: a job past its time limit ends with exit 124, one that is gone without a result is
// queued again once, and queued jobs start while their machine has fewer than local_ci_jobs running. It returns why a
// job could not be looked at or started; a failed start stays on its record until a request reads it. A machine found
// unreachable is not asked again in this look. The caller holds the lock.
func (r *Runner) scheduleCIJobs() map[string]error {
	errs := map[string]error{}
	running := map[string][]string{} // machine -> the tasks that hold its slots
	down := map[string]error{}
	var queued []*ciJob
	mainBusy := map[string]bool{} // at most one main job per project runs
	holds := func(j *ciJob, seen string) {
		name := j.Task
		if seen == jobUnknown {
			name += " " + jobUnknown
		}
		running[j.Machine] = append(running[j.Machine], name)
		mainBusy[j.Main] = true
		if r.noteCIJob(j, j.Reason, seen) && j.unresolvedStart() {
			state, action := j.startHold()
			_ = r.Log.Emit("ci_gate.start_held", nil, Event{Data: map[string]any{
				"task": j.Task, "head": j.Head, "machine": ciMachineLabel(j.Machine),
				"review": j.Review, "state": state, "action": action,
			}})
		}
	}
	unknown := func(j *ciJob, err error) {
		holds(j, jobUnknown) // unknown counts as running
		errs[j.key()] = err
		if j.Machine != "" {
			down[j.Machine] = err
		}
	}
	ended := func(j *ciJob, rc int) { // gate_cmd ended: a first timeout waits again, anything else holds no slot
		if !r.requeueTimedOut(j, rc) {
			r.noteCIJob(j, j.Reason, jobDone)
		} else if j.Started.IsZero() {
			queued = append(queued, j)
		}
	}
	for _, j := range r.ciJobs() {
		if j.unresolvedStart() { // even a legacy zero-time job holds its slot and cannot enter jobGone recovery
			holds(j, jobUnknown)
			continue
		}
		if err := down[j.Machine]; err != nil {
			if j.Started.IsZero() && !j.Dropped {
				queued = append(queued, j)
			} else {
				unknown(j, err)
			}
			continue
		}
		if j.Dropped {
			if !r.dropCIJob(j) {
				unknown(j, fmt.Errorf("%w: %s: a dropped job is not confirmed ended", errLocalCIMachine, j.Machine))
			}
			continue
		}
		st, rc, err := r.ciJobState(j)
		if err != nil {
			unknown(j, err)
			continue
		}
		switch st {
		case jobFailed:
			r.noteCIJob(j, j.Reason, jobFailed)
		case jobDone: // a timeout whose 124 was written by a look that could not read the answer
			ended(j, rc)
		case jobRunning:
			limit := time.Duration(j.LimitS) * time.Second
			if time.Since(j.Started) < limit {
				holds(j, "")
				continue
			}
			// Persist the timeout before killing: a lost reply must not reset its retry budget.
			j.TimedOut = true
			if err := r.saveCIJob(j); err != nil {
				unknown(j, err)
				continue
			}
			if err := r.killCIJob(j); err != nil {
				unknown(j, err)
				continue
			}
			if err := r.timeOutCIJob(j, limit); err != nil {
				unknown(j, err)
			} else if st, rc, err := r.ciJobState(j); err != nil {
				r.noteCIJob(j, j.Reason, jobDone) // its 124 is written: it ended, and the next look reads it
			} else if st == jobDone {
				ended(j, rc)
			}
		case jobGone:
			if j.TimedOut { // a lost kill reply may have left children behind
				if err := r.killCIOrphans(j); err != nil {
					unknown(j, err)
					continue
				}
				if err := r.timeOutCIJob(j, time.Duration(j.LimitS)*time.Second); err != nil {
					unknown(j, err)
				} else if st, rc, err := r.ciJobState(j); err != nil {
					r.noteCIJob(j, j.Reason, jobDone)
				} else if st == jobDone {
					ended(j, rc)
				}
				continue
			}
			if err := r.killCIOrphans(j); err != nil {
				unknown(j, err)
				continue
			}
			lostShared := j.Float && j.Machine != "" && len(j.Avoid) < 3 // a shared machine lost it: another place may not
			if j.Restarts > 0 && !lostShared {
				j.Failed = "the local gate job ended twice without a result"
			} else {
				if lostShared {
					r.removeCICheckout(j)
					j.Avoid = append(j.Avoid, j.Machine)
					j.setPlace("")
				} else {
					j.Restarts = 1
				}
				j.Started, j.PID = time.Time{}, 0
				if j.Main == "" { // a main job stays behind the judged runs until it ages
					j.Rank = -1
				}
				queued = append(queued, j)
				r.printf("%s: the local gate job is gone without a result; starting it again\n", j.Task)
			}
			r.scrubJobLog(j) // a failed or requeued job may keep its record, and this log, for a long time
			_ = r.saveCIJob(j)
		case jobQueued:
			queued = append(queued, j)
		}
	}
	r.sortQueuedCIJobs(queued)
	usable := r.sharedProbe()
	for _, j := range queued {
		if j.unresolvedStart() {
			continue
		}
		if j.Float && j.Started.IsZero() && !j.StartFailed && j.Failed == "" {
			r.placeCIJob(j, running, down, usable)
		}
		if err := down[j.Machine]; err != nil {
			errs[j.key()] = err
			if !j.StartFailed { // its own reason stays until a request reads it
				r.noteCIJob(j, "machine down: "+err.Error(), "")
			}
			continue
		}
		limit := r.localCIJobs(j.Machine)
		if n := len(running[j.Machine]); n >= limit {
			r.noteCIJob(j, fmt.Sprintf("slots full on %s: %d/%d running (%s)", machineName(j.Machine), n, limit,
				strings.Join(running[j.Machine], ", ")), "")
			continue
		}
		if j.Main != "" && mainBusy[j.Main] {
			r.noteCIJob(j, "main job busy for "+j.Main, "")
			continue
		}
		outcome, err := r.startCIJob(j)
		if outcome == ciLaunchUnknown || j.Preparing {
			if errors.Is(err, errLocalCIMachine) {
				down[j.Machine] = err // no further requests to this machine in this pass
			}
			j.Reason = ciReason(err.Error())
			holds(j, jobUnknown)
			continue
		}
		if outcome == ciPreparationFailed {
			j.Started, j.PID = time.Time{}, 0
			errs[j.key()] = err
			if errors.Is(err, errLocalCIMachine) {
				down[j.Machine] = err // unreachable before checkout
				j.Reason = ciReason("machine down: " + err.Error())
			} else if j.Float && j.Machine != "" && len(j.Avoid) < 3 {
				// the shared machine could not start it (not a lost connection): try another place
				j.Avoid = append(j.Avoid, j.Machine)
				j.setPlace("")
				j.Reason = ciReason("start failed on a shared machine, queued again: " + err.Error())
				delete(errs, j.key())
			} else {
				j.Failed, j.StartFailed = err.Error(), true
				j.Reason = ciReason("start failed: " + err.Error())
				r.scrubJobLog(j)
			}
			_ = r.saveCIJob(j)
			continue
		}
		if st, _, err := r.ciJobState(j); err != nil {
			holds(j, jobUnknown)
		} else if st == jobRunning {
			holds(j, "")
		} else if st == jobDone {
			r.noteCIJob(j, "", jobDone)
		}
	}
	return errs
}

// noteCIJob reports whether a changed scheduling observation was saved.
func (r *Runner) noteCIJob(j *ciJob, reason, seen string) bool {
	reason = ciReason(reason)
	if j.Reason == reason && j.Seen == seen {
		return false
	}
	j.Reason, j.Seen = reason, seen
	if err := r.saveCIJob(j); err != nil {
		r.printf("%s: %v\n", j.Task, err)
		return false
	}
	return true
}

func ciReason(s string) string { return strings.Join(strings.Fields(ScrubSecrets(s)), " ") }

func machineName(machine string) string { return or(machine, "this machine") }

// CIQueue is one line for each local CI job that is queued or running, as of the last scheduling look. It reads only the
// records, so it answers at once when a machine is down. It never probes a job's lock: that could mislead the scheduler.
func (r *Runner) CIQueue(now time.Time) []string {
	var out []string
	for _, j := range r.ciJobs() {
		state, since, reason := jobRunning, j.Started, ""
		switch {
		case j.unresolvedStart():
			state, reason = j.startHold()
			reason = ": " + reason
			if since.IsZero() {
				since = j.Queued
			}
			if j.Reason != "" {
				reason += " (" + ciReason(j.Reason) + ")"
			}
		case j.Dropped || j.Seen == jobUnknown:
			state = jobUnknown
			if since.IsZero() {
				since = j.Queued
			}
		case j.Failed != "" && !j.StartFailed:
			continue
		case j.StartFailed || j.Started.IsZero():
			why := j.Reason
			if why == "" && j.StartFailed && j.Failed != "" {
				why = ciReason("start failed: " + j.Failed)
			}
			state, since, reason = jobQueued, j.Queued, ": "+or(why, "not looked at yet")
		case j.Seen == jobDone:
			continue
		}
		out = append(out, fmt.Sprintf("local CI: %s on %s %s %s%s", j.Task, machineName(j.Machine), state,
			now.Sub(since).Round(time.Second), reason))
	}
	return out
}

// localCIFallbackJobs is the slot count of a machine that auto could not read.
const localCIFallbackJobs = 1

// localCISizeTTL is how long one reading of a machine's cpus and free memory stays in use.
const localCISizeTTL = time.Minute

type machineSize struct {
	at        time.Time
	cpus, kib int
	failed    bool
}

var (
	machineSizeMu    sync.Mutex
	machineSizeCache = map[string]machineSize{}
	// readMachineSize reads the cpu count and the available memory (KiB) of a machine ("" = this one). Tests replace it.
	readMachineSize = func(r *Runner, machine string) (int, int, error) {
		const script = `if [ "$(uname)" = Darwin ]; then c=$(sysctl -n hw.ncpu) || exit 1; ps=$(sysctl -n hw.pagesize) || exit 1; ` +
			`p=$(vm_stat | awk '/^Pages (free|inactive|speculative):/{gsub(/\./,"",$NF); s+=$NF} END{print s+0}'); echo "$c $((p*ps/1024))"; ` +
			`else echo "$(getconf _NPROCESSORS_ONLN) $(awk '/^MemAvailable:/{print $2}' /proc/meminfo)"; fi`
		var out string
		if machine == "" {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "sh", "-c", script)
			cmd.WaitDelay = time.Second
			b, err := cmd.Output()
			if err != nil {
				return 0, 0, err
			}
			out = string(b)
		} else {
			var err error
			if out, err = r.rshOK(machine, "", 5*time.Second, script); err != nil {
				return 0, 0, err
			}
		}
		f := strings.Fields(out)
		if len(f) != 2 {
			return 0, 0, fmt.Errorf("unreadable machine size %q", firstLine(out))
		}
		cpus, err1 := strconv.Atoi(f[0])
		kib, err2 := strconv.Atoi(f[1])
		if err1 != nil || err2 != nil || cpus < 1 || kib < 0 {
			return 0, 0, fmt.Errorf("unreadable machine size %q", firstLine(out))
		}
		return cpus, kib, nil
	}
)

// autoJobSlots is clamp(min(cpus/perCPU, free GB/perGB), 1, max).
func autoJobSlots(cpus, freeKiB, perCPU, perGB, maxJobs int) int {
	n := cpus / max(1, perCPU)
	if g := freeKiB / (1 << 20) / max(1, perGB); g < n {
		n = g
	}
	return min(max(n, 1), max(1, maxJobs))
}

// localCIJobs is how many gate jobs may run at once on a machine: local_ci_jobs as a number, or with "auto" a size from
// the machine's cpus and free memory, read at most once per minute (one slot when it cannot be read).
func (r *Runner) localCIJobs(machine string) int {
	v := strings.TrimSpace(r.Store.Cfg("local_ci_jobs"))
	if !strings.EqualFold(v, "auto") {
		return max(1, cfgInt(r.Store, "local_ci_jobs"))
	}
	perCPU, perGB, maxJobs := cfgInt(r.Store, "local_ci_job_cpus"), cfgInt(r.Store, "local_ci_job_mem_gb"), cfgInt(r.Store, "local_ci_jobs_max")
	// the reading is cached, not the slot count, so a changed config applies at once; a failed read is tried again after 15 seconds
	key := r.Env.Home + "\x00" + machine
	machineSizeMu.Lock()
	c, ok := machineSizeCache[key]
	machineSizeMu.Unlock()
	if ttl := localCISizeTTL; !ok || time.Since(c.at) >= map[bool]time.Duration{false: ttl, true: 15 * time.Second}[c.failed] {
		cpus, kib, err := readMachineSize(r, machine)
		c = machineSize{at: time.Now(), cpus: cpus, kib: kib, failed: err != nil}
		if err != nil {
			r.printf("local CI slots on %q: %v; using %d\n", machine, err, localCIFallbackJobs)
		}
		machineSizeMu.Lock()
		machineSizeCache[key] = c
		machineSizeMu.Unlock()
	}
	if c.failed {
		return localCIFallbackJobs
	}
	return autoJobSlots(c.cpus, c.kib, perCPU, perGB, maxJobs)
}

// ciAgedAfter is the age of a job's Order past which it goes ahead of the younger ones, so they cannot starve it.
const ciAgedAfter = 20 * time.Minute

// sortQueuedCIJobs orders queued jobs: the active refresh-slot owner, merging runs, then aged jobs (Order, the time its gate passed or it was judged,
// else queued, more than ciAgedAfter ago), oldest first, whatever their rank and dependents; then by rank (judged before gated), then the job that unblocks more
// todo tasks (directly or through a chain), then by the time its gate passed. The dependents come from one read of the
// todo tasks per pass; nothing else is asked.
func (r *Runner) sortQueuedCIJobs(queued []*ciJob) {
	if len(queued) < 2 {
		return
	}
	merging := map[*ciJob]bool{}
	refreshing := map[*ciJob]bool{}
	for _, j := range queued {
		if run, err := r.Store.Run(j.Task); j.Main == "" && err == nil && run != nil {
			merging[j] = run.State == Merging
			if h := r.refreshSlotOwner(run.Repo); h != nil && h.Task == run.Task {
				refreshing[j] = true
			}
		}
	}
	unblocks := r.todoDependents()
	cutoff := time.Now().Add(-ciAgedAfter) // one reading, so a job cannot age in the middle of the sort
	slices.SortStableFunc(queued, func(a, b *ciJob) int {
		if refreshing[a] != refreshing[b] {
			if refreshing[a] {
				return -1
			}
			return 1
		}
		if merging[a] != merging[b] {
			if merging[a] {
				return -1
			}
			return 1
		}
		if aged := a.Order.Before(cutoff); aged != b.Order.Before(cutoff) {
			if aged {
				return -1
			}
			return 1
		} else if aged {
			return a.Order.Compare(b.Order)
		}
		if a.Rank != b.Rank {
			return a.Rank - b.Rank
		}
		if da, db := unblocks(a.Task), unblocks(b.Task); da != db {
			return db - da
		}
		return a.Order.Compare(b.Order)
	})
}

// todoDependents returns a counter of the todo tasks that depend on a task, directly or through a chain of todo tasks.
func (r *Runner) todoDependents() func(task string) int {
	src, ok := r.Store.(interface {
		Tasks(goal, status string) ([]Task, error)
	})
	if !ok {
		return func(string) int { return 0 }
	}
	todo, err := src.Tasks("", "todo")
	if err != nil {
		return func(string) int { return 0 }
	}
	waiting := map[string][]string{} // task -> todo tasks that list it in depends_on
	for _, t := range todo {
		var deps []string
		_ = json.Unmarshal([]byte(t.DependsOn), &deps)
		for _, d := range deps {
			waiting[d] = append(waiting[d], t.ID)
		}
	}
	counts := map[string]int{}
	return func(task string) int {
		if n, ok := counts[task]; ok {
			return n
		}
		seen := map[string]bool{}
		for stack := []string{task}; len(stack) > 0; {
			id := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			for _, w := range waiting[id] {
				if !seen[w] && w != task {
					seen[w] = true
					stack = append(stack, w)
				}
			}
		}
		counts[task] = len(seen)
		return counts[task]
	}
}

// timeOutCIJob records exit 124 for a job that was killed at its limit, unless it finished before the kill.
func (r *Runner) timeOutCIJob(j *ciJob, limit time.Duration) error {
	note := fmt.Sprintf("\ntimed out after %s\n", limit)
	if j.Machine != "" {
		if _, err := r.rshOK(j.Machine, "", 30*time.Second, fmt.Sprintf("[ -f %[3]s ] || { printf %%s %[1]s >>%[2]s; echo 124 >%[3]s; }",
			shlex.Quote(note), shlex.Quote(path.Join(j.RDir, "log")), shlex.Quote(path.Join(j.RDir, "rc")))); err != nil {
			return fmt.Errorf("%w: %w", errLocalCIMachine, err)
		}
		return nil
	}
	if _, err := os.Stat(filepath.Join(j.Dir, "result")); err == nil {
		return nil
	}
	if f, err := os.OpenFile(filepath.Join(j.Dir, "gate-cmd.log"), os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_, _ = f.WriteString(note)
		_ = f.Close()
	}
	return writeFile(filepath.Join(j.Dir, "result"), "124", 0o600)
}

// ciRequeued is why a job that ended at its limit runs again.
const ciRequeued = "gate timed out, re-queued"

// ciInfraRequeued is why a job whose gate exited 75 runs again.
const ciInfraRequeued = "gate could not test (exit 75), re-queued"

// secondTimeout: the job ended at its limit again, so its 124 is final and the owner decides.
func (j *ciJob) secondTimeout(rc int) bool { return j.TimedOut && rc == 124 && j.Timeouts > 0 }

// requeueTimedOut queues a job again after its first end at the limit: a timeout (mostly a wait for a gate slot, or a
// slow machine) says nothing about the head, so it is not a result. An exit code of gate_cmd's own stays one.
func (r *Runner) requeueTimedOut(j *ciJob, rc int) bool {
	// exit 75 (a package timeout under load, a failed fetch) says as little about the head: one more run first. On
	// 2026-12-08 single exit-75 results held T-2385 and T-2387 for the owner for 23 h and froze main for 25 h.
	if j.Review {
		return false // the review stage counts its own tries
	}
	infra := rc == 75 && j.InfraRetries == 0
	if !infra && (!j.TimedOut || rc != 124 || j.Timeouts > 0) {
		return false
	}
	was := *j
	why := ciRequeued
	if infra {
		j.InfraRetries, why = 1, ciInfraRequeued
	} else {
		j.Timeouts, j.TimedOut = 1, false
	}
	j.Started, j.PID = time.Time{}, 0
	j.Reason, j.Seen = why, "" // until a look says why it still waits
	r.scrubJobLog(j)           // the job may wait a long time with this log
	if err := r.saveCIJob(j); err != nil {
		r.printf("%s: %v\n", j.Task, err)
		*j = was
		return true // still not a result: the job stays the timeout it is on disk, and a later look queues it again
	}
	r.printf("%s: %s (head %.12s)\n", j.Task, why, j.Head)
	_ = r.Log.Emit("ci_gate.requeued", nil, Event{Data: map[string]any{"task": j.Task, "head": j.Head, "why": why}})
	return true
}

// staleCIJob reports whether settings invalidate this job. An expired or timed-out
// job must settle first, otherwise changing settings can erase its timeout history.
func (r *Runner) staleCIJob(j *ciJob, cmd string, limit time.Duration) bool {
	if j.Cmd == cmd && j.LimitS == int(limit/time.Second) {
		return false
	}
	past := !j.Started.IsZero() && time.Since(j.Started) >= time.Duration(j.LimitS)*time.Second
	if !j.TimedOut && !past {
		return true
	}
	st, rc, err := r.ciJobState(j)
	if err != nil {
		return false
	}
	if j.TimedOut {
		return st == jobDone && rc != 124
	}
	return st != jobRunning
}

// requestCIJob is one look at the (run, head) job, made and queued when there is none. With a result it records it on
// the run and returns gate_cmd's note. Without one it returns errLocalCIRunning ("local CI running since <t>"). Any
// other error means gate_cmd gave no result. retry replaces a job that had failed for good.
func (r *Runner) requestCIJob(run *Run, head, cmd string, limit time.Duration, logdir string, retry bool) (string, error) {
	l := r.lock("localci", true)
	if l == nil {
		return "", errors.New("gate_cmd: cannot lock the local CI jobs")
	}
	defer l.Close()
	// A stale caller must not recreate a job after another pass adopted its final timeout.
	stored, err := r.Store.Run(run.Task)
	if err != nil {
		return "", err
	}
	if stored != nil && stored.LocalCI.blocked(head) {
		run.LocalCI = stored.LocalCI
	}
	if run.LocalCI.blocked(head) {
		return "local CI blocked; owner recovery required", nil
	}
	want := &ciJob{Task: run.Task, Head: head}
	var job *ciJob
	timeouts, restarts := 0, 0
	for _, j := range r.ciJobs() {
		switch {
		case j.Task != run.Task || j.Review: // a review job is the review stage's (review.go)
		case j.unresolvedStart():
			return "", j.startPending()
		case j.key() != want.key() || j.Head != head || (retry && j.Failed != ""):
			r.dropCIJob(j) // an older head's job has no use any more
		case r.staleCIJob(j, cmd, limit):
			timeouts, restarts = max(timeouts, j.Timeouts), max(restarts, j.Restarts)
			// the project's gate_cmd or limit changed: the old one's result says nothing about the new one
			if !r.dropCIJob(j) {
				return "", fmt.Errorf("%w: %s: a dropped job is not confirmed ended", errLocalCIMachine, j.Machine)
			}
		case j.Dropped:
			if !r.dropCIJob(j) {
				return "", fmt.Errorf("%w: %s: a dropped job is not confirmed ended", errLocalCIMachine, j.Machine)
			}
		default:
			job = j
		}
	}
	if job == nil {
		job = r.newCIJob(run, head, cmd, limit, logdir)
		job.Timeouts, job.Restarts = timeouts, restarts
		r.jobPlace(job, nil).git(job.Clone, "fetch", "-q", "origin", run.Branch)
		if err := r.saveCIJob(job); err != nil {
			return "", fmt.Errorf("gate_cmd: %w", err)
		}
	}
	errs := r.scheduleCIJobs()
	if err := errs[job.key()]; err != nil {
		if !errors.Is(err, errLocalCIMachine) {
			r.forgetCIJob(job) // its owner has read why
			return "", fmt.Errorf("%w start failed: %w", errLocalCIRunning, err)
		}
		return "", err
	}
	for _, j := range r.ciJobs() {
		if j.key() != job.key() {
			continue
		}
		st, rc, err := r.ciJobState(j)
		if err != nil {
			return "", err
		}
		if st == jobDone && r.requeueTimedOut(j, rc) {
			st = jobQueued // the next look starts it
		}
		switch st {
		case jobUnknown:
			return "", j.startPending()
		case jobDone:
			return r.adoptCIJob(run, j, rc, logdir)
		case jobFailed:
			if j.StartFailed {
				r.forgetCIJob(j)
				return "", fmt.Errorf("%w start failed: %s", errLocalCIRunning, j.Failed)
			}
			return "", errors.New(j.Failed)
		}
		again := ""
		if j.Timeouts > 0 {
			again = " (" + ciRequeued + ")"
		}
		if st == jobQueued {
			return "", fmt.Errorf("%w queued since %s%s", errLocalCIRunning, j.Queued.Format(time.RFC3339), again)
		}
		return "", fmt.Errorf("%w running since %s%s", errLocalCIRunning, j.Started.Format(time.RFC3339), again)
	}
	return "", errors.New("gate_cmd: the job record is gone")
}

func (r *Runner) newCIJob(run *Run, head, cmd string, limit time.Duration, logdir string) *ciJob {
	now := time.Now()
	j := &ciJob{Task: run.Task, Head: head, Clone: run.Worktree, Cmd: cmd, LimitS: int(limit / time.Second), Queued: now,
		Rank: 1, Order: now}
	if run.cloned() {
		j.Machine, j.RemoteHome = run.Machine, run.RemoteHome
		j.Checkout = path.Join(remoteBase(j.RemoteHome), "gate", j.key())
		j.RDir = j.Checkout + ".job"
	} else {
		j.Float, j.Prefer = true, run.Machine
	}
	j.Dir = filepath.Join(logdir, "localci-"+fmt.Sprintf("%.12s", head))
	since := ""
	switch run.State {
	case Judged, Merging:
		j.Rank = 0
		if n := len(run.Verdicts); n > 0 {
			since = run.Verdicts[n-1].TS
		}
	case Gated:
		since = run.Gated
	}
	if t, err := time.Parse(time.RFC3339, since); err == nil {
		j.Order = t
	}
	return j
}

// adoptCIJob records a finished job's result on the run and removes the job. The log stays in the round's log dir.
func (r *Runner) adoptCIJob(run *Run, j *ciJob, rc int, logdir string) (string, error) {
	var b []byte
	var err error
	if j.Machine == "" {
		b, err = os.ReadFile(filepath.Join(j.Dir, "gate-cmd.log"))
	} else if b, err = r.jobPlace(j, nil).read(path.Join(j.RDir, "log")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%w: %w", errLocalCIMachine, err)
	}
	if err != nil {
		r.printf("%s: gate_cmd log: %v\n", j.Task, err)
	}
	// the checkout's name differs between jobs: an unchanged failure must read the same, or it looks new each time
	text := strings.ReplaceAll(string(b), j.Checkout, "<checkout>")
	_ = os.MkdirAll(logdir, 0o700)
	log := filepath.Join(logdir, "gate-cmd.log")
	lost := writeScrubbedLog(log, b)
	if j.RemoteHome != "" { // the other machine's home names its user: it must not reach the PR comment
		text = strings.ReplaceAll(text, j.RemoteHome, "~")
	}
	// the whole log is checked: the tail alone may have lost the line that marks it as private
	private := true
	if args, why := r.guardArgs(); why == "" {
		// before the key scrub: a log that held a key is still withheld, not posted redacted
		refused, _ := r.guardText(args, r.replaceHomes(text))
		private = refused != 0
	}
	infra := ""
	if rc == 75 {
		if infra = r.retryGateInfra(run, j); infra == "" {
			return "", fmt.Errorf("%w queued since %s (%s on %s, retried on %s)", errLocalCIRunning, j.Queued.Format(time.RFC3339),
				gateInfraFailure, j.InfraFrom, ciMachineLabel(j.Machine))
		}
	}
	run.LocalCI = &LocalCI{Head: j.Head, Cmd: j.Cmd, LimitS: int64(j.LimitS), RC: rc, Tail: r.commentTail(text), Private: private, TimedOut: j.secondTimeout(rc)}
	switch rc {
	case 75:
		run.LocalCI.Blocked = infra
	case 76:
		run.LocalCI.Blocked = baselineFails
		if !private { // a withheld log names no test either: the hold reason reaches alerts and the board
			run.LocalCI.Blocked = baselineBlocked(ScrubSecrets(r.replaceHomes(text)))
		}
	}
	if run.LocalCI.blocked(j.Head) {
		stored, err := r.Store.Run(run.Task)
		if err != nil {
			return "", err
		}
		if stored == nil {
			return "", fmt.Errorf("missing run %s", run.Task)
		}
		stored.LocalCI = run.LocalCI
		if err := r.Store.PutRun(stored); err != nil {
			return "", err
		}
	}
	r.dropCIJob(j)
	// scrubbed before gateNote cuts the last lines: half a key block would not be recognised
	note := gateNote(j.Cmd, rc, time.Duration(j.LimitS)*time.Second, log, ScrubSecrets(text))
	if lost != "" {
		r.printf("%s: %s\n", j.Task, lost)
		if named := strings.Replace(note, "log "+log, lost, 1); named != note {
			note = named
		} else { // an ok note names no log
			note += " (" + lost + ")"
		}
	}
	return strings.ReplaceAll(ScrubSecrets(note), j.Checkout, "<checkout>"), nil
}

// gateInfraFailure begins LocalCI.Blocked for gate_cmd's exit 75: the gate's own infrastructure failed, not the head.
const gateInfraFailure = "gate infrastructure failure"

func ciMachineLabel(machine string) string { return or(machine, localMachine) }

// retryGateInfra handles gate_cmd's exit 75. The first one at a head re-queues the same job once on another machine
// that holds the run's code and returns "". Otherwise it returns the hold reason, naming each attempt. The only other
// machine is this one, for a job that ran on a clone-mode machine (from the run's mirror): a shared-home run's code is
// in one place, so its job has nowhere else to go.
func (r *Runner) retryGateInfra(run *Run, j *ciJob) string {
	from := ciMachineLabel(j.Machine)
	if j.InfraFrom != "" {
		return fmt.Sprintf("%s (exit 75 on %s, then on %s)", gateInfraFailure, j.InfraFrom, from)
	}
	none := fmt.Sprintf("%s (exit 75 on %s; no other machine can run the gate)", gateInfraFailure, from)
	if j.Machine == "" || j.Main != "" || !run.cloned() {
		return none
	}
	if st, err := os.Stat(run.Mirror); err != nil || !st.IsDir() {
		return none
	}
	was := *j
	r.removeCICheckout(j) // the failed attempt's files on its machine
	j.Machine, j.RemoteHome, j.Clone, j.Checkout, j.RDir = "", "", run.Mirror, "", ""
	j.Started, j.PID, j.StartLost, j.Reason, j.Seen, j.InfraFrom = time.Time{}, 0, false, "", "", from
	r.scrubJobLog(j)
	r.jobPlace(j, nil).git(j.Clone, "fetch", "-q", "origin", run.Branch)
	if err := r.saveCIJob(j); err != nil {
		r.printf("%s: %v\n", j.Task, err)
		*j = was
		return none
	}
	to := ciMachineLabel(j.Machine)
	r.printf("%s: %s on %s at head %.12s; retrying once on %s\n", j.Task, gateInfraFailure, from, j.Head, to)
	_ = r.Log.Emit("ci_gate.infra_retry", nil, Event{Data: map[string]any{"task": j.Task, "head": j.Head, "from": from, "to": to}})
	return ""
}

const ciWaiter = "localci-wait-"

// ciMachineGrace is how long a waiting gate bears an unreachable machine before it gives up.
var ciMachineGrace = 3 * time.Minute

func (r *Runner) ciWaited(task string) bool {
	l := r.lock(ciWaiter+task, false)
	if l == nil {
		return true
	}
	l.Close()
	return false
}

// waitLocalCI is the gate's gate_cmd step: the same background job, waited for here (the session's Stop hook must give
// its answer; the daemon passes on meanwhile). A job that outlives this process is picked up by the next one.
func (r *Runner) waitLocalCI(run *Run, head, cmd string, limit time.Duration, logdir string) (bool, string, error) {
	// tells the sweep that this job has a waiter, whatever its run's state (`hivemill gate T-x`, an eval)
	if w := r.lock(ciWaiter+run.Task, true); w != nil {
		defer w.Close()
	}
	var lost time.Time // since when the machine has not answered
	for retry := true; ; retry = false {
		note, err := r.requestCIJob(run, head, cmd, limit, logdir, retry)
		switch {
		case err == nil:
			return run.LocalCI.RC == 0, note, nil
		case errors.Is(err, errLocalCIRunning):
			lost = time.Time{}
		case !errors.Is(err, errLocalCIMachine):
			return false, "", err
		case lost.IsZero():
			lost = time.Now()
		case time.Since(lost) >= ciMachineGrace:
			return false, "", err
		}
		time.Sleep(r.Poll)
	}
}

// sweepLocalCI is each pass's look at the jobs, so a new daemon adopts what finished while none ran: jobs of ended runs
// are dropped, queued and lost jobs are started, and results are recorded on their runs.
func (r *Runner) sweepLocalCI() {
	defer r.sweepMainCI() // after the lock below is released; main jobs have no run
	if len(r.ciJobs()) == 0 {
		return
	}
	l := r.lock("localci", true)
	if l == nil {
		return
	}
	for _, j := range r.ciJobs() {
		if run, err := r.Store.Run(j.Task); j.Main == "" && err == nil && (run == nil || !Active(run.State)) && !r.ciWaited(j.Task) {
			r.dropCIJob(j)
		}
	}
	for _, err := range r.scheduleCIJobs() {
		r.printf("local CI: %v\n", err)
	}
	jobs := r.ciJobs()
	l.Close() // a task lock is never taken while holding this one: its holder may be waiting for it
	for _, j := range jobs {
		if j.Main == "" && !j.Review {
			r.adoptFinished(j)
		}
	}
}

func (r *Runner) adoptFinished(j *ciJob) {
	task := r.lock(j.Task, false)
	if task == nil {
		return // its gate is waiting for this job
	}
	defer task.Close()
	if j.Dropped || r.ciWaited(j.Task) {
		return
	}
	l := r.lock("localci", true)
	if l == nil {
		return
	}
	defer l.Close()
	run, err := r.Store.Run(j.Task)
	if err != nil || run == nil {
		return
	}
	// the record as it is now: another process may have started or dropped the job since the caller read it
	jobs := r.ciJobs()
	i := slices.IndexFunc(jobs, func(x *ciJob) bool { return x.key() == j.key() })
	if i < 0 || jobs[i].Dropped {
		return
	}
	j = jobs[i]
	if run.State == Working && !j.TimedOut {
		return // its own gate reads the job, or replaces it
	}
	cmd, limit, err := r.readPRGate(run.Project)
	if err != nil {
		return // unread: nothing to compare the job with
	}
	if r.staleCIJob(j, cmd, limit) {
		// Keep consumed retry counters until requestCIJob can transfer them.
		// An ordinary result with no retries can be discarded immediately.
		if j.Timeouts == 0 && j.Restarts == 0 {
			r.dropCIJob(j)
		}
		return
	}
	st, rc, err := r.ciJobState(j)
	if err != nil || st != jobDone || r.requeueTimedOut(j, rc) {
		return
	}
	// a working session's gate has yet to read it (its hook may have ended first): adopting it here would make that
	// gate start gate_cmd over, for good when gate_cmd outlasts the hook. A second timeout is adopted: the gate does not
	// run that head again, and the owner is asked
	if run.State == Working && !j.secondTimeout(rc) {
		return
	}
	if _, err := r.adoptCIJob(run, j, rc, filepath.Dir(j.Dir)); err != nil {
		if !errors.Is(err, errLocalCIRunning) { // an infrastructure retry is queued, not a failure
			r.printf("%s: %v\n", j.Task, err)
		}
		return
	}
	r.noteLocalCI(run)
	if err := r.Store.PutRun(run); err != nil {
		r.printf("%s: %v\n", j.Task, err)
	}
}

func (r *Runner) noteLocalCI(run *Run) {
	_ = r.Log.Emit("ci_gate.gate_cmd", run, Event{Data: map[string]any{"head": run.LocalCI.Head, "exit": run.LocalCI.RC}})
}

// setPlace puts the job on a session machine that shares this machine's files ("" = this machine). The checkout is at
// the same path on both, so the job's files are too.
func (j *ciJob) setPlace(machine string, stateDir ...string) {
	j.Machine, j.RemoteHome, j.Checkout, j.RDir = machine, "", "", ""
	if machine != "" && len(stateDir) > 0 {
		j.Checkout = filepath.Join(stateDir[0], "gate", j.key())
		j.RDir = j.Checkout + ".job"
	}
}

// sharedProbe answers, once per scheduling look for each machine and clone, whether a session machine can run a job
// of that clone: it answers ssh and has the head in the clone at the same path.
func (r *Runner) sharedProbe() func(machine, clone, head string) bool {
	seen := map[string]bool{}
	return func(machine, clone, head string) bool {
		k := machine + "\x00" + clone + "\x00" + head
		if ok, done := seen[k]; done {
			return ok
		}
		_, err := r.rshOK(machine, "", 10*time.Second, "git -C "+shlex.Quote(clone)+" cat-file -e "+shlex.Quote(head+"^{commit}"))
		seen[k] = err == nil
		return err == nil
	}
}

// sharedMachines are the session machines that share the coordinator's files, those tried for gate jobs.
func (r *Runner) sharedMachines() []string {
	var out []string
	for _, m := range r.otherMachines() {
		if !r.cloneMode(m) && !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out
}

// placeCIJob chooses the machine of a job that has not started: the run's own machine if it shares the checkout and has
// a free slot, else the shared session machine with the most free slots, else this machine; when every slot is full
// it stays with a shared machine (the first look with a free slot moves it). Slots are counted per machine.
func (r *Runner) placeCIJob(j *ciJob, running map[string][]string, down map[string]error, usable func(string, string, string) bool) {
	shared := r.sharedMachines()
	if len(shared) == 0 {
		if j.Machine != "" {
			j.setPlace("")
			_ = r.saveCIJob(j)
		}
		return
	}
	free := func(m string) int { return r.localCIJobs(m) - len(running[m]) }
	var cands []string
	for _, m := range shared {
		if down[m] == nil && !slices.Contains(j.Avoid, m) && usable(m, j.Clone, j.Head) {
			cands = append(cands, m)
		}
	}
	pick, best, own := "", 0, false
	for _, m := range cands {
		if f := free(m); f > 0 && !own && (m == j.Prefer || f > best) {
			pick, best, own = m, f, m == j.Prefer
		}
	}
	if pick == "" && free("") <= 0 && len(cands) > 0 {
		pick = cands[0] // everything is full: queue behind a shared machine
		for _, m := range cands {
			if free(m) > free(pick) {
				pick = m
			}
		}
	}
	if pick == j.Machine && (pick == "" || j.Checkout != "") {
		return
	}
	r.removeCICheckout(j) // what an earlier place left
	j.setPlace(pick, r.Env.StateDir())
	_ = r.saveCIJob(j)
}

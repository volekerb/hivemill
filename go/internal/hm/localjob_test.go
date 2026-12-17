package hm

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// jobFake is a localCIFake with real background jobs. Its gate_cmd notes its task in dir/started, then waits for the
// file dir/go-<task> and exits with the number in it.
func jobFake(t *testing.T) (*localCIFake, string) {
	t.Helper()
	dir := t.TempDir()
	cmd := fmt.Sprintf(`d=%s; n=$(basename "$PWD"); n=${n%%-*}; echo $n >>$d/started; echo zz-gate-output-line; i=0; `+
		`while [ ! -f $d/go-$n ] && [ $i -lt 1200 ]; do sleep 0.05; i=$((i+1)); done; exit $(cat $d/go-$n)`, dir)
	f := newLocalCIFake(t, "none", cmd)
	f.r.Tools.Detach = detach
	if err := f.s.PutRun(f.run); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, j := range f.r.ciJobs() {
			f.r.dropCIJob(j)
		}
	})
	return f, dir
}

func release(t *testing.T, dir, task string, rc int) {
	t.Helper()
	if err := writeFile(filepath.Join(dir, "go-"+task), fmt.Sprint(rc), 0o600); err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

func started(dir string) string {
	b, _ := os.ReadFile(filepath.Join(dir, "started"))
	return strings.Join(strings.Fields(string(b)), " ")
}

func theJob(t *testing.T, r *Runner, task string) *ciJob {
	t.Helper()
	for _, j := range r.ciJobs() {
		if j.Task == task {
			return j
		}
	}
	t.Fatal("no job for " + task)
	return nil
}

func ended(r *Runner, j *ciJob) func() bool {
	return func() bool { st, _, _ := r.ciJobState(j); return st == jobDone }
}

// restarted is a new runner on the same home, as a new daemon is.
func restarted(r *Runner) *Runner {
	return &Runner{Env: r.Env, Store: r.Store, Tools: r.Tools, Log: r.Log, Out: r.Out, Poll: r.Poll, SSH: r.SSH}
}

func TestLocalCIRunsInBackground(t *testing.T) {
	f, dir := jobFake(t)
	f.r.gated(f.run) // returns although gate_cmd waits
	if !strings.HasPrefix(f.run.MergeHold, "local CI running since ") || f.run.LocalCI != nil || f.run.JudgeHead != "" {
		t.Fatalf("hold %q, local ci %+v", f.run.MergeHold, f.run.LocalCI)
	}
	j := theJob(t, f.r, "T-0001")
	if pg, err := syscall.Getpgid(j.PID); err != nil || pg != j.PID {
		t.Fatalf("the job must lead its own process group: %d (%v)", pg, err)
	}
	waitFor(t, "gate_cmd", func() bool { return started(dir) == "T-0001" })
	f.run.CI = nil // the next poll
	f.r.gated(f.run)
	if started(dir) != "T-0001" || len(f.r.ciJobs()) != 1 {
		t.Fatalf("one job per run and head: started %q", started(dir))
	}
	release(t, dir, "T-0001", 0)
	waitFor(t, "the result", ended(f.r, j))
	f.run.CI = nil
	f.r.gated(f.run)
	if f.run.LocalCI == nil || f.run.LocalCI.RC != 0 || f.run.JudgeHead != headA || len(f.r.ciJobs()) != 0 {
		t.Fatalf("local ci %+v, judge head %q, hold %q", f.run.LocalCI, f.run.JudgeHead, f.run.MergeHold)
	}
	if !strings.Contains(f.run.LocalCI.Tail, "zz-gate-output-line") {
		t.Errorf("tail %q", f.run.LocalCI.Tail)
	}
	if b, err := os.ReadFile(filepath.Join(f.r.logDir(f.run), "gate-cmd.log")); err != nil || !strings.Contains(string(b), "zz-gate") {
		t.Errorf("log %q %v", b, err)
	}

	// the gate's own step waits for the same kind of job
	_ = os.Remove(filepath.Join(dir, "go-T-0001"))
	go func() {
		time.Sleep(200 * time.Millisecond)
		_ = writeFile(filepath.Join(dir, "go-T-0001"), "3", 0o600)
	}()
	cmd, limit := f.r.projectGate("www")
	ok, note, err := f.r.waitLocalCI(f.run, headC, cmd, limit, f.r.logDir(f.run))
	if err != nil || ok || !strings.Contains(note, "exited 3") {
		t.Fatalf("ok %v note %q err %v", ok, note, err)
	}
}

func TestLocalCISurvivesDaemonRestart(t *testing.T) {
	f, dir := jobFake(t)
	f.r.gated(f.run)
	j := theJob(t, f.r, "T-0001")
	waitFor(t, "gate_cmd", func() bool { return started(dir) == "T-0001" })

	r2 := restarted(f.r)
	r2.sweepLocalCI()
	if st, _, err := r2.ciJobState(j); err != nil || st != jobRunning || started(dir) != "T-0001" {
		t.Fatalf("the job must run on: %s %v, started %q", st, err, started(dir))
	}

	// gone without a result: started again, once
	kill := func() {
		j = theJob(t, r2, "T-0001")
		if err := syscall.Kill(-j.PID, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the kill", func() bool { st, _, _ := r2.ciJobState(j); return st == jobGone })
	}
	kill()
	r2.sweepLocalCI()
	waitFor(t, "the second start", func() bool { return started(dir) == "T-0001 T-0001" })
	kill()
	r2.sweepLocalCI()
	err := r2.localCI(f.run, headA)
	if err == nil || !strings.Contains(err.Error(), "twice without a result") || f.run.LocalCI != nil {
		t.Fatalf("a second loss must not start a third job or record a result: %v %+v", err, f.run.LocalCI)
	}
	if started(dir) != "T-0001 T-0001" {
		t.Fatalf("started %q", started(dir))
	}
}

// With the default config one job runs per machine: a second one queues, and starts after the first ends.
func TestLocalCIJobsDefaultOne(t *testing.T) {
	f, dir := jobFake(t)
	second := *f.run
	second.Task, second.State = "T-0002", Gated
	if err := f.s.PutRun(&second); err != nil {
		t.Fatal(err)
	}
	if err := f.r.localCI(f.run, headA); err == nil || !strings.HasPrefix(err.Error(), "local CI running since ") {
		t.Fatalf("first: %v", err)
	}
	if err := f.r.localCI(&second, headA); err == nil || !strings.HasPrefix(err.Error(), "local CI queued since ") {
		t.Fatalf("second: %v", err)
	}
	waitFor(t, "the first job", func() bool { return started(dir) == "T-0001" })
	f.r.sweepLocalCI()
	if j := theJob(t, f.r, "T-0002"); !j.Started.IsZero() {
		t.Fatalf("the second job must wait: %+v", j)
	}
	j := theJob(t, f.r, "T-0001")
	release(t, dir, "T-0001", 0)
	waitFor(t, "the first result", ended(f.r, j))
	f.r.sweepLocalCI()
	waitFor(t, "the second job", func() bool { return started(dir) == "T-0001 T-0002" })
}

func TestLocalCIJobCap(t *testing.T)     { testLocalCIJobCap(t, false) }
func TestLocalCIJobAutoCap(t *testing.T) { testLocalCIJobCap(t, true) }
func testLocalCIJobCap(t *testing.T, auto bool) {
	f, dir := jobFake(t)
	if err := f.s.SetCfg("local_ci_jobs", "2"); err != nil {
		t.Fatal(err)
	}
	if auto {
		old := readMachineSize
		t.Cleanup(func() { readMachineSize = old; machineSizeCache = map[string]machineSize{} })
		machineSizeCache = map[string]machineSize{}
		readMachineSize = func(*Runner, string) (int, int, error) { return 8, 8 << 20, nil }
		if err := f.s.SetCfg("local_ci_jobs", "auto"); err != nil {
			t.Fatal(err)
		}
	}
	base := time.Now().Add(-10 * time.Minute) // recent: no job here has aged
	at := func(n int) string { return base.Add(time.Duration(n) * time.Minute).Format(time.RFC3339) }
	add := func(task, state, gated, judged string) *Run {
		run := *f.run
		run.Task, run.State, run.Gated = task, state, gated
		if judged != "" {
			run.Verdicts = []Verdict{{TS: judged}}
		}
		if err := f.s.PutRun(&run); err != nil {
			t.Fatal(err)
		}
		return &run
	}
	runs := []*Run{f.run, add("T-0002", Gated, at(1), ""), add("T-0003", Gated, at(2), ""), add("T-0004", Gated, at(3), ""),
		add("T-0005", Merging, at(9), at(10))}
	for i, run := range runs {
		want := "local CI running since "
		if i >= 2 {
			want = "local CI queued since "
		}
		if err := f.r.localCI(run, headA); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Fatalf("%s: %v, want %q", run.Task, err, want)
		}
	}
	waitFor(t, "two jobs", func() bool { return len(strings.Fields(started(dir))) == 2 })
	running := func() (out []string) {
		for _, j := range f.r.ciJobs() {
			if st, _, _ := f.r.ciJobState(j); st == jobRunning {
				out = append(out, j.Task)
			}
		}
		return out
	}
	// judged runs go first, then the order the gates passed
	for _, step := range []struct{ done, want string }{{"T-0001", "T-0002 T-0005"}, {"T-0002", "T-0003 T-0005"},
		{"T-0005", "T-0003 T-0004"}} {
		j := theJob(t, f.r, step.done)
		release(t, dir, step.done, 0)
		waitFor(t, step.done, ended(f.r, j))
		f.r.sweepLocalCI()
		if got := strings.Join(running(), " "); got != step.want {
			t.Fatalf("after %s: running %q, want %q", step.done, got, step.want)
		}
	}
	if err := f.s.SetCfg("local_ci_jobs", "3"); err != nil {
		t.Fatal(err)
	}
	if err := f.r.localCI(add("T-0006", Gated, at(4), ""), headA); err == nil || !strings.HasPrefix(err.Error(), "local CI running") {
		t.Fatalf("a higher cap: %v", err)
	}
}

// queueRun puts a second run beside the fake's own and asks for its job.
func queueRun(t *testing.T, f *localCIFake, task string) {
	t.Helper()
	run := *f.run
	run.Task, run.State = task, Gated
	if err := f.s.PutRun(&run); err != nil {
		t.Fatal(err)
	}
	if err := f.r.localCI(&run, headA); !errors.Is(err, errLocalCIRunning) {
		t.Fatalf("%s: %v", task, err)
	}
}

func TestQueuedCIJobReasonSlotsFull(t *testing.T) {
	f, _ := jobFake(t)
	if err := f.s.SetCfg("local_ci_jobs", "2"); err != nil {
		t.Fatal(err)
	}
	for _, task := range []string{"T-0001", "T-0002", "T-0003"} {
		queueRun(t, f, task)
	}
	want := "slots full on this machine: 2/2 running (T-0001, T-0002)"
	if j := theJob(t, f.r, "T-0003"); !j.Started.IsZero() || j.Reason != want {
		t.Fatalf("started %v, reason %q, want %q", j.Started, j.Reason, want)
	}
	lines := f.r.CIQueue(time.Now())
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "local CI: T-0001 on this machine running ") ||
		!strings.HasPrefix(lines[2], "local CI: T-0003 on this machine queued ") || !strings.HasSuffix(lines[2], ": "+want) {
		t.Errorf("lines %q", lines)
	}
}

func TestQueuedCIJobReasonMachineDown(t *testing.T) {
	r, _ := testRunner(t, "")
	m := newFakeRemote(t, r)
	repo := filepath.Join(m.home, "clone")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "init", "-q")
	mustGit(t, repo, "commit", "-q", "--allow-empty", "-m", "zz")
	head := mustGit(t, repo, "rev-parse", "HEAD")
	run := &Run{Task: "T-0001", State: Gated, Round: 1, Machine: "w1", Mirror: t.TempDir(), RemoteHome: m.home, Worktree: repo}
	request := func(run *Run) error {
		_, err := r.requestCIJob(run, head, "sleep 60", time.Minute, r.logDir(run), false)
		return err
	}
	up := r.SSH
	down := func(string, string, time.Duration, string) (int, string, string) { return sshFailed, "", "no route" }
	t.Cleanup(func() {
		r.SSH = up
		for _, j := range r.ciJobs() {
			r.dropCIJob(j)
		}
	})
	r.SSH = down
	if err := request(run); !errors.Is(err, errLocalCIMachine) {
		t.Fatal(err)
	}
	if j := theJob(t, r, "T-0001"); !strings.HasPrefix(j.Reason, "machine down: ") || !strings.Contains(j.Reason, "no route") {
		t.Fatalf("reason %q", j.Reason)
	}

	// a running job that cannot be read holds its slot and is named as unknown
	r.SSH = up
	if err := request(run); !errors.Is(err, errLocalCIRunning) {
		t.Fatal(err)
	}
	second := *run
	second.Task = "T-0002"
	r.SSH = down
	if err := request(&second); !errors.Is(err, errLocalCIMachine) {
		t.Fatal(err)
	}
	if j := theJob(t, r, "T-0002"); !strings.HasPrefix(j.Reason, "machine down: ") {
		t.Fatalf("reason %q", j.Reason)
	}
	lines := strings.Join(r.CIQueue(time.Now()), "\n")
	if !strings.Contains(lines, "T-0001 on w1 unknown (counted as running) ") || !strings.Contains(lines, "T-0002 on w1 queued ") {
		t.Errorf("lines %q", lines)
	}
}

func TestQueuedCIJobReasonClearedOnStart(t *testing.T) {
	f, dir := jobFake(t)
	queueRun(t, f, "T-0001")
	queueRun(t, f, "T-0002")
	if j := theJob(t, f.r, "T-0002"); j.Reason != "slots full on this machine: 1/1 running (T-0001)" {
		t.Fatalf("reason %q", j.Reason)
	}
	j := theJob(t, f.r, "T-0001")
	release(t, dir, "T-0001", 0)
	waitFor(t, "the first result", ended(f.r, j))
	f.r.sweepLocalCI()
	if j := theJob(t, f.r, "T-0002"); j.Started.IsZero() || j.Reason != "" {
		t.Fatalf("started %v, reason %q", j.Started, j.Reason)
	}
}

func TestLocalCIResultAdoptedOnStart(t *testing.T) {
	f, dir := jobFake(t)
	f.r.gated(f.run)
	j := theJob(t, f.r, "T-0001")
	release(t, dir, "T-0001", 7)
	waitFor(t, "the result", ended(f.r, j))

	r2 := restarted(f.r)
	r2.sweepLocalCI()
	run, err := f.s.Run("T-0001")
	if err != nil || run.LocalCI == nil || run.LocalCI.Head != headA || run.LocalCI.RC != 7 {
		t.Fatalf("run %+v %v", run.LocalCI, err)
	}
	if len(r2.ciJobs()) != 0 || started(dir) != "T-0001" {
		t.Errorf("jobs %v, started %q", r2.ciJobs(), started(dir))
	}

	// a job of an ended run is stopped and forgotten
	_ = os.Remove(filepath.Join(dir, "go-T-0001"))
	run.LocalCI = nil
	if err := r2.localCI(run, headA); err == nil {
		t.Fatal("want a running job")
	}
	j = theJob(t, r2, "T-0001")
	run.State = Failed
	if err := f.s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	r2.sweepLocalCI()
	waitFor(t, "the job to be stopped", func() bool { return !lockHeld(filepath.Join(j.Dir, "lock")) })
	if len(r2.ciJobs()) != 0 {
		t.Errorf("jobs %v", r2.ciJobs())
	}
}

// A result of a gate_cmd the project no longer has is not recorded.
func TestLocalCIOldCommandResultDropped(t *testing.T) {
	f, dir := jobFake(t)
	f.r.gated(f.run)
	j := theJob(t, f.r, "T-0001")
	release(t, dir, "T-0001", 0)
	waitFor(t, "the result", ended(f.r, j))
	if _, err := f.s.db.Exec(`UPDATE projects SET gate_cmd=''`); err != nil { // removed, which counts as changed
		t.Fatal(err)
	}
	f.r.sweepLocalCI()
	if run, err := f.s.Run("T-0001"); err != nil || run.LocalCI != nil || len(f.r.ciJobs()) != 0 {
		t.Fatalf("run %+v %v, jobs %v", run.LocalCI, err, f.r.ciJobs())
	}
}

// A run placed on another machine runs its job there (T-2017): started, polled and read over ssh.
func TestLocalCIJobOnRunMachine(t *testing.T) {
	r, _ := testRunner(t, "")
	m := newFakeRemote(t, r)
	repo := filepath.Join(m.home, "clone")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "init", "-q")
	mustGit(t, repo, "commit", "-q", "--allow-empty", "-m", "zz")
	head := mustGit(t, repo, "rev-parse", "HEAD")
	run := &Run{Task: "T-0001", State: Gated, Round: 1, Machine: "w1", Mirror: t.TempDir(), RemoteHome: m.home, Worktree: repo}
	logdir := r.logDir(run)
	request := func() (string, error) {
		return r.requestCIJob(run, head, "echo zz-remote $HOME/zz; exit 5", time.Minute, logdir, false)
	}
	var note string
	waitFor(t, "the remote job", func() bool {
		var err error
		note, err = request()
		if err != nil && !strings.HasPrefix(err.Error(), "local CI running") {
			t.Fatal(err)
		}
		return err == nil
	})
	if run.LocalCI.RC != 5 || !strings.Contains(note, "exited 5") || !strings.Contains(run.LocalCI.Tail, "zz-remote") {
		t.Fatalf("local ci %+v note %q", run.LocalCI, note)
	}
	// the other machine's home names its user: neither the PR comment nor the note carries it
	if strings.Contains(run.LocalCI.Tail+note, m.home) || !strings.Contains(run.LocalCI.Tail, "zz-remote ~/zz") {
		t.Errorf("tail %q", run.LocalCI.Tail)
	}
	if left, _ := filepath.Glob(filepath.Join(remoteBase(m.home), "gate", "*")); len(left) != 0 {
		t.Errorf("left on the machine: %v", left)
	}

	// a job dropped while its machine is unreachable keeps its record until it is confirmed ended
	if _, err := r.requestCIJob(run, head, "sleep 60", time.Minute, logdir, false); !errors.Is(err, errLocalCIRunning) {
		t.Fatal(err)
	}
	j := theJob(t, r, "T-0001")
	up := r.SSH
	r.SSH = func(string, string, time.Duration, string) (int, string, string) { return sshFailed, "", "no route" }
	if r.dropCIJob(j) || !theJob(t, r, "T-0001").Dropped {
		t.Fatal("an unconfirmed job must stay on record")
	}
	r.SSH = up
	r.sweepLocalCI()
	waitFor(t, "the dropped job to end", func() bool { return syscall.Kill(j.PID, 0) != nil || zombie(j.PID) })
	if len(r.ciJobs()) != 0 {
		t.Errorf("jobs %v", r.ciJobs())
	}

	// a start whose answer was lost leaves a process: the next start ends it first
	if _, err := r.requestCIJob(run, head, "sleep 60", time.Minute, logdir, false); !errors.Is(err, errLocalCIRunning) {
		t.Fatal(err)
	}
	j = theJob(t, r, "T-0001")
	orphan := j.PID
	r.removeCICheckout(j)
	waitFor(t, "the orphan to end", func() bool { return syscall.Kill(orphan, 0) != nil || zombie(orphan) })
	r.forgetCIJob(j)

	// the pid on record may be missing (its starter died): the machine's pid file names the job
	if _, err := r.requestCIJob(run, head, "sleep 60", time.Minute, logdir, false); !errors.Is(err, errLocalCIRunning) {
		t.Fatal(err)
	}
	j = theJob(t, r, "T-0001")
	pid := j.PID
	j.PID = 0
	if st, _, err := r.ciJobState(j); err != nil || st != jobRunning || r.jobPID(j) != pid {
		t.Fatalf("%s %v, pid %d want %d", st, err, r.jobPID(j), pid)
	}
	// A legacy record can have neither start time nor PID. Regaining connectivity
	// alone cannot establish that its old wrapper has stopped.
	j.Started, j.StartLost = time.Time{}, true
	r.SSH = func(string, string, time.Duration, string) (int, string, string) { return sshFailed, "", "no route" }
	if r.dropCIJob(j) {
		t.Fatal("dropped without the machine")
	}
	r.SSH = up
	if r.dropCIJob(j) || len(r.ciJobs()) != 1 {
		t.Fatal("dropped without a reconciled launch")
	}
	// The fixture has the original launcher receipt for teardown.
	j.Started, j.StartLost, j.PID = time.Now(), false, pid
	if !r.dropCIJob(j) {
		t.Fatal("cannot clean up the confirmed wrapper")
	}
	waitFor(t, "the lost start to end", func() bool { return syscall.Kill(pid, 0) != nil || zombie(pid) })

	// a start that times out on the machine is no verdict on the head
	r.SSH = func(machine, stdin string, d time.Duration, script string) (int, string, string) {
		if strings.Contains(script, "hivemill-localci") {
			return 124, "", "timed out"
		}
		return up(machine, stdin, d, script)
	}
	if _, err := request(); !errors.Is(err, errLocalCIRunning) || !theJob(t, r, "T-0001").StartLost {
		t.Fatalf("%v", err)
	}
	r.SSH = up
	if r.dropCIJob(theJob(t, r, "T-0001")) {
		t.Fatal("a missing PID cannot rule out a late launch")
	}
}

func zombie(pid int) bool {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	return strings.Contains(string(b), ") Z ")
}

// A result no gate has read stays for a working session's gate; one that finished at its time limit keeps its exit code.
func TestLocalCILeftForWorkingSession(t *testing.T) {
	f, dir := jobFake(t)
	f.run.State = Working
	if err := f.s.PutRun(f.run); err != nil {
		t.Fatal(err)
	}
	if err := f.r.localCI(f.run, headA); !errors.Is(err, errLocalCIRunning) {
		t.Fatal(err)
	}
	j := theJob(t, f.r, "T-0001")
	release(t, dir, "T-0001", 3)
	waitFor(t, "the result", ended(f.r, j))
	f.r.sweepLocalCI()
	f.r.timeOutCIJob(j, time.Second)
	if run, err := f.s.Run("T-0001"); err != nil || run.LocalCI != nil {
		t.Fatalf("adopted behind the session: %+v %v", run.LocalCI, err)
	}
	if st, rc, err := f.r.ciJobState(j); err != nil || st != jobDone || rc != 3 {
		t.Fatalf("%s %d %v", st, rc, err)
	}
}

// Why a job could not start reaches the next request of its run, even when another look tried the start.
func TestLocalCIStartFailureKept(t *testing.T) {
	f, _ := jobFake(t)
	f.r.Tools.Detach = func(string, string, string, []string, ...string) (int, error) { return 0, errors.New("zz-no-start") }
	if err := f.r.saveCIJob(f.r.newCIJob(f.run, headA, "true", time.Minute, f.r.logDir(f.run))); err != nil {
		t.Fatal(err)
	}
	f.r.sweepLocalCI()
	f.r.sweepLocalCI()
	if err := f.r.localCI(f.run, headA); err == nil || !strings.Contains(err.Error(), "zz-no-start") || len(f.r.ciJobs()) != 0 {
		t.Fatalf("%v, jobs %v", err, f.r.ciJobs())
	}
}

// A merging run whose local CI has no result alerts the owner once.
func TestLocalCIMergeWaitAlerts(t *testing.T) {
	f, _ := jobFake(t)
	now := time.Now()
	f.r.localCIWaits(f.run, headA, now)
	if f.run.CI == nil || f.run.CI.Alerted {
		t.Fatalf("%+v", f.run.CI)
	}
	f.r.localCIWaits(f.run, headA, now.Add(24*time.Hour))
	if !f.run.CI.Alerted {
		t.Fatalf("%+v", f.run.CI)
	}
}

// A daemon that died while it started a job (no pid recorded) neither starts a second copy nor loses the first; a wrapper
// that dies alone takes what it ran with it; a changed gate_cmd gets its own job.
func TestLocalCIJobLeftovers(t *testing.T) {
	f, dir := jobFake(t)
	if err := f.r.localCI(f.run, headA); !errors.Is(err, errLocalCIRunning) {
		t.Fatal(err)
	}
	j := theJob(t, f.r, "T-0001")
	waitFor(t, "gate_cmd", func() bool { return started(dir) == "T-0001" })
	pid := j.PID
	j.PID = 0
	if err := f.r.saveCIJob(j); err != nil {
		t.Fatal(err)
	}
	f.r.sweepLocalCI()
	if got := f.r.jobPID(theJob(t, f.r, "T-0001")); got != pid || started(dir) != "T-0001" {
		t.Fatalf("pid %d, want %d; started %q", got, pid, started(dir))
	}

	group := func() bool { return syscall.Kill(-pid, 0) == nil }
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil { // the wrapper alone
		t.Fatal(err)
	}
	waitFor(t, "the wrapper to end", func() bool { st, _, _ := f.r.ciJobState(j); return st == jobGone })
	if !group() {
		t.Fatal("gate_cmd should still run")
	}
	f.r.sweepLocalCI()
	waitFor(t, "the old group to end", func() bool { return !group() })
	waitFor(t, "the second start", func() bool { return started(dir) == "T-0001 T-0001" })

	old := theJob(t, f.r, "T-0001").PID
	if _, err := f.r.requestCIJob(f.run, headA, "exit 0", time.Minute, f.r.logDir(f.run), false); err != nil &&
		!errors.Is(err, errLocalCIRunning) {
		t.Fatal(err)
	}
	waitFor(t, "the old job to end", func() bool { return syscall.Kill(old, 0) != nil || zombie(old) })
	for _, j := range f.r.ciJobs() {
		if j.Cmd != "exit 0" {
			t.Errorf("job of the old command: %+v", j)
		}
	}
}

// The wrapper's lock is free before its pid is: a wrapper not yet reaped must not save what it left running.
func TestLocalCIJobOrphansOfUnreapedWrapper(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("zombie reads /proc")
	}
	cmd := exec.Command("bash", "-c", "sleep 60 >/dev/null 2>&1 &")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
	waitFor(t, "the wrapper to exit", func() bool { return zombie(pid) })
	reaped := make(chan error, 1)
	go func() {
		time.Sleep(200 * time.Millisecond)
		reaped <- cmd.Wait()
	}()
	if err := (&Runner{}).killCIOrphans(&ciJob{PID: pid}); err != nil {
		t.Fatal(err)
	}
	if err := <-reaped; err != nil {
		t.Fatal(err)
	}
	waitFor(t, "its orphans to end", func() bool { return syscall.Kill(-pid, 0) != nil })
}

// A live process that has the pid by now is someone else's: its group is left alone, without a wait.
func TestLocalCIJobOrphansOfReusedPID(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	cmd := exec.Command("sleep", "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	pid, from := cmd.Process.Pid, time.Now()
	if err := (&Runner{}).killCIOrphans(&ciJob{PID: pid, Dir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if time.Since(from) > 4*time.Second || zombie(pid) {
		t.Fatalf("waited %s; killed %v", time.Since(from), zombie(pid))
	}
}

// timeOut makes the running job of T-0001 look older than its limit and runs the pass's look at the jobs.
func timeOut(t *testing.T, r *Runner) {
	t.Helper()
	j := theJob(t, r, "T-0001")
	j.Started = time.Now().Add(-2 * time.Hour)
	if err := r.saveCIJob(j); err != nil {
		t.Fatal(err)
	}
	r.sweepLocalCI()
}

func TestLocalCITimeoutRequeuesNotRed(t *testing.T) {
	f, dir := jobFake(t)
	f.r.gated(f.run)
	waitFor(t, "gate_cmd", func() bool { return started(dir) == "T-0001" })
	timeOut(t, f.r)
	waitFor(t, "the second start", func() bool { return started(dir) == "T-0001 T-0001" })
	f.run.CI = nil // the next poll
	f.r.gated(f.run)
	if f.run.LocalCI != nil || f.run.State != Gated || f.run.CIRounds != 0 || len(f.comments) != 0 {
		t.Fatalf("a first timeout is not red CI: %s %+v rounds %d comments %q", f.run.State, f.run.LocalCI, f.run.CIRounds, f.comments)
	}
	if !strings.HasSuffix(f.run.MergeHold, "(gate timed out, re-queued)") {
		t.Fatalf("hold %q", f.run.MergeHold)
	}
	j := theJob(t, f.r, "T-0001")
	release(t, dir, "T-0001", 0)
	waitFor(t, "the result", ended(f.r, j))
	f.run.CI = nil
	f.r.gated(f.run)
	if f.run.LocalCI == nil || f.run.LocalCI.RC != 0 || f.run.LocalCI.TimedOut || f.run.JudgeHead != headA {
		t.Fatalf("local ci %+v, hold %q", f.run.LocalCI, f.run.MergeHold)
	}
}

func TestLocalCISecondTimeoutAsksOwner(t *testing.T) {
	// a Working run too: its gate left the job behind, and the owner is asked all the same
	for _, state := range []string{Gated, Working} {
		t.Run(state, func(t *testing.T) {
			f, dir := jobFake(t)
			f.run.State = state
			if err := f.s.PutRun(f.run); err != nil {
				t.Fatal(err)
			}
			if err := f.r.localCI(f.run, headA); !errors.Is(err, errLocalCIRunning) {
				t.Fatal(err)
			}
			waitFor(t, "gate_cmd", func() bool { return started(dir) == "T-0001" })
			timeOut(t, f.r)
			waitFor(t, "the second start", func() bool { return started(dir) == "T-0001 T-0001" })
			timeOut(t, f.r)
			var list []Terminal
			if state == Working { // held once its session has stopped
				run, err := f.s.Run("T-0001")
				if err != nil {
					t.Fatal(err)
				}
				run.IdleSince = time.Now().Add(-time.Hour).Format(time.RFC3339)
				if err := f.s.PutRun(run); err != nil {
					t.Fatal(err)
				}
				list = []Terminal{{Name: run.Agent, State: "live", Status: "idle"}}
				f.r.idleWatch(run, list)
				if err := f.s.PutRun(run); err != nil {
					t.Fatal(err)
				}
			} else if _, err := f.r.Advance("T-0001", nil, false); err != nil {
				t.Fatal(err)
			}
			run, err := f.s.Run("T-0001")
			if err != nil || run.State != Held || run.CIRounds != 0 || run.Round != f.run.Round {
				t.Fatalf("held, not resumed: %+v %v", run, err)
			}
			if started(dir) != "T-0001 T-0001" || len(f.r.ciJobs()) != 0 {
				t.Fatalf("two runs only: %q", started(dir))
			}
			asks, err := f.s.Asks("open")
			if err != nil || len(asks) != 1 || !strings.Contains(asks[0].Question, "timed out twice") ||
				!strings.Contains(asks[0].Question, "zz-gate-output-line") {
				t.Fatalf("asks %+v %v", asks, err)
			}
		})
	}
}

func TestNoStallWhileLocalCIQueued(t *testing.T) {
	f, dir := jobFake(t)
	f.run.State, f.run.CIRounds, f.run.IdleNudges = Working, 1, 1
	if err := f.s.PutRun(f.run); err != nil {
		t.Fatal(err)
	}
	if err := f.r.localCI(f.run, headA); !errors.Is(err, errLocalCIRunning) {
		t.Fatal(err)
	}
	list := []Terminal{{Name: f.run.Agent, Status: "idle"}}
	long := func() {
		f.run.IdleSince = time.Now().Add(-time.Hour).Format(time.RFC3339)
		f.r.idleWatch(f.run, list)
	}
	j := theJob(t, f.r, "T-0001")
	for _, queued := range []bool{false, true} {
		if queued {
			f.r.dropCIJob(j)
			if err := f.r.saveCIJob(f.r.newCIJob(f.run, headA, j.Cmd, time.Hour, f.r.logDir(f.run))); err != nil {
				t.Fatal(err)
			}
		}
		long()
		if f.run.State != Working {
			t.Fatalf("queued %v: stalled while CI is out: %s %q", queued, f.run.State, f.run.FailReason)
		}
	}
	f.r.scheduleCIJobs()
	j = theJob(t, f.r, "T-0001")
	release(t, dir, "T-0001", 1)
	waitFor(t, "the result", ended(f.r, j))
	long() // the result is there: one more nudge first
	if f.run.State != Working || f.run.IdleNudges != 1 {
		t.Fatalf("not nudged again: %s %d", f.run.State, f.run.IdleNudges)
	}
	long()
	if f.run.State != Failed || !strings.HasPrefix(f.run.FailReason, "stalled: ") {
		t.Fatalf("with its CI done an idle session stalls: %s %q", f.run.State, f.run.FailReason)
	}
}

func TestFinalTimeoutSurvivesStaleCallerAndOwnerRetry(t *testing.T) {
	f, dir := jobFake(t)
	if err := f.r.localCI(f.run, headA); !errors.Is(err, errLocalCIRunning) {
		t.Fatal(err)
	}
	waitFor(t, "first start", func() bool { return started(dir) == "T-0001" })
	timeOut(t, f.r)
	waitFor(t, "retry", func() bool { return started(dir) == "T-0001 T-0001" })
	timeOut(t, f.r)
	// The caller still has its original run, before adoption by the sweep.
	f.run.LocalCI = nil
	if _, err := f.r.requestCIJob(f.run, headA, "changed command", time.Minute, f.r.logDir(f.run), true); err != nil {
		t.Fatal(err)
	}
	if !f.run.LocalCI.timedOut(headA) || len(f.r.ciJobs()) != 0 || started(dir) != "T-0001 T-0001" {
		t.Fatal("a stale caller reset the timeout budget")
	}
	f.r.holdGateTimeout(f.run)
	if err := f.s.PutRun(f.run); err != nil {
		t.Fatal(err)
	}
	f.r.Env.Actor = "planner"
	if err := f.r.RetryGate(f.run.Task); !errors.Is(err, ErrRefused) {
		t.Fatalf("planner retry: %v", err)
	}
	f.r.Env.Actor = ""
	f.prHead = headC
	if err := f.r.RetryGate(f.run.Task); !errors.Is(err, ErrRefused) {
		t.Fatalf("changed head retry: %v", err)
	}
	f.prHead = headA
	if err := f.r.RetryGate(f.run.Task); err != nil {
		t.Fatal(err)
	}
	run, err := f.s.Run(f.run.Task)
	if err != nil || run.State != Gated || run.LocalCI != nil || run.CIRounds != 0 {
		t.Fatalf("retry: %+v %v", run, err)
	}
	if started(dir) != "T-0001 T-0001" {
		t.Fatal("owner retry started work synchronously")
	}
}

// TestGateRetryOtherAgentsRefused: gate retry is the owner's, or the boss's on accepted owner words; any other agent is
// refused even when it carries owner words, and a boss without them is refused too.
func TestGateRetryOtherAgentsRefused(t *testing.T) {
	f, _ := jobFake(t)
	f.run.State, f.run.LocalCI = Held, &LocalCI{Head: headA, TimedOut: true}
	if err := f.s.PutRun(f.run); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"boss", "planner", "claude-coder-t-0002-a7", "judge-1"} {
		role := map[string]string{"boss": BossName, "planner": "planner", "claude-coder-t-0002-a7": "coder", "judge-1": "judge"}[name]
		if _, err := f.s.db.Exec("INSERT INTO agents(name,role,status) VALUES(?,?,'live')", name, role); err != nil {
			t.Fatal(err)
		}
	}
	for _, actor := range []string{"planner", "claude-coder-t-0002-a7", "judge-1", "boss"} {
		for _, sha := range []string{"", "sha-of-owner-words"} {
			if actor == "boss" && sha != "" {
				continue
			}
			f.r.Env.Actor, f.r.OwnerWords, f.r.OwnerWordsSHA = actor, "", sha
			if sha != "" {
				f.r.OwnerWords = "gate retry T-0001"
			}
			if err := f.r.RetryGate(f.run.Task); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "owner-only") {
				t.Fatalf("%s (owner words %q): %v", actor, sha, err)
			}
		}
	}
	if run, err := f.s.Run(f.run.Task); err != nil || run.State != Held {
		t.Fatalf("a refused retry changed the run: %+v %v", run, err)
	}
	// the boss's quote was accepted from the owner's latest message, which asks for this retry
	said, _ := json.Marshal([]ownerSaid{{SID: "sid-1", TS: time.Now().UTC().Format(time.RFC3339), SHA256: "sha-of-owner-words", Text: "OK, gate retry T-0001"}})
	if err := f.s.SetMeta("boss_sid", "sid-1"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetMeta("boss_said", string(said)); err != nil {
		t.Fatal(err)
	}
	f.r.Env.Actor, f.r.OwnerWords, f.r.OwnerWordsSHA = "boss", "gate retry T-0001", "sha-of-owner-words"
	// a task reserved for an outside owner is not the boss's to retry
	if err := f.s.SetMeta(reservePrefix+f.run.Task, "done by hand"); err != nil {
		t.Fatal(err)
	}
	if err := f.r.RetryGate(f.run.Task); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("boss retry of a reserved task: %v", err)
	}
	if err := f.s.SetMeta(reservePrefix+f.run.Task, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.r.RetryGate(f.run.Task); err != nil {
		t.Fatalf("boss on the owner's words: %v", err)
	}
	if run, err := f.s.Run(f.run.Task); err != nil || run.State != Gated || run.LocalCI != nil {
		t.Fatalf("boss retry: %+v %v", run, err)
	}
	// the message is spent: put the run back on hold, and the same words retry nothing
	f.run.State, f.run.LocalCI = Held, &LocalCI{Head: headA, TimedOut: true}
	if err := f.s.PutRun(f.run); err != nil {
		t.Fatal(err)
	}
	if err := f.r.RetryGate(f.run.Task); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "already used") {
		t.Fatalf("boss retry on a spent message: %v", err)
	}
}

func TestLocalCISettingsChangeKeepsTimeoutBudget(t *testing.T) {
	f, dir := jobFake(t)
	if err := f.r.localCI(f.run, headA); !errors.Is(err, errLocalCIRunning) {
		t.Fatal(err)
	}
	waitFor(t, "first start", func() bool { return started(dir) == "T-0001" })
	timeOut(t, f.r)
	waitFor(t, "retry start", func() bool { return started(dir) == "T-0001 T-0001" })
	old := theJob(t, f.r, "T-0001")
	if _, err := f.r.requestCIJob(f.run, headA, old.Cmd, 2*time.Hour, f.r.logDir(f.run), false); !errors.Is(err, errLocalCIRunning) {
		t.Fatal(err)
	}
	next := theJob(t, f.r, "T-0001")
	if next.Timeouts != 1 || next.LimitS != 7200 {
		t.Fatalf("settings reset retry budget: %+v", next)
	}
	waitFor(t, "replacement start", func() bool { return started(dir) == "T-0001 T-0001 T-0001" })
	timeOut(t, f.r)
	waitFor(t, "final timeout recorded", func() bool {
		stored, err := f.s.Run("T-0001")
		return err == nil && stored.LocalCI.timedOut(headA)
	})
	if _, err := f.r.requestCIJob(f.run, headA, old.Cmd+"; :", 3*time.Hour, f.r.logDir(f.run), false); err != nil {
		t.Fatal(err)
	}
	if len(f.r.ciJobs()) != 0 {
		t.Fatal("settings recreated a final timeout")
	}

}

func TestLocalCIExpiredJobSettlesBeforeSettingsChange(t *testing.T) {
	f, dir := jobFake(t)
	if err := f.r.localCI(f.run, headA); !errors.Is(err, errLocalCIRunning) {
		t.Fatal(err)
	}
	waitFor(t, "start", func() bool { return started(dir) == "T-0001" })
	old := theJob(t, f.r, "T-0001")
	old.Started = time.Now().Add(-2 * time.Hour)
	if err := f.r.saveCIJob(old); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.requestCIJob(f.run, headA, old.Cmd, 3*time.Hour, f.r.logDir(f.run), false); !errors.Is(err, errLocalCIRunning) {
		t.Fatal(err)
	}
	next := theJob(t, f.r, "T-0001")
	if next.Timeouts != 1 || next.LimitS != old.LimitS {
		t.Fatalf("expired job replaced before accounting: %+v", next)
	}
}

func TestLocalCIJobDefaultLimit(t *testing.T) {
	f, _ := jobFake(t)
	if _, err := f.s.db.Exec(`UPDATE projects SET gate_timeout_s=0 WHERE id='www'`); err != nil {
		t.Fatal(err)
	}
	if _, limit, err := f.r.readProjectGate("www"); err != nil || limit != time.Hour {
		t.Fatalf("default: %s %v", limit, err)
	}
	f.s.SetCfg("local_ci_timeout_s", "1234")
	if err := f.r.localCI(f.run, headA); !errors.Is(err, errLocalCIRunning) {
		t.Fatal(err)
	}
	if j := theJob(t, f.r, "T-0001"); j.LimitS != 1234 {
		t.Fatalf("fallback ignored: %d", j.LimitS)
	}
	if _, err := f.s.db.Exec(`UPDATE projects SET gate_timeout_s=1800 WHERE id='www'`); err != nil {
		t.Fatal(err)
	}
	if _, limit, err := f.r.readProjectGate("www"); err != nil || limit != 30*time.Minute {
		t.Fatalf("project override: %s %v", limit, err)
	}
}

// ciQueueSecond fills the one slot with T-0001, queues T-0002 and T-0003 behind it (T-0002 passed its gate first), makes
// a todo task depend on dep and frees the slot. It returns the task that started second.
func ciQueueSecond(t *testing.T, third, dep string) string {
	t.Helper()
	f, dir := jobFake(t)
	base := time.Now().Add(-10 * time.Minute) // recent: no job here has aged
	at := func(n int) string { return base.Add(time.Duration(n) * time.Minute).Format(time.RFC3339) }
	add := func(task, state, gated string) *Run {
		run := *f.run
		run.Task, run.State, run.Gated = task, state, gated
		if err := f.s.PutRun(&run); err != nil {
			t.Fatal(err)
		}
		return &run
	}
	if err := f.r.localCI(f.run, headA); err == nil || !strings.HasPrefix(err.Error(), "local CI running since ") {
		t.Fatalf("first: %v", err)
	}
	waitFor(t, "the first job", func() bool { return started(dir) == "T-0001" })
	for _, run := range []*Run{add("T-0002", Gated, at(1)), add("T-0003", Gated, at(2))} {
		if err := f.r.localCI(run, headA); err == nil || !strings.HasPrefix(err.Error(), "local CI queued since ") {
			t.Fatalf("%s: %v", run.Task, err)
		}
	}
	if third != Gated { // queued at rank 1, then the run moved on: only the merging check can put it first
		run := add("T-0003", third, at(2))
		if err := f.s.PutRun(run); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.s.db.Exec(`INSERT INTO tasks(id,goal_id,title,status,depends_on) VALUES('T-0004','G-001','waits','todo',?)`, `["`+dep+`"]`); err != nil {
		t.Fatal(err)
	}
	j := theJob(t, f.r, "T-0001")
	release(t, dir, "T-0001", 0)
	waitFor(t, "the first result", ended(f.r, j))
	f.r.sweepLocalCI()
	var got string
	waitFor(t, "the second start", func() bool {
		fs := strings.Fields(started(dir))
		if len(fs) < 2 {
			return false
		}
		got = fs[1]
		return true
	})
	return got
}

func TestCIQueueUnblockersFirst(t *testing.T) {
	if got := ciQueueSecond(t, Gated, "T-0003"); got != "T-0003" {
		t.Fatalf("second to start is %s, want T-0003 (a todo task depends on it)", got)
	}
}

func TestCIQueueMergingFirst(t *testing.T) {
	// T-0002 has an earlier gate; T-0002 has a dependent, T-0003 is merging.
	if got := ciQueueSecond(t, Merging, "T-0002"); got != "T-0003" {
		t.Fatalf("second to start is %s, want the merging T-0003", got)
	}
}

func TestCIQueueDependentChains(t *testing.T) {
	f := newLocalCIFake(t, "none", "true")
	for _, row := range []struct{ id, status, deps string }{
		{"T-0101", "todo", `["T-0100","T-0100"]`},
		{"T-0102", "todo", `["T-0100","T-0101"]`},
		{"T-0103", "todo", `["T-0102","T-0104"]`},
		{"T-0104", "todo", `["T-0103"]`},
		{"T-0105", "done", `["T-0100"]`},
		{"T-0106", "todo", `["T-0105"]`},
	} {
		if _, err := f.s.db.Exec(`INSERT INTO tasks(id,goal_id,title,status,depends_on) VALUES(?,'G-001','dependency',?,?)`, row.id, row.status, row.deps); err != nil {
			t.Fatal(err)
		}
	}
	count := f.r.todoDependents()
	for _, task := range []string{"T-0100", "T-0100", "T-0101", "T-0103", "T-0104", "T-9999"} {
		want := map[string]int{"T-0100": 4, "T-0101": 3, "T-0103": 1, "T-0104": 1}[task]
		if got := count(task); got != want {
			t.Fatalf("%s: %d dependents, want %d", task, got, want)
		}
	}
}

func TestCIQueueRankAndStableTies(t *testing.T) {
	f := newLocalCIFake(t, "none", "true")
	now := time.Now()
	older := &ciJob{Task: "T-0100", Rank: 1, Order: now}
	newer := &ciJob{Task: "T-0101", Rank: 1, Order: now.Add(time.Second)}
	judged := &ciJob{Task: "T-0102", Rank: 0, Order: now.Add(time.Minute)}
	retry := &ciJob{Task: "T-0103", Rank: -1, Order: now.Add(time.Hour)}
	tie := &ciJob{Task: "T-0104", Rank: 1, Order: now}
	queued := []*ciJob{newer, older, judged, retry, tie}
	f.r.sortQueuedCIJobs(queued)
	for i, want := range []*ciJob{retry, judged, older, tie, newer} {
		if queued[i] != want {
			t.Fatalf("position %d: %s, want %s", i, queued[i].Task, want.Task)
		}
	}
}

// ciDependents makes n todo tasks depend on a task.
func ciDependents(t *testing.T, f *localCIFake, task string, n int) {
	t.Helper()
	for i := range n {
		if _, err := f.s.db.Exec(`INSERT INTO tasks(id,goal_id,title,status,depends_on) VALUES(?,'G-001','dependency','todo',?)`,
			fmt.Sprintf("%s-dep%d", task, i), fmt.Sprintf(`["%s"]`, task)); err != nil {
			t.Fatal(err)
		}
	}
}

func ciSortedTasks(f *localCIFake, queued ...*ciJob) string {
	f.r.sortQueuedCIJobs(queued)
	var ids []string
	for _, j := range queued {
		ids = append(ids, j.Task)
	}
	return strings.Join(ids, " ")
}

func TestLocalCIOrderAgedJobGoesFirst(t *testing.T) {
	f := newLocalCIFake(t, "none", "true")
	now := time.Now()
	queued := []*ciJob{}
	for n := 1; n <= 6; n++ {
		task := fmt.Sprintf("T-010%d", n)
		ciDependents(t, f, task, n)
		queued = append(queued, &ciJob{Task: task, Rank: 0, Order: now.Add(-time.Duration(n) * time.Minute)})
	}
	queued = append(queued,
		&ciJob{Task: "T-0200", Rank: 1, Order: now.Add(-25 * time.Minute)},
		&ciJob{Task: "main", Main: "factory", Rank: 1, Order: now.Add(-30 * time.Minute)})
	want := "main T-0200 T-0106 T-0105 T-0104 T-0103 T-0102 T-0101"
	if got := ciSortedTasks(f, queued...); got != want {
		t.Fatalf("order %s, want %s", got, want)
	}
}

func TestLocalCIOrderYoungJobsUnchanged(t *testing.T) {
	f := newLocalCIFake(t, "none", "true")
	now := time.Now()
	ciDependents(t, f, "T-0101", 1)
	ciDependents(t, f, "T-0102", 3)
	got := ciSortedTasks(f,
		&ciJob{Task: "T-0100", Rank: 1, Order: now.Add(-19 * time.Minute)},
		&ciJob{Task: "T-0101", Rank: 1, Order: now.Add(-10 * time.Minute)},
		&ciJob{Task: "T-0102", Rank: 1, Order: now.Add(-time.Minute)},
		&ciJob{Task: "T-0103", Rank: 0, Order: now})
	if want := "T-0103 T-0102 T-0101 T-0100"; got != want {
		t.Fatalf("order %s, want %s", got, want)
	}
}

func TestLocalCIOrderMergingBeforeAged(t *testing.T) {
	f := newLocalCIFake(t, "none", "true")
	now := time.Now()
	if err := f.s.PutRun(&Run{Task: "T-0101", State: Merging}); err != nil {
		t.Fatal(err)
	}
	got := ciSortedTasks(f,
		&ciJob{Task: "T-0100", Rank: 1, Order: now.Add(-time.Hour)},
		&ciJob{Task: "T-0101", Rank: 0, Order: now})
	if want := "T-0101 T-0100"; got != want {
		t.Fatalf("order %s, want %s", got, want)
	}
}

func TestLocalCIJobsAuto(t *testing.T) {
	f, _ := jobFake(t)
	if err := f.s.SetCfg("local_ci_jobs", "auto"); err != nil {
		t.Fatal(err)
	}
	old := readMachineSize
	t.Cleanup(func() { readMachineSize = old })
	cases := []struct {
		cpus, gb, want int
	}{{16, 64, 6}, {8, 64, 4}, {16, 12, 3}, {1, 1, 1}, {64, 512, 6}}
	for _, c := range cases {
		machineSizeCache = map[string]machineSize{}
		readMachineSize = func(*Runner, string) (int, int, error) { return c.cpus, c.gb << 20, nil }
		if got := f.r.localCIJobs(""); got != c.want {
			t.Errorf("cpus %d mem %dGB: %d slots, want %d", c.cpus, c.gb, got, c.want)
		}
	}
	// one read per machine inside the cache time
	machineSizeCache = map[string]machineSize{}
	reads := 0
	readMachineSize = func(*Runner, string) (int, int, error) { reads++; return 8, 64 << 20, nil }
	f.r.localCIJobs("m1")
	f.r.localCIJobs("m1")
	f.r.localCIJobs("m2")
	if reads != 2 {
		t.Errorf("%d reads, want 2", reads)
	}
	// a read error conservatively gives one slot
	machineSizeCache = map[string]machineSize{}
	readMachineSize = func(*Runner, string) (int, int, error) { return 0, 0, errors.New("no") }
	if got := f.r.localCIJobs("m3"); got != 1 {
		t.Errorf("read error: %d, want 1", got)
	}
}

func TestLocalCIJobsNumber(t *testing.T) {
	f, _ := jobFake(t)
	old := readMachineSize
	t.Cleanup(func() { readMachineSize = old })
	readMachineSize = func(*Runner, string) (int, int, error) { t.Fatal("a number reads no machine"); return 0, 0, nil }
	for v, want := range map[string]int{"3": 3, "1": 1, "0": 1} {
		if err := f.s.SetCfg("local_ci_jobs", v); err != nil {
			t.Fatal(err)
		}
		if got := f.r.localCIJobs("m1"); got != want {
			t.Errorf("local_ci_jobs %s: %d, want %d", v, got, want)
		}
	}
}

func TestLocalCIJobsAutoFailureRespectsCap(t *testing.T) {
	f, _ := jobFake(t)
	old := readMachineSize
	t.Cleanup(func() { readMachineSize = old; machineSizeCache = map[string]machineSize{} })
	machineSizeCache = map[string]machineSize{}
	readMachineSize = func(*Runner, string) (int, int, error) { return 0, 0, errors.New("unavailable") }
	f.s.SetCfg("local_ci_jobs", "auto")
	f.s.SetCfg("local_ci_jobs_max", "1")
	if got := f.r.localCIJobs(""); got != 1 {
		t.Fatalf("failed probe allows %d jobs beyond configured cap 1", got)
	}
}

func TestLocalCIJobsAutoCacheRefresh(t *testing.T) {
	f, _ := jobFake(t)
	other, _ := jobFake(t)
	old := readMachineSize
	t.Cleanup(func() { readMachineSize = old; machineSizeCache = map[string]machineSize{} })
	machineSizeCache = map[string]machineSize{}
	calls := 0
	fail := false
	readMachineSize = func(*Runner, string) (int, int, error) {
		calls++
		if fail {
			return 0, 0, errors.New("offline")
		}
		return 16, 64 << 20, nil
	}
	f.s.SetCfg("local_ci_jobs", "auto")
	other.s.SetCfg("local_ci_jobs", "auto")
	if f.r.localCIJobs("") != 6 || other.r.localCIJobs("") != 6 || calls != 2 {
		t.Fatal("factory caches not isolated")
	}
	f.s.SetCfg("local_ci_jobs_max", "2")
	if f.r.localCIJobs("") != 2 || calls != 2 {
		t.Fatal("cached reading ignored cap change")
	}
	key := f.r.Env.Home + "\x00"
	cached := machineSizeCache[key]
	cached.at = time.Now().Add(-2 * time.Minute)
	machineSizeCache[key] = cached
	fail = true
	if f.r.localCIJobs("") != 1 || calls != 3 {
		t.Fatal("expired reading did not fail conservatively")
	}
	fail = false
	if f.r.localCIJobs("") != 1 || calls != 3 {
		t.Fatal("failed reading retried immediately")
	}
	cached = machineSizeCache[key]
	cached.at = time.Now().Add(-16 * time.Second)
	machineSizeCache[key] = cached
	if f.r.localCIJobs("") != 2 || calls != 4 {
		t.Fatal("failed reading did not recover")
	}
}

func TestLocalCIResourceProbeLocal(t *testing.T) {
	f, _ := jobFake(t)
	cpus, kib, err := readMachineSize(f.r, "")
	if err != nil || cpus < 1 || kib < 0 {
		t.Fatalf("resource probe: cpus=%d KiB=%d err=%v", cpus, kib, err)
	}
}

func TestJobEnvDropsFactoryAndGuardVars(t *testing.T) {
	t.Setenv("FACTORY_PUSH_TASK", "T-1")
	t.Setenv("FACTORY_AGENT", "a")
	t.Setenv("WORKER_GUARD_X", "x")
	t.Setenv("UNRELATED_VAR", "kept")
	got := map[string]bool{}
	for _, kv := range jobEnv() {
		got[kv] = true
	}
	for _, kv := range []string{"FACTORY_PUSH_TASK=T-1", "FACTORY_AGENT=a", "WORKER_GUARD_X=x"} {
		if got[kv] {
			t.Errorf("jobEnv kept %s", kv)
		}
	}
	if !got["UNRELATED_VAR=kept"] {
		t.Error("jobEnv dropped UNRELATED_VAR")
	}
}

// A down machine makes all previously started jobs on it conservative slot
// holders, even a record with an earlier failure. Health must list every holder
// named by the scheduler and must not probe or mutate the job while reading it.
func TestCIQueueListsUnknownFailedSlotHolder(t *testing.T) {
	r, _ := testRunner(t, "")
	now := time.Now()
	for _, j := range []*ciJob{
		{Task: "T-0001", Machine: "w1", Started: now, Queued: now, LimitS: 60},
		{Task: "T-0002", Machine: "w1", Started: now, Queued: now, LimitS: 60, Failed: "old failure"},
		{Task: "T-0003", Machine: "w1", Queued: now, LimitS: 60},
	} {
		if err := r.saveCIJob(j); err != nil {
			t.Fatal(err)
		}
	}
	probes := 0
	r.SSH = func(string, string, time.Duration, string) (int, string, string) {
		probes++
		return sshFailed, "", "no route"
	}
	r.scheduleCIJobs()
	before := probes
	lines := strings.Join(r.CIQueue(now), "\n")
	for _, task := range []string{"T-0001", "T-0002"} {
		if !strings.Contains(lines, task+" on w1 unknown (counted as running)") {
			t.Errorf("missing slot holder %s: %s", task, lines)
		}
	}
	if !strings.Contains(lines, "T-0003 on w1 queued") || !strings.Contains(lines, "machine down:") {
		t.Errorf("missing queued reason: %s", lines)
	}
	if probes != before {
		t.Fatal("health probed the remote machine")
	}
	// Once the machine is reachable, confirmed failures no longer hold a slot.
	if err := os.Remove(filepath.Join(r.ciJobDir(), "T-0003-.json")); err != nil {
		t.Fatal(err)
	}
	r.SSH = func(string, string, time.Duration, string) (int, string, string) { return 0, "done 0", "" }
	r.scheduleCIJobs()
	if lines := r.CIQueue(now); len(lines) != 0 {
		t.Fatalf("stale unknown holder after recovery: %v", lines)
	}
}

func TestCIQueueLegacyStartFailureReason(t *testing.T) {
	r, _ := testRunner(t, "")
	j := &ciJob{Task: "T-0001", Queued: time.Now(), StartFailed: true, Failed: "clone failed\nno checkout"}
	if err := r.saveCIJob(j); err != nil {
		t.Fatal(err)
	}
	lines := strings.Join(r.CIQueue(time.Now()), "\n")
	if !strings.Contains(lines, ": start failed: clone failed no checkout") {
		t.Fatalf("lost recorded start failure: %s", lines)
	}
}

func TestCIStartLostLegacyKeepsSlot(t *testing.T) {
	r, _ := testRunner(t, "")
	now := time.Now()
	for _, task := range []string{"T-0001", "T-0002"} {
		j := &ciJob{Task: task, Head: headA, Machine: "w1", Queued: now, StartLost: task == "T-0001"}
		if err := r.saveCIJob(j); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	r.SSH = func(string, string, time.Duration, string) (int, string, string) {
		calls++
		return 0, "done 0", "" // even a result file without launch identity is insufficient
	}
	r = restarted(r)
	for range 3 {
		schedule(r)
	}
	j := theJob(t, r, "T-0001")
	if st, _, _ := r.ciJobState(j); st != jobUnknown || !j.StartLost || !j.Started.IsZero() || j.PID != 0 {
		t.Errorf("legacy job: %s %+v", st, j)
	}
	if next := theJob(t, r, "T-0002"); !strings.Contains(next.Reason, "slots full") || !next.Started.IsZero() {
		t.Errorf("slot was released: %+v", next)
	}
	if r.gateRunning("w1") == "" || r.dropCIJob(j) || calls != 0 {
		t.Errorf("cleanup must preserve the uncertain job, remote calls=%d", calls)
	}
	if events := mainEvents(t, r, "ci_gate.start_held"); len(events) != 1 || events[0].Data["state"] != "launch unknown" {
		t.Errorf("want one transition, got %+v", events)
	}
}

func TestCIStartDefinitiveCheckoutErrorIsRetryable(t *testing.T) {
	f := newLocalCIFake(t, "none", "make test")
	git := f.r.Tools.Git
	f.r.Tools.Git = func(dir string, args ...string) (int, string, string) {
		if args[0] == "worktree" && args[1] == "add" {
			return 128, "", "missing object"
		}
		return git(dir, args...)
	}
	f.r.gated(f.run)
	if f.run.State != Gated || f.run.CIRounds != 0 || f.run.LocalCI != nil || len(f.gateAt) != 0 ||
		!strings.Contains(f.run.MergeHold, "missing object") || len(f.r.ciJobs()) != 0 {
		t.Fatalf("checkout error: state %s hold %q, jobs %d", f.run.State, f.run.MergeHold, len(f.r.ciJobs()))
	}
	f.r.Tools.Git, f.run.CI = git, nil
	f.r.gated(f.run)
	if strings.Join(f.gateAt, ",") != headA || f.run.JudgeHead != headA {
		t.Fatalf("after recovery: gate runs %v, judge %s", f.gateAt, f.run.JudgeHead)
	}
}

func TestCIStartUnknownBlocksReplacement(t *testing.T) {
	f := newLocalCIFake(t, "none", "make test")
	for _, j := range []*ciJob{
		{Task: f.run.Task, Head: headA, StartLost: true},
		{Task: f.run.Task, Head: headA, StartLost: true, Review: true, Dropped: true},
		{Task: "main-www", Main: "www", Head: headA, StartLost: true},
	} {
		if err := f.r.saveCIJob(j); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.r.requestCIJob(f.run, headC, "new", time.Minute, f.r.logDir(f.run), true); !errors.Is(err, errLocalCIRunning) {
		t.Fatal(err)
	}
	if _, _, done, err := f.r.reviewJob(f.run, headC, "new", time.Minute); done || !errors.Is(err, errLocalCIRunning) {
		t.Fatalf("review done %v, err %v", done, err)
	}
	f.mergeRun("7", headC)
	jobs := f.r.ciJobs()
	if len(jobs) != 3 || len(f.gateAt) != 0 {
		t.Fatalf("jobs %v, gate runs %v", jobs, f.gateAt)
	}
	for _, j := range jobs {
		if !j.StartLost || j.Head != headA {
			t.Fatalf("replaced unresolved job %+v", j)
		}
	}
}

// A job that waits for a gate slot fires no ci.timeout: the budget starts when it starts, and the queue wait is its own event.
func TestCITimeoutIgnoresQueueWait(t *testing.T) {
	f, _ := jobFake(t)
	j := f.r.newCIJob(f.run, headA, "true", time.Minute, f.r.logDir(f.run))
	if err := f.r.saveCIJob(j); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	f.r.localCIWaits(f.run, headA, now)
	f.r.localCIWaits(f.run, headA, now.Add(24*time.Hour))
	if f.run.CI.Alerted || !f.run.CI.QueueNoted || events(t, f.r, "ci.timeout") != 0 || events(t, f.r, "ci.queue_wait") != 1 {
		t.Fatalf("queued: %+v timeout %d queue_wait %d", f.run.CI, events(t, f.r, "ci.timeout"), events(t, f.r, "ci.queue_wait"))
	}
	j.Started = now.Add(24 * time.Hour)
	if err := f.r.saveCIJob(j); err != nil {
		t.Fatal(err)
	}
	f.r.localCIWaits(f.run, headA, now.Add(24*time.Hour+time.Minute))
	if f.run.CI.Alerted {
		t.Fatal("a minute after its start is within the budget")
	}
	f.r.localCIWaits(f.run, headA, now.Add(48*time.Hour))
	if !f.run.CI.Alerted || events(t, f.r, "ci.timeout") != 1 {
		t.Fatalf("a job running past the budget must fire: %+v", f.run.CI)
	}
}

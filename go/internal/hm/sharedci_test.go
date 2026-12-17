package hm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// sharedCI is a runner whose session machine w1 shares the coordinator's files (the fake machine runs its commands on
// this one), with real git for both and a repository the runs' clone is.
func sharedCI(t *testing.T) (*Runner, *fakeRemote, string, string) {
	t.Helper()
	r, _ := testRunner(t, "")
	m := newFakeRemote(t, r)
	r.Tools.Detach = detach
	r.Tools.Git = func(dir string, args ...string) (int, string, string) {
		rc, out, errs := run(time.Minute, "", "", nil,
			append([]string{"git", "-C", dir, "-c", "core.hooksPath=/dev/null"}, args...)...)
		return rc, strings.TrimSpace(out), strings.TrimSpace(errs)
	}
	if err := r.Store.SetCfg("session_machines", "w1"); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(t.TempDir(), "clone")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "init", "-q")
	mustGit(t, repo, "commit", "-q", "--allow-empty", "-m", "zz")
	head := mustGit(t, repo, "rev-parse", "HEAD")
	t.Cleanup(func() {
		for _, j := range r.ciJobs() {
			r.dropCIJob(j)
		}
	})
	return r, m, repo, head
}

func sharedRun(r *Runner, task, repo string) *Run {
	run := &Run{Task: task, State: Gated, Round: 1, Worktree: repo}
	if err := r.Store.PutRun(run); err != nil {
		panic(err)
	}
	return run
}

func sharedRequest(r *Runner, run *Run, head, cmd string) error {
	_, err := r.requestCIJob(run, head, cmd, time.Minute, r.logDir(run), false)
	return err
}

// A disconnected start can leave the wrapper running after the caller lost its reply.
// Inject failures at the checkout, launch and receipt boundaries without touching a worker.
func TestCIStartUnknownNotRelaunched(t *testing.T) {
	for _, stage := range []string{"checkout", "verify", "lost reply", "invalid pid", "receipt save"} {
		t.Run(stage, func(t *testing.T) {
			r, _ := testRunner(t, "")
			if err := r.Store.SetCfg("session_machines", "w1"); err != nil {
				t.Fatal(err)
			}
			run := sharedRun(r, "T-0001", t.TempDir())
			wantState, wantStarts := "launch unknown", 1
			if stage == "checkout" || stage == "verify" {
				wantState, wantStarts = "preparing", 0
			}
			checkouts, starts, cleanups := 0, 0, 0
			r.SSH = func(machine, stdin string, d time.Duration, script string) (int, string, string) {
				switch {
				case strings.Contains(script, "worktree add"):
					checkouts++
					if stage == "checkout" {
						return 124, "", "checkout timeout"
					}
				case strings.Contains(script, "rev-parse HEAD"):
					if stage == "verify" {
						return 124, "", "head timeout"
					}
					return 0, headA, ""
				case strings.Contains(script, "hivemill-localci"):
					starts++
					switch stage {
					case "lost reply":
						return sshFailed, "", "lost reply"
					case "invalid pid":
						return 0, "0", ""
					case "receipt save":
						// Crash window between receiving a PID and durably recording it.
						tmp := filepath.Join(r.ciJobDir(), theJob(t, r, run.Task).key()+".json.tmp")
						if err := os.Mkdir(tmp, 0o700); err != nil && !os.IsExist(err) {
							t.Fatal(err)
						}
						return 0, "42", ""
					}
				case strings.Contains(script, "worktree remove") || strings.Contains(script, "rm -rf") || strings.Contains(script, "kill -KILL"):
					if checkouts > 0 {
						cleanups++
					}
				case strings.Contains(script, "echo gone"):
					return 0, "gone", ""
				}
				return 0, "", ""
			}
			if err := sharedRequest(r, run, headA, "true"); !errors.Is(err, errLocalCIRunning) {
				t.Errorf("expected a pending check, got %v", err)
			}
			if stage == "receipt save" {
				if err := os.Remove(filepath.Join(r.ciJobDir(), (&ciJob{Task: run.Task, Head: headA}).key()+".json.tmp")); err != nil {
					t.Fatal(err)
				}
			}
			r = restarted(r)
			for range 3 {
				schedule(r)
			}
			if err := sharedRequest(r, run, headA, "true"); !errors.Is(err, errLocalCIRunning) || run.LocalCI != nil {
				t.Errorf("unproven result: err=%v localCI=%+v", err, run.LocalCI)
			}
			j := theJob(t, r, run.Task)
			if j.Machine != "w1" || j.StartLost != (wantStarts == 1) || j.Started.IsZero() != (wantStarts == 0) || j.Failed != "" {
				t.Errorf("incorrect launch record: %+v", j)
			}
			if q := strings.Join(r.CIQueue(time.Now()), " "); !strings.Contains(q, wantState) || !strings.Contains(q, "verify") {
				t.Errorf("queue missing state or next action: %s", q)
			}
			if events := mainEvents(t, r, "ci_gate.start_held"); len(events) != 1 || events[0].Data["state"] != wantState {
				t.Errorf("want one transition, got %+v", events)
			}
			if r.dropCIJob(j) || len(r.ciJobs()) != 1 || checkouts != 1 || starts != wantStarts || cleanups != 0 {
				t.Errorf("checkouts=%d starts=%d cleanups=%d jobs=%d", checkouts, starts, cleanups, len(r.ciJobs()))
			}
		})
	}
}

func TestCIStartLostStopsMachineForPass(t *testing.T) {
	r, _ := testRunner(t, "")
	if err := r.Store.SetCfg("local_ci_jobs", "2"); err != nil {
		t.Fatal(err)
	}
	for rank, task := range []string{"T-0001", "T-0002"} {
		j := &ciJob{Task: task, Head: headA, Rank: rank, Order: time.Now(), Machine: "w1",
			Dir: t.TempDir(), RDir: t.TempDir(), Checkout: t.TempDir(), Clone: t.TempDir()}
		if err := r.saveCIJob(j); err != nil {
			t.Fatal(err)
		}
	}
	lost := false
	r.SSH = func(machine, stdin string, d time.Duration, script string) (int, string, string) {
		if lost {
			t.Fatal("contacted the disconnected machine again in the same pass")
		}
		if strings.Contains(script, "worktree add") {
			lost = true
			return sshFailed, "", "disconnected"
		}
		return 0, "", ""
	}
	schedule(r)
	if !theJob(t, r, "T-0001").Preparing || !strings.HasPrefix(theJob(t, r, "T-0002").Reason, "machine down: ") {
		t.Fatalf("unexpected queue: %v", r.CIQueue(time.Now()))
	}
}

func TestCIJobPlacedOnSharedSessionMachine(t *testing.T) {
	r, m, repo, head := sharedCI(t)
	run := sharedRun(r, "T-0001", repo)
	const cmd = "echo zz-shared; sleep 1; exit 4"
	if err := sharedRequest(r, run, head, cmd); err != nil && !errors.Is(err, errLocalCIRunning) {
		t.Fatal(err)
	}
	j := theJob(t, r, "T-0001")
	if j.Machine != "w1" || j.Checkout == "" || !strings.HasPrefix(j.RDir, j.Checkout) {
		t.Fatalf("job %+v", j)
	}
	started := false
	for _, c := range m.log {
		started = started || strings.Contains(c, "hivemill-localci")
	}
	if !started {
		t.Fatal("the job was not started over the remote-job path")
	}
	var note string
	waitFor(t, "the shared job", func() bool {
		var err error
		note, err = r.requestCIJob(run, head, cmd, time.Minute, r.logDir(run), false)
		if err != nil && !errors.Is(err, errLocalCIRunning) {
			t.Fatal(err)
		}
		return err == nil
	})
	if run.LocalCI.RC != 4 || !strings.Contains(run.LocalCI.Tail, "zz-shared") || !strings.Contains(note, "exited 4") {
		t.Fatalf("local ci %+v note %q", run.LocalCI, note)
	}
	if len(r.ciJobs()) != 0 {
		t.Errorf("jobs left %v", r.ciJobs())
	}
}

func TestCIJobSlotsPerSharedMachine(t *testing.T) {
	r, _, repo, head := sharedCI(t)
	if err := r.Store.SetCfg("local_ci_jobs", "2"); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		task := fmt.Sprintf("T-%04d", i)
		if err := sharedRequest(r, sharedRun(r, task, repo), head, "sleep 60"); !errors.Is(err, errLocalCIRunning) {
			t.Fatalf("%s: %v", task, err)
		}
	}
	on := map[string]int{}
	queued := 0
	for _, j := range r.ciJobs() {
		if j.Started.IsZero() {
			queued++
		} else {
			on[j.Machine]++
		}
	}
	if on["w1"] != 2 || on[""] != 2 || queued != 1 {
		t.Fatalf("running %v, queued %d", on, queued)
	}
	if j := theJob(t, r, "T-0005"); !j.Started.IsZero() || !strings.HasPrefix(j.Reason, "slots full on ") {
		t.Fatalf("fifth: started %v reason %q", j.Started, j.Reason)
	}
}

func TestCIJobSharedMachineFallbackAndRequeue(t *testing.T) {
	r, _, repo, head := sharedCI(t)
	if err := r.Store.SetCfg("local_ci_jobs", "2"); err != nil {
		t.Fatal(err)
	}
	up := r.SSH
	r.SSH = func(string, string, time.Duration, string) (int, string, string) { return sshFailed, "", "no route" }
	if err := sharedRequest(r, sharedRun(r, "T-0001", repo), head, "sleep 60"); !errors.Is(err, errLocalCIRunning) {
		t.Fatal(err)
	}
	if j := theJob(t, r, "T-0001"); j.Machine != "" || j.Started.IsZero() {
		t.Fatalf("an unreachable machine must send the job here: %+v", j)
	}
	r.SSH = up

	// a job lost mid-run on the shared machine is queued again, away from it, and does not fail
	if err := sharedRequest(r, sharedRun(r, "T-0002", repo), head, "sleep 60"); !errors.Is(err, errLocalCIRunning) {
		t.Fatal(err)
	}
	j := theJob(t, r, "T-0002")
	if j.Machine != "w1" {
		t.Fatalf("job %+v", j)
	}
	// The SSH reply can precede setsid. Inject a real loss only once the
	// wrapper owns its group, otherwise the signal can miss the job entirely.
	waitFor(t, "the wrapper process group", func() bool {
		pg, err := syscall.Getpgid(j.PID)
		return err == nil && pg == j.PID
	})
	if err := syscall.Kill(-j.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the job to be gone", func() bool { st, _, _ := r.ciJobState(j); return st == jobGone })
	schedule(r)
	j = theJob(t, r, "T-0002")
	if j.Failed != "" || j.Machine != "" || j.Started.IsZero() || len(j.Avoid) != 1 {
		t.Fatalf("requeued job %+v", j)
	}
}

func TestCIJobSharedMachineKill(t *testing.T) {
	r, _, repo, head := sharedCI(t)
	dir := t.TempDir()
	cmd := fmt.Sprintf("sleep 300 & echo $! >%s/child; wait", dir)
	childPID := func() int {
		b, _ := os.ReadFile(filepath.Join(dir, "child"))
		var pid int
		fmt.Sscan(string(b), &pid)
		return pid
	}
	alive := func(pid int) bool { return pid > 1 && syscall.Kill(pid, 0) == nil && !zombie(pid) }
	childAlive := func() bool { return alive(childPID()) }
	start := func(task string) *ciJob {
		_ = os.Remove(filepath.Join(dir, "child"))
		if err := sharedRequest(r, sharedRun(r, task, repo), head, cmd); !errors.Is(err, errLocalCIRunning) {
			t.Fatal(err)
		}
		j := theJob(t, r, task)
		if j.Machine != "w1" {
			t.Fatalf("job %+v", j)
		}
		waitFor(t, "the child", childAlive)
		return j
	}
	j := start("T-0001")
	if err := r.killCIJob(j); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the kill to end the child", func() bool { return !childAlive() })
	r.dropCIJob(j)

	// at its time limit the job is killed there and ends with 124
	j = start("T-0002")
	j.Started = time.Now().Add(-time.Hour)
	if err := r.saveCIJob(j); err != nil {
		t.Fatal(err)
	}
	child := childPID()
	schedule(r) // a first timeout is queued again, which starts a new child: the old one must be gone
	waitFor(t, "the timeout to end the child", func() bool { return !alive(child) })
}

// schedule is one scheduling look of the sweep, without its adoption of results.
func schedule(r *Runner) {
	l := r.lock("localci", true)
	defer l.Close()
	r.scheduleCIJobs()
}

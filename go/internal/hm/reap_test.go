package hm

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeProc is a sleep child of the test; done closes when it has ended.
type fakeProc struct {
	cmd  *exec.Cmd
	done chan struct{}
}

func startFake(t *testing.T, dir string, attr *syscall.SysProcAttr, env []string) *fakeProc {
	t.Helper()
	cmd := exec.Command("sleep", "300")
	cmd.Dir, cmd.SysProcAttr, cmd.Env = dir, attr, env
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &fakeProc{cmd: cmd, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(p.done) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-p.done })
	return p
}

func (p *fakeProc) ended(wait time.Duration) bool {
	select {
	case <-p.done:
		return true
	case <-time.After(wait):
		return false
	}
}

func marked(task string) []string { return append(os.Environ(), runMarkerVar+"="+task+"/1") }

// gone reports whether pid (not a child of the test) has ended within wait.
func gone(pid int, wait time.Duration) bool {
	for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		procs, _ := listProcs()
		found := false
		for _, p := range procs {
			if p.pid == pid && !p.zombie {
				found = true
			}
		}
		if !found {
			return true
		}
	}
	return false
}

func reapEvents(t *testing.T, r *Runner) []string {
	t.Helper()
	b, _ := os.ReadFile(r.Log.Path)
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		if strings.Contains(line, `"run.reaped"`) {
			out = append(out, line)
		}
	}
	return out
}

func reapRunner(t *testing.T) (*Runner, *SQLite) {
	t.Helper()
	r, s := testRunner(t, "")
	r.Log.Path = filepath.Join(t.TempDir(), "events.jsonl")
	return r, s
}

// The end of a run kills its recorded group and a setsid process in its worktree; a foreign sleep in the same worktree
// and in a recorded group (a reused id) carries no marker and is left alone.
func TestReapRunEndKillsGroupAndSetsidLeavesForeign(t *testing.T) {
	r, _ := reapRunner(t)
	wt := t.TempDir()
	group := startFake(t, t.TempDir(), &syscall.SysProcAttr{Setpgid: true}, marked("T-0001"))
	setsid := startFake(t, wt, &syscall.SysProcAttr{Setsid: true}, marked("T-0001"))
	foreign := startFake(t, wt, &syscall.SysProcAttr{Setpgid: true}, os.Environ())
	other := startFake(t, wt, &syscall.SysProcAttr{Setsid: true}, marked("T-00011")) // another task's marker
	run := &Run{Task: "T-0001", Round: 1, Worktree: wt, State: Failed}
	_ = os.MkdirAll(r.procDir(), 0o700)
	for _, pid := range []int{group.cmd.Process.Pid, foreign.cmd.Process.Pid} {
		if err := recordGroup(r.procFile(run.Task), pid); err != nil {
			t.Fatal(err)
		}
	}
	r.reapRun(run, "failed")
	if !group.ended(5 * time.Second) {
		t.Fatal("the recorded group still runs")
	}
	if !setsid.ended(5 * time.Second) {
		t.Fatal("the setsid process in the worktree still runs")
	}
	if foreign.ended(300*time.Millisecond) || other.ended(0) {
		t.Fatal("a process without the run's marker was killed")
	}
	if _, err := os.Stat(r.procFile(run.Task)); !os.IsNotExist(err) {
		t.Fatalf("groups file kept: %v", err)
	}
	ev := reapEvents(t, r)
	if len(ev) != 1 || !strings.Contains(ev[0], strconv.Itoa(group.cmd.Process.Pid)) || !strings.Contains(ev[0], `"cwd"`) ||
		!strings.Contains(ev[0], `"group"`) || strings.Contains(ev[0], strconv.Itoa(foreign.cmd.Process.Pid)) {
		t.Fatalf("run.reaped events: %v", ev)
	}
}

// A held or active run keeps its processes.
func TestReapHeldRunKeepsProcesses(t *testing.T) {
	r, _ := reapRunner(t)
	wt := t.TempDir()
	p := startFake(t, wt, &syscall.SysProcAttr{Setpgid: true}, marked("T-0001"))
	_ = os.MkdirAll(r.procDir(), 0o700)
	_ = recordGroup(r.procFile("T-0001"), p.cmd.Process.Pid)
	for _, st := range []string{Held, Working, Judged} {
		r.reapRun(&Run{Task: "T-0001", Round: 1, Worktree: wt, State: st}, "ended")
	}
	if p.ended(300 * time.Millisecond) {
		t.Fatal("a held or active run lost its process")
	}
	if _, err := os.Stat(r.procFile("T-0001")); err != nil {
		t.Fatalf("groups file lost: %v", err)
	}
}

// Daemon start reaps the recorded group of a run that has finished, and leaves a working run's group alone.
func TestReapDaemonStartReapsFinishedRun(t *testing.T) {
	r, s := reapRunner(t)
	done := startFake(t, t.TempDir(), &syscall.SysProcAttr{Setpgid: true}, marked("T-0001"))
	live := startFake(t, t.TempDir(), &syscall.SysProcAttr{Setpgid: true}, marked("T-0002"))
	if err := s.PutRun(&Run{Task: "T-0001", Round: 2, State: Merged, Machine: "-"}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutRun(&Run{Task: "T-0002", Round: 1, State: Working}); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(r.procDir(), 0o700)
	_ = recordGroup(r.procFile("T-0001"), done.cmd.Process.Pid)
	_ = recordGroup(r.procFile("T-0002"), live.cmd.Process.Pid)
	r.reapEnded("daemon start")
	if !done.ended(5 * time.Second) {
		t.Fatal("the finished run's group still runs")
	}
	if live.ended(300 * time.Millisecond) {
		t.Fatal("a working run's group was killed")
	}
	if ev := reapEvents(t, r); len(ev) != 1 || !strings.Contains(ev[0], "daemon start") {
		t.Fatalf("run.reaped events: %v", ev)
	}
}

// A command the runner runs for a run (a proof) records its group, so a background child it leaves is reaped.
func TestReapProofLeftoverRecordedByRun(t *testing.T) {
	r, _ := reapRunner(t)
	run := &Run{Task: "T-0001", Round: 1, State: Working, Machine: "-"}
	rc, out, errs := startLeftover(r, run)
	if rc != 0 {
		t.Fatalf("rc %d: %s", rc, errs)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		t.Fatalf("pid %q", out)
	}
	if b, _ := os.ReadFile(r.procFile(run.Task)); strings.TrimSpace(string(b)) == "" {
		t.Fatal("no group recorded")
	}
	if gone(pid, 200*time.Millisecond) {
		t.Fatal("the leftover ended on its own")
	}
	run.State = Failed
	r.reapRun(run, "failed")
	if !gone(pid, 5*time.Second) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatal("the proof's leftover still runs")
	}
}

func startLeftover(r *Runner, x *Run) (int, string, string) {
	return run(10*time.Second, "", "", r.markEnv(x, os.Environ()), "sh", "-c", "sleep 300 >/dev/null 2>&1 </dev/null & echo $!")
}

func TestReapMarkEnvReplacesInherited(t *testing.T) {
	r, _ := reapRunner(t)
	env := r.markEnv(&Run{Task: "T-0003", Round: 4}, []string{"A=1", runMarkerVar + "=T-9/1", runGroupsVar + "=/x/procs/T-9.groups"})
	got := strings.Join(env, " ")
	if strings.Contains(got, "T-9") || !strings.Contains(got, runMarkerVar+"=T-0003/4") || !strings.Contains(got, r.procFile("T-0003")) {
		t.Fatalf("env: %v", env)
	}
	if markedEnv([]string{runMarkerVar + "=T-00031/1"}, "T-0003") || !markedEnv(env, "T-0003") {
		t.Fatal("markedEnv")
	}
}

// In the daemon, a process that ignores SIGTERM does not hold up the caller: the grace and the SIGKILL run in the
// background, and the event names the pid that needed SIGKILL.
func TestReapDaemonGraceInBackground(t *testing.T) {
	r, s := reapRunner(t)
	if err := s.SetCfg("proc_reap_grace_s", "1"); err != nil {
		t.Fatal(err)
	}
	r.inDaemon = true
	cmd := exec.Command("sh", "-c", `trap "" TERM; exec sleep 300`)
	cmd.SysProcAttr, cmd.Env = &syscall.SysProcAttr{Setpgid: true}, marked("T-0001")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stubborn := &fakeProc{cmd: cmd, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(stubborn.done) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-stubborn.done })
	time.Sleep(100 * time.Millisecond) // the trap is set before sleep runs
	_ = os.MkdirAll(r.procDir(), 0o700)
	_ = recordGroup(r.procFile("T-0001"), cmd.Process.Pid)
	start := time.Now()
	r.reapRun(&Run{Task: "T-0001", Round: 1, State: Failed, Machine: "-"}, "failed")
	if d := time.Since(start); d > 700*time.Millisecond {
		t.Fatalf("reapRun blocked the daemon for %v", d)
	}
	if stubborn.ended(300 * time.Millisecond) {
		t.Fatal("ended before the grace")
	}
	r.reapWG.Wait()
	if !stubborn.ended(5 * time.Second) {
		t.Fatal("SIGKILL after the grace did not end it")
	}
	if ev := reapEvents(t, r); len(ev) != 1 || !strings.Contains(ev[0], `"killed":[`+strconv.Itoa(cmd.Process.Pid)+`]`) {
		t.Fatalf("run.reaped events: %v", ev)
	}
	if files, _ := filepath.Glob(r.procFile("T-0001") + "*"); len(files) != 0 {
		t.Fatalf("groups files kept: %v", files)
	}
}

// A new round's groups file keeps the groups an earlier round recorded and that were not reaped yet.
func TestReapTouchGroupsKeepsRecorded(t *testing.T) {
	file := filepath.Join(t.TempDir(), "procs", "T-0001.groups")
	_ = os.MkdirAll(filepath.Dir(file), 0o700)
	if err := recordGroup(file, 4242); err != nil {
		t.Fatal(err)
	}
	if err := touchGroups(file); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); string(b) != "4242\n" {
		t.Fatalf("groups file: %q", b)
	}
}

// A run that recorded no group and has no worktree on this machine costs nothing at its end: no process table scan,
// no grace wait, no event; its empty groups file goes. A runner with no groups files reaps nothing at start.
func TestReapNothingRecordedReturnsAtOnce(t *testing.T) {
	r, _ := reapRunner(t)
	start := time.Now()
	r.reapEnded("daemon start") // no procs directory yet
	if err := os.MkdirAll(r.procDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := touchGroups(r.procFile("T-0001")); err != nil {
		t.Fatal(err)
	}
	r.reapRun(&Run{Task: "T-0001", Round: 1, State: Failed, Machine: "-"}, "failed")
	if d := time.Since(start); d > time.Second {
		t.Fatalf("an empty reap took %v", d)
	}
	if ev := reapEvents(t, r); len(ev) != 0 {
		t.Fatalf("events: %v", ev)
	}
	if files, _ := filepath.Glob(r.procFile("T-0001") + "*"); len(files) != 0 {
		t.Fatalf("groups files kept: %v", files)
	}
}

func TestReapLockedByOtherProcessKeepsGroups(t *testing.T) {
	r, _ := reapRunner(t)
	if err := os.MkdirAll(r.procDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := recordGroup(r.procFile("T-0001"), 999999); err != nil {
		t.Fatal(err)
	}
	unlock, ok := lockReap(r.procDir(), "T-0001") // another process reaping the task holds its lock
	if !ok {
		t.Fatal("lock not taken")
	}
	r.reapRun(&Run{Task: "T-0001", Round: 1, State: Failed, Machine: "-"}, "failed")
	if _, err := os.Stat(r.procFile("T-0001")); err != nil {
		t.Fatalf("groups file taken while another reap held the lock: %v", err)
	}
	unlock()
	r.reapRun(&Run{Task: "T-0001", Round: 1, State: Failed, Machine: "-"}, "failed")
	if files, _ := filepath.Glob(r.procFile("T-0001") + "*"); len(files) != 0 {
		t.Fatalf("groups files kept after the lock was released: %v", files)
	}
}

// A relaunched session records no group: the end of a run with a local worktree still scans its cwd.
func TestReapLocalWorktreeWithoutGroupsFile(t *testing.T) {
	r, _ := reapRunner(t)
	wt := t.TempDir()
	p := startFake(t, wt, &syscall.SysProcAttr{Setsid: true}, marked("T-0001"))
	r.reapRun(&Run{Task: "T-0001", Round: 1, State: Failed, Worktree: wt}, "failed")
	if !p.ended(5 * time.Second) {
		t.Fatal("a marked process in the worktree survived a run without a groups file")
	}
	if files, _ := filepath.Glob(r.procFile("T-0001") + "*"); len(files) != 0 {
		t.Fatalf("files kept: %v", files)
	}
}

// A run failed only to wait for the owner's merge is held: its processes stay until it really ends.
func TestReapOwnerMergeHoldKeepsProcesses(t *testing.T) {
	r, _ := reapRunner(t)
	wt := t.TempDir()
	p := startFake(t, wt, &syscall.SysProcAttr{Setsid: true}, marked("T-0001"))
	r.reapRun(&Run{Task: "T-0001", Round: 1, State: Failed, Worktree: wt,
		FailReason: "merge blocked: tier T3 is above T2; the owner merges"}, "failed")
	if p.ended(300 * time.Millisecond) {
		t.Fatal("a run held for the owner's merge lost its process")
	}
}

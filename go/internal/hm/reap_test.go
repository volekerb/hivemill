package hm

import (
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeProc is a child of the test; done closes when it has ended.
type fakeProc struct {
	cmd  *exec.Cmd
	done chan struct{}
}

func startFake(t *testing.T, dir string, attr *syscall.SysProcAttr, env []string) *fakeProc {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Platform sleep binaries can hide their environment on macOS. A Go helper
	// keeps the marker observable, so the test exercises cleanup, not refusal.
	cmd := exec.Command(exe, "-test.run=^TestReapProcessHelper$")
	cmd.Dir, cmd.SysProcAttr, cmd.Env = dir, attr, append(append([]string{}, env...), "HIVEMILL_REAP_TEST_HELPER=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &fakeProc{cmd: cmd, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(p.done) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-p.done })
	// Start returns once the kernel closed the child's close-on-exec fds, before the exec has set up the new
	// environment: /proc/<pid>/environ can still read empty then, so a reap right away would not see the marker.
	// Wait for the marker the child was given (the last entry wins, as exec keeps it), as a real session has it.
	want := ""
	for _, kv := range cmd.Env {
		if v, ok := strings.CutPrefix(kv, runMarkerVar+"="); ok {
			want = v
		}
	}
	for end := time.Now().Add(10 * time.Second); want != "" && procMarker(cmd.Process.Pid) != want; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the helper's run marker %q never became readable", want)
		}
	}
	return p
}

func TestReapProcessHelper(t *testing.T) {
	if os.Getenv("HIVEMILL_REAP_TEST_HELPER") != "1" {
		return
	}
	if ready := os.Getenv("HIVEMILL_REAP_IGNORE_TERM_READY"); ready != "" {
		signal.Ignore(syscall.SIGTERM)
		if err := os.WriteFile(ready, []byte("ready"), 0600); err != nil {
			os.Exit(1)
		}
	}
	time.Sleep(300 * time.Second)
	os.Exit(0)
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
		if err := recordGroup(r.procFile(run.Task), pid, runMarker(run)); err != nil {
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
	_ = recordGroup(r.procFile("T-0001"), p.cmd.Process.Pid, "T-0001/1")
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
	_ = recordGroup(r.procFile("T-0001"), done.cmd.Process.Pid, "T-0001/1")
	_ = recordGroup(r.procFile("T-0002"), live.cmd.Process.Pid, "T-0002/1")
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
	exe, err := os.Executable()
	if err != nil {
		return 1, "", err.Error()
	}
	env := append(r.markEnv(x, os.Environ()), "HIVEMILL_REAP_TEST_HELPER=1")
	return run(10*time.Second, "", "", env, "sh", "-c", `"$1" -test.run=^TestReapProcessHelper$ >/dev/null 2>&1 </dev/null & echo $!`, "reap-helper", exe)
}

func TestReapMarkEnvReplacesInherited(t *testing.T) {
	r, _ := reapRunner(t)
	env := r.markEnv(&Run{Task: "T-0003", Round: 4}, []string{"A=1", runMarkerVar + "=T-9/1", runGroupsVar + "=/x/procs/T-9.groups"})
	got := strings.Join(env, " ")
	if strings.Contains(got, "T-9") || !strings.Contains(got, runMarkerVar+"=T-0003/4") || !strings.Contains(got, r.procFile("T-0003")) {
		t.Fatalf("env: %v", env)
	}
	if markedEnv([]string{runMarkerVar + "=T-00031/4"}, "T-0003/4") || markedEnv(env, "T-0003/1") || !markedEnv(env, "T-0003/4") {
		t.Fatal("markedEnv")
	}
	if none := strings.Join(r.markEnv(nil, []string{"A=1", runMarkerVar + "=T-9/1", runGroupsVar + "=/x"}), " "); none != "A=1" {
		t.Fatalf("no run keeps inherited marks: %s", none)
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
	ready := filepath.Join(t.TempDir(), "ready")
	stubborn := startFake(t, t.TempDir(), &syscall.SysProcAttr{Setpgid: true}, append(marked("T-0001"), "HIVEMILL_REAP_IGNORE_TERM_READY="+ready))
	cmd := stubborn.cmd
	waitFor(t, "helper ignores SIGTERM", func() bool { _, err := os.Stat(ready); return err == nil })
	_ = os.MkdirAll(r.procDir(), 0o700)
	_ = recordGroup(r.procFile("T-0001"), cmd.Process.Pid, "T-0001/1")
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
	if err := recordGroup(file, 99999999, "T-0001/1"); err != nil {
		t.Fatal(err)
	}
	if err := touchGroups(file); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); string(b) != "99999999 - T-0001/1\n" {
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
	if err := recordGroup(r.procFile("T-0001"), 999999, "T-0001/1"); err != nil {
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

func markedAs(marker string) []string { return append(os.Environ(), runMarkerVar+"="+marker) }

// The reap of T-23 round 1 signals only the processes of exactly that run: not T-230 (a task id with T-23 as prefix),
// not round 2 of T-23, even in the same worktree and even when their group is recorded in T-23's groups file. The group
// of round 2 is put back for that round's own reap.
func TestReapExactTaskRound(t *testing.T) {
	r, _ := reapRunner(t)
	wt := t.TempDir()
	own := startFake(t, wt, &syscall.SysProcAttr{Setpgid: true}, markedAs("T-23/1"))
	prefix := startFake(t, wt, &syscall.SysProcAttr{Setpgid: true}, markedAs("T-230/1"))
	later := startFake(t, wt, &syscall.SysProcAttr{Setpgid: true}, markedAs("T-23/2"))
	other := startFake(t, wt, &syscall.SysProcAttr{Setsid: true}, markedAs("T-230/1"))
	_ = os.MkdirAll(r.procDir(), 0o700)
	for _, g := range []struct {
		pid    int
		marker string
	}{{own.cmd.Process.Pid, "T-23/1"}, {prefix.cmd.Process.Pid, "T-23/1"}, {later.cmd.Process.Pid, "T-23/2"}} {
		if err := recordGroup(r.procFile("T-23"), g.pid, g.marker); err != nil {
			t.Fatal(err)
		}
	}
	_ = recordGroup(r.procFile("T-230"), other.cmd.Process.Pid, "T-230/1")
	r.reapRun(&Run{Task: "T-23", Round: 1, Worktree: wt, State: Failed}, "failed")
	if !own.ended(5 * time.Second) {
		t.Fatal("the process of T-23 round 1 still runs")
	}
	if prefix.ended(300*time.Millisecond) || later.ended(0) || other.ended(0) {
		t.Fatal("the reap of T-23 round 1 signalled T-230 or T-23 round 2")
	}
	ev := reapEvents(t, r)
	if len(ev) != 1 || !strings.Contains(ev[0], `"pids":[`+strconv.Itoa(own.cmd.Process.Pid)+`]`) {
		t.Fatalf("run.reaped events: %v", ev)
	}
	b, _ := os.ReadFile(r.procFile("T-23"))
	if f := strings.Fields(string(b)); len(f) != 3 || f[0] != strconv.Itoa(later.cmd.Process.Pid) || f[2] != "T-23/2" {
		t.Fatalf("round 2's group not put back: %q", b)
	}
	if b, _ := os.ReadFile(r.procFile("T-230")); !strings.Contains(string(b), "T-230/1") {
		t.Fatalf("T-230's groups file touched: %q", b)
	}
	for _, c := range []struct {
		env, marker string
		want        bool
	}{{"T-23/1", "T-23/1", true}, {"T-230/1", "T-23/1", false}, {"T-23/12", "T-23/1", false}, {"T-23/2", "T-23/1", false},
		{"T-23/1x", "T-23/1", false}, {"T-23", "T-23", false}} {
		if got := markedEnv([]string{runMarkerVar + "=" + c.env}, c.marker); got != c.want {
			t.Errorf("markedEnv(%s, %s) = %v", c.env, c.marker, got)
		}
	}
	// A task session started in round 1 and resumed for round 2 keeps its round-1 marker: the run's end at round 2
	// takes it from the worktree scan, with round 2's group; T-230 stays.
	warm := startFake(t, wt, &syscall.SysProcAttr{Setpgid: true}, markedAs("T-23/1"))
	r.reapRun(&Run{Task: "T-23", Round: 2, Worktree: wt, State: Merged}, "merged")
	if !warm.ended(5*time.Second) || !later.ended(5*time.Second) {
		t.Fatal("the end at round 2 left the round-1 session's process or round 2's group running")
	}
	if prefix.ended(300*time.Millisecond) || other.ended(0) {
		t.Fatal("the reap of T-23 round 2 signalled T-230")
	}
	for _, c := range []struct {
		m, run string
		want   bool
	}{{"T-23/1", "T-23/2", true}, {"T-23/2", "T-23/2", true}, {"T-23/3", "T-23/2", false}, {"T-230/1", "T-23/2", false},
		{"T-23/01", "T-23/2", false}, {"", "T-23/2", false}} {
		if got := runRound(c.m, c.run); got != c.want {
			t.Errorf("runRound(%s, %s) = %v", c.m, c.run, got)
		}
	}
}

// A new attempt starts its rounds at 1 again: before it starts anything, the old attempt's leftovers of every round
// go, whatever round its record ended at, a held one's too; an active old run is left alone. In the daemon too the
// reap is over (grace and run.reaped) when reapAttempt returns.
func TestReapNewAttemptTakesEarlierRounds(t *testing.T) {
	r, _ := reapRunner(t)
	wt := t.TempDir()
	grouped := startFake(t, wt, &syscall.SysProcAttr{Setpgid: true}, markedAs("T-24/3"))
	stray := startFake(t, wt, &syscall.SysProcAttr{Setpgid: true}, markedAs("T-24/2"))
	_ = os.MkdirAll(r.procDir(), 0o700)
	if err := recordGroup(r.procFile("T-24"), grouped.cmd.Process.Pid, "T-24/3"); err != nil {
		t.Fatal(err)
	}
	r.reapAttempt(&Run{Task: "T-24", Round: 1, Worktree: wt, State: Working})
	if grouped.ended(300*time.Millisecond) || stray.ended(0) {
		t.Fatal("the reap before a new attempt signalled an active run's processes")
	}
	// while another process reaps the task, the new attempt waits up to reapWaitMax, then reports the reap not over
	unlockOther, ok := lockReap(r.procDir(), "T-24")
	if !ok {
		t.Fatal("lock")
	}
	defer func(w time.Duration) { reapWaitMax = w }(reapWaitMax)
	reapWaitMax = 200 * time.Millisecond
	if r.reapAttempt(&Run{Task: "T-24", Round: 1, Worktree: wt, State: Failed}) || grouped.ended(0) {
		t.Fatal("the attempt reap reported over, or signalled, while another process held the task's reap")
	}
	unlockOther()
	r.inDaemon = true
	if !r.reapAttempt(&Run{Task: "T-24", Round: 1, Worktree: wt, State: Held}) {
		t.Fatal("the attempt reap did not report over")
	}
	if ev := reapEvents(t, r); len(ev) != 1 {
		t.Fatalf("the reap of the old attempt was not over when reapAttempt returned: %v", ev)
	}
	if !grouped.ended(5*time.Second) || !stray.ended(5*time.Second) {
		t.Fatal("the old attempt's round 2 or 3 processes still run")
	}
	if b, err := os.ReadFile(r.procFile("T-24")); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		t.Fatalf("the old attempt's groups were put back: %q", b)
	}
	// a line its writer appended to a taken file after the reap read it goes back to the groups file
	taken := r.procFile("T-24") + ".1.reaping"
	if err := os.WriteFile(taken, []byte("11 - T-24/1\n12 - T-24/1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	putBackLate(r.procFile("T-24"), taken, int64(len("11 - T-24/1\n")))
	if b, _ := os.ReadFile(r.procFile("T-24")); string(b) != "12 - T-24/1\n" {
		t.Fatalf("late line not put back: %q", b)
	}
}

// Right before a signal the target's start time and marker are read again: a pid that names another process than the
// one found (reused between scan and signal), or a process whose marker is not the run's, is skipped and named; a
// recorded group whose leader has another start time is skipped by the reap and named in run.reaped.
func TestReapRechecksIdentity(t *testing.T) {
	p := startFake(t, t.TempDir(), &syscall.SysProcAttr{Setpgid: true}, markedAs("T-0001/1"))
	pid := p.cmd.Process.Pid
	start, err := procStart(pid)
	if err != nil || start == "" {
		t.Fatalf("procStart: %q %v", start, err)
	}
	for _, tg := range []target{
		{how: "group", marker: "T-0001/1", start: start + "0"}, // the found process had another start time
		{how: "group", marker: "T-0001/1", start: ""},          // unknown start: fail closed
		{how: "group", marker: "T-0002/1", start: start},       // another run's process
	} {
		failed, skipped := signalTargets(map[int]target{pid: tg}, syscall.SIGTERM)
		if len(failed) != 0 || len(skipped) != 1 || !strings.HasPrefix(skipped[0], strconv.Itoa(pid)+": ") {
			t.Fatalf("%+v: failed %v skipped %v", tg, failed, skipped)
		}
	}
	if p.ended(300 * time.Millisecond) {
		t.Fatal("a process whose identity changed was signalled")
	}
	if _, err := procStart(99999999); err != errProcGone {
		t.Fatalf("procStart of no process: %v", err)
	}

	r, _ := reapRunner(t)
	_ = os.MkdirAll(r.procDir(), 0o700)
	if err := os.WriteFile(r.procFile("T-0001"), []byte(strconv.Itoa(pid)+" "+start+"0 T-0001/1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.reapRun(&Run{Task: "T-0001", Round: 1, State: Failed, Machine: "-"}, "failed")
	if p.ended(300 * time.Millisecond) {
		t.Fatal("a recorded group whose leader start changed was signalled")
	}
	if ev := reapEvents(t, r); len(ev) != 1 || !strings.Contains(ev[0], "id reused") || !strings.Contains(ev[0], `"pids":[]`) {
		t.Fatalf("run.reaped events: %v", ev)
	}

	failed, skipped := signalTargets(map[int]target{pid: {how: "group", marker: "T-0001/1", start: start}}, syscall.SIGTERM)
	if len(failed) != 0 || len(skipped) != 0 || !p.ended(5*time.Second) {
		t.Fatalf("the unchanged process was not signalled: failed %v skipped %v", failed, skipped)
	}
}

package hm

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeBuild makes the running build "aaaaaaaa", records the exec instead of doing it and writes build.json.
func fakeBuild(t *testing.T, r *Runner, installed string) (execs *[][]string, mu *sync.Mutex) {
	t.Helper()
	oldExec, oldBuild := restartExec, runningBuild
	t.Cleanup(func() { restartExec, runningBuild = oldExec, oldBuild })
	runningBuild = func() string { return "aaaaaaaa" }
	mu = &sync.Mutex{}
	execs = &[][]string{}
	restartExec = func(bin string, argv []string, _ []string) error {
		mu.Lock()
		defer mu.Unlock()
		*execs = append(*execs, append([]string{bin}, argv...))
		return nil
	}
	_ = os.MkdirAll(r.Env.StateDir(), 0o755)
	b := `{"installed":"` + installed + `","previous":"","at":"","pending_restart":true}`
	if err := os.WriteFile(filepath.Join(r.Env.StateDir(), "build.json"), []byte(b), 0o644); err != nil {
		t.Fatal(err)
	}
	return execs, mu
}

func eventKinds(t *testing.T, r *Runner, kind string) (n int, data map[string]any) {
	t.Helper()
	evs, err := r.Log.Read()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Event == kind {
			n++
			data = e.Data
		}
	}
	return n, data
}

func TestDaemonRestartsOnNewBuild(t *testing.T) {
	r, s := testRunner(t, "")
	_ = s.SetCfg("pass_interval_s", "3600")
	_ = s.SetCfg("clean_every_min", "off")
	execs, _ := fakeBuild(t, r, strings.Repeat("b", 40))
	if err := r.Daemon(context.Background()); err != nil {
		t.Fatalf("daemon: %v", err)
	}
	if len(*execs) != 1 || (*execs)[0][0] != filepath.Join(r.Env.UserHome, ".local", "bin", "hivemill") {
		t.Fatalf("exec calls: %v", *execs)
	}
	if lockHost(r) != "" {
		t.Errorf("the daemon lock is held at the exec: %q", lockHost(r))
	}
	n, d := eventKinds(t, r, "daemon.restart")
	if n != 1 || d["from"] != "aaaaaaaa" || d["to"] != strings.Repeat("b", 12) {
		t.Errorf("daemon.restart events: %d %v", n, d)
	}

	// the same build: no restart
	execs, _ = fakeBuild(t, r, "aaaaaaaa"+strings.Repeat("c", 32))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.Daemon(ctx); err != nil {
		t.Fatalf("daemon: %v", err)
	}
	if len(*execs) != 0 {
		t.Errorf("same build exec: %v", *execs)
	}
	if n, _ := eventKinds(t, r, "daemon.restart"); n != 1 {
		t.Errorf("daemon.restart events after the same build: %d", n)
	}
}

func TestDaemonRestartWaitsForPass(t *testing.T) {
	r, s := testRunner(t, "")
	_ = s.SetCfg("pass_interval_s", "1")
	_ = s.SetCfg("clean_every_min", "off")
	execs, mu := fakeBuild(t, r, strings.Repeat("b", 40))
	count := func() int { mu.Lock(); defer mu.Unlock(); return len(*execs) }

	// a run in the judge keeps the restart back, and stays an active run for reconcile
	run := &Run{Task: "T-0001", Goal: "G-001", Project: "www", Repo: "zz-test/www", Base: "main", Worktree: t.TempDir(),
		Branch: "factory/t-0001", State: Judging, Round: 1}
	_ = s.PutRun(run)
	if why := r.restartBusy(); why == "" {
		t.Error("a judging run is not in flight")
	}
	run.State = Working
	_ = s.PutRun(run)
	if why := r.restartBusy(); why != "" {
		t.Errorf("busy with a working run: %s", why)
	}

	// a clean in flight keeps the restart back for every pass
	l := r.lock("clean", false)
	if l == nil {
		t.Fatal("clean lock")
	}
	if why := r.restartBusy(); why == "" {
		t.Error("a running clean is not in flight")
	}
	done := make(chan error, 1)
	go func() { done <- r.Daemon(context.Background()) }()
	time.Sleep(2500 * time.Millisecond) // two or more passes
	if n := count(); n != 0 {
		t.Fatalf("restarted %d times during a clean", n)
	}
	select {
	case err := <-done:
		t.Fatalf("daemon stopped during a clean: %v", err)
	default:
	}
	l.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("daemon: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("no restart after the clean ended")
	}
	if n := count(); n != 1 {
		t.Fatalf("exec calls: %d", n)
	}
	// the run is untouched by the restart: reconcile of the next daemon resumes it
	got, err := s.Runs()
	if err != nil || len(got) != 1 || got[0].State != Working {
		t.Errorf("runs after the restart: %v %v", got, err)
	}
}

func TestObsRestartsOnNewBuild(t *testing.T) {
	r, _ := testRunner(t, "")
	execs, mu := fakeBuild(t, r, "aaaaaaaa"+strings.Repeat("c", 32)) // the running build
	var busy sync.Mutex
	isBusy := true
	idle := func() bool { busy.Lock(); defer busy.Unlock(); return !isBusy }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan struct{})
	go func() { r.restartOnNewBuild(ctx, 5*time.Millisecond, idle); close(finished) }()
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	n := len(*execs)
	mu.Unlock()
	if n != 0 {
		t.Fatalf("restarted on the same build: %d", n)
	}
	// a new build while a request is in flight waits; once idle it re-execs
	nb := `{"installed":"` + strings.Repeat("b", 40) + `","pending_restart":true}`
	if err := os.WriteFile(filepath.Join(r.Env.StateDir(), "build.json"), []byte(nb), 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	n = len(*execs)
	mu.Unlock()
	if n != 0 {
		t.Fatalf("restarted with a request in flight: %d", n)
	}
	busy.Lock()
	isBusy = false
	busy.Unlock()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("no restart when idle")
	}
	if k, d := eventKinds(t, r, "obs.restart"); k != 1 || d["to"] != strings.Repeat("b", 12) {
		t.Errorf("obs.restart events: %d %v", k, d)
	}
}

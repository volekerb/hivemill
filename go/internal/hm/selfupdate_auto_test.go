package hm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// autoFix is a daemon runner whose home is a hivemill checkout, with the fake update (resolve and install).
type autoFix struct {
	r        *Runner
	s        *SQLite
	mu       sync.Mutex
	target   string
	inst     string
	installs atomic.Int32
	machines atomic.Int32
	gotTgt   string // the target the last install was handed
	failWith error
	block    chan struct{} // non-nil: the install waits on it
	started  chan struct{} // the install began
}

func newAutoFix(t *testing.T) *autoFix {
	t.Helper()
	r, s := testRunner(t, "")
	for _, d := range []string{".git", "go/cmd/hivemill", "go/cmd/worker-guard"} {
		if err := os.MkdirAll(filepath.Join(r.Env.Home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(r.Env.StateDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	r.Tools.Git = func(string, ...string) (int, string, string) { return 1, "", "" } // merge-base: not an ancestor
	oldRunning := runningBuild
	t.Cleanup(func() { runningBuild = oldRunning })
	f := &autoFix{r: r, s: s, target: suNew, inst: suOld, started: make(chan struct{}, 8)}
	runningBuild = func() string { // the daemon restarted onto each install
		f.mu.Lock()
		defer f.mu.Unlock()
		return short(f.inst)
	}
	oldResolve, oldInstall := suAutoResolve, suAutoInstall
	t.Cleanup(func() { suAutoResolve, suAutoInstall = oldResolve, oldInstall })
	suAutoResolve = func(*Runner, SelfUpdateOpts) (string, string, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.target, f.inst, nil
	}
	oldMachines := suAutoMachines
	t.Cleanup(func() { suAutoMachines = oldMachines })
	suAutoMachines = func(*Runner, string) { f.machines.Add(1) }
	suAutoInstall = func(_ *Runner, o SelfUpdateOpts) error {
		f.installs.Add(1)
		f.started <- struct{}{}
		if f.block != nil {
			<-f.block
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.failWith != nil {
			return f.failWith
		}
		f.gotTgt = o.Target
		f.inst = f.target
		*o.Did = "installed"
		return nil
	}
	return f
}

// tick runs the trigger at now and waits for the attempt it started.
func (f *autoFix) tick(now time.Time) bool {
	ok := f.r.AutoUpdate(context.Background(), now)
	f.r.AutoUpdateWait()
	return ok
}

func (f *autoFix) checks(t *testing.T) []Event { return mainEvents(t, f.r, "update.check") }

func TestAutoUpdate(t *testing.T) {
	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	t.Run("runs once per interval and logs update.check", func(t *testing.T) {
		f := newAutoFix(t)
		if !f.tick(t0) {
			t.Fatal("a newer green main commit must start an update")
		}
		if n := f.installs.Load(); n != 1 {
			t.Fatalf("installs = %d, want 1", n)
		}
		if f.gotTgt != suNew {
			t.Fatalf("install handed target %q, want the checked %q", f.gotTgt, suNew)
		}
		ev := f.checks(t)
		if len(ev) != 1 {
			t.Fatalf("update.check events = %d, want 1", len(ev))
		}
		d := ev[0].Data
		if d["installed"] != short(suOld) || d["target"] != short(suNew) || d["result"] != "installed" {
			t.Fatalf("update.check data = %v", d)
		}
		// main moves again inside the interval: no attempt until update_every_min (15) has passed
		f.mu.Lock()
		f.target = suMid
		f.mu.Unlock()
		if f.tick(t0.Add(14 * time.Minute)) {
			t.Fatal("an attempt inside update_every_min")
		}
		if !f.tick(t0.Add(15 * time.Minute)) {
			t.Fatal("no attempt after update_every_min")
		}
		if n := f.installs.Load(); n != 2 {
			t.Fatalf("installs = %d, want 2", n)
		}
	})

	t.Run("up to date installs nothing", func(t *testing.T) {
		f := newAutoFix(t)
		f.inst = suNew
		f.tick(t0)
		if n := f.installs.Load(); n != 0 {
			t.Fatalf("installs = %d, want 0", n)
		}
		if ev := f.checks(t); len(ev) != 1 || ev[0].Data["result"] != "up to date" {
			t.Fatalf("update.check = %v", ev)
		}
		if n := f.machines.Load(); n != 1 {
			t.Fatalf("machine pushes retried = %d, want 1", n)
		}
	})

	t.Run("custom interval", func(t *testing.T) {
		f := newAutoFix(t)
		_ = f.s.SetCfg("update_every_min", "60")
		f.tick(t0)
		if f.tick(t0.Add(30 * time.Minute)) {
			t.Fatal("update_every_min 60: an attempt after 30 minutes")
		}
		if !f.tick(t0.Add(60 * time.Minute)) {
			t.Fatal("update_every_min 60: no attempt after 60 minutes")
		}
	})

	never := map[string]func(t *testing.T, f *autoFix){
		"drain on": func(t *testing.T, f *autoFix) {
			if err := f.r.SetDrain(true); err != nil {
				t.Fatal(err)
			}
		},
		"update_every_min 0": func(t *testing.T, f *autoFix) { _ = f.s.SetCfg("update_every_min", "0") },
		"pending rollback": func(t *testing.T, f *autoFix) {
			if err := writeBuildRecord(f.r.Env.StateDir(), BuildRecord{Installed: suMid, Previous: suOld, PendingRestart: true}); err != nil {
				t.Fatal(err)
			}
		},
		"home not a hivemill checkout": func(t *testing.T, f *autoFix) {
			_ = os.RemoveAll(filepath.Join(f.r.Env.Home, "go"))
		},
	}
	for name, set := range never {
		t.Run("never with "+name, func(t *testing.T) {
			f := newAutoFix(t)
			set(t, f)
			if f.tick(t0) {
				t.Fatal("an update started")
			}
			if n := f.installs.Load(); n != 0 {
				t.Fatalf("installs = %d, want 0", n)
			}
			if ev := f.checks(t); len(ev) != 0 {
				t.Fatalf("update.check logged: %v", ev)
			}
		})
	}

	t.Run("a dev or modified installed build is left alone", func(t *testing.T) {
		f := newAutoFix(t)
		f.inst = ""
		f.tick(t0)
		if n := f.installs.Load(); n != 0 {
			t.Fatalf("installs = %d, want 0", n)
		}
		if ev := f.checks(t); len(ev) != 1 || ev[0].Data["result"] != "skipped: installed build unknown or modified" {
			t.Fatalf("update.check = %v", ev)
		}
	})

	t.Run("a daemon not running the installed build is left alone", func(t *testing.T) {
		f := newAutoFix(t)
		runningBuild = func() string { return "dev" }
		f.tick(t0)
		if n := f.installs.Load(); n != 0 {
			t.Fatalf("installs = %d, want 0", n)
		}
		if ev := f.checks(t); len(ev) != 1 || ev[0].Data["result"] != "skipped: the daemon does not run the installed build" {
			t.Fatalf("update.check = %v", ev)
		}
	})

	t.Run("a stopped daemon's attempt is told to stop", func(t *testing.T) {
		f := newAutoFix(t)
		ctx, cancel := context.WithCancel(context.Background())
		var stop func() bool
		suAutoInstall = func(_ *Runner, o SelfUpdateOpts) error { stop = o.Stop; return nil }
		f.r.AutoUpdate(ctx, t0)
		f.r.AutoUpdateWait()
		if stop == nil || stop() {
			t.Fatal("a live daemon's attempt must not be stopped")
		}
		cancel()
		if !stop() {
			t.Fatal("a cancelled daemon context must stop the attempt")
		}
	})

	t.Run("a stopping daemon starts no attempt", func(t *testing.T) {
		f := newAutoFix(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if f.r.AutoUpdate(ctx, t0) {
			t.Fatal("an update started after the daemon was told to stop")
		}
		f.r.AutoUpdateWait()
		if n := f.installs.Load(); n != 0 {
			t.Fatalf("installs = %d, want 0", n)
		}
		if ev := f.checks(t); len(ev) != 0 {
			t.Fatalf("update.check logged: %v", ev)
		}
	})

	t.Run("a commit marked bad is skipped", func(t *testing.T) {
		f := newAutoFix(t)
		_ = writeBuildRecord(f.r.Env.StateDir(), BuildRecord{Installed: suOld, Bad: []string{suNew}})
		f.tick(t0)
		if n := f.installs.Load(); n != 0 {
			t.Fatalf("installs = %d, want 0", n)
		}
		if ev := f.checks(t); len(ev) != 1 || ev[0].Data["result"] != "skipped: marked bad" {
			t.Fatalf("update.check = %v", ev)
		}
	})
}

func TestAutoUpdateOnce(t *testing.T) {
	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	t.Run("two updates never run at once", func(t *testing.T) {
		f := newAutoFix(t)
		f.block = make(chan struct{})
		if !f.r.AutoUpdate(context.Background(), t0) {
			t.Fatal("first trigger did not start")
		}
		<-f.started
		// past the interval while the first still runs: no second in this process
		if f.r.AutoUpdate(context.Background(), t0.Add(time.Hour)) {
			t.Fatal("a second update started beside the first")
		}
		// another process (a second runner on the same home) finds the lock file held
		other := &Runner{Env: f.r.Env, Store: f.s, Tools: f.r.Tools, Log: f.r.Log, Out: f.r.Out}
		if !other.AutoUpdate(context.Background(), t0) {
			t.Fatal("the other runner did not try")
		}
		other.AutoUpdateWait()
		close(f.block)
		f.r.AutoUpdateWait()
		if n := f.installs.Load(); n != 1 {
			t.Fatalf("installs = %d, want 1", n)
		}
		if _, err := os.Stat(filepath.Join(f.r.Env.StateDir(), "auto-update.lock")); err != nil {
			t.Fatalf("lock file under state/hivemill: %v", err)
		}
		busy := false
		for _, e := range f.checks(t) {
			if e.Data["result"] == "busy: another update runs" {
				busy = true
			}
		}
		if !busy {
			t.Fatalf("the locked-out attempt logged no busy check: %v", f.checks(t))
		}
	})

	t.Run("a failed commit is tried once", func(t *testing.T) {
		f := newAutoFix(t)
		f.failWith = suBuildErr{suStep("build", os.ErrInvalid)}
		f.tick(t0)
		f.tick(t0.Add(15 * time.Minute))
		f.tick(t0.Add(30 * time.Minute))
		if n := f.installs.Load(); n != 1 {
			t.Fatalf("installs of the failed commit = %d, want 1", n)
		}
		ev := f.checks(t)
		if len(ev) != 3 || ev[1].Data["result"] != "skipped: failed before" {
			t.Fatalf("update.check = %v", ev)
		}
		// a newer green commit is tried, and its success clears the failed mark
		f.mu.Lock()
		f.target, f.failWith = suMid, nil
		f.mu.Unlock()
		f.tick(t0.Add(45 * time.Minute))
		if n := f.installs.Load(); n != 2 {
			t.Fatalf("installs after a newer commit = %d, want 2", n)
		}
		if _, err := os.Stat(suAutoFailed(f.r.Env.StateDir())); !os.IsNotExist(err) {
			t.Fatalf("failed mark kept after a good install: %v", err)
		}
	})
}

func TestAutoUpdateOnceRetriesOtherErrors(t *testing.T) {
	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	f := newAutoFix(t)
	f.failWith = suStep("build", errors.New("another update is running")) // a held update.lock, not a broken build
	f.tick(t0)
	f.tick(t0.Add(15 * time.Minute))
	if n := f.installs.Load(); n != 2 {
		t.Fatalf("installs = %d, want 2: only a failed build or smoke blocks a commit", n)
	}
	if _, err := os.Stat(suAutoFailed(f.r.Env.StateDir())); !os.IsNotExist(err) {
		t.Fatalf("a lock error marked the commit failed: %v", err)
	}
}

func TestSelfUpdateTargetAndStop(t *testing.T) {
	f := newSuFix(t, suOld)
	var did string
	// a stopping daemon: the update ends before the build and installs nothing
	err := f.r.SelfUpdate(SelfUpdateOpts{BinDir: f.bin, LibDir: f.lib, Target: suMid, Stop: func() bool { return true }, Did: &did})
	if err != nil || did != "stopped" {
		t.Fatalf("stop: err %v, did %q", err, did)
	}
	for _, c := range f.calls {
		if strings.Contains(c, " build ") || strings.HasPrefix(c, "git fetch") {
			t.Fatalf("a stopped update with a target ran %q", c)
		}
	}
	if a, _ := f.installedBytes(t); a != "old-hm" {
		t.Fatalf("a stopped update swapped the binary: %q", a)
	}
	// a failed build is a suBuildErr: the daemon does not try the commit again
	f.buildRC = 1
	if err := f.r.SelfUpdate(SelfUpdateOpts{BinDir: f.bin, LibDir: f.lib, Target: suMid}); !errors.Is(err, errSuBuild) {
		t.Fatalf("failed build: %v, want errSuBuild", err)
	}
	// a build killed by the daemon's stop is not the commit's failure
	checks, did := 0, ""
	stopAfterBuild := func() bool { checks++; return checks > 1 } // live until the build has started
	if err := f.r.SelfUpdate(SelfUpdateOpts{BinDir: f.bin, LibDir: f.lib, Target: suMid, Stop: stopAfterBuild, Did: &did}); err != nil || did != "stopped" {
		t.Fatalf("stopped build: err %v, did %q, want nil and stopped", err, did)
	}
	f.buildRC = 0
	did = ""
	if err := f.r.SelfUpdate(SelfUpdateOpts{BinDir: f.bin, LibDir: f.lib, Target: suMid, Did: &did}); err != nil || did != "installed" {
		t.Fatalf("install: err %v, did %q", err, did)
	}
}

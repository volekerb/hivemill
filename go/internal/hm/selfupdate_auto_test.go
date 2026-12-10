package hm

import (
	"os"
	"path/filepath"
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
	f := &autoFix{r: r, s: s, target: suNew, inst: suOld, started: make(chan struct{}, 8)}
	oldResolve, oldInstall := suAutoResolve, suAutoInstall
	t.Cleanup(func() { suAutoResolve, suAutoInstall = oldResolve, oldInstall })
	suAutoResolve = func(*Runner, SelfUpdateOpts) (string, string, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.target, f.inst, nil
	}
	suAutoInstall = func(*Runner, SelfUpdateOpts) error {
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
		f.inst = f.target
		return nil
	}
	return f
}

// tick runs the trigger at now and waits for the attempt it started.
func (f *autoFix) tick(now time.Time) bool {
	ok := f.r.AutoUpdate(now)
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
		if !f.r.AutoUpdate(t0) {
			t.Fatal("first trigger did not start")
		}
		<-f.started
		// past the interval while the first still runs: no second in this process
		if f.r.AutoUpdate(t0.Add(time.Hour)) {
			t.Fatal("a second update started beside the first")
		}
		// another process (a second runner on the same home) finds the lock file held
		other := &Runner{Env: f.r.Env, Store: f.s, Tools: f.r.Tools, Log: f.r.Log, Out: f.r.Out}
		if !other.AutoUpdate(t0) {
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
		f.failWith = suStep("build", os.ErrInvalid)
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

package hm

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// restartEnv carries the build a process was re-exec'd for, so a binary that does not report it never restarts in a loop.
const restartEnv = "HIVEMILL_RESTARTED_FOR"

// Test seams: the exec that replaces the process, and the commit this binary was built from.
var (
	restartExec  = syscall.Exec
	runningBuild = buildVersion
)

// newBuild is the installed commit (from state/hivemill/build.json) when it differs from the running build ("" = none).
// A binary without a commit ("dev") never restarts: it cannot tell the builds apart.
func (r *Runner) newBuild() string {
	cur := runningBuild()
	if cur == "dev" || cur == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(r.Env.StateDir(), "build.json"))
	if err != nil {
		return ""
	}
	var rec BuildRecord
	if json.Unmarshal(b, &rec) != nil || rec.Installed == "" || strings.HasPrefix(rec.Installed, cur) {
		return ""
	}
	if os.Getenv(restartEnv) == rec.Installed { // already re-exec'd for this build: the installed binary reports another one
		return ""
	}
	return rec.Installed
}

// restartBusy says what keeps the daemon from restarting now ("" = nothing): a gate or CI job, a clean, a judge or a
// merge of a run. Task sessions are not counted: they run outside the daemon and reconcile picks them up again.
func (r *Runner) restartBusy() string {
	if why := r.gateRunning(""); why != "" {
		return why
	}
	if lockHeld(filepath.Join(r.Env.StateDir(), "locks", "clean.lock")) {
		return "a clean runs"
	}
	runs, err := r.Store.Runs()
	if err != nil {
		return "the runs cannot be read"
	}
	for _, x := range runs {
		if x.State == Judging || x.State == Judged || x.State == Merging {
			return "the judge or merge of " + x.Task + " is in flight"
		}
	}
	return ""
}

// execInstalled logs <kind>.restart and replaces this process with the installed binary, with the same arguments.
// It returns only when the exec failed.
func (r *Runner) execInstalled(kind, to string) error {
	bin := filepath.Join(r.Env.UserHome, ".local", "bin", "hivemill")
	_ = r.Log.Emit(kind+".restart", nil, Event{Data: map[string]any{"from": runningBuild(), "to": short(to)}})
	r.printf("%s: restarting on build %s (running %s)\n", kind, short(to), runningBuild())
	return restartExec(bin, os.Args, append(os.Environ(), restartEnv+"="+to))
}

// reqTracker counts the connections of the obs server that are serving a request.
type reqTracker struct {
	mu     sync.Mutex
	active map[net.Conn]bool
	watch  func(context.Context) // started once the server listens
}

func (t *reqTracker) connState(c net.Conn, s http.ConnState) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.active == nil {
		t.active = map[net.Conn]bool{}
	}
	if s == http.StateActive {
		t.active[c] = true
	} else {
		delete(t.active, c)
	}
}

func (t *reqTracker) idle() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.active) == 0
}

// restartOnNewBuild checks build.json every tick and re-execs the installed binary once a new build is there and idle()
// holds. It returns when ctx ends (a real exec never returns; after a failed one it keeps polling).
func (r *Runner) restartOnNewBuild(ctx context.Context, tick time.Duration, idle func() bool) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(tick):
		}
		if ctx.Err() != nil {
			return
		}
		if to := r.newBuild(); to != "" && idle() {
			if err := r.execInstalled("obs", to); err == nil {
				return // only a fake exec returns nil
			} else { // keep polling: a later install may fix it
				r.printf("obs restart: %v\n", err)
			}
		}
	}
}

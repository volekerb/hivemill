package remotegate

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

type runningGate struct {
	cmd    *exec.Cmd
	done   chan error
	log    string
	waited bool
}

func startGate(t *testing.T, f *fixture) *runningGate {
	t.Helper()
	log := filepath.Join(f.home, "gate-output")
	out, err := os.Create(log)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", filepath.Join(f.root, "ci/remote_gate.sh"))
	cmd.Dir, cmd.Env = f.repo, f.environment()
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		out.Close()
		t.Fatal(err)
	}
	g := &runningGate{cmd: cmd, done: make(chan error, 1), log: log}
	go func() { g.done <- cmd.Wait(); out.Close() }()
	t.Cleanup(func() {
		if !g.waited {
			select {
			case <-g.done:
			default:
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
				select {
				case <-g.done:
				case <-time.After(15 * time.Second):
					_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
					<-g.done
				}
			}
		}
	})
	return g
}
func (g *runningGate) output() string { b, _ := os.ReadFile(g.log); return string(b) }
func waitGateCondition(t *testing.T, g *runningGate, check func() bool) {
	t.Helper()
	for until := time.Now().Add(30 * time.Second); time.Now().Before(until); {
		if check() {
			return
		}
		select {
		case err := <-g.done:
			g.waited = true
			t.Fatalf("gate ended before condition: %v\n%s", err, g.output())
		default:
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("condition timed out:\n%s", g.output())
}
func (g *runningGate) finish(t *testing.T) {
	t.Helper()
	select {
	case err := <-g.done:
		g.waited = true
		if err == nil {
			t.Fatalf("failing fixture passed: %s", g.output())
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("gate failed to exit: %s", g.output())
	}
}
func gateRun(g *runningGate) string {
	m := regexp.MustCompile(` dir ((?:/var)?/tmp/fg-[A-Za-z0-9]{6}) `).FindStringSubmatch(g.output())
	if len(m) == 2 {
		return m[1]
	}
	return ""
}
func lifetimeFixture(t *testing.T, sleep bool) (*fixture, string) {
	f := runtimeFixture(t)
	mark := filepath.Join(f.home, "project-started")
	pause := ""
	if sleep {
		pause = "sleep 120"
	}
	f.write(filepath.Join(f.home, ".local/go/bin/go"), fmt.Sprintf(`#!/bin/bash
case "$*" in *gate-supervisor*) GOCACHE=%q exec %q "$@" ;; esac
printf 'started\n' > %q
%s
exit 7
`, goBuildCache(t), filepath.Join(runtime.GOROOT(), "bin/go"), mark, pause), 0700)
	return f, mark
}
func TestTransportCancellationCleansRun(t *testing.T) {
	f, mark := lifetimeFixture(t, true)
	g := startGate(t, f)
	waitGateCondition(t, g, func() bool { _, err := os.Stat(mark); return err == nil })
	run := gateRun(g)
	if run == "" {
		t.Fatalf("missing run: %s", g.output())
	}
	if err := syscall.Kill(-g.cmd.Process.Pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	g.finish(t)
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until); {
		if _, err := os.Stat(run); os.IsNotExist(err) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("cancelled gate left run directory %s", run)
}
func TestTransportWaitsForLockThenRuns(t *testing.T) {
	f, mark := lifetimeFixture(t, false)
	lockPath := filepath.Join(f.home, "factory-gate/.lock")
	f.write(lockPath, "", 0600)
	lock, err := os.OpenFile(lockPath, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	before, _ := lock.Stat()
	g := startGate(t, f)
	waitGateCondition(t, g, func() bool {
		run := gateRun(g)
		if run == "" {
			return false
		}
		paths, _ := filepath.Glob("/proc/[0-9]*/exe")
		for _, p := range paths {
			if exe, _ := os.Readlink(p); exe == run+"/gate-supervisor" {
				return true
			}
		}
		return false
	})
	time.Sleep(150 * time.Millisecond)
	if _, err := os.Stat(mark); !os.IsNotExist(err) {
		t.Fatalf("project ran while lock held: %v", err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	g.finish(t)
	if _, err := os.Stat(mark); err != nil {
		t.Fatalf("project did not run after unlock: %v", err)
	}
	current, err := os.Stat(lockPath)
	if err != nil || !os.SameFile(before, current) {
		t.Fatal("lock inode changed")
	}
	run := gateRun(g)
	if run == "" {
		t.Fatalf("missing run: %s", g.output())
	}
	if _, err := os.Stat(run); !os.IsNotExist(err) {
		t.Fatalf("run not cleaned: %v", err)
	}
	if !strings.Contains(g.output(), "remote-gate-driver: FAIL") {
		t.Fatal(g.output())
	}
}

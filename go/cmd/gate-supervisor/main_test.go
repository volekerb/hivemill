package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestParseProcessIdentity(t *testing.T) {
	fields := make([]string, 20)
	for i := range fields {
		fields[i] = "0"
	}
	fields[0], fields[1], fields[2], fields[19] = "S", "4", "17", "123"
	text := "17 (name with ) spaces) " + strings.Join(fields, " ")
	p, err := parseProc(17, text)
	if err != nil || p.parent != 4 || p.group != 17 || p.start != "123" {
		t.Fatalf("%+v %v", p, err)
	}
	for _, bad := range []string{"", "1 (x) S 1", "1 x S 1"} {
		if _, err := parseProc(1, bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func linuxOnly(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("Linux process and lock integration")
	}
}
func waitFile(t *testing.T, path string) {
	t.Helper()
	for until := time.Now().Add(3 * time.Second); time.Now().Before(until); {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("missing %s", path)
}
func waitCode(t *testing.T, ch <-chan int, want int) {
	t.Helper()
	select {
	case code := <-ch:
		if code != want {
			t.Fatalf("code=%d want %d", code, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("supervisor did not finish")
	}
}

func TestTimeoutStopsGroupBeforeNextGate(t *testing.T) {
	linuxOnly(t)
	root := t.TempDir()
	lock := filepath.Join(root, "lock")
	ready := filepath.Join(root, "ready")
	next := filepath.Join(root, "next")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := make(chan int, 1)
	go func() {
		first <- testSupervise(ctx, root, lock, 300*time.Millisecond, nil, []string{"bash", "-c", fmt.Sprintf("trap '' TERM; echo $$ > %q; while :; do sleep 1; done", ready)})
	}()
	waitFile(t, ready)
	second := make(chan int, 1)
	go func() {
		second <- testSupervise(ctx, root, lock, time.Second, nil, []string{"bash", "-c", fmt.Sprintf("echo started > %q", next)})
	}()
	time.Sleep(100 * time.Millisecond)
	if _, err := os.Stat(next); err == nil {
		t.Fatal("second gate overlapped first")
	}
	waitCode(t, first, 124)
	waitCode(t, second, 0)
	waitFile(t, next)
}

func TestWaitingGateCancellationDoesNotBreakLock(t *testing.T) {
	linuxOnly(t)
	root := t.TempDir()
	lock := filepath.Join(root, "lock")
	ready := filepath.Join(root, "ready")
	marker := filepath.Join(root, "marker")
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	first := make(chan int, 1)
	go func() {
		first <- testSupervise(ctx, root, lock, 10*time.Second, nil, []string{"bash", "-c", fmt.Sprintf("echo ready > %q; exec sleep 60", ready)})
	}()
	waitFile(t, ready)
	before, err := os.Stat(lock)
	if err != nil {
		t.Fatal(err)
	}
	waiting, cancel := context.WithCancel(context.Background())
	second := make(chan int, 1)
	go func() {
		second <- testSupervise(waiting, root, lock, time.Second, nil, []string{"bash", "-c", fmt.Sprintf("echo bad > %q", marker)})
	}()
	cancel()
	waitCode(t, second, 143)
	after, err := os.Stat(lock)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("lock inode changed")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("cancelled gate ran")
	}
	stop()
	waitCode(t, first, 143)
}

func TestRemovedRunDirectoryStopsGate(t *testing.T) {
	linuxOnly(t)
	root := t.TempDir()
	run := filepath.Join(root, "run")
	os.Mkdir(run, 0700)
	ready := filepath.Join(root, "ready")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan int, 1)
	go func() {
		result <- testSupervise(ctx, run, filepath.Join(root, "lock"), 10*time.Second, nil, []string{"bash", "-c", fmt.Sprintf("echo ready > %q; exec sleep 60", ready)})
	}()
	waitFile(t, ready)
	if err := os.Remove(run); err != nil {
		t.Fatal(err)
	}
	waitCode(t, result, 143)
}

func TestWatchedIdentityCannotBeReused(t *testing.T) {
	linuxOnly(t)
	p, err := readProc(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if gone(p) {
		t.Fatal("current process reported gone")
	}
	p.start = "different"
	if !gone(p) {
		t.Fatal("reused identity accepted")
	}
}

func TestNormalExitKillsLeftoverGroup(t *testing.T) {
	linuxOnly(t)
	root := t.TempDir()
	pidfile := filepath.Join(root, "pid")
	code := testSupervise(context.Background(), root, filepath.Join(root, "lock"), time.Second, nil, []string{"bash", "-c", fmt.Sprintf("echo $$ > %q; sleep 60 & exit 7", pidfile)})
	if code != 7 {
		t.Fatalf("exit code %d", code)
	}
	b, _ := os.ReadFile(pidfile)
	var pid int
	fmt.Sscan(strings.TrimSpace(string(b)), &pid)
	if pid < 2 || groupAlive(pid) {
		t.Fatal("leftover group survived")
	}
}

func TestEscapedChildMustNotOutliveGate(t *testing.T) {
	linuxOnly(t)
	root := t.TempDir()
	pidfile := filepath.Join(root, "escaped")
	// A gate can launch a new session; that process must not retain the inherited
	// lock forever after the gate leader exits.
	command := fmt.Sprintf("setsid bash -c 'echo $$ > \"$1\"; exec sleep 60' child %q & while [ ! -s %q ]; do sleep 0.01; done", pidfile, pidfile)
	code := testSupervise(context.Background(), root, filepath.Join(root, "lock"), time.Second, nil, []string{"bash", "-c", command})
	b, err := os.ReadFile(pidfile)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	fmt.Sscan(strings.TrimSpace(string(b)), &pid)
	if pid < 2 {
		t.Fatal("missing escaped child identity")
	}
	p, err := readProc(pid)
	if err == nil {
		t.Cleanup(func() {
			current, e := readProc(pid)
			if e == nil && current.start == p.start {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		})
	}
	if code != 0 {
		t.Fatalf("unexpected gate exit %d", code)
	}
	if err == nil && p.state != "Z" && p.state != "X" {
		t.Fatal("escaped child survived gate and may retain its lock")
	}
}

// Each supervisor owns its own process: subreaper adoption must never mix jobs
// from two supervisors inside the test process.
type testIdentity struct {
	PID   int
	Start string
}

type testConfig struct {
	Run, Lock string
	Limit     time.Duration
	Watch     []testIdentity
	Args      []string
}

func testSupervise(ctx context.Context, runDir, lock string, limit time.Duration, watch []proc, args []string) int {
	var identities []testIdentity
	for _, p := range watch {
		identities = append(identities, testIdentity{p.pid, p.start})
	}
	b, _ := json.Marshal(testConfig{runDir, lock, limit, identities, args})
	cmd := exec.Command(os.Args[0], "-test.run=^TestSupervisorProcess$")
	cmd.Env = append(os.Environ(), "HM_SUPERVISOR_TEST="+string(b))
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	ready, writer, err := os.Pipe()
	if err != nil {
		return 1
	}
	defer ready.Close()
	cmd.ExtraFiles = []*os.File{writer}
	if err := cmd.Start(); err != nil {
		writer.Close()
		return 1
	}
	writer.Close()
	var signalReady [1]byte
	if _, err := ready.Read(signalReady[:]); err != nil {
		_ = cmd.Wait()
		return 1
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	err = nil
	select {
	case err = <-done:
	case <-ctx.Done():
		_ = cmd.Process.Signal(syscall.SIGTERM)
		err = <-done
	}
	if err == nil {
		return 0
	}
	if exit, ok := err.(*exec.ExitError); ok {
		return exit.ExitCode()
	}
	return 1
}
func TestSupervisorProcess(t *testing.T) {
	raw := os.Getenv("HM_SUPERVISOR_TEST")
	if raw == "" {
		return
	}
	var cfg testConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		os.Exit(2)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	ready := os.NewFile(3, "supervisor-ready")
	_, _ = ready.Write([]byte{1})
	ready.Close()
	var watch []proc
	for _, p := range cfg.Watch {
		watch = append(watch, proc{pid: p.PID, start: p.Start})
	}
	os.Exit(supervise(ctx, cfg.Run, cfg.Lock, cfg.Limit, watch, cfg.Args))
}

func TestDriverQueuedRunRemoval(t *testing.T) {
	linuxOnly(t)
	root := t.TempDir()
	home := filepath.Join(root, "home")
	run := filepath.Join(root, "fg-testxx")
	trusted := filepath.Join(run, "trusted", "go", "cmd", "gate-supervisor")
	for _, dir := range []string{trusted, filepath.Join(run, "head"), filepath.Join(run, "base"), filepath.Join(home, ".local"), filepath.Join(home, "factory-gate")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(runtime.GOROOT(), filepath.Join(home, ".local", "go")); err != nil {
		t.Fatal(err)
	}
	sources, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range sources {
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(trusted, src), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	driver, err := filepath.Abs("../../../ci/remote_gate_driver.sh")
	if err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(home, "factory-gate", ".lock")
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	identity, _ := lock.Stat()
	cache, err := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "env", "GOCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", driver, run, "a", "b", "1")
	cmd.Env = append(os.Environ(), "HOME="+home, "GOCACHE="+strings.TrimSpace(string(cache)))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		if !waited {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Wait()
		}
	}()
	launched := false
	for until := time.Now().Add(20 * time.Second); time.Now().Before(until); {
		executable, _ := os.Readlink(fmt.Sprintf("/proc/%d/exe", cmd.Process.Pid))
		if executable == filepath.Join(run, "gate-supervisor") {
			launched = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !launched {
		t.Fatal("driver did not launch native supervisor")
	}
	// The held lock ensures no build/test step has started. Removing its queued run
	// must end the actual driver without touching another holder's lock inode.
	time.Sleep(100 * time.Millisecond)
	if err := os.RemoveAll(run); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		waited = true
		exit, ok := err.(*exec.ExitError)
		if !ok || exit.ExitCode() != 143 {
			t.Fatalf("driver exit: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("queued driver did not exit")
	}
	current, err := os.Stat(lockPath)
	if err != nil || !os.SameFile(identity, current) {
		t.Fatal("lock inode replaced")
	}
}

func TestCallerDeathStopsGate(t *testing.T) {
	linuxOnly(t)
	caller := exec.Command("sleep", "60")
	if err := caller.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = caller.Process.Kill(); _ = caller.Wait() }()
	identity, err := readProc(caller.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	ready := filepath.Join(root, "ready")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		done <- testSupervise(ctx, root, filepath.Join(root, "lock"), 10*time.Second, []proc{identity}, []string{"bash", "-c", fmt.Sprintf("echo ready > %q; exec sleep 60", ready)})
	}()
	waitFile(t, ready)
	if err := caller.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	waitCode(t, done, 143)
}

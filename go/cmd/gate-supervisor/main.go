// Command gate-supervisor owns a Linux remote gate's lock and process lifetime.
// It never unlinks a held lock or signals an unrelated recorded PID.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type proc struct {
	pid, parent, group int
	start              string
	state              string
}

func parseProc(pid int, text string) (proc, error) {
	end := strings.LastIndex(text, ") ")
	if end < 0 {
		return proc{}, errors.New("malformed process stat")
	}
	f := strings.Fields(text[end+2:])
	if len(f) < 20 {
		return proc{}, errors.New("short process stat")
	}
	parent, e1 := strconv.Atoi(f[1])
	group, e2 := strconv.Atoi(f[2])
	if e1 != nil || e2 != nil {
		return proc{}, errors.New("invalid process identity")
	}
	return proc{pid, parent, group, f[19], f[0]}, nil
}

func readProc(pid int) (proc, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return proc{}, err
	}
	return parseProc(pid, string(b))
}

func gone(w proc) bool {
	p, err := readProc(w.pid)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	// An unreadable identity does not authorize declaring a live process dead.
	return err == nil && (p.start != w.start || p.state == "Z" || p.state == "X")
}

func groupAlive(id int) bool {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return true
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		p, err := readProc(pid)
		if err == nil && p.group == id && p.state != "Z" && p.state != "X" {
			return true
		}
	}
	return false
}

func stopGroup(leader proc) {
	signalGroup := func(sig syscall.Signal) {
		p, err := readProc(leader.pid)
		if err == nil && p.start != leader.start {
			return
		} // never signal a reused leader PID
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return
		}
		_ = syscall.Kill(-leader.pid, sig)
	}
	signalGroup(syscall.SIGTERM)
	end := time.Now().Add(time.Second)
	for groupAlive(leader.pid) && time.Now().Before(end) {
		time.Sleep(20 * time.Millisecond)
	}
	signalGroup(syscall.SIGKILL)
	// Keep the lock if the kernel has not ended a group member yet (e.g. uninterruptible I/O).
	for groupAlive(leader.pid) {
		time.Sleep(100 * time.Millisecond)
	}
}

func supervise(ctx context.Context, runDir, lockPath string, limit time.Duration, watch []proc, argv []string) int {
	if runtime.GOOS != "linux" {
		fmt.Fprintln(os.Stderr, "gate-supervisor requires Linux")
		return 2
	}
	if err := enableSubreaper(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	info, err := os.Stat(runDir)
	if err != nil || !info.IsDir() || limit <= 0 || len(argv) == 0 {
		return 2
	}
	if err := os.MkdirAll(filepath.Dir(lockPath), 0700); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer lock.Close()
	if info, err := lock.Stat(); err != nil || !info.Mode().IsRegular() {
		return 1
	}
	cancelled := func() bool {
		if ctx.Err() != nil {
			return true
		}
		if _, err := os.Stat(runDir); errors.Is(err, os.ErrNotExist) {
			return true
		}
		for _, w := range watch {
			if gone(w) {
				return true
			}
		}
		return false
	}
	for {
		if cancelled() {
			return 143
		}
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EAGAIN {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		time.Sleep(100 * time.Millisecond)
	}
	// The child inherits the lock deliberately: if this supervisor is killed abruptly,
	// surviving work still excludes another gate instead of appearing unlocked.
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.ExtraFiles = []*os.File{lock}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	leader, err := readProc(cmd.Process.Pid)
	if err != nil {
		// Wait has not reaped the child: its PID cannot yet have been reused.
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
		stopAdoptedChildren()
		return 1
	}
	finished := make(chan error, 1)
	go func() { finished <- cmd.Wait() }()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	code := 0
	done := false
	reaped := false
	for !done {
		select {
		case err := <-finished:
			done = true
			reaped = true
			if err != nil {
				var exit *exec.ExitError
				if errors.As(err, &exit) {
					code = exit.ExitCode()
				} else {
					code = 1
				}
			}
		case <-deadline.C:
			code = 124
			done = true
		case <-ctx.Done():
			code = 143
			done = true
		case <-ticker.C:
			if cancelled() {
				code = 143
				done = true
			}
		}
	}
	stopGroup(leader)
	if !reaped {
		<-finished
	}
	stopAdoptedChildren()
	if code < 0 {
		code = 1
	}
	return code
}

func main() {
	runDir := flag.String("run-dir", "", "existing run directory")
	lock := flag.String("lock", "", "persistent lock file")
	seconds := flag.Int("timeout", 3600, "execution timeout in seconds (queue time excluded)")
	cleanup := flag.Bool("cleanup", false, "remove the owned fg-XXXXXX run directory after stopping descendants")
	watchPID := flag.Int("watch-pid", 0, "additional caller PID to watch")
	flag.Parse()
	if *runDir == "" || *lock == "" || *seconds <= 0 || len(flag.Args()) == 0 {
		flag.Usage()
		os.Exit(2)
	}
	if *cleanup {
		name := filepath.Base(*runDir)
		if !filepath.IsAbs(*runDir) || len(name) != 9 || !strings.HasPrefix(name, "fg-") || strings.ContainsAny(name[3:], "./\\") {
			fmt.Fprintln(os.Stderr, "refusing cleanup of non-run directory")
			os.Exit(2)
		}
	}
	var watch []proc
	for _, pid := range []int{os.Getppid(), *watchPID} {
		if pid <= 1 {
			continue
		}
		p, err := readProc(pid)
		if err != nil {
			fmt.Fprintln(os.Stderr, "cannot identify watched process:", err)
			os.Exit(1)
		}
		watch = append(watch, p)
	}
	// A remote SSH shell can outlive a disconnected transport; also watch its
	// nearest sshd ancestor. Local mode watches the explicit client script instead.
	if *watchPID == 0 {
		for pid := os.Getppid(); pid > 1; {
			p, err := readProc(pid)
			if err != nil {
				break
			}
			comm, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
			if strings.HasPrefix(strings.TrimSpace(string(comm)), "sshd") {
				watch = append(watch, p)
				break
			}
			pid = p.parent
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer cancel()
	code := supervise(ctx, *runDir, *lock, time.Duration(*seconds)*time.Second, watch, flag.Args())
	if *cleanup {
		if err := os.RemoveAll(*runDir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			if code == 0 {
				code = 1
			}
		}
	}
	os.Exit(code)
}

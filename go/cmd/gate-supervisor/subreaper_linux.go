package main

import (
	"os"
	"strconv"
	"syscall"
	"time"
)

func enableSubreaper() error {
	const prSetChildSubreaper = 36
	_, _, err := syscall.Syscall6(syscall.SYS_PRCTL, prSetChildSubreaper, 1, 0, 0, 0, 0)
	if err != 0 {
		return err
	}
	return nil
}

// Called only after exec.Cmd has reaped the gate leader. Orphaned descendants
// are now our children, even if they created separate sessions or process groups.
// A direct child's PID cannot be reused until we reap it ourselves.
func stopAdoptedChildren() {
	for {
		entries, err := os.ReadDir("/proc")
		if err != nil {
			time.Sleep(100 * time.Millisecond)
			continue
		} // keep the lock on an unreadable process table
		found := false
		for _, entry := range entries {
			pid, err := strconv.Atoi(entry.Name())
			if err != nil {
				continue
			}
			p, err := readProc(pid)
			if err != nil || p.parent != os.Getpid() {
				continue
			}
			found = true
			_ = syscall.Kill(pid, syscall.SIGKILL)
			var status syscall.WaitStatus
			_, _ = syscall.Wait4(pid, &status, syscall.WNOHANG, nil)
		}
		if !found {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

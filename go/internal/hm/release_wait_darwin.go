//go:build darwin

package hm

import (
	"fmt"
	"golang.org/x/sys/unix"
	"time"
)

func waitReleaseExit(pid int) error {
	for {
		info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
		if err != nil {
			return err
		}
		if int(info.Proc.P_pid) != pid {
			return fmt.Errorf("release process identity unavailable")
		}
		// Darwin sys/proc.h SZOMB: awaiting collection by the parent.
		if info.Proc.P_stat == 5 {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
}

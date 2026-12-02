//go:build linux

package hm

import (
	"errors"
	"golang.org/x/sys/unix"
)

// Observe exit without reaping: the owned leader pins its process-group identity
// until runReleaseCmd has signalled descendants and calls cmd.Wait.
func waitReleaseExit(pid int) error {
	var info unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

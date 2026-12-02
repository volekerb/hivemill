package freshbox

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strconv"
	"time"
)

type CleanupHost interface {
	SafetyHost
	RunCleanup([]string, time.Duration) (int, error)
	CountUID(int) (int, error)
	Sleep(time.Duration)
}
type Process interface{ Stop() error }

// UserCommand never inherits the invoking user's environment or core socket.
func UserCommand(o Ownership, args ...string) []string {
	c := []string{"runuser", "-u", o.User, "--", "env", "-i", "HOME=" + o.Home, "USER=" + o.User, "LOGNAME=" + o.User, "SHELL=/bin/bash", "PATH=" + o.Home + "/.local/bin:/usr/local/bin:/usr/bin:/bin", "XDG_RUNTIME_DIR=" + o.Home + "/.xdg-runtime", "LANG=C.UTF-8", "TERM=xterm-256color"}
	return append(c, args...)
}
func safeCleanupCall(f func() error) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("cleanup operation panicked")
		}
	}()
	return f()
}

// Cleanup keeps going through command failures and closed output streams. Final
// account/process verification is authoritative; a command's success is not.
// Only callers that acquired Ownership after their own useradd may call this.
func Cleanup(h CleanupHost, o Ownership, procs []Process, coreStarted bool, out io.Writer) error {
	var failures []error
	for _, p := range procs {
		if err := safeCleanupCall(func() error {
			if p == nil {
				return nil
			}
			return p.Stop()
		}); err != nil {
			fmt.Fprintln(out, "cleanup: background stop failed; checking account processes")
		}
	}
	if !o.Created {
		return nil
	}
	if o.UID <= 0 {
		return errors.New("cleanup refused invalid owned uid")
	}
	// Recheck identity before every action, not just at cleanup entry. Once the
	// account disappears, leave it absent; never target a replacement by name.
	identity := func() bool {
		err := o.CheckIdentity(h)
		if err == nil {
			return true
		}
		if !errors.Is(err, fs.ErrNotExist) {
			failures = append(failures, err)
		}
		return false
	}
	commands := [][]string{UserCommand(o, "gh", "auth", "logout", "-h", "github.com")}
	if coreStarted {
		commands = append(commands, UserCommand(o, "hc", "server", "stop"))
	}
	commands = append(commands, []string{"pkill", "-TERM", "-u", strconv.Itoa(o.UID)}, []string{"loginctl", "terminate-user", o.User}, []string{"pkill", "-KILL", "-u", strconv.Itoa(o.UID)})
	for _, args := range commands {
		if !identity() {
			break
		}
		var rc int
		err := safeCleanupCall(func() error { var e error; rc, e = h.RunCleanup(args, time.Minute); return e })
		if err != nil || rc > 1 {
			fmt.Fprintln(out, "cleanup: command failed; continuing to verification")
		}
	}
	for n := 0; n < 5; n++ {
		if !identity() {
			break
		}
		h.Sleep(time.Second)
		// Sleep can let another process replace the account: verify again.
		if !identity() {
			break
		}
		err := safeCleanupCall(func() error { _, e := h.RunCleanup([]string{"userdel", "-r", o.User}, time.Minute); return e })
		if err != nil {
			fmt.Fprintln(out, "cleanup: account deletion failed; retrying")
		}
	}
	a, err := h.Lookup(o.User)
	if err == nil {
		failures = append(failures, fmt.Errorf("test account remains (uid %d); inspect before manual cleanup", a.UID))
	} else if !errors.Is(err, fs.ErrNotExist) {
		failures = append(failures, fmt.Errorf("cannot verify account removal: %w", err))
	}
	count, err := h.CountUID(o.UID)
	if err != nil {
		failures = append(failures, fmt.Errorf("cannot verify remaining processes: %w", err))
	} else if count != 0 {
		failures = append(failures, fmt.Errorf("%d processes remain for the test uid", count))
	}
	// Account deletion may succeed while leaving an unremovable home/mailbox.
	// Report leftovers, never attempt an unverified recursive removal here.
	for _, path := range []string{o.Home, filepath.Join("/var/mail", o.User)} {
		exists, e := h.Exists(path)
		if e != nil {
			failures = append(failures, fmt.Errorf("cannot verify removed account path: %w", e))
		} else if exists {
			failures = append(failures, fmt.Errorf("test account path remains: %s", path))
		}
	}
	return errors.Join(failures...)
}

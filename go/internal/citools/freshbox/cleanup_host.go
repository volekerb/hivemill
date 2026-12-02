package freshbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func (OSHost) RunCleanup(args []string, timeout time.Duration) (int, error) {
	// This adapter is for Linux account cleanup only. Never resolve a privileged
	// command from the invoking user's PATH.
	paths := map[string]string{"runuser": "/usr/sbin/runuser", "userdel": "/usr/sbin/userdel", "pkill": "/usr/bin/pkill", "loginctl": "/usr/bin/loginctl"}
	if len(args) == 0 {
		return 127, errors.New("empty cleanup command")
	}
	bin, ok := paths[args[0]]
	if !ok {
		return 127, errors.New("unsupported cleanup command")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c := exec.CommandContext(ctx, bin, args[1:]...)
	c.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8"}
	c.Stdout = io.Discard
	c.Stderr = io.Discard
	c.WaitDelay = time.Second
	err := c.Run()
	if ctx.Err() != nil {
		return 124, ctx.Err()
	}
	if err == nil {
		return 0, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	return 127, err
}
func (OSHost) Sleep(d time.Duration)         { time.Sleep(d) }
func (OSHost) CountUID(uid int) (int, error) { return countUID("/proc", uid) }
func countUID(root string, uid int) (int, error) {
	if uid <= 0 {
		return 0, errors.New("refuse process inspection for a non-test uid")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, e.Name(), "status"))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} // exited while inspecting
		if err != nil {
			return 0, fmt.Errorf("inspect process %s: %w", e.Name(), err)
		}
		found := false
		for _, line := range strings.Split(string(b), "\n") {
			if !strings.HasPrefix(line, "Uid:") {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) < 2 {
				return 0, errors.New("malformed process uid record")
			}
			real, err := strconv.Atoi(fields[1])
			if err != nil {
				return 0, fmt.Errorf("malformed process uid: %w", err)
			}
			if real == uid {
				n++
			}
			found = true
			break
		}
		if !found {
			return 0, errors.New("process status has no uid record")
		}
	}
	return n, nil
}

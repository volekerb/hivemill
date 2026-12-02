package freshbox

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
)

// OSHost implements only read-only safety inspection. No account mutation or
// process termination belongs in this adapter.
type OSHost struct{}

func (OSHost) EUID() int { return os.Geteuid() }
func (OSHost) TTY() bool {
	c := exec.Command("/usr/bin/test", "-t", "0")
	c.Stdin = os.Stdin
	return c.Run() == nil
}
func (OSHost) Lookup(name string) (Account, error) {
	u, err := user.Lookup(name)
	if err != nil {
		var absent user.UnknownUserError
		if errors.As(err, &absent) {
			return Account{}, fs.ErrNotExist
		}
		return Account{}, err
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return Account{}, err
	}
	gid, err := strconv.Atoi(u.Gid)
	if err != nil {
		return Account{}, err
	}
	return Account{uid, gid, u.HomeDir}, nil
}
func (OSHost) Exists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
func (OSHost) Resolve(path string) (string, error) {
	p, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var suffix []string
	for {
		_, err = os.Lstat(p)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", fmt.Errorf("no existing parent for %s", path)
		}
		suffix = append(suffix, filepath.Base(p))
		p = parent
	}
	p, err = filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	for i := len(suffix) - 1; i >= 0; i-- {
		p = filepath.Join(p, suffix[i])
	}
	return p, nil
}
func (OSHost) PortBusy(port int) (bool, error) {
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	// A failed bind is unsafe to proceed with, regardless of whether it is an
	// existing listener, permission error, or resource exhaustion.
	if err != nil {
		return true, err
	}
	return false, l.Close()
}

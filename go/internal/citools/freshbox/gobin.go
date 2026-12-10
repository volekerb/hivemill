package freshbox

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// PathFS is the read-only view the go-bin preflight needs: lstat mode bits
// (symlinks not followed) and link targets. Tests use an in-memory fake.
type PathFS interface {
	LstatMode(string) (fs.FileMode, error)
	Readlink(string) (string, error)
}

func (OSHost) LstatMode(path string) (fs.FileMode, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	return st.Mode(), nil
}
func (OSHost) Readlink(path string) (string, error) { return os.Readlink(path) }

const goBinFix = "install Go under a world-readable prefix such as /usr/local/go, or pass --go-bin pointing to one"

// maxLinkHops matches the Linux limit on symlinks followed in one lookup.
const maxLinkHops = 40

// CheckGoBinary refuses a Go binary the disposable account could not run. That
// account is neither owner nor group member, so every directory the kernel
// traverses to reach the binary, including those holding intermediate
// symlinks, must grant execute to "other", and the final file must be a regular
// file granting read and execute to "other". It runs before any account exists.
func CheckGoBinary(fsys PathFS, path string) error {
	refuse := func(blocker, why string) error {
		return fmt.Errorf("--go-bin %s is not usable by the disposable account: %s %s; %s", path, blocker, why, goBinFix)
	}
	if !filepath.IsAbs(path) {
		return refuse(path, "is not an absolute path")
	}
	cur := "/"
	rest := components(path)
	hops := 0
	for len(rest) > 0 {
		part := rest[0]
		rest = rest[1:]
		switch part {
		case ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, part)
		m, err := fsys.LstatMode(next)
		if err != nil {
			return refuse(next, "cannot be inspected ("+err.Error()+")")
		}
		if m&fs.ModeSymlink != 0 {
			if hops++; hops > maxLinkHops {
				return refuse(next, "starts too many levels of symbolic links")
			}
			target, err := fsys.Readlink(next)
			if err != nil {
				return refuse(next, "cannot be read as a link ("+err.Error()+")")
			}
			if filepath.IsAbs(target) {
				cur = "/"
			}
			rest = append(components(target), rest...)
			continue
		}
		cur = next
		if len(rest) > 0 {
			if !m.IsDir() {
				return refuse(cur, "is not a directory")
			}
			if m.Perm()&0o001 == 0 {
				return refuse(cur, "is not searchable by other users (needs o+x)")
			}
			continue
		}
		if !m.IsRegular() {
			return refuse(cur, "is not a regular file")
		}
		if m.Perm()&0o005 != 0o005 {
			return refuse(cur, "is not readable and executable by other users (needs o+rx)")
		}
		return nil
	}
	return refuse(path, "does not name a file")
}

func components(p string) []string {
	var out []string
	for _, c := range strings.Split(p, "/") {
		if c != "" {
			out = append(out, c)
		}
	}
	return out
}

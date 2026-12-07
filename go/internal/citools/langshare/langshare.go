// Package langshare checks which languages the tracked tree holds. Its first
// rule is G-048: no Python file is tracked outside roles/. Python detection
// reuses the G-041 rules in internal/nonewpy, so both checks agree.
package langshare

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"factory/go/internal/nonewpy"
)

// keptPrefix is the tree the owner keeps as it is (old roles and skills).
const keptPrefix = "roles/"

// shebangLimit bounds how much of a file is read to find its first line.
const shebangLimit = 512

// PythonFiles lists the files tracked by git under root that are Python:
// a Python extension (.py, .pyi, .pyw, .pyx), or a first line that is a
// Python shebang. Files under roles/ are skipped, as are tracked paths
// missing from the worktree.
func PythonFiles(root string) ([]string, error) {
	cmd := exec.Command("git", "-C", root, "ls-files", "-z")
	cmd.Env = cleanEnv()
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var found []string
	for _, path := range strings.Split(string(out), "\x00") {
		if path == "" || strings.HasPrefix(path, keptPrefix) {
			continue
		}
		if nonewpy.IsPythonPath(path) {
			found = append(found, path)
			continue
		}
		py, err := hasPythonShebang(filepath.Join(root, filepath.FromSlash(path)))
		if err != nil {
			return nil, err
		}
		if py {
			found = append(found, path)
		}
	}
	sort.Strings(found)
	return found, nil
}

func hasPythonShebang(path string) (bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	head, err := io.ReadAll(io.LimitReader(f, shebangLimit))
	if err != nil {
		return false, err
	}
	return nonewpy.HasPythonShebang(head), nil
}

// cleanEnv drops GIT_* variables so a hook's GIT_DIR or GIT_INDEX_FILE cannot
// redirect git to another repository.
func cleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	return env
}

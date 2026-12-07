// Package langshare checks which languages the tracked tree holds. Its first
// rule is G-048: no Python file is tracked outside roles/.
package langshare

import (
	"bufio"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// pythonShebang matches "#!/usr/bin/python3", "#!/usr/bin/env python",
// "#!/usr/bin/env -S python3 -u" and similar first lines.
var pythonShebang = regexp.MustCompile(`^#!\S*(\s+-\S+)*\s*\S*python[0-9.]*(\s|$)`)

// keptPrefix is the tree the owner keeps as it is (old roles and skills).
const keptPrefix = "roles/"

// IsPythonShebang reports whether line is a shebang that runs Python.
func IsPythonShebang(line string) bool {
	return pythonShebang.MatchString(strings.TrimRight(line, "\r"))
}

// PythonFiles lists the files tracked by git under root that are Python:
// a .py name, or a first line that is a Python shebang. Files under roles/
// are skipped. Tracked paths missing from the worktree are skipped too.
func PythonFiles(root string) ([]string, error) {
	cmd := exec.Command("git", "-C", root, "ls-files", "-z")
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var found []string
	for _, p := range bytes.Split(out, []byte{0}) {
		path := string(p)
		if path == "" || strings.HasPrefix(path, keptPrefix) {
			continue
		}
		if strings.EqualFold(filepath.Ext(path), ".py") {
			found = append(found, path)
			continue
		}
		py, err := firstLineIsPython(filepath.Join(root, filepath.FromSlash(path)))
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

func firstLineIsPython(path string) (bool, error) {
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
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil && line == "" {
		return false, nil
	}
	return IsPythonShebang(line), nil
}

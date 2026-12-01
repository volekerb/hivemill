// Package affected runs native Go validation and provides shared diff helpers.
package affected

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

const (
	QuickBudgetS = 120
	ExitBudget   = 4
)

// Error is a git or parse failure; the message says what to do next.
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

// Git runs `git -C root -c core.fsmonitor=false args` and returns stdout.
func Git(root string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", root, "-c", "core.fsmonitor=false"}, args...)...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		code := -1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
		return "", &Error{fmt.Sprintf("git %s failed (exit %d): %s; check that the base ref exists (git fetch origin)",
			strings.Join(args, " "), code, strings.TrimSpace(stderr.String()))}
	}
	return string(out), nil
}

// ChangedFile is a path of `git diff base...head` and whether it exists at head; renames show as delete + add.
type ChangedFile struct {
	Path   string
	Exists bool
}

func ChangedFiles(root, base, head string) ([]ChangedFile, error) {
	out, err := Git(root, "diff", "--name-status", "--no-renames", base+"..."+head)
	if err != nil {
		return nil, err
	}
	var res []ChangedFile
	for _, line := range pyLines(out) {
		st, p, _ := strings.Cut(line, "\t")
		res = append(res, ChangedFile{p, !strings.HasPrefix(st, "D")})
	}
	return res, nil
}

// pyLines is str.splitlines for git output: split on \n, drop the final empty piece.
func pyLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}

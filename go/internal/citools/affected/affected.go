// Package affected runs native Go validation and provides shared diff helpers.
package affected

import (
	"context"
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

// TestID names one top-level Go test by its package import path.
type TestID struct{ Pkg, Test string }

func (id TestID) String() string { return id.Pkg + " " + id.Test }

// BaseRunner re-runs the named top-level tests of one package on the merge base and
// returns each test's result there ("pass", "fail" or "skip"). A test missing from the
// map did not run on the base: it is new in the task or its package does not build there.
type BaseRunner func(ctx context.Context, pkg string, tests []string) (map[string]string, error)

// SplitBaseline sorts head failures by their result on the merge base. A test that also
// fails there is baseline; one that passes, skips or is absent there counts against the task.
// When the base cannot be run, every failure counts.
func SplitBaseline(ctx context.Context, failed []TestID, base BaseRunner) (regressions, baseline []TestID, err error) {
	byPkg := map[string][]string{}
	var order []string
	for _, id := range failed {
		if _, ok := byPkg[id.Pkg]; !ok {
			order = append(order, id.Pkg)
		}
		byPkg[id.Pkg] = append(byPkg[id.Pkg], id.Test)
	}
	for _, pkg := range order {
		res, err := base(ctx, pkg, byPkg[pkg])
		if err != nil {
			return failed, nil, err
		}
		for _, test := range byPkg[pkg] {
			if res[test] == "fail" {
				baseline = append(baseline, TestID{pkg, test})
			} else {
				regressions = append(regressions, TestID{pkg, test})
			}
		}
	}
	return regressions, baseline, nil
}

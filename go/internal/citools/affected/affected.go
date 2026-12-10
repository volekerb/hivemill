// Package affected runs native Go validation and provides shared diff helpers.
package affected

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

// BaseResult is what a merge-base re-run of one package reports.
type BaseResult struct {
	Results  map[string]string   // full test name (subtests included) -> "pass", "fail" or "skip"
	Messages map[string][]string // top-level test -> its failure messages, see FailureMessage
}

// BaseRunner re-runs the named top-level tests of one package on the merge base. A
// test missing from Results did not run on the base: it is new in the task or its
// package does not build there.
type BaseRunner func(ctx context.Context, pkg string, tests []string) (BaseResult, error)

var failureLine = regexp.MustCompile(`^\s+([\w.-]+\.go):\d+: (.*)$`)

// FailureMessage normalises one line of test output to "file.go: message", without the
// line number, which moves with unrelated edits; ok is false for any other line.
func FailureMessage(line string) (msg string, ok bool) {
	m := failureLine.FindStringSubmatch(strings.TrimRight(line, "\n"))
	if m == nil {
		return "", false
	}
	return m[1] + ": " + m[2], true
}

var (
	pathLineNumber = regexp.MustCompile(`((?:<root>|<tmp>|/)[^\s:]*\.go):\d+`) // a trace location
	tempSuffix     = regexp.MustCompile(`(<tmp>/[^/\s]*?)\d+/`)                // t.TempDir and os.MkdirTemp names
	hexAddress     = regexp.MustCompile(`\b0x[0-9a-f]{8,}\b`)                  // a pointer, not a small value
)

// NormaliseMessage drops what differs between the head checkout and the merge-base
// tree for the same failure: the repository top (root) and the temp dir, as given and
// with symlinks resolved, become fixed placeholders; random temp-dir suffixes and
// pointer addresses are dropped; and a path's "file.go:N" loses its line number, as in
// testify's Error Trace. Values and relative file names in the message stay as written.
func NormaliseMessage(msg, root string) string {
	msg = replacePath(msg, root, "<root>")
	msg = replacePath(msg, os.TempDir(), "<tmp>")
	msg = tempSuffix.ReplaceAllString(msg, "$1/")
	msg = hexAddress.ReplaceAllString(msg, "0x")
	return pathLineNumber.ReplaceAllString(msg, "$1")
}

func replacePath(msg, dir, placeholder string) string {
	dir = strings.TrimRight(dir, "/")
	if dir == "" {
		return msg
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil && real != dir {
		msg = strings.ReplaceAll(msg, real, placeholder)
	}
	return strings.ReplaceAll(msg, dir, placeholder)
}

// SplitBaseline sorts head failures by their result on the merge base. A test is
// baseline when it fails there too, so does every subtest that failed on the head
// (subs, keyed by top-level test, full subtest names), and every failure message it
// printed on the head (msgs) also appears on the base: a new assertion, or a base
// failure for another reason such as a file missing from the base checkout, counts
// against the task. When the base cannot be run, every failure counts.
func SplitBaseline(ctx context.Context, failed []TestID, subs, msgs map[TestID][]string, base BaseRunner) (regressions, baseline []TestID, err error) {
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
			id := TestID{pkg, test}
			same := res.Results[test] == "fail"
			for _, sub := range subs[id] {
				same = same && res.Results[sub] == "fail"
			}
			// Each head message needs its own copy on the base. A head failure without a
			// "file.go:N:" message (an Example's got/want, plain stdout) cannot be
			// compared, so it always counts.
			onBase := map[string]int{}
			for _, m := range res.Messages[test] {
				onBase[m]++
			}
			for _, m := range msgs[id] {
				same = same && onBase[m] > 0
				onBase[m]--
			}
			if len(msgs[id]) == 0 {
				same = false
			}
			if same {
				baseline = append(baseline, id)
			} else {
				regressions = append(regressions, id)
			}
		}
	}
	return regressions, baseline, nil
}

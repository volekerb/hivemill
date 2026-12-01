// Package testcount counts Go tests and rejects unexplained test-count drops.
// count prints one integer; check accepts --base, --pr and --body-file.
package testcount

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"factory/go/internal/citools/affected"
)

// LoadError means test discovery hit import errors (each would count as one test) or a tool could not run.
type LoadError struct{ Msg string }

func (e *LoadError) Error() string { return e.Msg }

var goTestName = regexp.MustCompile(`^(Test|Fuzz)\S*$`)

// CountGo counts Go tests and fuzz targets in the root module or <tree>/go.
// It returns zero if neither contains a module and fails on build errors.
func CountGo(tree string) (int, error) {
	dir := tree
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		dir = filepath.Join(tree, "go")
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		return 0, nil
	}
	cmd := exec.Command("go", "test", "-mod=readonly", "-p", "2", "-list", ".", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return 0, &LoadError{fmt.Sprintf("go test -list failed in %s: %v %s; fix the build or install go", dir, err, strings.TrimSpace(stderr.String()+" "+tail(stdout.String())))}
	}
	n := 0
	sc := bufio.NewScanner(&stdout)
	for sc.Scan() {
		if goTestName.MatchString(strings.TrimSpace(sc.Text())) {
			n++
		}
	}
	if err := sc.Err(); err != nil {
		return 0, &LoadError{fmt.Sprintf("read test names: %v", err)}
	}
	return n, nil
}

func tail(s string) string {
	if len(s) > 400 {
		return s[len(s)-400:]
	}
	return s
}

var bypass = regexp.MustCompile(`(?im)^[ \t]*tests-removed:[ \t]*([^` + affected.PySpaceClassBody + `].*)$`)

// Decide returns (ok, message) for a base/PR test count and the PR body.
func Decide(base, pr int, body string) (bool, string) { return decide("", "test", base, pr, body) }

// DecideGo is Decide for the Go test count: the message keys read go-base, go-pr and "go test count".
func DecideGo(base, pr int, body string) (bool, string) {
	return decide("go-", "go test", base, pr, body)
}

func decide(key, what string, base, pr int, body string) (bool, string) {
	head := fmt.Sprintf("%sbase=%d %spr=%d", key, base, key, pr)
	if pr >= base {
		return true, head
	}
	m := bypass.FindStringSubmatch(body)
	drop := fmt.Sprintf("%s count dropped from %d to %d", what, base, pr)
	if m != nil {
		return true, fmt.Sprintf("%s\n%s; allowed by tests-removed: %s", head, drop, affected.PyStrip(m[1]))
	}
	return false, fmt.Sprintf("%s\n%s; add 'tests-removed: <reason>' to the PR body if intended", head, drop)
}

package hm

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// internal/guard and the three cmd/ci-* test packages leave nothing of their builds in the temp directory. They run with a private TMPDIR, so the
// leftovers of other processes in /tmp cannot fail or hide the check.
// The test cache does not see changes in those packages: run it with -count=1.
func TestNoTmpLeftoversFromBuildHelpers(t *testing.T) {
	t.Parallel()
	tmp, err := os.MkdirTemp("", "nl-") // short: the nested tests make their own paths below it
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmp) })
	// The go tool's own work files (go-build*) go to a separate directory, so leaks of go-build work dirs are not checked, only what the nested tests leave in TMPDIR is checked.
	gotmp, err := os.MkdirTemp("", "ng-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(gotmp) })

	// A generous limit for each nested run, but never beyond the deadline of this test binary: its panic would skip the cleanup.
	// It is taken afresh for each run, so the sequential runs together stay inside the deadline.
	nestedTimeout := func() time.Duration {
		limit := 20 * time.Minute
		if d, ok := t.Deadline(); ok {
			left := time.Until(d) - 30*time.Second
			if left < 10*time.Second {
				t.Fatal("not enough time left before the test deadline for the nested go test")
			}
			limit = min(limit, left)
		}
		return limit
	}

	run := func(args []string, mustRun ...string) {
		t.Helper()
		cmd := exec.Command("go", append([]string{"test", "-count=1", "-v", "-timeout=" + nestedTimeout().String()}, args...)...)
		cmd.Dir = "../.." // the module root
		cmd.Env = append(os.Environ(), "TMPDIR="+tmp, "GOTMPDIR="+gotmp)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go test %v: %v\n%s", args, err, out)
		}
		for _, name := range mustRun { // a renamed test must not turn the check into a no-op
			switch {
			case strings.Contains(string(out), "--- PASS: "+name+" "):
			case strings.Contains(string(out), "--- SKIP: "+name+" "): // no python3 or no reference script
				t.Logf("go test %v: %s skipped, its build is not checked", args, name)
			default:
				t.Errorf("go test %v: %s did not run", args, name)
			}
		}
	}
	// internal/guard is slow as a whole: one test for each of its two build helpers.
	run([]string{"./internal/guard", "-run", "^(TestCursorAdapterOutcomes|TestDockerPruneEntryBlocked)$"},
		"TestCursorAdapterOutcomes", "TestDockerPruneEntryBlocked")
	for pkg, name := range map[string]string{ // each of these tests builds its tool
		"./cmd/ci-scrub-scan":           "TestScrubParityTree",
		"./cmd/ci-public-text-guard":    "TestPublicTextParityText",
		"./cmd/ci-pre-push-public-text": "TestPrePushParity",
	} {
		run([]string{pkg}, name)
	}

	left, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range left {
		if strings.HasPrefix(e.Name(), "xcrun_db") { // the cache of the macOS git and python3 shims
			continue
		}
		t.Errorf("left behind in the temp directory: %s", e.Name())
	}
}

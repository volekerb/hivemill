package affected

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAffectedBadArgs(t *testing.T) {
	f := newFixture(t)
	_, _, code := runGo(Main, "--root", f.dir)
	if code != 2 {
		t.Errorf("missing --base: exit %d, want 2", code)
	}
	_, _, code = runGo(Main, "--root", f.dir, "--base", "HEAD", "--list", "--run")
	if code != 2 {
		t.Errorf("--list with --run: exit %d, want 2", code)
	}
	_, _, code = runGo(Main, "--root", f.dir, "--base", "HEAD", "--budget", "0")
	if code != 2 {
		t.Errorf("--budget 0: exit %d, want 2", code)
	}
}

// Frozen AST results exercise syntax independently of the files still in this checkout.
func TestPysrcContracts(t *testing.T) {
	b, err := os.ReadFile("testdata/pysrc.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Source string
		Units        map[string]Unit
		Calls        map[string]int
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != 36 {
		t.Fatalf("contracts: %d", len(cases))
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			units, err := TopUnits(c.Source)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(units, c.Units) {
				t.Fatalf("units: %#v; want %#v", units, c.Units)
			}
			calls, err := CallSites(c.Source)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(calls, c.Calls) {
				t.Fatalf("calls: %#v; want %#v", calls, c.Calls)
			}
		})
	}
}

func TestFnMatch(t *testing.T) {
	cases := []struct {
		path, pat string
		want      bool
	}{
		{"ci/scrub_allowlist.txt", "ci/scrub_*", true},
		{"ci/x/scrub_allowlist.txt", "ci/scrub_*", false},
		{"roles/hooks/a/b.py", "roles/hooks/*", true}, // `*` crosses `/`, like fnmatch
		{"roles/x-settings.json", "roles/*settings*", true},
		{".github/workflows/t.yml", ".github/*", true},
		{"a.py", "?.py", true},
		{"ab.py", "?.py", false},
		{"a1.py", "a[0-9].py", true},
		{"ax.py", "a[!0-9].py", true},
		{"a1.py", "a[!0-9].py", false},
	}
	for _, c := range cases {
		if got := FnMatch(c.path, c.pat); got != c.want {
			t.Errorf("FnMatch(%q, %q) = %v, want %v", c.path, c.pat, got, c.want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	for _, src := range []string{"x = 'abc\n", "x = (1,\n", "x = \"\"\"abc\n", "y = 1)\n"} {
		if _, err := TopUnits(src); err == nil {
			t.Errorf("TopUnits(%q) = nil error, want a parse error", src)
		}
	}
}

// fakeGoRun puts a fake `go` on PATH. The full run prints the head's test events and
// exits 1; a `-skip` run (the head re-run without baseline tests) passes its package
// when skipPasses is set and fails it otherwise.
func fakeGoRun(t *testing.T, skipPasses bool, events ...string) string {
	t.Helper()
	dir := t.TempDir()
	stream := filepath.Join(dir, "events.json")
	if err := os.WriteFile(stream, []byte(strings.Join(events, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	skipAction, skipRC := "fail", "1"
	if skipPasses {
		skipAction, skipRC = "pass", "0"
	}
	script := "#!/bin/sh\n" +
		"case \"$*\" in *-skip*) for a; do pkg=$a; done; " +
		"printf '{\"Action\":\"" + skipAction + "\",\"Package\":\"%s\"}\\n' \"$pkg\"; exit " + skipRC + ";; esac\n" +
		"cat '" + stream + "'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

func ev(action, pkg, test string) string {
	b, _ := json.Marshal(map[string]string{"Action": action, "Package": pkg, "Test": test})
	return string(b)
}

// fakeBase answers from a fixed table of base results by full test name and records
// which top-level tests it was asked to re-run.
func fakeBase(results map[string]string, asked *[]TestID) BaseRunner {
	return func(_ context.Context, pkg string, tests []string) (map[string]string, error) {
		for _, test := range tests {
			*asked = append(*asked, TestID{pkg, test})
		}
		res := map[string]string{}
		for name, r := range results {
			for _, test := range tests {
				if name == test || strings.HasPrefix(name, test+"/") {
					res[name] = r
				}
			}
		}
		return res, nil
	}
}

func TestAffectedBaselineFailure(t *testing.T) {
	const pkg = "example.test/m/p"
	old, reg, added, table := TestID{pkg, "TestOld"}, TestID{pkg, "TestReg"}, TestID{pkg, "TestNew"}, TestID{pkg, "TestTable"}
	// TestNew is absent on the base; TestTable fails there only in case1.
	base := map[string]string{"TestOld": "fail", "TestReg": "pass",
		"TestTable": "fail", "TestTable/case1": "fail", "TestTable/case7": "pass"}
	cases := []struct {
		name       string
		failing    []TestID
		subs       []string // failing subtests of TestTable on the head
		skipPasses bool
		want       int
		baseline   []TestID
		counted    []TestID
	}{
		{"fails on base too: baseline", []TestID{old}, nil, true, 0, []TestID{old}, nil},
		{"passes on base: fails", []TestID{reg}, nil, true, 1, nil, []TestID{reg}},
		{"new test: always counts", []TestID{added}, nil, true, 1, nil, []TestID{added}},
		{"baseline beside a regression: fails", []TestID{old, reg}, nil, true, 1, []TestID{old}, []TestID{reg}},
		{"same failing subtest: baseline", []TestID{table}, []string{"TestTable/case1"}, true, 0, []TestID{table}, nil},
		{"new failing subtest under a baseline test: fails", []TestID{table}, []string{"TestTable/case1", "TestTable/case7"}, true, 1, nil, []TestID{table}},
		{"package still fails without its baseline tests: fails", []TestID{old}, nil, false, 1, []TestID{old}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			events := []string{ev("pass", pkg, "TestOk")}
			for _, sub := range c.subs {
				events = append(events, ev("fail", pkg, sub))
			}
			for _, id := range c.failing {
				events = append(events, ev("fail", id.Pkg, id.Test))
			}
			dir := fakeGoRun(t, c.skipPasses, append(events, ev("fail", pkg, ""))...)
			var asked []TestID
			var so, se strings.Builder
			rc := runGoTests(dir, 10*time.Second, fakeBase(base, &asked), &so, &se)
			if rc != c.want {
				t.Fatalf("exit %d, want %d\nstdout: %s\nstderr: %s", rc, c.want, so.String(), se.String())
			}
			if !reflect.DeepEqual(asked, c.failing) {
				t.Errorf("base re-ran %v, want exactly the failing top-level tests %v", asked, c.failing)
			}
			for _, id := range c.baseline {
				if !strings.Contains(so.String(), "baseline failure (also fails on the merge base): "+id.String()) {
					t.Errorf("baseline %s not named in stdout: %s", id, so.String())
				}
			}
			for _, id := range c.counted {
				if strings.Contains(so.String(), "baseline failure (also fails on the merge base): "+id.String()) {
					t.Errorf("%s reported as baseline: %s", id, so.String())
				}
				if !strings.Contains(se.String(), "failure (passes or is absent on the merge base): "+id.String()) {
					t.Errorf("counted failure %s not named in stderr: %s", id, se.String())
				}
			}
			if !c.skipPasses && !strings.Contains(se.String(), "package fails with its baseline tests skipped: "+pkg) {
				t.Errorf("skip-run failure not named: %s", se.String())
			}
			if c.want == 0 && !strings.Contains(so.String(), "Ran 2 tests in 1 packages: OK") {
				t.Errorf("baseline-only run summary: %s", so.String())
			}
		})
	}

	t.Run("baseline test that panics on the head: fails", func(t *testing.T) {
		out, _ := json.Marshal(map[string]string{"Action": "output", "Package": pkg, "Test": "TestTable/case1", "Output": "panic: boom\n"})
		dir := fakeGoRun(t, true, string(out), ev("fail", pkg, "TestTable/case1"), ev("fail", pkg, "TestTable"), ev("fail", pkg, ""))
		var asked []TestID
		var so, se strings.Builder
		rc := runGoTests(dir, 10*time.Second, fakeBase(base, &asked), &so, &se)
		if rc != 1 || strings.Contains(so.String(), "baseline failure") || !strings.Contains(se.String(), "panicked on the head; its later checks never ran): "+table.String()) {
			t.Fatalf("exit %d, want 1\nstdout: %s\nstderr: %s", rc, so.String(), se.String())
		}
	})

	t.Run("base unavailable: every failure counts", func(t *testing.T) {
		dir := fakeGoRun(t, true, ev("fail", pkg, "TestOld"), ev("fail", pkg, ""))
		var se strings.Builder
		rc := runGoTests(dir, 10*time.Second, func(context.Context, string, []string) (map[string]string, error) {
			return nil, context.DeadlineExceeded
		}, &strings.Builder{}, &se)
		if rc != 1 || !strings.Contains(se.String(), "every failure counts") {
			t.Fatalf("exit %d, want 1: %s", rc, se.String())
		}
	})

	t.Run("package failure outside tests: no baseline", func(t *testing.T) {
		dir := fakeGoRun(t, true, ev("fail", pkg, "TestOld"), ev("fail", pkg, ""), ev("fail", "example.test/m/broken", ""))
		var asked []TestID
		if rc := runGoTests(dir, 10*time.Second, fakeBase(base, &asked), &strings.Builder{}, &strings.Builder{}); rc != 1 || len(asked) != 0 {
			t.Fatalf("exit %d asked %v; a build failure must fail without a base re-run", rc, asked)
		}
	})
}

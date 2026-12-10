package affected

import (
	"context"
	"encoding/json"
	"errors"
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

// fakeGoRun puts a fake `go` on PATH that prints the head's test events and exits 1.
func fakeGoRun(t *testing.T, events ...string) string {
	t.Helper()
	dir := t.TempDir()
	stream := filepath.Join(dir, "events.json")
	if err := os.WriteFile(stream, []byte(strings.Join(events, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncat '" + stream + "'\nexit 1\n"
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

// fakeBase answers from a fixed table of base results and records what it was asked.
func fakeBase(results map[TestID]string, asked *[]TestID) BaseRunner {
	return func(_ context.Context, pkg string, tests []string) (map[string]string, error) {
		res := map[string]string{}
		for _, test := range tests {
			*asked = append(*asked, TestID{pkg, test})
			if r, ok := results[TestID{pkg, test}]; ok {
				res[test] = r
			}
		}
		return res, nil
	}
}

func TestAffectedBaselineFailure(t *testing.T) {
	const pkg = "example.test/m/p"
	old, reg, added := TestID{pkg, "TestOld"}, TestID{pkg, "TestReg"}, TestID{pkg, "TestNew"}
	base := map[TestID]string{old: "fail", reg: "pass"} // TestNew is absent on the base
	cases := []struct {
		name     string
		failing  []TestID
		want     int
		baseline []TestID
		counted  []TestID
	}{
		{"fails on base too: baseline", []TestID{old}, 0, []TestID{old}, nil},
		{"passes on base: fails", []TestID{reg}, 1, nil, []TestID{reg}},
		{"new test: always counts", []TestID{added}, 1, nil, []TestID{added}},
		{"baseline beside a regression: fails", []TestID{old, reg}, 1, []TestID{old}, []TestID{reg}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			events := []string{ev("pass", pkg, "TestOk")}
			for _, id := range c.failing {
				events = append(events, ev("fail", id.Pkg, id.Test+"/sub"), ev("fail", id.Pkg, id.Test))
			}
			dir := fakeGoRun(t, append(events, ev("fail", pkg, ""))...)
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
			if c.want == 0 && !strings.Contains(so.String(), "Ran 2 tests in 1 packages: OK") {
				t.Errorf("baseline-only run summary: %s", so.String())
			}
		})
	}

	t.Run("base unavailable: every failure counts", func(t *testing.T) {
		regs, bl, err := SplitBaseline(context.Background(), []TestID{old}, func(context.Context, string, []string) (map[string]string, error) {
			return nil, errors.New("no base")
		})
		if err == nil || len(bl) != 0 || !reflect.DeepEqual(regs, []TestID{old}) {
			t.Fatalf("regressions %v baseline %v err %v", regs, bl, err)
		}
	})

	t.Run("package failure outside tests: no baseline", func(t *testing.T) {
		dir := fakeGoRun(t, ev("fail", pkg, "TestOld"), ev("fail", pkg, ""), ev("fail", "example.test/m/broken", ""))
		var asked []TestID
		if rc := runGoTests(dir, 10*time.Second, fakeBase(base, &asked), &strings.Builder{}, &strings.Builder{}); rc != 1 || len(asked) != 0 {
			t.Fatalf("exit %d asked %v; a build failure must fail without a base re-run", rc, asked)
		}
	})
}

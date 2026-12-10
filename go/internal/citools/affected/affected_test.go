package affected

import (
	"context"
	"encoding/json"
	"io"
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

// out is a test output event with one line of text.
func out(pkg, test, text string) string {
	b, _ := json.Marshal(map[string]string{"Action": "output", "Package": pkg, "Test": test, "Output": text})
	return string(b)
}

// fakeBase answers from a fixed table of base results by full test name, and of base
// failure messages by top-level test, and records which tests it was asked to re-run.
func fakeBase(results map[string]string, msgs map[string][]string, asked *[]TestID) BaseRunner {
	return func(_ context.Context, pkg string, tests []string) (BaseResult, error) {
		for _, test := range tests {
			*asked = append(*asked, TestID{pkg, test})
		}
		res := BaseResult{Results: map[string]string{}, Messages: map[string][]string{}}
		for name, r := range results {
			for _, test := range tests {
				if name == test || strings.HasPrefix(name, test+"/") {
					res.Results[name] = r
				}
			}
		}
		for _, test := range tests {
			res.Messages[test] = msgs[test]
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
	// On the base TestOld fails with one message; line numbers are not compared.
	baseMsgs := map[string][]string{"TestOld": {"old_test.go: broken on main"}, "TestTable": {"table_test.go: case1 broken"}}
	const case1 = "    table_test.go:7: case1 broken\n"
	const fatal = "    old_test.go:12: broken on main\n"
	cases := []struct {
		name       string
		failing    []TestID
		subs       []string // failing subtests of TestTable on the head
		output     []string // TestOld's output lines on the head
		skipPasses bool
		want       int
		baseline   []TestID
		counted    []TestID
	}{
		{"fails on base too: baseline", []TestID{old}, nil, []string{fatal}, true, 0, []TestID{old}, nil},
		{"passes on base: fails", []TestID{reg}, nil, nil, true, 1, nil, []TestID{reg}},
		{"new test: always counts", []TestID{added}, nil, nil, true, 1, nil, []TestID{added}},
		{"baseline beside a regression: fails", []TestID{old, reg}, nil, []string{fatal}, true, 1, nil, []TestID{reg}},
		{"same failing subtest: baseline", []TestID{table}, []string{"TestTable/case1"}, nil, true, 0, []TestID{table}, nil},
		{"new failing subtest under a baseline test: fails", []TestID{table}, []string{"TestTable/case1", "TestTable/case7"}, nil, true, 1, nil, []TestID{table}},
		{"same failure message on a moved line: baseline", []TestID{old}, nil, []string{"    old_test.go:40: broken on main\n"}, true, 0, []TestID{old}, nil},
		{"new failure message in a baseline test: fails", []TestID{old}, nil, []string{"    old_test.go:12: broken on main\n", "    old_test.go:20: new check\n"}, true, 1, nil, []TestID{old}},
		{"base fails for another reason: fails", []TestID{old}, nil, []string{"    old_test.go:12: want 2, got 3\n"}, true, 1, nil, []TestID{old}},
		{"multi-line message with a new continuation: fails", []TestID{old}, nil, []string{fatal, "        extra field X\n"}, true, 1, nil, []TestID{old}},
		{"same message printed twice: fails", []TestID{old}, nil, []string{fatal, fatal}, true, 1, nil, []TestID{old}},
		{"silent head failure, base fails with a message: fails", []TestID{old}, nil, nil, true, 1, nil, []TestID{old}},
		{"run still fails without the baseline tests: fails", []TestID{old}, nil, []string{fatal}, false, 1, nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			events := []string{ev("pass", pkg, "TestOk")}
			for _, line := range c.output {
				events = append(events, out(pkg, "TestOld", line))
			}
			for _, sub := range c.subs {
				if sub == "TestTable/case1" {
					events = append(events, out(pkg, sub, case1))
				}
				events = append(events, ev("fail", pkg, sub))
			}
			for _, id := range c.failing {
				events = append(events, ev("fail", id.Pkg, id.Test))
			}
			dir := fakeGoRun(t, c.skipPasses, append(events, ev("fail", pkg, ""))...)
			var asked []TestID
			var so, se strings.Builder
			rc := runGoTests(dir, 10*time.Second, fakeBase(base, baseMsgs, &asked), &so, &se)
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
			if !c.skipPasses && !strings.Contains(se.String(), "Go tests still fail with the baseline tests skipped") {
				t.Errorf("skip-run failure not named: %s", se.String())
			}
			if c.want == 0 && !strings.Contains(so.String(), "affected: 1 baseline failures tolerated\nRan 1 tests in 1 packages: OK") {
				t.Errorf("baseline-only run summary: %s", so.String())
			}
		})
	}

	t.Run("baseline test that panics on the head: fails", func(t *testing.T) {
		dir := fakeGoRun(t, true, out(pkg, "TestTable/case1", case1), out(pkg, "TestTable/case1", "panic: boom\n"), ev("fail", pkg, "TestTable/case1"), ev("fail", pkg, "TestTable"), ev("fail", pkg, ""))
		var asked []TestID
		var so, se strings.Builder
		rc := runGoTests(dir, 10*time.Second, fakeBase(base, baseMsgs, &asked), &so, &se)
		if rc != 1 || strings.Contains(so.String(), "baseline failure") || !strings.Contains(se.String(), "panicked on the head; its later checks never ran): "+table.String()) {
			t.Fatalf("exit %d, want 1\nstdout: %s\nstderr: %s", rc, so.String(), se.String())
		}
	})

	t.Run("timeout blamed on another test: the package's baseline counts", func(t *testing.T) {
		dir := fakeGoRun(t, true, out(pkg, "TestOld", fatal), ev("fail", pkg, "TestOld"),
			out(pkg, "TestOk", "panic: test timed out after 1s\n"), ev("fail", pkg, ""))
		var asked []TestID
		var so, se strings.Builder
		rc := runGoTests(dir, 10*time.Second, fakeBase(base, baseMsgs, &asked), &so, &se)
		if rc != 1 || strings.Contains(so.String(), "baseline failure") || !strings.Contains(se.String(), "its later checks never ran): "+old.String()) {
			t.Fatalf("exit %d, want 1\nstdout: %s\nstderr: %s", rc, so.String(), se.String())
		}
	})

	for _, crash := range []struct{ name, line string }{
		{"runtime fatal error", "fatal error: concurrent map writes\n"},
		{"test cut off with no result", ""},
	} {
		t.Run(crash.name+": the package's baseline counts", func(t *testing.T) {
			events := []string{ev("run", pkg, "TestOk"), out(pkg, "TestOld", fatal), ev("fail", pkg, "TestOld")}
			if crash.line != "" {
				events = append(events, out(pkg, "TestOk", crash.line), ev("fail", pkg, "TestOk"))
			}
			dir := fakeGoRun(t, true, append(events, ev("fail", pkg, ""))...)
			var so, se strings.Builder
			rc := runGoTests(dir, 10*time.Second, fakeBase(base, baseMsgs, &[]TestID{}), &so, &se)
			if rc != 1 || strings.Contains(so.String(), "baseline failure") || !strings.Contains(se.String(), "its later checks never ran): "+old.String()) {
				t.Fatalf("exit %d, want 1\nstdout: %s\nstderr: %s", rc, so.String(), se.String())
			}
		})
	}

	t.Run("parallel subtests: a continuation stays with its subtest", func(t *testing.T) {
		stream := strings.Join([]string{
			out(pkg, "TestTable/a", "    a_test.go:5: x\n"),
			out(pkg, "TestTable/b", "    b_test.go:9: y\n"),
			out(pkg, "TestTable/a", "        more of x\n"),
		}, "\n")
		got, err := scanGoEvents(strings.NewReader(stream), io.Discard, "")
		want := []string{"a_test.go: x\nmore of x", "b_test.go: y"}
		if err != nil || !reflect.DeepEqual(got.messages[table], want) {
			t.Fatalf("messages %q (%v), want %q", got.messages[table], err, want)
		}
	})

	t.Run("checkout paths and line numbers are not compared", func(t *testing.T) {
		head := NormaliseMessage("x_test.go: Error Trace:\t/src/w/repo/go/p/x_test.go:40\nin "+filepath.Join(os.TempDir(), "TestX1/001"), "/src/w/repo/go")
		onBase := NormaliseMessage("x_test.go: Error Trace:\t/tmp/base-1/tree/go/p/x_test.go:41\nin "+filepath.Join(os.TempDir(), "TestX1/001"), "/tmp/base-1/tree/go")
		if head != onBase {
			t.Fatalf("head %q != base %q", head, onBase)
		}
	})

	t.Run("temp-dir suffixes and paths outside the module are not compared", func(t *testing.T) {
		tmp := os.TempDir()
		head := NormaliseMessage("x_test.go: open /src/w/repo/roles/x.md in "+filepath.Join(tmp, "TestX123/001")+"", "/src/w/repo")
		onBase := NormaliseMessage("x_test.go: open /t/base-1/tree/roles/x.md in "+filepath.Join(tmp, "TestX987/001")+"", "/t/base-1/tree")
		if head != onBase {
			t.Fatalf("head %q != base %q", head, onBase)
		}
	})

	t.Run("values and relative line numbers in a message are compared", func(t *testing.T) {
		for _, pair := range [][2]string{
			{"x_test.go: want 0xdeadbeef", "x_test.go: want 0xcafebabe"},
			{"x_test.go: got main/x.go:3", "x_test.go: got main/x.go:7"},
		} {
			if NormaliseMessage(pair[0], "/r") == NormaliseMessage(pair[1], "/r") {
				t.Fatalf("%q and %q normalised to the same message", pair[0], pair[1])
			}
		}
	})

	t.Run("silent failure on head and base: counts", func(t *testing.T) {
		silent := func(context.Context, string, []string) (BaseResult, error) {
			return BaseResult{Results: map[string]string{"ExampleFoo": "fail"}}, nil
		}
		ex := TestID{pkg, "ExampleFoo"}
		reg, bl, err := SplitBaseline(context.Background(), []TestID{ex}, nil, nil, silent)
		if err != nil || len(bl) != 0 || !reflect.DeepEqual(reg, []TestID{ex}) {
			t.Fatalf("regressions %v baseline %v err %v; a failure with no message must count", reg, bl, err)
		}
	})

	t.Run("base unavailable: every failure counts", func(t *testing.T) {
		dir := fakeGoRun(t, true, ev("fail", pkg, "TestOld"), ev("fail", pkg, ""))
		var se strings.Builder
		rc := runGoTests(dir, 10*time.Second, func(context.Context, string, []string) (BaseResult, error) {
			return BaseResult{}, context.DeadlineExceeded
		}, &strings.Builder{}, &se)
		if rc != 1 || !strings.Contains(se.String(), "every failure counts") {
			t.Fatalf("exit %d, want 1: %s", rc, se.String())
		}
	})

	t.Run("package failure outside tests: no baseline", func(t *testing.T) {
		dir := fakeGoRun(t, true, ev("fail", pkg, "TestOld"), ev("fail", pkg, ""), ev("fail", "example.test/m/broken", ""))
		var asked []TestID
		if rc := runGoTests(dir, 10*time.Second, fakeBase(base, baseMsgs, &asked), &strings.Builder{}, &strings.Builder{}); rc != 1 || len(asked) != 0 {
			t.Fatalf("exit %d asked %v; a build failure must fail without a base re-run", rc, asked)
		}
	})
}

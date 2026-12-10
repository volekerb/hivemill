package affected

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestNativeGoPreservesDirtyCheckout(t *testing.T) {
	f := newFixture(t)
	f.write("go/go.mod", "module example.test/dirty\n\ngo 1.23\n")
	f.write("tracked.txt", "base\n")
	base := f.commit("base")
	f.write("README.md", "committed change\n")
	f.commit("head")
	f.write("tracked.txt", "unstaged\n")
	f.write("staged.txt", "staged\n")
	f.git("add", "staged.txt")
	f.write("scratch.txt", "untracked\n")
	snapshot := func() []string {
		out := []string{f.git("status", "--porcelain=v1", "-uall"), f.git("diff", "--cached", "--binary")}
		for _, name := range []string{"tracked.txt", "staged.txt", "scratch.txt"} {
			b, err := os.ReadFile(filepath.Join(f.dir, name))
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, string(b))
		}
		return out
	}
	before := snapshot()
	_, errs, rc := runGo(Main, "--root", f.dir, "--base", base, "--run")
	if rc != 2 || !strings.Contains(errs, "uncommitted changes") {
		t.Fatalf("dirty run must refuse: %d %s", rc, errs)
	}
	if !reflect.DeepEqual(before, snapshot()) {
		t.Fatal("refusal changed user edits or index")
	}
	out, errs, rc := runGo(Main, "--root", f.dir, "--base", base, "--list")
	if rc != 0 || strings.TrimSpace(out) != "./..." {
		t.Fatalf("listing: %d %s %s", rc, out, errs)
	}
	if !reflect.DeepEqual(before, snapshot()) {
		t.Fatal("listing changed user edits or index")
	}
}

func TestNativeGoMissingBaseHasRecoveryHint(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "base\n")
	f.commit("base")
	_, errs, rc := runGo(Main, "--root", f.dir, "--base", "missing-ref", "--run")
	if rc != 2 || !strings.Contains(errs, "git fetch") {
		t.Fatalf("missing base: %d %s", rc, errs)
	}
}

func TestNativeGoValidation(t *testing.T) {
	f := newFixture(t)
	f.write("go/go.mod", "module example.test/nativegate\n\ngo 1.23\n")
	f.write("go/value_test.go", "package nativegate\nimport \"testing\"\nfunc TestValue(t *testing.T) {}\n")
	base := f.commit("base")
	f.write("README.md", "changed\n")
	f.commit("change")
	// The fixture's isolated HOME needs a writable compiler cache.
	t.Setenv("GOCACHE", filepath.Join(t.TempDir(), "cache"))
	f.write(".hivemill/evidence.json", "{}\n")
	args := []string{"--root", f.dir, "--base", base, "--run"}
	out, errs, rc := runGo(Main, args...)
	if rc != 0 || !strings.Contains(out, "Ran 1 tests in 1 packages: OK") {
		t.Fatalf("pass: %d %s %s", rc, out, errs)
	}
	f.write("go/value_test.go", "package nativegate\nimport \"testing\"\nfunc TestValue(t *testing.T) { t.Fatal(\"regression\") }\n")
	if _, _, rc := runGo(Main, args...); rc != 2 {
		t.Fatalf("dirty tree passed: %d", rc)
	}
	f.commit("failure")
	if _, _, rc := runGo(Main, args...); rc != 1 {
		t.Fatalf("regression passed: %d", rc)
	}
	if _, _, rc := runGo(Main, append(args, "--head", base)...); rc != 2 {
		t.Fatalf("wrong checkout passed: %d", rc)
	}
	f.write("go/value_test.go", "package nativegate\n")
	f.commit("no tests")
	if _, _, rc := runGo(Main, args...); rc != 2 {
		t.Fatalf("zero tests passed: %d", rc)
	}
}

func TestNativeGoDeadline(t *testing.T) {
	dir := t.TempDir()
	// Fake go keeps the deadline test independent of compiler/cache speed.
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte("#!/bin/sh\nsleep 30\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	start := time.Now()
	rc := runGoTests(dir, 100*time.Millisecond, nil, &strings.Builder{}, &strings.Builder{})
	if rc != ExitBudget || time.Since(start) > 3*time.Second {
		t.Fatalf("deadline: rc=%d elapsed=%s", rc, time.Since(start))
	}
}

func TestNativeGoUnsupportedProject(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "no module\n")
	base := f.commit("base")
	_, errs, rc := runGo(Main, "--root", f.dir, "--base", base, "--run")
	if rc != 2 || !strings.Contains(errs, "gate_cmd") {
		t.Fatalf("unsupported project: %d %s", rc, errs)
	}
}

func TestNativeGoDependentPackageFailure(t *testing.T) {
	f := newFixture(t)
	f.write("go/go.mod", "module example.test/dependent\n\ngo 1.23\n")
	f.write("go/value.go", "package dependent\nfunc Value() int { return 1 }\n")
	f.write("go/consumer/value_test.go", "package consumer\nimport (\"testing\"; value \"example.test/dependent\")\nfunc TestValue(t *testing.T) { if value.Value() != 1 { t.Fatal(\"dependency regression\") } }\n")
	base := f.commit("base")
	f.write("README.md", "changed\n")
	f.commit("docs change")
	args := []string{"--root", f.dir, "--base", base, "--run"}
	if out, errs, rc := runGo(Main, args...); rc != 0 {
		t.Fatalf("baseline: %d %s %s", rc, out, errs)
	}
	f.write("go/value.go", "package dependent\nfunc Value() int { return 2 }\n")
	f.commit("changed dependency")
	out, errs, rc := runGo(Main, args...)
	if rc != 1 || !strings.Contains(out, "dependency regression") {
		t.Fatalf("dependent test missed: %d %s %s", rc, out, errs)
	}
}

func TestNativeGoBaselineFailure(t *testing.T) {
	f := newFixture(t)
	f.write("go/go.mod", "module example.test/baseline\n\ngo 1.23\n")
	f.write("go/old_test.go", "package baseline\nimport \"testing\"\nfunc TestOk(t *testing.T) {}\nfunc TestOld(t *testing.T) { t.Fatal(\"broken on main\") }\n")
	base := f.commit("base")
	f.write("README.md", "changed\n")
	f.commit("docs change")
	t.Setenv("GOCACHE", filepath.Join(t.TempDir(), "cache"))
	args := []string{"--root", f.dir, "--base", base, "--run"}
	out, errs, rc := runGo(Main, args...)
	if rc != 0 || !strings.Contains(out, "baseline failure (also fails on the merge base): example.test/baseline TestOld") {
		t.Fatalf("baseline: %d %s %s", rc, out, errs)
	}
	if wt := f.git("worktree", "list"); strings.Count(wt, "\n") != 0 {
		t.Fatalf("base worktree left behind: %s", wt)
	}
	// A baseline test (same message as on the base) that then panics stops its package;
	// the new failure after it must still count.
	f.write("go/old_test.go", "package baseline\nimport \"testing\"\nfunc TestOk(t *testing.T) {}\nfunc TestOld(t *testing.T) { t.Error(\"broken on main\"); panic(\"stop\") }\nfunc TestZNew(t *testing.T) { t.Fatal(\"new\") }\n")
	f.commit("panic hides a new failure")
	out, errs, rc = runGo(Main, args...)
	if rc != 1 || !strings.Contains(errs, "panicked on the head; its later checks never ran): example.test/baseline TestOld") {
		t.Fatalf("hidden failure passed: %d %s %s", rc, out, errs)
	}
}

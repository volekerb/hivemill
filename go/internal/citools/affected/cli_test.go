package affected

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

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
	rc := runGoTests(dir, 100*time.Millisecond, &strings.Builder{}, &strings.Builder{})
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

func TestSmokeConfigNativeReadOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FACTORY_HOME", home)
	if _, ok := readSmokeConfig(); ok {
		t.Fatal("missing database returned a value")
	}
	if _, err := os.Stat(filepath.Join(home, "db")); !os.IsNotExist(err) {
		t.Fatal("read created database directory")
	}
	if err := os.Mkdir(filepath.Join(home, "db"), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE config(key TEXT, value TEXT); INSERT INTO config VALUES('affected_smoke', 'test_custom.py')"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	if value, ok := readSmokeConfig(); !ok || value != "test_custom.py" {
		t.Fatalf("native read: %q %v", value, ok)
	}
}

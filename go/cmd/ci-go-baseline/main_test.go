package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInheritedRequiresMatchingNamedFailures(t *testing.T) {
	head := parse([]byte("{\"Action\":\"fail\",\"Package\":\"p\",\"Test\":\"TestA\"}\n{\"Action\":\"fail\",\"Package\":\"p\"}\n"), 1)
	same := parse([]byte("{\"Action\":\"fail\",\"Package\":\"p\",\"Test\":\"TestA\"}\n"), 1)
	other := parse([]byte("{\"Action\":\"fail\",\"Package\":\"p\",\"Test\":\"TestB\"}\n"), 1)
	if !inherited(head, same) {
		t.Fatal("matching failure not detected")
	}
	for _, base := range []result{other, parse(nil, 0), parse(nil, 75)} {
		if inherited(head, base) {
			t.Fatal("unrelated or unavailable baseline excused PR")
		}
	}
	head.Packages["compile-failed"] = true
	if inherited(head, same) {
		t.Fatal("build failure excused")
	}
}

// fixture makes a committed one-package repo, enters it and returns a file writer.
func fixture(t *testing.T, testSource string) func(name, body string) {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "go"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		t.Helper()
		a := append([]string{"-c", "user.name=test", "-c", "user.email=test@users.noreply.github.com"}, args...)
		if b, rc := command(root, time.Minute, "git", a...); rc != 0 {
			t.Fatalf("git: %s", b)
		}
	}
	git("init", "-q")
	write("go/go.mod", "module baseline.test/fixture\n\ngo 1.22\n")
	write("go/a_test.go", testSource)
	git("add", ".")
	git("commit", "-qm", "fixture")
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })
	return write
}

func TestBaselineCacheAndNewRegression(t *testing.T) {
	cache := t.TempDir()
	write := fixture(t, "package fixture\nimport \"testing\"\nfunc TestInherited(t *testing.T){t.Fatal(\"existing\")}\n")
	var out bytes.Buffer
	args := []string{"--base", "HEAD", "--cache", cache, "./..."}
	if code := run(args, &out); code != 76 {
		t.Fatalf("inherited exit %d: %s", code, out.String())
	}
	out.Reset()
	if code := run(args, &out); code != 76 || strings.Contains(out.String(), "cached baseline") {
		t.Fatalf("rerun exit %d: %s", code, out.String())
	}
	write("go/a_test.go", "package fixture\nimport \"testing\"\nfunc TestInherited(t *testing.T){t.Fatal(\"existing\")}\nfunc TestNewRegression(t *testing.T){t.Fatal(\"new\")}\n")
	out.Reset()
	if code := run(args, &out); code != 1 {
		t.Fatalf("new regression exit %d: %s", code, out.String())
	}
}

func TestBaselineCleanEnv(t *testing.T) {
	t.Setenv("FACTORY_PUSH_TASK", "T-1")
	fixture(t, "package fixture\nimport (\"os\"; \"testing\")\nfunc TestEnv(t *testing.T){if _, ok := os.LookupEnv(\"FACTORY_PUSH_TASK\"); ok {t.Fatal(\"leaked\")}}\n")
	var out bytes.Buffer
	// The PR side still inherits the variable and fails; the baseline must pass.
	if code := run([]string{"--base", "HEAD", "--cache", t.TempDir(), "./..."}, &out); code != 1 {
		t.Fatalf("exit %d, want 1: %s", code, out.String())
	}
}

func TestBaselineFailureNotCached(t *testing.T) {
	cache := t.TempDir()
	write := fixture(t, "package fixture\nimport \"testing\"\nfunc TestA(t *testing.T){t.Fatal(\"existing\")}\n")
	args := []string{"--base", "HEAD", "--cache", cache, "./..."}
	var out bytes.Buffer
	check := func(want int, cached bool) {
		t.Helper()
		out.Reset()
		if code := run(args, &out); code != want || strings.Contains(out.String(), "cached baseline") != cached {
			t.Fatalf("exit %d, want %d (cached %v): %s", code, want, cached, out.String())
		}
	}
	entries := func() []string {
		t.Helper()
		files, err := filepath.Glob(filepath.Join(cache, "*"))
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	check(76, false)
	if files := entries(); len(files) != 0 {
		t.Fatalf("failing baseline cached: %v", files)
	}
	check(76, false)

	// A passing baseline is cached and reused.
	write = fixture(t, "package fixture\nimport \"testing\"\nfunc TestA(t *testing.T){}\n")
	write("go/a_test.go", "package fixture\nimport \"testing\"\nfunc TestA(t *testing.T){t.Fatal(\"new\")}\n")
	check(1, false)
	check(1, true)

	// A failing entry left by an older run is recomputed, not trusted.
	files := entries()
	if len(files) != 1 {
		t.Fatalf("cache entries: %v", files)
	}
	poisoned := `{"Failed":{"baseline.test/fixture/TestA":true},"Packages":{"baseline.test/fixture":true},"Code":1}`
	if err := os.WriteFile(files[0], []byte(poisoned), 0600); err != nil {
		t.Fatal(err)
	}
	check(1, false)
}

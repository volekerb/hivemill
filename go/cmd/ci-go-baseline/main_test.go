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

func TestBaselineCacheAndNewRegression(t *testing.T) {
	root := t.TempDir()
	cache := t.TempDir()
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
	write("go/a_test.go", "package fixture\nimport \"testing\"\nfunc TestInherited(t *testing.T){t.Fatal(\"existing\")}\n")
	git("add", ".")
	git("commit", "-qm", "fixture")
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)
	var out bytes.Buffer
	args := []string{"--base", "HEAD", "--cache", cache, "./..."}
	if code := run(args, &out); code != 76 {
		t.Fatalf("inherited exit %d: %s", code, out.String())
	}
	out.Reset()
	if code := run(args, &out); code != 76 || !strings.Contains(out.String(), "cached baseline") {
		t.Fatalf("cache exit %d: %s", code, out.String())
	}
	write("go/a_test.go", "package fixture\nimport \"testing\"\nfunc TestInherited(t *testing.T){t.Fatal(\"existing\")}\nfunc TestNewRegression(t *testing.T){t.Fatal(\"new\")}\n")
	out.Reset()
	if code := run(args, &out); code != 1 {
		t.Fatalf("new regression exit %d: %s", code, out.String())
	}
}

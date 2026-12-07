package langshare

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestNoPythonInRepo keeps G-048: no tracked Python file outside roles/.
func TestNoPythonInRepo(t *testing.T) {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Skipf("not in a git worktree: %v", err)
	}
	root := strings.TrimSpace(string(out))
	found, err := PythonFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) > 0 {
		t.Fatalf("tracked Python files outside roles/ (G-048: port them to Go and delete them):\n%s", strings.Join(found, "\n"))
	}
}

func TestIsPythonShebang(t *testing.T) {
	for line, want := range map[string]bool{
		"#!/usr/bin/python3\n":             true,
		"#!/usr/bin/python":                true,
		"#!/usr/bin/env python3":           true,
		"#!/usr/bin/env python\r\n":        true,
		"#!/usr/bin/env -S python3 -u":     true,
		"#!/usr/local/bin/python3.12 -I":   true,
		"#!/bin/sh":                        false,
		"#!/usr/bin/env bash":              false,
		"# python helper":                  false,
		"#!/usr/bin/env pythonista-runner": false,
		"":                                 false,
	} {
		if got := IsPythonShebang(line); got != want {
			t.Errorf("IsPythonShebang(%q) = %v, want %v", line, got, want)
		}
	}
}

func TestPythonFilesFindsNameAndShebang(t *testing.T) {
	root := t.TempDir()
	put := func(p, s string) {
		t.Helper()
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("ci/tool.py", "print(1)\n")
	put("ci/run", "#!/usr/bin/env python3\nprint(1)\n")
	put("ci/run.sh", "#!/bin/sh\necho python\n")
	put("docs/x.md", "#!/usr/bin/python3 is not code here\n")
	put("roles/old/keep.py", "print(1)\n")
	put("roles/old/keep", "#!/usr/bin/python3\n")
	put("untracked.py", "print(1)\n")
	put("empty", "")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("add", "ci", "docs", "roles", "empty")

	found, err := PythonFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"ci/run", "ci/tool.py", "docs/x.md"}
	if !reflect.DeepEqual(found, want) {
		t.Fatalf("PythonFiles = %v, want %v", found, want)
	}
}

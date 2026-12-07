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
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not installed: %v", err)
	}
	out, err := git(".", "rev-parse", "--show-toplevel", "--git-path", "index")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 2 {
		t.Fatalf("git rev-parse: unexpected output %q", out)
	}
	root, index := lines[0], lines[1]
	if !filepath.IsAbs(index) {
		index = filepath.Join(".", index)
	}
	// Opening the index puts it in go test's cache key, so staging a new
	// Python file invalidates a cached pass.
	if _, err := os.ReadFile(index); err != nil {
		t.Fatal(err)
	}
	found, err := PythonFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) > 0 {
		t.Fatalf("tracked Python files outside roles/ (G-048: port them to Go and delete them):\n%s", strings.Join(found, "\n"))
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
	put("ci/stub.pyi", "x: int\n")
	put("ci/fast.pyx", "x = 1\n")
	put("ci/run", "#!/usr/bin/env python3\nprint(1)\n")
	put("ci/runw", "#!/usr/bin/pythonw\n")
	put("ci/envvar", "#!/usr/bin/env PYTHONPATH=lib python3\n")
	put("ci/run.sh", "#!/bin/sh\necho python\n")
	put("ci/blob.bin", strings.Repeat("x", 4096)) // no newline: read stays bounded
	put("docs/notes.md", "# python notes\n")
	put("roles/old/keep.py", "print(1)\n")
	put("roles/old/keep", "#!/usr/bin/python3\n")
	put("untracked.py", "print(1)\n")
	put("empty", "")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		cmd.Env = cleanEnv()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	put("tools/gone", "#!/usr/bin/env python3\n")
	git("add", "ci", "docs", "roles", "tools", "empty")
	// Deleted from the worktree but still in the index: the blob is read.
	if err := os.Remove(filepath.Join(root, "tools", "gone")); err != nil {
		t.Fatal(err)
	}

	found, err := PythonFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"ci/envvar", "ci/fast.pyx", "ci/run", "ci/runw", "ci/stub.pyi", "ci/tool.py", "tools/gone"}
	if !reflect.DeepEqual(found, want) {
		t.Fatalf("PythonFiles = %v, want %v", found, want)
	}
}

// TestPythonFilesIgnoresHookGitEnv checks that a hook's GIT_DIR does not
// redirect the listing to another repository.
func TestPythonFilesIgnoresHookGitEnv(t *testing.T) {
	root := t.TempDir()
	cmd := exec.Command("git", "-C", root, "init", "-q")
	cmd.Env = cleanEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "missing.git"))
	found, err := PythonFiles(root)
	if err != nil {
		t.Fatalf("PythonFiles with GIT_DIR set: %v", err)
	}
	if len(found) != 0 {
		t.Fatalf("PythonFiles = %v, want none", found)
	}
}

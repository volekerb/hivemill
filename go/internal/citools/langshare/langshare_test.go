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
	// Fail closed: without git or outside a checkout the guard cannot run,
	// and a skip would pass silently.
	out, err := git(".", "rev-parse", "--show-toplevel", "--git-path", "index")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 2 {
		t.Fatalf("git rev-parse: unexpected output %q", out)
	}
	root, index := lines[0], lines[1]
	index, err = filepath.Abs(index)
	if err != nil {
		t.Fatal(err)
	}
	// The index lives outside this Go module, so go test ignores an open
	// dependency on it. Chdir is tracked even outside the module. Git writes
	// the index by renaming index.lock, changing the containing directory's
	// metadata and invalidating the cached result (also in linked worktrees).
	t.Chdir(filepath.Dir(index))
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

// TestPythonFilesReadsEveryConflictStage checks that a conflicted path is
// flagged when any stage blob is Python, and listed once.
func TestPythonFilesReadsEveryConflictStage(t *testing.T) {
	root := t.TempDir()
	run := func(stdin string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		cmd.Env = cleanEnv()
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	run("", "init", "-q")
	base := run("#!/bin/sh\n", "hash-object", "-w", "--stdin")
	ours := run("#!/bin/bash\n", "hash-object", "-w", "--stdin")
	theirs := run("#!/usr/bin/env python3\n", "hash-object", "-w", "--stdin")
	run("100644 "+base+" 1\tci/run\n100644 "+ours+" 2\tci/run\n100644 "+theirs+" 3\tci/run\n",
		"update-index", "--index-info")

	found, err := PythonFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"ci/run"}; !reflect.DeepEqual(found, want) {
		t.Fatalf("PythonFiles = %v, want %v", found, want)
	}
}

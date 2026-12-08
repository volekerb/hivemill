package main

import (
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// dryRunHome is gateHome with a real checkout: a temp bare repo is its origin, and main holds tracked.txt. It returns
// the checkout and a function that commits a file to origin main from another clone.
func dryRunHome(t *testing.T) (cli, string, string, func(name string)) {
	t.Helper()
	c, home := standalone(t)
	t.Setenv("FACTORY_AGENT", "")
	t.Setenv("CLAUDECODE", "")
	for _, kv := range []string{"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid"} {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	root := t.TempDir()
	origin := filepath.Join(root, "origin.git")
	git := func(dir string, args ...string) {
		t.Helper()
		if dir != "" {
			args = append([]string{"-C", dir}, args...)
		}
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	commit := func(dir, name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		git(dir, "add", name)
		git(dir, "commit", "-q", "-m", "add "+name)
		git(dir, "push", "-q", "origin", "HEAD:main")
	}
	git("", "init", "-q", "--bare", "-b", "main", origin)
	seed := filepath.Join(root, "seed")
	git("", "init", "-q", "-b", "main", seed)
	git(seed, "remote", "add", "origin", origin)
	commit(seed, "tracked.txt")
	checkout := filepath.Join(root, "checkout")
	git("", "clone", "-q", origin, checkout)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", checkout, "--gate", "make test")
	return c, home, checkout, func(name string) { commit(seed, name) }
}

func TestProjectGateDryRunRefusesFailing(t *testing.T) {
	c, home, _, _ := dryRunHome(t)
	code, out, errs := c.run("", "project", "gate", "www", "--gate", "echo dry-run-says-hi", "--gate", "exit 7")
	if code != 3 || !strings.Contains(errs, "failed its dry run") {
		t.Fatalf("a failing gate command: %d %q", code, errs)
	}
	if !strings.Contains(out, "exit 7") || !strings.Contains(out, "dry-run-says-hi") {
		t.Errorf("the dry run prints the exit code and the output tail: %q", out)
	}
	if got := gateOf(t, home); got != "make test" {
		t.Fatalf("a refused gate command was stored: %q", got)
	}
}

func TestProjectGateDryRunSetsPassing(t *testing.T) {
	c, home, _, _ := dryRunHome(t)
	out := c.ok("project", "gate", "www", "--gate", "test -f tracked.txt", "--gate", "echo all-good")
	if !strings.Contains(out, "exit 0") || !strings.Contains(out, "all-good") || !strings.Contains(out, "fresh clone") {
		t.Errorf("dry run output %q", out)
	}
	if got := gateOf(t, home); got != "test -f tracked.txt && echo all-good" {
		t.Fatalf("gate %q", got)
	}
}

func TestProjectGateDryRunFreshClone(t *testing.T) {
	c, home, checkout, push := dryRunHome(t)
	// a build artifact present only in the caller's working tree is not there for the gate
	if err := os.WriteFile(filepath.Join(checkout, "artifact.out"), []byte("built\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := c.run("", "project", "gate", "www", "--gate", "test -f artifact.out"); code != 3 || !strings.Contains(errs, "failed its dry run") {
		t.Fatalf("a command that needs a caller-only file: %d %q", code, errs)
	}
	if got := gateOf(t, home); got != "make test" {
		t.Fatalf("gate %q", got)
	}
	// main as origin has it now, not the caller's stale checkout; the gate's environment has no Claude variables
	push("fresh.txt")
	t.Setenv("CLAUDE_DRYRUN_PROBE", "1")
	c.ok("project", "gate", "www", "--gate", "test -f fresh.txt", "--gate", `test -z "$CLAUDE_DRYRUN_PROBE"`, "--gate", "test ! -e artifact.out")
	if got := gateOf(t, home); !strings.HasPrefix(got, "test -f fresh.txt") {
		t.Fatalf("gate %q", got)
	}
	if _, err := os.Stat(filepath.Join(checkout, "fresh.txt")); err == nil {
		t.Fatal("the dry run wrote into the caller's checkout")
	}
}

// --no-check is a bypass: the owner may use it, the planner and task sessions may not.
func TestProjectGateNoCheckBypass(t *testing.T) {
	c, home, _, _ := dryRunHome(t)
	c.ok("project", "gate", "www", "--no-check", "--gate", "exit 7")
	if got := gateOf(t, home); got != "exit 7" {
		t.Fatalf("owner --no-check: gate %q", got)
	}
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, role := range []string{"planner", "task", "coder"} {
		name := "agent-" + role
		if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES(?,?,'live')", name, role); err != nil {
			t.Fatal(err)
		}
		t.Setenv("FACTORY_AGENT", name)
		if code, _, errs := c.run("", "project", "gate", "www", "--no-check", "--gate", "true", "--owner-words", "change the gate of www"); code == 0 {
			t.Errorf("%s set the gate with --no-check: %q", role, errs)
		}
		if got := gateOf(t, home); got != "exit 7" {
			t.Fatalf("%s changed the gate to %q", role, got)
		}
	}
}

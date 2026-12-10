package main

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitCheckout is a project checkout whose origin is a temp bare repo; main holds tracked.txt. push commits a file to
// origin main from another clone, so the checkout falls behind.
func gitCheckout(t *testing.T) (checkout string, push func(name string)) {
	t.Helper()
	for _, kv := range []string{"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=1+t@users.noreply.github.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=1+t@users.noreply.github.com"} {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	root := t.TempDir()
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
	git(root, "init", "-q", "--bare", "-b", "main", "origin.git")
	seed := filepath.Join(root, "seed")
	git("", "init", "-q", "-b", "main", seed)
	git(seed, "remote", "add", "origin", filepath.Join(root, "origin.git"))
	commit(seed, "tracked.txt")
	checkout = filepath.Join(root, "checkout")
	// a relative origin URL, as `git clone ../origin.git` records it: the dry run resolves it from the checkout
	git(root, "clone", "-q", "origin.git", "checkout")
	git(checkout, "remote", "set-url", "origin", "../origin.git")
	return checkout, func(name string) { commit(seed, name) }
}

// dryRunHome is gateHome with a real checkout (gitCheckout).
func dryRunHome(t *testing.T) (cli, string, string, func(name string)) {
	t.Helper()
	c, home := standalone(t)
	t.Setenv("FACTORY_AGENT", "")
	t.Setenv("CLAUDECODE", "")
	checkout, push := gitCheckout(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", checkout, "--gate", "make test")
	return c, home, checkout, push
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

// A caller's GIT_DIR must not reach the command: git there works on the fresh clone.
func TestGateDryRunDropsCallerGitDir(t *testing.T) {
	c, home, checkout, _ := dryRunHome(t)
	t.Setenv("GIT_DIR", checkout+"/.git")
	out := c.ok("project", "gate", "www", "--gate", `test -z "${GIT_DIR-}" && test -f tracked.txt`)
	if !strings.Contains(out, "exit 0") {
		t.Errorf("dry run output %q", out)
	}
	if got := gateOf(t, home); got == "" {
		t.Fatal("gate not set")
	}
}

func TestGateDryRunNoOrigin(t *testing.T) {
	c, home, checkout, _ := dryRunHome(t)
	t.Setenv("LANG", "de_DE.UTF-8")
	if out, err := gitOut(context.Background(), checkout, "remote", "remove", "origin"); err != nil {
		t.Fatal(err, out)
	}
	out := c.ok("project", "gate", "www", "--gate", "test -f tracked.txt")
	if !strings.Contains(out, "has no origin") || !strings.Contains(out, "exit 0") {
		t.Errorf("dry run output %q", out)
	}
	if got := gateOf(t, home); got != "test -f tracked.txt" {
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

// --no-check is the owner's bypass: the planner, task sessions and the boss (even with the owner's words) may not use it.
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
	for _, role := range []string{"planner", "task", "coder", "boss"} {
		if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES(?,?,'live')", role, role); err != nil {
			t.Fatal(err)
		}
	}
	for _, role := range []string{"planner", "task", "coder", "boss"} {
		t.Setenv("FACTORY_AGENT", role)
		if role == "boss" {
			bossSays(c)
		}
		if code, _, errs := c.run("", "project", "gate", "www", "--no-check", "--gate", "true", "--owner-words", "change the gate of www"); code == 0 {
			t.Errorf("%s set the gate with --no-check: %q", role, errs)
		} else if role == "boss" && !strings.Contains(errs, "owner's bypass") {
			t.Errorf("boss --no-check: %q", errs)
		}
		if got := gateOf(t, home); got != "exit 7" {
			t.Fatalf("%s changed the gate to %q", role, got)
		}
	}
	// the boss with the owner's words goes through the dry run instead
	bossSays(c)
	if code, out, errs := c.run("", "project", "gate", "www", "--gate", "true", "--owner-words", "change the gate of www"); code != 0 || !strings.Contains(out, "dry run: exit 0") {
		t.Fatalf("boss dry run: %d %q %q", code, out, errs)
	}
	if got := gateOf(t, home); got != "true" {
		t.Fatalf("gate %q", got)
	}
}

// bossSays records the owner's words "change the gate of www" in the boss pane (FACTORY_AGENT is boss).
func bossSays(c cli) {
	c.run(`{"session_id":"sid-1"}`, "run", "hook-session")
	c.run(`{"session_id":"sid-1","hook_event_name":"UserPromptSubmit","prompt":"change the gate of www"}`, "boss", "hook")
}

func TestGateDryRunRedactsOriginToken(t *testing.T) {
	// the user info is built at run time, so the test holds no credential-shaped literal
	cred := strings.Join([]string{"zz-user", "zz-pw"}, ":")
	for in, want := range map[string]string{
		"https://" + cred + "@host.invalid/o/r.git":         "https://host.invalid/o/r.git",
		"git" + "@host.invalid:o/r.git":                     "git" + "@host.invalid:o/r.git",
		"https://host.invalid/x.git?k=zz-pw":                "https://host.invalid/x.git",
		"../origin.git":                                     "../origin.git",
		"https://" + cred + "%zz" + "@host.invalid/o/r.git": "https://host.invalid/o/r.git",
	} {
		if got := redactURL(in); got != want || strings.Contains(got, "zz-pw") {
			t.Errorf("redactURL(%q) = %q, want %q", in, got, want)
		}
	}
	msg := "fatal: unable to access 'https://" + cred + "/x" + "@host.invalid/o/r/': not found"
	if got := redactText(msg); strings.Contains(got, "zz-pw") || !strings.Contains(got, "https://host.invalid/o/r/") {
		t.Errorf("redactText(%q) = %q", msg, got)
	}
}

func TestTaskAddDryRunsProofsOnBase(t *testing.T) {
	c, _, _, _ := dryRunHome(t)
	c.ok("goal", "new", "--project", "www", "--title", "dry run")
	code, _, errs := c.run("", "task", "add", "--goal", "G-001", "--title", "t", "--spec", "FILES: other.txt",
		"--acceptance", "1. a - cmd:cd zz-nodir && true => exit 0")
	if code != 3 || !strings.Contains(errs, "criterion 1") || !strings.Contains(errs, "base commit") {
		t.Fatalf("a proof whose program does not exist: %d %q", code, errs)
	}
	// a proof that only fails on base is the work that is missing: filed
	c.ok("task", "add", "--goal", "G-001", "--title", "t", "--spec", "s", "--acceptance", "1. a - cmd:test -f missing.txt => exit 0")
	// a draft is not dry-run, and promoting it is
	c.ok("task", "add", "--goal", "G-001", "--title", "d", "--spec", "FILES: other.txt", "--draft",
		"--acceptance", "1. a - cmd:cd zz-nodir && true => exit 0")
	code, _, errs = c.run("", "task", "update", "T-0002", "--status", "todo")
	if code != 3 || !strings.Contains(errs, "base commit") {
		t.Fatalf("promoting a draft: %d %q", code, errs)
	}
	c.ok("config", "proof_dryrun_timeout_s", "0")
	c.ok("task", "update", "T-0002", "--status", "todo")
}

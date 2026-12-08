package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"factory/go/internal/hm"
)

// L-061: a gate command was set that needed build artifacts and a library the gate environment lacks, so every gate
// after it failed. `hivemill project gate` therefore runs the proposed command first in a fresh clone of the project's
// base branch, in the gate's own environment, and sets it only when it exits 0.

// gateDryRunTail is how many output lines the dry run prints.
const gateDryRunTail = 15

// gateDryRun clones the project's base branch from its origin into a temp directory, runs cmd there as the gate would
// and prints the exit code and the output tail. It reports whether the command passed.
func gateDryRun(r *hm.Runner, s *hm.SQLite, project, cmd string, stdout io.Writer) (bool, error) {
	ps, err := s.Projects()
	if err != nil {
		return false, err
	}
	i := slices.IndexFunc(ps, func(p hm.Project) bool { return p.ID == project })
	if i < 0 {
		return false, fmt.Errorf("%w: no project %s (`hivemill project add`)", hm.ErrRefused, project)
	}
	p := ps[i]
	if p.RepoPath == "" {
		return false, fmt.Errorf("%w: project %s has no checkout path to clone from", hm.ErrRefused, project)
	}
	base := p.Base
	if base == "" {
		base = "main"
	}
	// the origin holds what main is now; a checkout without one is cloned itself (its committed base branch only)
	src := p.RepoPath
	if out, err := gitOut(p.RepoPath, "remote", "get-url", "origin"); err == nil && out != "" {
		src = out
	}
	tmp, err := os.MkdirTemp("", "hivemill-gate-dryrun-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)
	clone := filepath.Join(tmp, "clone")
	if out, err := gitOut("", "clone", "--quiet", "--no-hardlinks", "--single-branch", "--branch", base, "--", src, clone); err != nil {
		return false, fmt.Errorf("dry run: clone %s of %s: %v: %s", base, src, err, out)
	}
	fmt.Fprintf(stdout, "dry run: %q in a fresh clone of %s %s\n", cmd, src, base)
	rc, text := r.DryRunProjectGate(project, clone, cmd, tmp)
	fmt.Fprintf(stdout, "dry run: exit %d\n", rc)
	if tail := outputTail(text, gateDryRunTail); tail != "" {
		fmt.Fprintln(stdout, tail)
	}
	return rc == 0, nil
}

// gitOut runs git (in dir when it is set) without the caller's repository variables and returns its trimmed output.
func gitOut(dir string, args ...string) (string, error) {
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	c := exec.Command("git", args...)
	c.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GIT_DIR=") || strings.HasPrefix(kv, "GIT_WORK_TREE=") || strings.HasPrefix(kv, "GIT_INDEX_FILE=")
	})
	out, err := c.CombinedOutput()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		err = fmt.Errorf("git exited %d", ee.ExitCode())
	}
	return strings.TrimSpace(string(out)), err
}

// outputTail is the last n lines of s.
func outputTail(s string, n int) string {
	ls := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(ls) > n {
		ls = ls[len(ls)-n:]
	}
	return strings.TrimSpace(strings.Join(ls, "\n"))
}

// noCheckRefused reports whether the caller's role may not skip the dry run: the planner and task sessions propose
// gate commands, so theirs are always checked.
func noCheckRefused(r *hm.Runner) bool {
	if r.Env.Actor == "" || r.Env.Actor == "owner" {
		return false
	}
	switch r.Store.AgentRole(r.Env.Actor) {
	case "planner", "task", "coder":
		return true
	}
	return false
}

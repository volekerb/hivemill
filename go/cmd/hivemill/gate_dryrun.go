package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"factory/go/internal/hm"
)

// L-061: a gate command was set that needed build artifacts and a library the gate environment lacks, so every gate
// after it failed. `hivemill project gate` therefore runs the proposed command first in a fresh clone of the project's
// base branch, in the gate's own environment, and sets it only when it exits 0.

// gateDryRunTail is how many output lines the dry run prints.
const gateDryRunTail = 15

// gateDryRunCloneLimit bounds the clone, which never prompts for credentials.
const gateDryRunCloneLimit = 10 * time.Minute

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
	// Ctrl-C, SIGTERM or a closed terminal kills the command's group and still removes the clone
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	tmp, err := os.MkdirTemp("", "hivemill-gate-dryrun-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)
	clone, shown, local, base, err := cloneProjectBase(ctx, p, tmp)
	if err != nil {
		if ctx.Err() != nil {
			return false, fmt.Errorf("dry run interrupted; the gate of %s is unchanged", project)
		}
		return false, err
	}
	fmt.Fprintf(stdout, "dry run: %q in a fresh clone of %s %s%s on this machine\n", cmd, shown, base, local)
	rc, text, err := r.DryRunProjectGate(ctx, project, clone, cmd)
	if err != nil {
		return false, err
	}
	if ctx.Err() != nil {
		return false, fmt.Errorf("dry run interrupted; the gate of %s is unchanged", project)
	}
	fmt.Fprintf(stdout, "dry run: exit %d\n", rc)
	if tail := outputTail(text, gateDryRunTail); tail != "" {
		fmt.Fprintln(stdout, tail)
	}
	return rc == 0, nil
}

// cloneProjectBase clones the project's base branch from its origin (a checkout without one: its committed base branch)
// into tmp/clone. It returns the clone, the origin shown without credentials, a note for a checkout without an origin and
// the branch cloned. A clone that fails is an error whose text holds no credentials.
func cloneProjectBase(ctx context.Context, p hm.Project, tmp string) (clone, shown, local, base string, err error) {
	base = p.Base
	if base == "" {
		base = "main"
	}
	// the origin holds what main is now; a checkout without one is cloned itself (its committed base branch only)
	src := p.RepoPath
	gctx, gcancel := context.WithTimeout(ctx, time.Minute)
	out, err := gitOut(gctx, p.RepoPath, "remote", "get-url", "origin")
	gcancel()
	switch {
	case err == nil && out != "":
		src = out
	case strings.Contains(out, "No such remote"):
		local = " (the checkout has no origin: its committed branch)"
	default:
		return "", "", "", "", fmt.Errorf("dry run: read the origin of %s: %v: %s", p.ID, err, redactText(out))
	}
	shown = redactURL(src)
	clone = filepath.Join(tmp, "clone")
	cctx, cancel := context.WithTimeout(ctx, gateDryRunCloneLimit)
	defer cancel()
	// from the checkout, so a relative origin URL resolves as git resolves it there
	if out, err := gitOut(cctx, p.RepoPath, "clone", "--quiet", "--no-hardlinks", "--branch", base, "--", src, clone); err != nil {
		return "", "", "", "", fmt.Errorf("dry run: clone %s of %s: %v: %s", base, shown, err, redactText(strings.ReplaceAll(out, src, shown)))
	}
	return clone, shown, local, base, nil
}

// gitOut runs git (in dir when it is set) without the caller's repository variables and returns its trimmed output.
func gitOut(ctx context.Context, dir string, args ...string) (string, error) {
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	c := exec.CommandContext(ctx, "git", args...)
	c.WaitDelay = 10 * time.Second
	// git's helpers (remote-https, ssh) die with it, so a cut clone leaves no writer in the temp dir
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(gitRepoVars, name) || strings.HasPrefix(name, "GIT_CONFIG_KEY_") || strings.HasPrefix(name, "GIT_CONFIG_VALUE_") ||
			name == "LC_ALL" || name == "LANGUAGE"
	})
	// never wait on a credential prompt: a missing credential fails the clone (an ssh prompt ends at the clone limit)
	// LC_ALL=C: the dry run reads git's "No such remote" message
	c.Env = append(env, "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=true", "SSH_ASKPASS=true", "LC_ALL=C", "LANGUAGE=C")
	out, err := c.CombinedOutput()
	if errors.Is(err, exec.ErrWaitDelay) { // git exited 0; a helper (an ssh ControlMaster) kept its pipe open
		err = nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		err = fmt.Errorf("git exited %d", ee.ExitCode())
	}
	return strings.TrimSpace(string(out)), err
}

// gitRepoVars point git at another repository or config, or let it prompt; gitOut drops them.
var gitRepoVars = []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_PREFIX", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT",
	"GIT_TERMINAL_PROMPT", "GIT_ASKPASS", "SSH_ASKPASS"}

// outputTail is the last n lines of s.
func outputTail(s string, n int) string {
	ls := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(ls) > n {
		ls = ls[len(ls)-n:]
	}
	return strings.TrimSpace(strings.Join(ls, "\n"))
}

// redactURL drops the user info and the query (a token) from a URL, so the dry run never prints it.
func redactURL(u string) string {
	if pu, err := url.Parse(u); err == nil && (pu.User != nil || pu.RawQuery != "" || pu.Fragment != "") {
		pu.User, pu.RawQuery, pu.ForceQuery, pu.Fragment, pu.RawFragment = nil, "", false, "", ""
		return pu.String()
	} else if err != nil {
		return redactText(u)
	}
	return u
}

// redactText drops the user info of every URL in s, also of URLs that url.Parse refuses (a bad percent escape, a
// decoded token with a slash); it may cut more than the user info, never less.
func redactText(s string) string { return userInfo.ReplaceAllString(s, "$1") }

var userInfo = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^\s@'"]*@`)

// noCheckRefused reports whether the caller may not skip the dry run. --no-check is the owner's bypass from a plain
// shell: the planner, task sessions and the boss (even with the owner's words) always have their gate command checked.
func noCheckRefused(r *hm.Runner) bool {
	return r.Env.AgentSession || (r.Env.Actor != "" && r.Env.Actor != "owner")
}

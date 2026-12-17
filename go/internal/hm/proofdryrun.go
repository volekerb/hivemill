package hm

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func init() {
	// A proof of a task being filed or promoted is run once on the base commit, in a clean checkout (ProofDryRun);
	// a proof that takes longer is not refused. 0 or off = the filing dry run is off.
	Defaults["proof_dryrun_timeout_s"] = "120"
}

// proofDryRunLimit is the filing dry run's time limit per proof from config proof_dryrun_timeout_s (0 = off).
func proofDryRunLimit(cfg func(string) string) time.Duration {
	v := strings.ToLower(strings.TrimSpace(cfg("proof_dryrun_timeout_s")))
	if v == "off" || v == "0" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		n, _ = strconv.Atoi(Defaults["proof_dryrun_timeout_s"])
	}
	return time.Duration(n) * time.Second
}

// ProofDryRunLimit is proofDryRunLimit for the CLI.
func ProofDryRunLimit(cfg func(string) string) time.Duration { return proofDryRunLimit(cfg) }

// DryRunProof runs one proof of kind cmd (bash -o pipefail -c, as the gate runs it) or test (bash -c, shell form
// only) in dir, a clean checkout of the base commit, in the gate's environment (jobEnv, no repository variables) and
// own session. A limit that runs out ends its whole process group (exit 124).
func DryRunProof(ctx context.Context, dir, kind, proof string, limit time.Duration) (int, string) {
	return DryRunCriterion(ctx, dir, Criterion{Kind: kind, Proof: proof}, limit)
}

// DryRunCriterion uses the same typed invocation as the gate for runner proofs.
func DryRunCriterion(ctx context.Context, dir string, c Criterion, limit time.Duration) (int, string) {
	env := slices.DeleteFunc(jobEnv(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(dryRunGitVars, name) || strings.HasPrefix(name, "GIT_CONFIG_KEY_") || strings.HasPrefix(name, "GIT_CONFIG_VALUE_")
	})
	argv := []string{"bash", "-c", c.Proof}
	if proof, err := c.runnerProof(); err != nil {
		return 126, err.Error()
	} else if proof != nil {
		dir, argv = proof.command(dir)
	} else if c.Kind == "cmd" {
		argv = []string{"bash", "-o", "pipefail", "-c", c.Proof}
	}
	rc, out, errs := runCtxAttr(ctx, &syscall.SysProcAttr{Setsid: true}, limit, dir, "", env, argv...)
	return rc, out + errs
}

// DryRunnableProofs are the criteria a filing dry run runs: each cmd: proof and each test: proof that is a shell
// command. A bare test name or file is no command; the gate finds its runner.
func DryRunnableProofs(acceptance string) []Criterion {
	var out []Criterion
	for _, c := range Criteria(acceptance) {
		if c.Proof != "" && (c.Kind == "cmd" || c.Kind == "test" && strings.ContainsAny(strings.TrimSpace(c.Proof), " \t")) {
			out = append(out, c)
		}
	}
	return out
}

var (
	proofShellErrRe = regexp.MustCompile(`(?m)(?:syntax error|unexpected token|unexpected EOF while looking for)`)
	proofNotFoundRe = regexp.MustCompile(`(?m)(?:^|: )(?:line \d+: )?\S+: (?:command not found|No such file or directory)`)
	// the Go tool's reasons a package pattern can never run here, whatever the work does
	goOutsideRe = regexp.MustCompile(`does not contain main module|go\.mod file not found|cannot find main module|` +
		`directory prefix \S+ outside|outside main module`)
	goNoPackagesRe = regexp.MustCompile(`matched no packages|no packages to (?:test|build|vet)|` +
		`no required module provides package|is not in std|directory not found`)
	// the package manager's own report that the checkout has no installed dependencies (pnpm, npm, yarn)
	missingDepsRe = regexp.MustCompile(`(?m)package\.json exists, but node_modules missing`)
	// a program word with no slash that the shell cannot find: a real missing program
	bareNotFoundRe = regexp.MustCompile(`(?m)(?:^|[: ])[^\s:/]+: command not found`)
	pathTokenRe    = regexp.MustCompile(`(\./[\w./-]+|[\w.-]+(?:/[\w.-]+)+)`)
)

// ProofWrongReason says why a proof's run on the base commit failed for a reason no work of the task can change (""
// = it passed, failed for a reason the work may fix, or the reason is unknown). rc 124 is a timeout, never refused.
// Refused: exit 126 or 127, a shell syntax error, a program or named path not found, and the Go tool reporting that
// the module or a package pattern cannot be used. A missing path or package that a file of the spec's FILES line
// contains is one the task adds, so it is not refused, and with no FILES line only a syntax error, a command word
// with no slash that is not found, and the Go outside-module reasons are refused. A proof that fails, or passes, for any other reason is fine.
func ProofWrongReason(rc int, out string, specFiles map[string]bool) string {
	if rc == 0 || rc == 124 {
		return ""
	}
	// the dry run's checkout has no installed dependencies: a program the package manager reports not found is then
	// the checkout's, not the spec's. A syntax error or a Go outside-module reason is still the spec's.
	if missingDepsRe.MatchString(out) && !proofShellErrRe.MatchString(out) && !goOutsideRe.MatchString(out) {
		return ""
	}
	tail := truncate(strings.TrimSpace(proofTailLines(out, 3)), 160)
	switch {
	case proofShellErrRe.MatchString(out):
		return fmt.Sprintf("exit %d: the shell reports a syntax error (%s)", rc, tail)
	case goOutsideRe.MatchString(out):
		return fmt.Sprintf("exit %d: the Go tool says the package is outside the module (%s): run it inside the module "+
			"directory with `go -C <dir> ...` or `cd <dir> && ...`", rc, tail)
	case bareNotFoundRe.MatchString(out):
		return fmt.Sprintf("exit %d: the command is not found on PATH (%s)", rc, tail)
	case rc == 126 || rc == 127 || proofNotFoundRe.MatchString(out) || goNoPackagesRe.MatchString(out):
		// a path the task adds, or a spec that names no files (so what it adds is unknown), is not a defect
		if len(specFiles) == 0 || addedByTask(out, specFiles) {
			return ""
		}
		if rc == 126 || rc == 127 {
			return fmt.Sprintf("exit %d: the command is not found or not executable (%s)", rc, tail)
		}
		return fmt.Sprintf("exit %d: a program, path or package it names is not found (%s)", rc, tail)
	}
	return ""
}

func proofTailLines(s string, n int) string {
	ls := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(ls) > n {
		ls = ls[len(ls)-n:]
	}
	return strings.Join(ls, " | ")
}

// addedByTask reports a missing path in out that a FILES path of the spec contains or lies in: the task creates it.
func addedByTask(out string, specFiles map[string]bool) bool {
	for _, m := range pathTokenRe.FindAllString(out, -1) {
		m = strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(m, "./"), "..."), "/")
		for f := range specFiles {
			if m != "" && (strings.Contains(f, m) || strings.Contains(m, f)) {
				return true
			}
		}
	}
	return false
}

// ProofDryRunProblems runs each dry-runnable proof once with run (the exit code and output of the proof on the base
// commit) and returns the wrong-reason failures, one per criterion. After budget (4 proof limits) the remaining proofs
// are not run. It never refuses a proof for failing or passing.
func ProofDryRunProblems(spec, acceptance string, limit time.Duration, run func(c Criterion) (int, string)) []string {
	if limit <= 0 {
		return nil
	}
	files := SpecFiles(spec)
	deadline := time.Now().Add(4 * limit)
	var probs []string
	for _, c := range DryRunnableProofs(acceptance) {
		if time.Now().After(deadline) {
			break
		}
		rc, out := run(c)
		if why := ProofWrongReason(rc, out, files); why != "" {
			probs = append(probs, fmt.Sprintf("criterion %d: %s:%s fails on the base commit for a reason no work can change, %s: write the exact command",
				c.ID, c.Kind, truncate(c.Proof, 80), why))
		}
	}
	return probs
}

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"syscall"

	"factory/go/internal/hm"
)

// proofDryRun is the filing dry run (L-061): when a task is filed as todo or promoted to it, each cmd: proof and each
// shell test: proof runs once on the base commit of the task's project, in a fresh clone, in the directory and shell mode
// the gate uses, with a time limit of config proof_dryrun_timeout_s (default 120 s; 0 = off). Filing is refused only for
// a failure no work can change (hm.ProofWrongReason): a proof that fails or passes on base, or times out, is fine. A
// project without a checkout or origin that cannot be cloned is skipped with a warning, never refused. It returns the
// problems to print.
func proofDryRun(r *hm.Runner, s *hm.SQLite, project, spec, acceptance string, stderr io.Writer) []string {
	limit := hm.ProofDryRunLimit(r.Store.Cfg)
	if limit <= 0 || len(hm.DryRunnableProofs(acceptance)) == 0 {
		return nil
	}
	ps, err := s.Projects()
	if err != nil {
		return nil
	}
	i := slices.IndexFunc(ps, func(p hm.Project) bool { return p.ID == project })
	if i < 0 || ps[i].RepoPath == "" {
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	tmp, err := os.MkdirTemp("", "hivemill-proof-dryrun-")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(tmp)
	clone, _, _, _, err := cloneProjectBase(ctx, ps[i], tmp)
	if err != nil {
		fmt.Fprintf(stderr, "hivemill: the proofs were not dry-run on the base commit: %v\n", err)
		return nil
	}
	return hm.ProofDryRunProblems(spec, acceptance, limit, func(c hm.Criterion) (int, string) {
		return hm.DryRunProof(ctx, clone, c.Kind, c.Proof, limit)
	})
}

// projectOfGoal is the project id of a goal ("" = unknown).
func projectOfGoal(s *hm.SQLite, goal string) string {
	g, err := s.Goal(goal)
	if err != nil {
		return ""
	}
	return g.Project
}

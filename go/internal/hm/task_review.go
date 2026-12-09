package hm

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// TaskReview gates and judges the current head of a task's open PR without a worker session. It is for a head that was
// finished outside the factory (a reserved task, finished by hand): a retry would start a session that edits the branch,
// and an eval run writes no verdict. The run it records is a normal one: the pass then runs CI and the judge on this head,
// the verdict is held or merge-ready by tier, and the merge path checks it like any other. It is not a retry (retry_max
// and the retry mark stay as they were) and it spends the task budget, which is checked first.
func (r *Runner) TaskReview(id, head string) (string, error) {
	head = strings.ToLower(strings.TrimSpace(head))
	if len(head) != 40 || strings.Trim(head, "0123456789abcdef") != "" {
		return "", fmt.Errorf("%w: --head needs the full 40-character SHA of the PR head", ErrRefused)
	}
	if r.OwnerWords == "" && (r.Env.AgentSession || (r.Env.Actor != "" && r.Env.Actor != "owner")) && r.Env.Actor != "boss" {
		return "", fmt.Errorf("%w: only the boss or the owner may start a review", ErrRefused)
	}
	l := r.lock(id, false)
	if l == nil {
		return "", fmt.Errorf("%w: %s is busy", ErrRefused, id)
	}
	defer l.Close()

	t, err := r.Store.Task(id)
	if err != nil {
		return "", err
	}
	if t.Kind == KindRelease {
		return "", fmt.Errorf("%w: %s is a release task: it is never reviewed by hand", ErrRefused, id)
	}
	if t.Status == "done" || t.Status == "cancelled" {
		return "", fmt.Errorf("%w: %s is %s", ErrRefused, id, t.Status)
	}
	if probs := DispatchProblems(t.Acceptance); len(probs) > 0 {
		return "", fmt.Errorf("%w: %s fails the spec gate: %s", ErrRefused, id, strings.Join(probs, "; "))
	}
	old, err := r.Store.Run(id)
	if err != nil {
		return "", err
	}
	if old != nil && (Active(old.State) || old.State == Merged) {
		return "", fmt.Errorf("%w: %s already has a run (%s)", ErrRefused, id, old.State)
	}
	if old != nil && old.Eval {
		return "", fmt.Errorf("%w: %s's last run is an eval run, which is never merged", ErrRefused, id)
	}
	if why := r.taskBudgetReason(id); why != "" {
		return "", fmt.Errorf("%w: %s", ErrRefused, why)
	}
	if why := r.runCapBlock(); why != "" {
		return "", fmt.Errorf("%w: %s", ErrRefused, why)
	}
	if t.RepoPath == "" || t.GHRepo == "" {
		return "", fmt.Errorf("%w: %s: its project has no repo_path or gh_repo", ErrRefused, id)
	}
	branch := r.workBranch(t)
	run := &Run{Task: id, Goal: t.Goal, Project: t.Project, Repo: t.GHRepo, Base: t.Base, Branch: branch,
		Agent: "claude-coder-" + strings.ToLower(id) + "-a7", State: Working, Round: 1,
		Dispatched: nowISO(), RoundStart: nowISO(), Criteria: len(Criteria(t.Acceptance))}
	if old != nil {
		run.Round = old.Round + 1
		run.History = append(append([]string(nil), old.History...), fmt.Sprintf("round %d: reviewed by hand at %.12s, no worker session", run.Round, head))
		run.JudgeRounds, run.GateBlocksTotal, run.CIRounds, run.Refreshes = old.JudgeRounds, old.GateBlocksTotal, old.CIRounds, old.Refreshes
		run.Continues = old.Continues
		if fi, err := os.Stat(old.Worktree); err == nil && fi.IsDir() {
			run.Worktree = old.Worktree
		}
		run.Machine = ""
	}
	if run.CINone, err = r.ciMode(t.Project); err != nil {
		return "", err
	}
	url := r.findPR(run, t)
	if url == "" {
		return "", fmt.Errorf("%w: %s: no open PR for %s", ErrRefused, id, branch)
	}
	pr, err := PRView(r.Tools, url)
	if err != nil {
		return "", err
	}
	if pr.State != "OPEN" {
		return "", fmt.Errorf("%w: %s: PR %s is %s, not open", ErrRefused, id, url, pr.State)
	}
	if !strings.EqualFold(pr.HeadRefOid, head) {
		return "", fmt.Errorf("%w: %s: the PR head is %s, not %s", ErrRefused, id, pr.HeadRefOid, head)
	}
	run.PRURL, run.Head = url, pr.HeadRefOid
	if run.Worktree == "" {
		if run.Worktree, err = r.Clone(t, branch); err != nil {
			return "", err
		}
	}
	if rc, _, errs := r.Tools.Git(run.Worktree, "fetch", "-q", "origin", branch); rc != 0 {
		return "", fmt.Errorf("fetch %s: %s", branch, firstLine(errs))
	}
	if rc, status, _ := r.Tools.Git(run.Worktree, "status", "--porcelain", "--untracked-files=normal"); rc != 0 || strings.TrimSpace(status) != "" {
		return "", fmt.Errorf("%w: %s: worktree is dirty or unreadable; preserve its work before reviewing", ErrRefused, id)
	}
	if rc, _, _ := r.Tools.Git(run.Worktree, "merge-base", "--is-ancestor", "HEAD", "origin/"+branch); rc != 0 {
		return "", fmt.Errorf("%w: %s: local commits are not contained in the PR branch; preserve them before reviewing", ErrRefused, id)
	}
	if rc, _, errs := r.Tools.Git(run.Worktree, "checkout", "-q", "--no-overwrite-ignore", "-B", branch, "origin/"+branch); rc != 0 {
		return "", fmt.Errorf("checkout %s: %s", branch, firstLine(errs))
	}
	if rc, out, _ := r.Tools.Git(run.Worktree, "rev-parse", "HEAD"); rc != 0 || !strings.EqualFold(strings.TrimSpace(out), head) {
		return "", fmt.Errorf("%w: %s: the PR moved while it was fetched: its head is no longer %s", ErrRefused, id, head)
	}
	artifacts := filepath.Join(run.Worktree, ".hivemill")
	if _, err := os.Lstat(artifacts); err == nil {
		parent := filepath.Join(r.Env.StateDir(), "runs", id)
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return "", err
		}
		archive, err := os.MkdirTemp(parent, "review-artifacts-")
		if err != nil {
			return "", err
		}
		if err := os.Rename(artifacts, filepath.Join(archive, ".hivemill")); err != nil {
			return "", err
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := os.MkdirAll(artifacts, 0o755); err != nil {
		return "", err
	}
	run.Risky, run.RiskWhy = r.CoderRisk(t, nil)
	if run.Model, run.Effort, err = r.ModelFor(run.Risky); err != nil {
		return "", err
	}
	gate := r.EvalGate
	if r.reviewGate != nil {
		gate = r.reviewGate
	}
	rec := gate(run)           // the gate's checks minus the session's own duties, every proof re-run on this head
	if len(rec.Problems) > 0 { // a normal run reaches Gated with none: the head is not recorded
		return "", fmt.Errorf("%w: %s: the gate finds %d problems on %s: %s", ErrRefused, id, len(rec.Problems), head,
			strings.Join(rec.Problems, "; "))
	}
	run.LastGate, run.Head, run.Tier = rec, rec.Head, rec.Tier
	run.State, run.Gated = Gated, nowISO()
	if err := r.Store.PutRun(run); err != nil {
		return "", err
	}
	_ = r.Store.TaskStatus(id, "in_review", "")
	_ = r.Log.Emit("task.review", run, Event{Data: map[string]any{"head": run.Head, "problems": rec.Problems, "tier": rec.Tier,
		"at": time.Now().UTC().Format(time.RFC3339)}})
	return fmt.Sprintf("%s: review of %s started: gate %d problems; CI and the judge run on the next pass (no worker session, retries unchanged)\n",
		id, run.Head, len(rec.Problems)), nil
}

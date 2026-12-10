package hm

import (
	"fmt"
	"slices"
	"time"
)

// A head can reach the PR branch without the task session pushing it (another worktree pushes, the worker's clone is
// fast-forwarded). The session's own push then moves nothing and its stop may never be a gate attempt, so every pass
// looks for such a head.

// followPushedHead takes a working run of a ci_gate none project to local CI when its PR has a head that was never gated
// or judged and the idle session's clean worktree is at it. It is no gate pass: regateMovedHead sends the head back to
// the session before the judge, so a task with no cmd: or test: criterion is not followed. A worktree that does not hold the PR head is noted in
// run.Diverged and left alone. It reports whether this step of the run is over.
func (r *Runner) followPushedHead(run *Run, list []Terminal) bool {
	// run.Head: only a run that was sent back has a head to differ from; the first round ends at its own gate
	if run.Eval || run.PRURL == "" || run.Head == "" || !r.ciNone(run.Project) {
		run.Diverged = ""
		return false
	}
	pr, err := r.prView(run)
	if err != nil {
		return false
	}
	head := pr.HeadRefOid
	seen := []string{run.Head, run.JudgeHead, run.RescuedHead, run.BlockHead}
	if run.LastGate != nil {
		seen = append(seen, run.LastGate.Head)
	}
	if pr.State != "OPEN" || pr.IsDraft || head == "" || slices.Contains(seen, head) {
		run.Diverged = ""
		return false
	}
	at := r.at(run)
	rc, local, _ := at.git(run.Worktree, "rev-parse", "HEAD")
	if rc != 0 {
		return false
	}
	if local != head {
		run.Diverged = ""
		// commits on top of the PR head are work not pushed yet, not a divergence
		if rc, _, _ := at.git(run.Worktree, "merge-base", "--is-ancestor", head, local); rc != 0 {
			run.Diverged = fmt.Sprintf("worktree HEAD %.12s does not hold PR head %.12s (behind or diverged): not advanced", local, head)
		}
		return false
	}
	run.Diverged = ""
	// a conflicting head would be sent straight back by gated()
	if pr.Mergeable == "CONFLICTING" || run.LocalCI.blocked(head) || !r.sessionIdle(run, list) {
		return run.State != Working // backgroundBusy can hold the run
	}
	if started, err := time.Parse(time.RFC3339, run.HookStarted); err == nil && time.Since(started) < gateHookTimeout {
		return false // the session's own gate is running on it
	}
	if r.failBlocked(run) {
		return true
	}
	if rc, dirty, _ := at.git(run.Worktree, "status", "--porcelain", "--untracked-files=no"); rc != 0 || dirty != "" {
		return false
	}
	if v, _, err := r.Store.LaneVerdict(run.Task, head); err != nil || v == "fail" {
		return false
	}
	// a blocked or rejected change with only the base merged in is not a new change
	v, _, err := r.Store.LaneVerdict(run.Task, run.JudgeHead)
	if err != nil {
		return false
	}
	rejectedHeads := []string{run.BlockHead}
	if v == "fail" {
		rejectedHeads = append(rejectedHeads, run.JudgeHead)
	}
	for _, old := range rejectedHeads {
		if covers, err := r.gateCovers(run, old, head); covers || err != nil {
			return false
		}
	}
	// as in rescueOpenPR: with no run of the required checks the head could not reach the judge
	if checks, _, err := r.RequiredChecks(run); err != nil || len(checks) > 0 {
		return false
	}
	t, err := r.Store.Task(run.Task)
	// without such a criterion nothing would stop a head that no gate or review saw from reaching the judge
	if err != nil || !slices.ContainsFunc(Criteria(t.Acceptance), func(c Criterion) bool {
		return c.Kind == "cmd" || c.Kind == "test"
	}) {
		return false
	}
	// as in rescueOpenPR: a keep-draft task reaches evaluation only by a gate pass and a handoff
	if wait, err := r.needsHandoff(run, head); wait || err != nil {
		return false
	}
	if held := r.notRunWhy(run, nil, pr, ""); held != "" {
		r.gateHold(run, held)
		return true
	}
	tier := run.Tier
	if !run.cloned() || r.syncMirror(run, head) == nil {
		tier = or(r.tierOf(run.Project, run.coordWT(), run.Base, head), tier)
	}
	const why = "the PR head moved without a gate run in the task session"
	run.State, run.Head, run.RescuedHead, run.Gated, run.Tier = Gated, head, head, nowISO(), tier
	run.LastGate = &GateRecord{PRURL: run.PRURL, Head: head, Tier: tier, TaskDigest: taskDigest(t),
		Checks: map[string]string{"gate": "FAIL no pass on this head: " + why + "; no test count or review was verified"}}
	run.LastGate.Problems = []string{"gate: " + run.LastGate.Checks["gate"]}
	run.Proven, run.Manual, run.MergeHold = 0, 0, ""
	run.IdleSince, run.HookStarted, run.IdleNudges = "", "", 0
	run.History = append(run.History, fmt.Sprintf("round %d: %s: local CI on %.12s", run.Round, why, head))
	_ = r.Store.TaskPR(run.Task, run.PRURL, tier)
	_ = r.Store.TaskStatus(run.Task, "in_review", "")
	_ = r.Store.Event(r.actor(), "task", run.Task, "run-head-followed", map[string]any{"head": head, "round": run.Round})
	_ = r.Log.Emit("run.head_followed", run, Event{Data: map[string]any{"pr": run.PRURL, "head": head}})
	if err := r.localCI(run, head); err != nil {
		run.MergeHold = err.Error() // "running since": the next pass reads the job
	}
	return true
}

// sessionIdle reports whether the task session has ended its turn and runs nothing in the background.
func (r *Runner) sessionIdle(run *Run, list []Terminal) bool {
	idle := slices.ContainsFunc(list, func(t Terminal) bool {
		return t.Name == run.Agent && (t.Status == "idle" || t.Status == "done")
	})
	// not idleWatch's 15 minutes: a session that just stopped must not delay its head. Open jobs still count
	settled := time.Now().Add(-time.Minute)
	return idle && !r.workflowBusy(run, settled) && !r.backgroundBusy(run, settled)
}

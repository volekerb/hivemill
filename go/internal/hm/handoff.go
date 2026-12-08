package hm

// The keep-draft handoff. A task whose spec has the line `keep-draft: yes` keeps its PR a draft until an outside
// reviewer hands it off: a passing gate parks the run as held, waiting for handoff, and `hivemill run handoff` releases
// that one head to CI, the judge and the merge. A `manual: [external]` criterion is such a reviewer's to check: until
// the head is released it is pending, never met, and the runner holds a judge MERGE.

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// keepDraftRe takes only a line that starts with the setting (after list and emphasis marks), so a spec that merely
// writes about it mid-line does not set it. Whatever follows the value is ignored: a near miss must not drop the hold.
var keepDraftRe = regexp.MustCompile("(?mi)^[ \t]*(?:(?:[-*]|[0-9]+[.)])[ \t]+)?[`*]*keep-draft[`*]*:[ \t`*]*(?:yes|true)\\b")

// KeepDraft reports the keep-draft setting of a task spec.
func KeepDraft(spec string) bool { return keepDraftRe.MatchString(spec) }

// keepsDraft reports whether the task's PR waits for a handoff: by the setting, or by an external criterion, which
// nothing but a handoff can ever meet.
func keepsDraft(t *Task) bool {
	return KeepDraft(t.Spec) || slices.ContainsFunc(Criteria(t.Acceptance), externalCriterion)
}

// needsHandoff reports whether head must wait for a handoff before CI and the judge. What cannot be read waits.
func (r *Runner) needsHandoff(run *Run, head string) (bool, error) {
	if run.Eval {
		return false, nil
	}
	t, err := r.Store.Task(run.Task)
	if err != nil {
		return true, err
	}
	if !keepsDraft(t) {
		return false, nil
	}
	ok, err := r.released(run, head)
	return !ok, err
}

const (
	pendingExternal = "pending external reviewer" // the evidence.json status of an external criterion
	handoffOutcome  = "waiting for handoff"
)

// externalCriterion reports a `manual: [external] ...` criterion: only an outside reviewer can satisfy it.
func externalCriterion(c Criterion) bool {
	return c.Kind == "manual" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(c.Proof)), "[external]")
}

// released reports whether the external handoff covers the current task contract and head: the released commit,
// or only merges of the base on it. Legacy releases without the task contract cannot satisfy new external checks.
func (r *Runner) released(run *Run, head string) (bool, error) {
	if run.Released == "" || run.ReleasedTaskDigest == "" {
		return false, nil
	}
	t, err := r.Store.Task(run.Task)
	if err != nil {
		return false, err
	}
	if taskDigest(t) != run.ReleasedTaskDigest {
		return false, nil
	}
	return r.gateCovers(run, run.Released, head)
}

// externalPending lists the external criteria no handoff of head covers.
func (r *Runner) externalPending(run *Run, crit []Criterion, head string) ([]int, error) {
	var ids []int
	for _, c := range crit {
		if externalCriterion(c) {
			ids = append(ids, c.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	ok, err := r.released(run, head)
	if ok {
		return nil, nil
	}
	return ids, err
}

// holdPending overrides the judge on pending external criteria: none of them is proven, and a MERGE becomes a HOLD.
func holdPending(v *Verdict, ids []int) {
	if len(ids) == 0 {
		return
	}
	seen := map[int]bool{}
	for _, a := range v.CriteriaAssessed {
		if n, err := strconv.Atoi(criterionNo.FindString(fmt.Sprint(a["id"]))); err == nil && slices.Contains(ids, n) {
			a["proven"], a["note"], seen[n] = false, pendingExternal, true
		}
	}
	var list []string
	for _, n := range ids {
		list = append(list, strconv.Itoa(n))
		if !seen[n] {
			v.CriteriaAssessed = append(v.CriteriaAssessed, map[string]any{"id": n, "proven": false, "note": pendingExternal})
		}
	}
	if v.Verdict == VerdictMerge {
		v.JudgeVerdict, v.Verdict = v.Verdict, VerdictHold
		v.Reasons = append([]string{"the judge said MERGE, but criteria " + strings.Join(list, ", ") + " are " + pendingExternal}, v.Reasons...)
	}
}

// parkHandoff holds a keep-draft run until `hivemill run handoff` releases head. It is called from the Stop hook, inside
// the session it closes, so the held state is saved before the sessions are ended (as gateHold does). A PR that is not a
// draft (a refile of a ready one, a release the head moved past) is turned back, which only the runner may do.
func (r *Runner) parkHandoff(run *Run, head string) {
	why := fmt.Sprintf("%s: head %.12s stays a draft until `hivemill run handoff %s` releases it", handoffOutcome, head, run.Task)
	if pr, err := r.prView(run); err != nil {
		why += fmt.Sprintf(" (cannot check that the PR is a draft: %s)", firstLine(err.Error()))
	} else if pr.State == "OPEN" && !pr.IsDraft {
		if rc, _, errs := r.Tools.GH("", "pr", "ready", run.PRURL, "--undo"); rc != 0 {
			why += " (the PR is NOT a draft and could not be turned back: " + firstLine(errs) + ")"
		}
	}
	agent, judges := run.Agent, run.Judges
	run.Agent, run.Judges = "", nil // hold closes no session here: closeSessions does, and logs it
	run.JudgeHead = ""              // nothing to approve: only the handoff releases the run
	r.hold(run, why)
	run.Agent, run.Judges, run.HookStarted = agent, judges, ""
	run.Outcome, run.Head, run.Handoff, run.Released = handoffOutcome, head, head, ""
	run.ReleasedTaskDigest = ""
	if err := r.Store.PutRun(run); err != nil {
		r.printf("%s: cannot save the handoff wait: %v\n", run.Task, err)
		return
	}
	if s, err := r.sq(); err == nil {
		r.fileHeldAsk(s, run, why)
	}
	r.ownerAlert("hivemill-handoff", fmt.Sprintf("%s: %s. PR %s", run.Task, why, or(run.PRURL, "-")))
	r.endSessions(run)
	r.closeSessions(run)
}

// waitHandoff is the runner's pass over a run parked for a handoff, with its PR open. A PR that is not a draft (the
// park could not turn it back, or someone marked it ready) is turned back. An approval releases nothing, so one that
// answered the question gets the question filed again, instead of leaving a held run that nothing asks about.
func (r *Runner) waitHandoff(run *Run, pr *PR) {
	if !pr.IsDraft {
		if rc, _, errs := r.Tools.GH("", "pr", "ready", run.PRURL, "--undo"); rc != 0 {
			r.printf("%s: cannot turn the PR back to a draft: %s\n", run.Task, firstLine(errs))
		}
	}
	s, err := r.sq()
	if err != nil {
		return
	}
	asks, err := s.Asks("answered")
	if err != nil {
		return
	}
	for _, a := range asks {
		if a.Ref != heldRef(run) || a.Task != run.Task || !approves(a.Answer) {
			continue
		}
		run.HeldAnswer = a.ID // the next question has its own ref
		if err := r.Store.PutRun(run); err != nil {
			r.printf("%s: cannot save the handoff wait: %v\n", run.Task, err)
			return
		}
		r.fileHeldAsk(s, run, fmt.Sprintf("%s (the approval in answer #%d released nothing)", run.MergeHold, a.ID))
		return
	}
}

// Handoff is `hivemill run handoff`: the outside reviewer is done with the parked head, so the PR is marked ready and
// that run, and no other, goes to CI and the judge. The planner and the boss may run it, a worker may not.
func (r *Runner) Handoff(id string) error {
	if a := r.Env.Actor; a != "" && a != "owner" && !actsForOwner(a) {
		return fmt.Errorf("%w: run handoff is for the owner, the planner or the boss, not %q", ErrRefused, a)
	}
	l := r.lock(id, false)
	if l == nil {
		return fmt.Errorf("%w: task is busy", ErrRefused)
	}
	defer l.Close()
	if why := r.reservedWork(id); why != "" {
		return fmt.Errorf("%w: %s; unreserve before handoff", ErrRefused, why)
	}
	run, err := r.Store.Run(id)
	if err != nil {
		return err
	}
	if run == nil || run.State != Held || run.Handoff == "" {
		return fmt.Errorf("%w: %s is not waiting for a handoff", ErrRefused, id)
	}
	t, err := r.Store.Task(id)
	if err != nil {
		return err
	}
	if t.Status == "cancelled" || t.Status == "done" {
		return fmt.Errorf("%w: %s is %s; a handoff does not reopen it", ErrRefused, id, t.Status)
	}
	if run.LastGate == nil || len(run.LastGate.Problems) != 0 || run.LastGate.TaskDigest == "" {
		return fmt.Errorf("%w: no passing gate verifies the task contract; answer the held question to gate it again", ErrRefused)
	}
	if staleGate(run, t) {
		return fmt.Errorf("%w: the task text changed after the gate passed; answer the held question to gate it again", ErrRefused)
	}
	pr, err := r.prView(run)
	if err != nil {
		return err
	}
	head := run.Handoff
	if pr.State != "OPEN" || pr.HeadRefOid != head {
		return fmt.Errorf("%w: the PR must still be open at the parked head %.12s (it is %s at %.12s); answer the held question to gate a new head",
			ErrRefused, head, pr.State, pr.HeadRefOid)
	}
	if run.cloned() && run.RemoteDone {
		wt, err := r.remoteWorktree(run.Machine, run.RemoteHome, t, run.Branch)
		if err != nil {
			return fmt.Errorf("cannot restore the held worktree: %w", err)
		}
		run.Worktree, run.RemoteDone, run.RemoteGone = wt, false, false
	}
	if pr.IsDraft {
		if err := prReady(r.Tools, run.PRURL); err != nil {
			return err
		}
	}
	run.State, run.Outcome, run.MergeHold, run.Handoff, run.Released = Gated, "", "", "", head
	run.ReleasedTaskDigest = taskDigest(t)
	run.CI, run.OwnerMerge, run.Gated = nil, "", nowISO()
	if err := r.Store.PutRun(run); err != nil {
		return err
	}
	if err := r.Store.TaskStatus(id, "in_review", ""); err != nil {
		return err
	}
	_ = r.Store.Event(r.actor(), "task", id, "run-handoff", head)
	_ = r.Log.Emit("run.handoff", run, Event{Data: map[string]any{"head": head, "pr": run.PRURL}})
	r.printf("%s: released %.12s; the PR is ready and the run is gated\n", id, head)
	return nil
}

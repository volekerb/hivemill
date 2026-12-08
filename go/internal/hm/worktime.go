package hm

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// A run is bounded in wall time too: a session that waits forever costs almost nothing, so no budget ever stops it.

// workGrace is the time between run_max_working_min (the one resume) and the deadline, counted from the round start.
const workGrace = 30 * time.Minute

// workDeadline is when a run in working fails as timed out: the round start plus run_max_working_min plus workGrace,
// or workGrace after the end of the last worker outage past the limit (a disconnected worker's outage does not count).
// It is fixed: a late runner pass, a failed send or a resumed session does not move it. ok is false when the limit is off
// or the round start is unreadable.
func (r *Runner) workDeadline(run *Run) (start time.Time, limit int, deadline time.Time, ok bool) {
	limit = cfgInt(r.Store, "run_max_working_min")
	start, err := time.Parse(time.RFC3339, run.RoundStart)
	if limit <= 0 || err != nil || strings.EqualFold(strings.TrimSpace(r.Store.Cfg("run_max_working_min")), "off") {
		return start, limit, time.Time{}, false
	}
	deadline = start.Add(time.Duration(limit)*time.Minute + workGrace)
	if back, err := time.Parse(time.RFC3339, run.LongOutage); err == nil && back.Add(workGrace).After(deadline) {
		deadline = back.Add(workGrace)
	}
	return start, limit, deadline, true
}

// workingExpired fails a run in working whose workDeadline has passed: it pushes the run branch first, so the work stays
// on the branch and its PR, then fails the run "timed out" (fail, which stops the session). A session on a disconnected
// worker is kept: it may be finishing, and its outage moves the deadline. It returns true when it failed the run. The
// runner checks it before it repairs or resumes a lost session: a run past its deadline is not resumed.
func (r *Runner) workingExpired(run *Run, now time.Time) bool {
	start, _, deadline, ok := r.workDeadline(run)
	if !ok || run.State != Working || now.Before(deadline) {
		return false
	}
	if run.Machine != "" && machineDown(r.Tools, run.Machine) {
		run.LongOutage = now.Format(time.RFC3339)
		return false
	}
	// a recorded PR merged or closed by hand is reconcile's to settle (finished, or failed "closed by hand"), not a
	// time-out. A PR state that cannot be read does not hold the stop: the error is logged and the run stops.
	settled, err := r.prSettled(run, false)
	if err != nil {
		r.printf("%s: time-out: the state of %s cannot be read: %v\n", run.Task, run.PRURL, err)
	}
	if settled {
		return false
	}
	reason := fmt.Sprintf("timed out: %d minutes in working", int(now.Sub(start)/time.Minute))
	// the rescue decides on the PR as the session left it: a push first would make unpushed, ungated commits look like
	// a finished PR
	if r.rescueOpenPR(run, reason) {
		r.Close(run.Agent)
		return true
	}
	r.pushRunBranch(run)
	r.fail(run, reason)
	return true
}

// workingLimit watches the time a run has been in working in this round (run_max_working_min, 0 or less = off). A run
// that leaves working (gate pass) starts over at its next round. It emits run.long_working at 50% and 100% of the limit,
// resumes the session once at 100% and fails the run at workDeadline (workingExpired). It returns true when it did
// either of the last two.
func (r *Runner) workingLimit(run *Run, now time.Time) bool {
	start, limit, _, ok := r.workDeadline(run)
	if !ok {
		return false
	}
	spent := now.Sub(start)
	mins, full := int(spent/time.Minute), time.Duration(limit)*time.Minute
	for _, pct := range []int{50, 100} {
		if run.LongPct < pct && spent >= full*time.Duration(pct)/100 {
			run.LongPct = pct
			_ = r.Log.Emit("run.long_working", run, Event{Data: map[string]any{"pct": pct, "minutes": mins, "limit": limit,
				"round": run.Round}})
		}
	}
	if spent < full {
		return false
	}
	if r.workingExpired(run, now) {
		return true
	}
	// every pass past the limit, before and after the message: a disconnected worker's outage moves the deadline, and
	// nothing can be sent to it
	if run.Machine != "" && machineDown(r.Tools, run.Machine) {
		run.LongOutage = now.Format(time.RFC3339)
		return false
	}
	if run.LongResumed != "" {
		return false
	}
	// Not resume(): the round goes on, so its findings and review evidence stay valid.
	text := fmt.Sprintf("You have worked %d minutes without a passing gate. Stop any wait loop, finish or report what "+
		"blocks you.", mins)
	if err := r.Prompt(run.Agent, text); err != nil {
		r.printf("%s: working limit resume: %v\n", run.Task, err) // the next pass tries again; the deadline stays
		return false
	}
	run.LongResumed = now.Format(time.RFC3339)
	// the message is new work: a quick answer must not read as 15 minutes idle, nor an earlier idle nudge fail it as
	// stalled inside the grace
	run.IdleSince, run.IdleNudges = "", 0
	r.recordPrompt(run, "task", "resume", text)
	_ = r.Store.Event(r.actor(), "task", run.Task, "run-resume", text)
	return true
}

// prSettled says whether the run's PR is merged or closed (settled); err says why its state could not be read. The
// recorded PR is read as reconcile reads it. Without one, lookup reads the branch's own PRs (a fork's PR of the same
// branch name does not count): one open is not settled; one merged or closed at the clone's head is settled, and so is a merged
// one whose head the clone's head continues while the branch is gone from origin (a PR merged by hand with the branch
// deleted, then more commits). An old PR of a branch that is still on origin, at another head, does not count: a retry
// in place continues the branch. Without lookup an unrecorded PR counts as not settled, since reconcile settles only a
// recorded one.
func (r *Runner) prSettled(run *Run, lookup bool) (settled bool, err error) {
	if run.PRURL != "" {
		pr, err := r.prView(run)
		if err != nil {
			return false, err
		}
		return pr.State == "MERGED" || pr.State == "CLOSED", nil
	}
	if !lookup {
		return false, nil
	}
	g := r.at(run).git
	rc, head, errs := g(run.Worktree, "rev-parse", "HEAD")
	if rc != 0 {
		return false, fmt.Errorf("rev-parse HEAD: %s", firstLine(errs))
	}
	head = strings.TrimSpace(head)
	rc, out, errs := r.Tools.GH("", "pr", "list", "-R", run.Repo, "--head", run.Branch, "--state", "all", "--json",
		"state,headRefOid,isCrossRepository", "-q", `.[] | select(.isCrossRepository|not) | "\(.state) \(.headRefOid)"`)
	if rc != 0 {
		return false, fmt.Errorf("gh pr list: %s", firstLine(errs))
	}
	var older []string // heads of settled PRs other than the clone's head
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		state, oid, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch {
		case state == "OPEN":
			return false, nil
		case (state == "MERGED" || state == "CLOSED") && oid == head:
			settled = true
		case state == "MERGED": // a closed, unmerged PR of a deleted branch does not stop a retry's push
			older = append(older, oid)
		}
	}
	if settled || len(older) == 0 {
		return settled, nil
	}
	switch rc, _, errs := g(run.Worktree, "ls-remote", "--exit-code", "origin", "refs/heads/"+run.Branch); rc {
	case 0:
		return false, nil // the branch is on origin: pushing to it brings nothing back
	case 2:
	default:
		return false, fmt.Errorf("ls-remote: %s", firstLine(errs))
	}
	for _, oid := range older {
		switch rc, _, errs := g(run.Worktree, "merge-base", "--is-ancestor", oid, "HEAD"); rc {
		case 0:
			return true, nil
		case 1:
		default: // the PR's head is not in the clone (a commit made on GitHub): cannot tell
			return false, fmt.Errorf("merge-base %s: %s", oid, firstLine(errs))
		}
	}
	return false, nil
}

// stopPushCheck runs the public-text guard over the commits a stop would push: the runner's git runs with hooks off,
// and these commits passed no gate. A clone on a worker is not checked here (its commits are not on the coordinator),
// so it is not pushed.
var stopPushCheck = func(r *Runner, run *Run) (bool, string) {
	if run.cloned() {
		return false, "its clone is on worker " + run.Machine + ", where the public-text guard does not run"
	}
	return r.publicText(run.Repo, run.Worktree, run.Base, nil)
}

// pushRunBranch pushes the committed head of the run's clone to its branch (never a force push), so the work of a run
// the runner stops stays on the branch and its PR. A failed push is logged and does not keep the run going. An eval
// run's branch is not pushed (nothing would delete it), nor one on a disconnected worker (the push would hang the pass),
// nor one whose PR is merged or closed (the push could bring back a deleted branch), nor commits the public-text guard
// does not pass. A PR state that cannot be read is logged and the branch is not pushed (the work stays in the clone).
func (r *Runner) pushRunBranch(run *Run) {
	if run.Worktree == "" || run.Branch == "" || run.Eval {
		return
	}
	if run.Machine != "" && machineDown(r.Tools, run.Machine) {
		r.printf("%s: %s not pushed before the stop: worker %s is disconnected\n", run.Task, run.Branch, run.Machine)
		return
	}
	// the guard first: it refuses a worker's clone before any git or gh call goes to the worker
	if ok, note := stopPushCheck(r, run); !ok {
		r.printf("%s: %s not pushed before the stop: %s\n", run.Task, run.Branch, note)
		return
	}
	settled, err := r.prSettled(run, true)
	if err != nil { // the PR may be merged with its branch deleted: a push would bring the branch back
		r.printf("%s: %s not pushed before the stop: its PR state cannot be read: %v\n", run.Task, run.Branch, err)
		return
	}
	if settled {
		r.printf("%s: %s not pushed before the stop: its PR is merged or closed\n", run.Task, run.Branch)
		return
	}
	if rc, _, errs := r.at(run).git(run.Worktree, "push", "-q", "origin", "HEAD:"+run.Branch); rc != 0 {
		r.printf("%s: push %s before the stop: %s\n", run.Task, run.Branch, firstLine(errs))
	}
}

// deadDeps lists the dependencies of t that can never be done, as id -> "cancelled" or "failed", in the order of the
// depends list: the goal or task is cancelled, or its run failed and the task is still where the failure left it (blocked; a
// task set back to todo is being retried, and a run held for the owner's merge can still merge).
func (r *Runner) deadDeps(t Task) (ids []string, why map[string]string) {
	var deps []string
	_ = json.Unmarshal([]byte(t.DependsOn), &deps)
	why = map[string]string{}
	for _, id := range deps {
		if IsGoalDep(id) {
			if r.depStatus(id) == "cancelled" {
				ids, why[id] = append(ids, id), "cancelled"
			}
			continue
		}
		d, err := r.Store.Task(id)
		if err != nil || d.Status == "done" {
			continue
		}
		state := ""
		if d.Status == "cancelled" {
			state = "cancelled"
		} else if run, err := r.Store.Run(id); err == nil && run != nil && d.Status == "blocked" && run.State == Failed && !run.Eval &&
			!heldForOwner(run) {
			state = "failed"
		}
		if state != "" {
			ids, why[id] = append(ids, id), state
		}
	}
	return ids, why
}

// deadDepLevel is the planner work item of a todo task with a dead dependency ("re-point or drop the dependency"), as
// one word: dead_dep:T-2=T-1(cancelled). Empty when every dependency can still be done.
func (r *Runner) deadDepLevel(t Task) string {
	if t.Status != "todo" {
		return ""
	}
	ids, why := r.deadDeps(t)
	if len(ids) == 0 {
		return ""
	}
	for i, id := range ids {
		ids[i] = id + "(" + why[id] + ")"
	}
	return "dead_dep:" + t.ID + "=" + strings.Join(ids, ",")
}

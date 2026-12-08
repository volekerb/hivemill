package hm

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"factory/go/internal/shlex"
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
// worker is kept: it may be finishing, and its outage moves the deadline; so is one whose gate is running (it ends within
// gateHookTimeout). It returns true when it failed the run. The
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
	// the session's gate is running on its head: it ends within gateHookTimeout, and its result decides the round
	if started, err := time.Parse(time.RFC3339, run.HookStarted); err == nil && now.Sub(started) < gateHookTimeout {
		return false
	}
	// a recorded PR merged or closed by hand is reconcile's to settle (finished, or failed "closed by hand"), not a
	// time-out. A PR state that cannot be read does not hold the stop: the error is logged and the run stops.
	settled, err := r.prSettled(run, false, "")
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
	r.fail(run, stopReason(reason, r.pushRunBranch(run)))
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
// recorded one. head is the commit the lookup matches against (the one a push would send); empty reads the clone's HEAD.
func (r *Runner) prSettled(run *Run, lookup bool, head string) (settled bool, err error) {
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
	if head == "" {
		rc, out, errs := g(run.Worktree, "rev-parse", "HEAD")
		if rc != 0 {
			return false, fmt.Errorf("rev-parse HEAD: %s", firstLine(errs))
		}
		head = strings.TrimSpace(out)
	}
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
		switch rc, _, errs := g(run.Worktree, "merge-base", "--is-ancestor", oid, head); rc {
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
// and these commits passed no gate. The guard and its terms stay on the coordinator: a worker's clone has its head
// copied into the run's mirror first (mirrorWorkerHead), and the guard reads the mirror. It returns the clone the push
// goes from and the commit the guard read; the push sends that commit, never HEAD, so a session that commits during the
// check cannot get an unchecked commit pushed. A HEAD that moved during the check fails it.
var stopPushCheck = func(r *Runner, run *Run) (dir, oid string, ok bool, note string) {
	dir = run.Worktree
	if run.cloned() {
		if err := r.mirrorWorkerHead(run); err != nil {
			return "", "", false, "its head cannot be copied from worker " + run.Machine + ": " + err.Error()
		}
		dir = run.Mirror
	}
	head := func() string {
		rc, out, _ := r.Tools.Git(dir, "rev-parse", "--verify", "HEAD^{commit}")
		if out = strings.TrimSpace(out); rc != 0 || !isOID(out) {
			return ""
		}
		return out
	}
	if oid = head(); oid == "" {
		return "", "", false, "HEAD cannot be read in " + dir
	}
	if ok, note = r.publicText(run.Repo, dir, run.Base, nil); !ok {
		return "", "", false, note
	}
	if after := head(); after != oid {
		return "", "", false, fmt.Sprintf("HEAD moved from %.12s during the check", oid)
	}
	return dir, oid, true, ""
}

// mirrorWorkerHead checks out the committed head of a worker's clone, detached, in the run's mirror on the coordinator.
// Commits the mirror lacks come over ssh as a git bundle of HEAD past origin/<base>; nothing is pushed for it.
func (r *Runner) mirrorWorkerHead(run *Run) error {
	g := r.Tools.Git
	if rc, _, errs := g(run.Mirror, "fetch", "-q", "origin", run.Base); rc != 0 {
		return fmt.Errorf("git fetch in the mirror: %s", firstLine(errs))
	}
	w := r.at(run)
	rc, head, errs := w.git(run.Worktree, "rev-parse", "--verify", "HEAD^{commit}")
	if rc != 0 || !isOID(head) {
		return fmt.Errorf("rev-parse HEAD: %s", firstLine(errs+" "+head))
	}
	if rc, _, _ := g(run.Mirror, "cat-file", "-e", head+"^{commit}"); rc != 0 {
		rc, out, errs := w.rsh("", 180*time.Second, `t=$(mktemp) || exit 1; GIT_TERMINAL_PROMPT=0 git -C `+
			shlex.Quote(run.Worktree)+` -c core.hooksPath=/dev/null bundle create "$t" HEAD `+
			shlex.Quote("^refs/remotes/origin/"+run.Base)+` >/dev/null && base64 < "$t"; rc=$?; rm -f "$t"; exit $rc`)
		if rc != 0 {
			return fmt.Errorf("git bundle on the worker: %s", firstLine(strings.TrimSpace(errs)))
		}
		data, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(out), ""))
		if err != nil {
			return fmt.Errorf("the bundle from the worker: %v", err)
		}
		f, err := os.CreateTemp("", "hm-stop-*.bundle")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		_, err = f.Write(data)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		if rc, _, errs := g(run.Mirror, "fetch", "-q", f.Name(), "HEAD"); rc != 0 {
			return fmt.Errorf("git fetch of the bundle: %s", firstLine(errs))
		}
		if rc, _, _ := g(run.Mirror, "cat-file", "-e", head+"^{commit}"); rc != 0 { // HEAD moved to another line
			return fmt.Errorf("the bundle from the worker lacks %.12s", head)
		}
	}
	if rc, _, errs := g(run.Mirror, "checkout", "-q", "-f", "--detach", head); rc != 0 {
		return fmt.Errorf("git checkout in the mirror: %s", firstLine(errs))
	}
	return nil
}

// pushRunBranch pushes the committed head of the run's clone to its branch (never a force push), so the work of a run
// the runner stops stays on the branch and its PR. A worker's clone is pushed from the run's mirror, where the guard read
// it. It returns why the branch was not pushed ("" when it was, or when nothing applies), for the fail reason; a failed
// push does not keep the run going. An eval run's branch is not pushed (nothing would delete it), nor one on a
// disconnected worker (the push would hang the pass), nor one whose PR is merged or closed (the push could bring back a
// deleted branch), nor commits the public-text guard does not pass or cannot read. A PR state that cannot be read is
// not pushed either (the work stays in the clone).
func (r *Runner) pushRunBranch(run *Run) string {
	if run.Worktree == "" || run.Branch == "" || run.Eval {
		return ""
	}
	skip := func(note string) string {
		r.printf("%s: %s not pushed before the stop: %s\n", run.Task, run.Branch, note)
		return note
	}
	if run.Machine != "" && machineDown(r.Tools, run.Machine) {
		return skip("worker " + run.Machine + " is disconnected")
	}
	// the guard first: no gh call and no push for commits it does not pass
	dir, oid, ok, note := stopPushCheck(r, run)
	if !ok {
		return skip("public-text guard: " + note)
	}
	settled, err := r.prSettled(run, true, oid)
	if err != nil { // the PR may be merged with its branch deleted: a push would bring the branch back
		return skip("its PR state cannot be read: " + err.Error())
	}
	if settled {
		return skip("its PR is merged or closed")
	}
	// the checked commit, not HEAD: the session may have committed since the check
	if rc, _, errs := r.Tools.Git(dir, "push", "-q", "origin", oid+":refs/heads/"+run.Branch); rc != 0 {
		return skip("push failed: " + firstLine(errs))
	}
	return ""
}

// isOID is true for a full hex object id (SHA-1 or SHA-256), the only head a stop copies or checks out.
func isOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// stopReason is a stop's fail reason with why the branch was not pushed, if it was not.
func stopReason(reason, skipped string) string {
	if skipped == "" {
		return reason
	}
	return reason + "; branch not pushed: " + skipped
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

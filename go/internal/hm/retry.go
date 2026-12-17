package hm

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Retry in place (owner 2026-11-27): a failed task is fixed on its own branch and its own PR, never filed again as a
// new task. Cancel-and-re-file left one open PR per attempt (32 orphans on 2026-11-27) and paid for the same work
// twice. `hivemill task retry` sets the failed task back to todo; the next pass starts a fresh session on the pushed
// branch, which updates the open PR. retry_max bounds the attempts; after that the owner decides.

// A run the owner stopped (`run stop`) leaves the task todo and is restarted the same way, without using a retry.

// retryMark is the meta row of a task's retries: N counted attempts so far, Of = the Dispatched time of the run that the
// pending retry replaces (empty once that run is replaced), and the planner's note for the next session.
type retryMark struct {
	N    int    `json:"n"`
	Of   string `json:"of,omitempty"`
	Note string `json:"note,omitempty"`
}

func retryKey(id string) string { return "retry:" + id }

func (r *Runner) retryMark(id string) retryMark {
	var m retryMark
	_ = json.Unmarshal([]byte(r.Store.Meta(retryKey(id))), &m)
	return m
}

// retryPending: the failed or stopped run old of task id was retried and no new run has replaced it yet.
func (r *Runner) retryPending(id string, old *Run) bool {
	if old == nil || (old.State != Failed && old.State != Cancelled) {
		return false
	}
	m := r.retryMark(id)
	return m.Of != "" && m.Of == old.Dispatched
}

func taskBranch(t *Task) string {
	if t.Branch != "" {
		return t.Branch
	}
	return "factory/" + strings.ToLower(t.ID)
}

// workBranch is the branch the task's run works on (a re-file's run may continue an older task's), else the task's own.
func (r *Runner) workBranch(t *Task) string {
	if run, _ := r.Store.Run(t.ID); run != nil && !run.Eval && run.Branch != "" {
		return run.Branch
	}
	return taskBranch(t)
}

// TaskPR is the open PR of the task's branch ("": none, or gh failed).
func (r *Runner) TaskPR(t *Task) string {
	rc, out, _ := r.listOpenPR(t.GHRepo, r.workBranch(t))
	if rc != 0 {
		return ""
	}
	return strings.TrimSpace(out)
}

// MayHavePR: the task ran or recorded a PR, so a gh lookup can find one (a task that never ran has none).
func (r *Runner) MayHavePR(t *Task) bool {
	run, _ := r.Store.Run(t.ID)
	return run != nil || t.PRURL != ""
}

// stoppedRun: run stop ended the run and nothing had failed (a failed run that was stopped keeps its FailReason).
func stoppedRun(x *Run) bool { return x.State == Cancelled && x.FailReason == "" }

// stoppedOwnerHold also recognizes evidence retained by binaries predating HeldStop.
// A retained merge block is ambiguous after stop, except for an exact local
// CI progress message from this attempt before a judge ever ran.
func stoppedOwnerHold(x *Run) bool {
	return x.HeldStop || (x.State == Cancelled && ((x.MergeHold != "" && !stoppedCIWait(x)) ||
		(strings.HasPrefix(x.FailReason, "merge blocked: ") && OwnerMerges(x.FailReason))))
}

// Local CI writes progress into MergeHold too. A stop preserves that text
// after dropping the job. Only recognize the two plain messages written by
// localjob.go, and only when the saved run corroborates the wait.
func stoppedCIWait(x *Run) bool {
	if !stoppedRun(x) || x.Outcome != "cancelled" || x.HeldStop || x.HeldAt != "" ||
		x.HeldApproval != nil || x.JudgeHead != "" || x.JudgeRounds != 0 || len(x.Judges) != 0 ||
		x.Head == "" || x.PRURL == "" {
		return false
	}
	stamp, ok := strings.CutPrefix(x.MergeHold, "local CI queued since ")
	if !ok {
		stamp, ok = strings.CutPrefix(x.MergeHold, "local CI running since ")
	}
	when, err := time.Parse(time.RFC3339, stamp)
	if !ok || err != nil || when.Format(time.RFC3339) != stamp {
		return false
	}
	start, gate, end := parseTS(x.Dispatched), parseTS(x.Gated), parseTS(x.Ended)
	return !start.IsZero() && !gate.Before(start) && !gate.After(end) && !when.Before(start) && !when.After(end)
}

// RefuseMergedPR refuses more work on a task whose PR already merged, also one merged outside the factory (L-060). It
// reads the newest PR of the work branch, since a recorded URL may be an earlier attempt's, else the recorded one. When
// gh cannot say, it only warns and the caller's own checks decide.
func (r *Runner) RefuseMergedPR(t *Task) error {
	warn := func(why string) {
		r.printf("warning: %s: cannot check whether its PR merged: %s\n", t.ID, why)
	}
	rc, out, errs := r.listPR(t.GHRepo, r.workBranch(t), "all")
	if rc != 0 {
		warn(fmt.Sprintf("gh pr list: exit %d: %s", rc, firstLine(errs)))
		return nil
	}
	url := strings.TrimSpace(out)
	if !strings.HasPrefix(url, "https://") {
		url = t.PRURL
		if run, _ := r.Store.Run(t.ID); run != nil && !run.Eval && run.PRURL != "" {
			url = run.PRURL
		}
	}
	if url == "" {
		return nil
	}
	pr, err := PRView(r.Tools, url)
	if err != nil {
		warn(err.Error())
		return nil
	}
	if pr.State == "MERGED" {
		return fmt.Errorf("%w: PR #%d already merged: reconcile the task to done, do not retry", ErrRefused, pr.Number)
	}
	return nil
}

// Retry sets a failed task back to todo, or restarts a stopped run of a todo task, so the next pass starts it again on
// its branch and PR. A run that run stop ended while it was held for the owner is held again instead (restoreStoppedHold),
// for the owner, the boss and the planner. note goes into the new session's kickoff. It refuses a task that never ran, an active, merged or
// held run, a PR the owner closed, a failed run past retry_max retries, and criteria that fail the spec gate.
func (r *Runner) Retry(id, note string) (string, error) { return r.retryTask(id, note, false) }

// Requeue preserves retry limits and history. Only the owner may reopen a cancelled task.
func (r *Runner) Requeue(id, note string) (string, error) { return r.retryTask(id, note, true) }

func (r *Runner) retryTask(id, note string, requeue bool) (string, error) {
	return r.retryTaskH(id, note, requeue, false)
}

// retryTaskH is retryTask; skipHeadroom lets the retry of an automatic budget extension past retry_min_headroom_pct.
func (r *Runner) retryTaskH(id, note string, requeue, skipHeadroom bool) (string, error) {
	l := r.lock(id, false)
	if l == nil {
		return "", fmt.Errorf("%w: %s is busy", ErrRefused, id)
	}
	defer l.Close()

	t, err := r.Store.Task(id)
	if err != nil {
		return "", err
	}
	if err := r.RefuseMergedPR(t); err != nil {
		return "", err
	}
	if why := r.reservedWork(id); why != "" {
		return "", fmt.Errorf("%w: %s: %s; `hivemill task update T --unreserve` on the reserved task gives it back", ErrRefused, id, why)
	}
	if t.Kind == KindRelease {
		return "", fmt.Errorf("%w: %s is a release task; first check for an existing upload, then explicitly use `hivemill task update %s --status todo` if another attempt is safe", ErrRefused, id, id)
	}
	// a hold run stop ended comes back as the hold (owner 2026-12-09): no session starts, so no budget or spec check
	if old, err := r.Store.Run(id); err == nil && old != nil && !requeue && old.State == Cancelled && stoppedOwnerHold(old) &&
		!old.Eval && !old.RepairPending && t.Status == "todo" && r.mayRestoreHold() {
		return r.retryRestoreHold(old, note)
	}
	if why := r.taskBudgetReason(id); why != "" {
		return "", fmt.Errorf("%w: %s", ErrRefused, why)
	}
	if why := r.retryHeadroomReason(id); why != "" && !skipHeadroom {
		return "", fmt.Errorf("%w: %s", ErrRefused, why)
	}
	reopen := requeue && t.Status == "cancelled"
	if reopen && r.OwnerWords == "" && (r.Env.AgentSession || (r.Env.Actor != "" && r.Env.Actor != "owner")) {
		return "", fmt.Errorf("%w: only the owner may requeue a cancelled task", ErrRefused)
	}
	old, err := r.Store.Run(id)
	if err != nil {
		return "", err
	}
	if old != nil && old.RepairPending && (r.Env.AgentSession || (r.Env.Actor != "" && r.Env.Actor != "owner")) && r.OwnerWords == "" {
		return "", fmt.Errorf("%w: %s was repaired; an explicit owner retry is required", ErrRefused, id)
	}
	if reopen && old == nil {
		if probs := DispatchProblems(t.Acceptance); len(probs) > 0 {
			return "", fmt.Errorf("%w: task fails the spec gate", ErrRefused)
		}
		if _, err := r.requeuePR(t); err != nil {
			return "", err
		}
		initial := retryMark{Of: "initial", Note: strings.TrimSpace(note)}
		if err := r.saveRetryState(t, nil, &initial); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s requeued; it starts on the next pass\n", id), nil
	}
	switch {
	case old == nil:
		return "", fmt.Errorf("%w: %s has never run: a todo task starts on its own", ErrRefused, id)
	case Active(old.State):
		return "", fmt.Errorf("%w: %s has an active run (%s)", ErrRefused, id, old.State)
	case stoppedOwnerHold(old):
		return "", fmt.Errorf("%w: %s was held for the owner when run stop ended it: ask the owner", ErrRefused, id)
	case old.Eval:
		return "", fmt.Errorf("%w: %s's stopped run is an eval run, which is never merged: start the eval again", ErrRefused, id)
	case heldForOwner(old):
		return "", fmt.Errorf("%w: %s is held for the owner: the owner merges or closes its PR", ErrRefused, id)
	case old.State != Failed && old.State != Cancelled:
		return "", fmt.Errorf("%w: %s's run is %s; only a failed or stopped run is retried", ErrRefused, id, old.State)
	case strings.HasPrefix(old.FailReason, "the owner closed"):
		return "", fmt.Errorf("%w: the owner closed %s's PR: ask the owner before working on it again", ErrRefused, id)
	case t.Status == "done" || (t.Status == "cancelled" && !reopen):
		return "", fmt.Errorf("%w: %s is %s", ErrRefused, id, t.Status)
	case old.State == Cancelled && t.Status != "todo" && !reopen:
		return "", fmt.Errorf("%w: %s's run is stopped but the task is %s, not todo", ErrRefused, id, t.Status)
	}
	if probs := DispatchProblems(t.Acceptance); len(probs) > 0 {
		return "", fmt.Errorf("%w: %s fails the spec gate (`hivemill task lint %s`): fix it with `hivemill task update` first",
			ErrRefused, id, id)
	}
	pr := ""
	if requeue || old.RepairPending {
		pr, err = r.requeuePR(t)
		if err != nil {
			return "", err
		}
	} else if old.State == Cancelled { // no pass watches a stopped run, so its PR may have been closed or merged since
		rc, out, errs := r.Tools.GH("", "pr", "list", "-R", t.GHRepo, "--head", r.workBranch(t), "--state", "all", "--json", "state",
			"-q", ".[0].state")
		if rc != 0 {
			return "", fmt.Errorf("%w: cannot read %s's PR (gh exited %d: %s): try again", ErrRefused, id, rc, strings.TrimSpace(errs))
		}
		if pr = strings.TrimSpace(out); pr == "CLOSED" || pr == "MERGED" {
			return "", fmt.Errorf("%w: %s's PR is %s: ask the owner before working on it again", ErrRefused, id, strings.ToLower(pr))
		}
	}
	m := r.retryMark(id)
	if m.Of == old.Dispatched && !old.RepairPending {
		if reopen {
			if err := r.saveRetryState(t, old, &m); err != nil {
				return "", err
			}
		}
		if note != "" && note != m.Note {
			m.Note = note
			if err := r.saveRetry(id, m); err != nil {
				return "", err
			}
		}
		if stoppedRun(old) {
			return fmt.Sprintf("%s already restarted; it starts on the next pass\n", id), nil
		}
		return fmt.Sprintf("%s already retried (attempt %d); it starts on the next pass\n", id, m.N+1), nil
	}
	max := cfgInt(r.Store, "retry_max")
	stopped := stoppedRun(old) && !reopen
	if !stopped && m.N >= max {
		return "", fmt.Errorf("%w: %s was retried %d times (retry_max %d): ask the owner (`hivemill ask add --task %s ...`)",
			ErrRefused, id, m.N, max, id)
	}
	note = strings.TrimSpace(note)
	if stopped && note == "" { // the stopped session's note still holds
		note = m.Note
	}
	m = retryMark{N: m.N, Of: old.Dispatched, Note: note}
	if !stopped {
		m.N++
	}
	if err := r.saveRetryState(t, old, &m); err != nil {
		return "", err
	}
	_ = r.Log.Emit("task.retried", old, Event{Data: map[string]any{"attempt": m.N + 1, "failed": truncate(old.FailReason, 300),
		"note": truncate(m.Note, 300), "stopped": stopped}})
	if stopped {
		on := r.workBranch(t)
		if pr == "OPEN" {
			on += " and its open PR"
		}
		return fmt.Sprintf("%s restarted: the stopped run starts on the next pass, on %s\n", id, on), nil
	}
	return fmt.Sprintf("%s retried: attempt %d of %d starts on the next pass, on %s and its open PR\n", id, m.N+1, max+1,
		r.workBranch(t)), nil
}

func (r *Runner) saveRetry(id string, m retryMark) error {
	b, _ := json.Marshal(m)
	return r.Store.SetMeta(retryKey(id), string(b))
}

// priorFail is the failure the run after old retries: old's own, or the one old was retrying when its session did not
// start.
func priorFail(old *Run) string {
	if old.NotStarted != "" && old.FailReason == "" {
		return old.PriorFail
	}
	return old.FailReason
}

// retryBrief is the part of a retried run's kickoff that says it continues the failed or stopped attempt.
func retryBrief(attempt int, old *Run, branch, pr, note string) string {
	var b strings.Builder
	at, next := "Branch "+branch+" already holds that attempt's commits", "read the PR and the failure, fix what failed"
	if failed := priorFail(old); stoppedRun(old) && failed == "" {
		why := "run stop ended the previous run, which had not failed."
		if old.NotStarted != "" {
			why = "the previous run had not failed: " + old.NotStarted + "."
		}
		b.WriteString("\n\nThis task is restarted in place: " + why + "\n")
		at, next = "Branch "+branch+" holds what that run pushed", "read the branch and any PR, finish the task"
	} else {
		fmt.Fprintf(&b, "\n\nThis is attempt %d of this task: a retry in place. The previous attempt failed: %s\n", attempt,
			truncate(failed, 600))
	}
	if old.NotStarted != "" && old.Unsent != "" {
		fmt.Fprintf(&b, "An earlier session did not receive this message (its .hivemill files are gone): %s\n", old.Unsent)
	}
	if pr != "" {
		at += " and its PR is " + pr
	}
	b.WriteString(at + ". Continue from there: " + next + " and push to the same branch, " +
		"which updates the PR. Do not start over and never open a second PR.\n")
	if note != "" {
		fmt.Fprintf(&b, "Planner note: %s\n", note)
	}
	return b.String()
}

// CloseTaskPR closes the open PR of a cancelled task with a comment, keeping the branch ("" = none was closed). The
// close is recorded as the runner's own, so a re-file reopens that PR, and a PR another run works on stays open.
func (r *Runner) CloseTaskPR(t *Task) (string, error) {
	run, err := r.Store.Run(t.ID)
	if err != nil {
		return "", err
	}
	if run != nil {
		if run.Eval {
			return "", fmt.Errorf("%w: evaluation PR lifecycle is managed separately", ErrRefused)
		}
		_, closed, err := r.closePR(run, t.ID+" was cancelled.", "")
		return closed, err
	}
	own := r.lock(t.ID, false)
	if own == nil {
		return "", fmt.Errorf("%w: cannot acquire task lock; PR left open", ErrRefused)
	}
	defer own.Close()
	if current, err := r.Store.Run(t.ID); err != nil {
		return "", err
	} else if current != nil {
		return "", fmt.Errorf("%w: run appeared during cancellation; retry after checking its state", ErrRefused)
	}
	pr := r.TaskPR(t)
	if pr == "" {
		return "", nil
	}
	l := r.lock(prLock, true)
	if l == nil {
		return "", fmt.Errorf("%w: cannot acquire PR coordination lock; PR left open", ErrRefused)
	}
	defer l.Close()
	if user, err := r.branchUser(t.ID, t.GHRepo, taskBranch(t), pr); err != nil || user != "" {
		return "", err
	}
	if by, err := r.reservedPR(t.ID, t.GHRepo, taskBranch(t), pr); err != nil || by != "" {
		if by != "" {
			r.printf("%s: kept its PR: %s is reserved for an outside owner\n", t.ID, by)
		}
		return "", err
	}
	view, err := PRView(r.Tools, pr)
	if err != nil {
		return "", err
	}
	if !ownedContinuationPR(view, t.GHRepo, taskBranch(t)) || view.State != "OPEN" {
		return "", nil
	}
	current, err := r.Store.Task(t.ID)
	if err != nil {
		return "", err
	}
	if current.Status != "cancelled" || current.GHRepo != t.GHRepo || taskBranch(current) != taskBranch(t) {
		return "", nil
	}
	before, err := readPRTransition(r.Tools, pr)
	if err != nil {
		return "", err
	}
	if before.State != "OPEN" {
		return "", nil
	}
	if err := r.Store.SetMeta(prClosedKey+pr, ""); err != nil {
		return "", err
	}
	rc, _, errs := r.Tools.GH("", "pr", "close", pr, "-R", t.GHRepo, "-c",
		"Closing: task "+t.ID+" was cancelled in hivemill, so no run will merge this PR. The branch is kept.")
	if rc != 0 {
		return pr, fmt.Errorf("gh pr close %s exited %d: %s", pr, rc, strings.TrimSpace(errs))
	}
	if err := r.Store.TaskPR(t.ID, pr, ""); err != nil {
		return pr, fmt.Errorf("PR closed remotely but task metadata could not be saved: %w", err)
	}
	if err := r.rememberPRClose(pr, t.GHRepo, taskBranch(t), before); err != nil {
		return pr, err
	}
	return pr, nil
}

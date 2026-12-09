package hm

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// answerHeld resumes corrective work, never interprets an answer as permission
// to merge. checkHeld owns approval and always runs before this path.
func (r *Runner) answerHeld(run *Run, list []Terminal, listed bool) {
	if !heldForOwner(run) || run.Eval || r.Draining() || !listed || r.reservedWork(run.Task) != "" {
		return
	}
	if run.LocalCI != nil && run.LocalCI.blocked(run.LocalCI.Head) {
		return
	}
	if run.Machine != "" && machineDown(r.Tools, run.Machine) {
		return
	}
	s, err := r.sq()
	if err != nil {
		return
	}
	since, err := time.Parse(time.RFC3339, run.Dispatched)
	if err != nil {
		return
	}
	asks, err := s.Asks("answered")
	if err != nil {
		return
	}
	var answer *Ask
	for i := range asks {
		a := &asks[i]
		asked, e1 := time.Parse(time.RFC3339, a.Asked)
		at, e2 := time.Parse(time.RFC3339, a.Answered)
		if a.Ref == heldRef(run) && a.Task == run.Task && a.ID > run.HeldAnswer && e1 == nil && e2 == nil && !asked.Before(since) && !at.Before(asked) {
			answer = a
		}
	}
	conflict := conflictOnlyHold(run.MergeHold) // read before the claim clears the hold
	if answer == nil || approves(answer.Answer) {
		return
	}
	t, err := r.Store.Task(run.Task)
	if err != nil || t.Status == "cancelled" || t.Status == "done" {
		return
	}
	var pr *PR
	if run.PRURL != "" {
		p, e := r.prView(run)
		if e != nil || p.State != "OPEN" {
			return
		}
		pr = p
	}
	working, _, countErr := r.runCounts()
	if countErr != nil || working >= cfgInt(r.Store, "max_concurrent") {
		return
	}
	caps := r.ReadCaps(time.Now())
	if caps.DispatchBlock(r.Store, run.Project) != "" || r.taskBudgetReason(run.Task) != "" {
		return
	}
	if !alive(list, true, run.Agent) && r.sessionID(run.Task, run.Agent) == "" {
		return
	}
	if run.cloned() && run.RemoteDone {
		wt, e := r.remoteWorktree(run.Machine, run.RemoteHome, t, run.Branch)
		if e != nil {
			r.printf("%s: cannot restore held worktree: %v\n", run.Task, e)
			return
		}
		run.Worktree, run.RemoteDone, run.RemoteGone = wt, false, false
	}
	// Claim durably before sending. A crash at the send boundary stays held with
	// an explicit uncertain-delivery question instead of replaying the instruction.
	claimed := *run
	claimed.HeldAnswer = answer.ID
	claimed.MergeHold = fmt.Sprintf("answer #%d delivery was interrupted; inspect the session before answering again", answer.ID)
	if err = s.claimHeldAnswer(&claimed, *answer); err != nil {
		r.printf("%s: cannot claim held answer: %v\n", run.Task, err)
		return
	}
	*run = claimed
	run.Outcome, run.FailReason, run.Ended, run.MergeHold = "", "", "", ""
	run.IdleSince, run.IdleNudges, run.Resumes = "", 0, 0
	who := "The owner"
	if answer.AnsweredBy != "owner" {
		who = fmt.Sprintf("%s (not owner approval)", answer.AnsweredBy)
	}
	// An unchanged head keeps its passing gate record: a stop with only the PR text changed is gated on that head
	// (bodyOnlyGate), as after a judge REJECT. Promised only when the runner can do it; never on a conflict, whose base
	// merge is a new head.
	head, tree, same := "", "", false
	if !conflict && pr != nil && run.Worktree != "" && rejudgeable(run, pr.HeadRefOid) {
		head = pr.HeadRefOid
		if tree, same = r.at(run).treeDigest(run.Worktree); same {
			same = tree == run.LastGate.WorktreeDigest
		}
	}
	said := fmt.Sprintf("%s answered the question about this held run: %s", who, strings.TrimSpace(answer.Answer))
	text := said + "\n\nAct on the requested changes, " + pushAndStop
	if conflict { // held on the merge conflict alone: the answer leads, then the base merge
		text = mergeMainKickoff(run.Base, said+"\n\nAct on this answer first; where it says nothing else:")
	}
	promise := ""
	if same {
		promise = ". If the answer only asks for reruns or a new PR title or body, no commit is needed: run the commands, " +
			"record them in .hivemill/evidence.json, edit the PR text, leave no new file in the worktree and write no new " +
			".hivemill/findings.json (the last one was moved to findings-rN.json), then stop; the same head is gated again. " +
			"If you commit anything, write .hivemill/findings.json (with the new head) and .hivemill/evidence.json before stopping"
	}
	r.resumeAs(run, "answer", text+promise)
	switch {
	case same && run.State == Working:
		run.RejectedHead, run.RejectedText, run.RejectedTree = head, prTextDigest(pr), tree
	case promise != "" && strings.Contains(run.Unsent, promise):
		// requeued unsent: the retried run has no rejected head, so it must not get the promise
		run.Unsent = strings.Replace(run.Unsent, promise, "", 1)
	}
	if err = r.Store.PutRun(run); err != nil {
		r.printf("%s: cannot save answered run: %v\n", run.Task, err)
	}
}

func (s *SQLite) claimHeldAnswer(run *Run, a Ask) error {
	b, err := json.Marshal(run)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`UPDATE hm_asks SET ref='used:' || id || ':' || ref WHERE id=? AND ref=? AND status='answered' AND answer=? AND answered_by=?`, a.ID, a.Ref, a.Answer, a.AnsweredBy)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("answer already consumed or changed")
	}
	result, err = tx.Exec(`UPDATE hm_runs SET data=? WHERE task=? AND json_extract(data,'$.Dispatched')=? AND json_extract(data,'$.Round')=?
 AND EXISTS(SELECT 1 FROM tasks WHERE id=? AND status NOT IN ('done','cancelled'))`, string(b), run.Task, run.Dispatched, run.Round, run.Task)
	if err != nil {
		return err
	}
	n, err = result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("held run disappeared")
	}
	return tx.Commit()
}

package hm

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A gate result speaks for one task text and one head. This file says when it no longer does.

const staleGateWhy = "the gate does not verify the current spec or acceptance criteria"

// taskDigest identifies the task text a gate checked.
func taskDigest(t *Task) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(t.Spec)+"\x00"+strings.TrimSpace(t.Acceptance))))
}

// staleGate rejects evidence for a different task text, including legacy records
// that never recorded which task text they checked. Eval records are not merged.
func staleGate(run *Run, t *Task) bool {
	g := run.LastGate
	return !run.Eval && t != nil && g != nil && g.TaskDigest != taskDigest(t)
}

// invalidateStaleGate sends a gated, judging, judged or merging run back to its task session when the task text changed
// after the gate: the gate record, the judges and an approval of a hold are dropped, so only a new gate pass and a new
// verdict can merge it. It reports whether this step of the run is over. A PR that is no longer open is left to the
// normal flow.
func (r *Runner) invalidateStaleGate(run *Run) bool {
	switch run.State {
	case Gated, Judging, Judged, Merging:
	default:
		return false
	}
	t, err := r.Store.Task(run.Task)
	if err != nil || !staleGate(run, t) {
		return false
	}
	// nothing acts on the old result while the PR cannot be read or the session cannot be told
	wait := func(why string) bool {
		run.MergeHold = why
		if run.State == Gated {
			now := time.Now()
			r.ciPolled(run, now)
			r.ciOverdue(run, now)
		}
		return true
	}
	pr, err := r.prView(run)
	if err != nil {
		return wait(err.Error())
	}
	if pr.State != "OPEN" {
		return false
	}
	if run.Machine != "" && machineDown(r.Tools, run.Machine) {
		return wait(staleGateWhy + "; waiting for machine " + run.Machine + " to resume the session")
	}
	// Keep the audit history, but supersede every verdict this gate could have
	// authorized. A fresh gate on an unchanged commit still needs a new judge.
	seen := map[string]bool{}
	for _, head := range []string{run.LastGate.Head, run.JudgeHead, pr.HeadRefOid} {
		if head == "" || seen[head] {
			continue
		}
		seen[head] = true
		if err := r.Store.Verdict(run.Task, run.PRURL, head, "stale", staleGateWhy, "runner"); err != nil {
			return wait("cannot invalidate the previous judge verdict: " + err.Error())
		}
	}
	if run.HeldApproval != nil || run.TierApproved != "" || run.OwnerMerge != "" {
		r.ownerAlert("hivemill-t3-held", fmt.Sprintf("%s: your approval no longer counts, %s; the run goes back to its "+
			"session. PR %s", run.Task, staleGateWhy, run.PRURL))
	}
	for _, j := range run.Judges {
		r.Close(j)
	}
	run.LastGate, run.JudgeHead, run.HeldApproval, run.TierApproved, run.OwnerMerge = nil, "", nil, "", ""
	run.TierApproval, run.JudgeApproval = nil, nil
	run.Proven, run.Manual, run.MergeHold, run.Released, run.ReleasedTaskDigest = 0, 0, "", "", "" // the reviewer saw the old text
	run.History = append(run.History, fmt.Sprintf("round %d: %s", run.Round, staleGateWhy))
	_ = r.Store.Event(r.actor(), "task", run.Task, "run-gate-invalidated", staleGateWhy)
	_ = r.Log.Emit("gate.invalidated", run, Event{Data: map[string]any{"why": staleGateWhy, "pr": run.PRURL, "head": run.Head}})
	r.resumeAs(run, "resume", "The gate record does not verify the current task text, so that pass and any verdict on it no longer count. Meet the "+
		"current text below, add an entry to .hivemill/evidence.json for every criterion except [runner] proofs, leave those to the gate, run /code-review, rewrite "+
		".hivemill/findings.json, "+pushAndStop+".\n\nSpec:\n"+strings.TrimSpace(t.Spec)+"\n\nAcceptance criteria:\n"+
		strings.TrimSpace(t.Acceptance))
	return true
}

// regateMovedHead sends a gated run with missing proofs on its current head back to its session before CI and the
// judge are spent on it: no verdict on that head could merge. It reports whether this step of the run is over.
func (r *Runner) regateMovedHead(run *Run, head string, now time.Time) bool {
	if run.Eval {
		return false
	}
	t, err := r.Store.Task(run.Task)
	if err != nil {
		return false
	}
	ids, err := r.unrerun(run, Criteria(t.Acceptance), head)
	switch {
	case len(ids) == 0:
		return false
	case err != nil:
		run.MergeHold = err.Error()
	case run.Machine != "" && machineDown(r.Tools, run.Machine):
		run.MergeHold = "the PR head moved after the gate; waiting for machine " + run.Machine + " to resume the session"
	default:
		message := "The current head has no passing gate proof record. "
		if run.LastGate != nil && run.LastGate.Head != head {
			message = "The PR head moved after your gate pass. First run `git fetch origin && git merge --ff-only origin/" + run.Branch +
				"`. If that fails, the branch was rewritten or has diverged: do not merge or push over it, say so in " +
				".hivemill/blocked.md and stop. Else, "
		}
		run.History = append(run.History, fmt.Sprintf("round %d: missing gate proof on current head", run.Round))
		r.resume(run, message+unrerunWhy(ids)+", "+pushAndStop+".")
		return true
	}
	r.ciOverdue(run, now)
	return true
}

// unrerun lists the cmd: and test: criteria that have no passing gate rerun record for head. With an error git could
// not say whether the record covers head: every one of them is listed, and a caller that can wait does.
func (r *Runner) unrerun(run *Run, crit []Criterion, head string) ([]int, error) {
	passed := map[int]string{}
	task, err := r.Store.Task(run.Task)
	if g := run.LastGate; g != nil && err == nil && g.TaskDigest == taskDigest(task) {
		var covers bool
		if covers, err = r.gateCovers(run, g.Head, head); covers {
			for _, c := range crit {
				if c.RunnerOnly && g.Head != head {
					continue
				}
				if x := g.passingProof(c); x != nil {
					passed[c.ID] = x.Kind
				}
			}
		}
	}
	var out []int
	for _, c := range crit {
		if (c.Kind == "cmd" || c.Kind == "test") && passed[c.ID] != c.Kind {
			out = append(out, c.ID)
		}
	}
	if len(out) == 0 {
		err = nil
	}
	return out, err
}

// gateCovers reports whether a gate record of the head gated speaks for head: the same commit, or head only adds
// git's own merges of the base branch to it (the runner's refresh), as the gate accepts for a review.
func (r *Runner) gateCovers(run *Run, gated, head string) (bool, error) {
	if gated == "" || head == "" {
		return false, nil
	}
	if gated == head {
		return true, nil
	}
	wt := run.coordWT()
	if wt == "" {
		return false, nil
	}
	rc, _, errs := r.Tools.Git(wt, "fetch", "-q", "origin", run.Base, run.Branch)
	if onlyBaseMerges(place{r: r}, wt, run.Base, gated, head) {
		return true, nil
	}
	if rc != 0 {
		return false, fmt.Errorf("cannot fetch to compare %.9s with the gated head: %s", head, firstLine(errs))
	}
	return false, nil
}

var criterionNo = regexp.MustCompile(`\d+`)

// markUnproven overrides the judge on the criteria in ids: without a rerun record none of them is proven, however the
// judge wrote the id, and one it left out is listed.
func markUnproven(v *Verdict, ids []int) {
	const note = "no gate rerun record on the judged head"
	seen := map[int]bool{}
	for _, a := range v.CriteriaAssessed {
		if n, err := strconv.Atoi(criterionNo.FindString(fmt.Sprint(a["id"]))); err == nil && slices.Contains(ids, n) {
			a["proven"], a["note"], seen[n] = false, note, true
		}
	}
	for _, n := range ids {
		if !seen[n] {
			v.CriteriaAssessed = append(v.CriteriaAssessed, map[string]any{"id": n, "proven": false, "note": note})
		}
	}
}

func unrerunWhy(ids []int) string {
	s := make([]string, len(ids))
	for i, n := range ids {
		s[i] = strconv.Itoa(n)
	}
	return "no passing gate rerun on this head for criteria " + strings.Join(s, ", ") + ": record every criterion except [runner] proofs in " +
		".hivemill/evidence.json, run /code-review and rewrite .hivemill/findings.json so the gate reruns them"
}

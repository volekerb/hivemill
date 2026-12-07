package hm

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// A gate result speaks for one task text and one head. This file says when it no longer does.

const staleGateWhy = "the spec or acceptance criteria changed after the gate"

// taskDigest identifies the task text a gate checked.
func taskDigest(t *Task) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(t.Spec)+"\x00"+strings.TrimSpace(t.Acceptance))))
}

// staleGate reports that the task text changed since the run's gate record. A record without a digest (written by an
// older binary) cannot say; unrerun still covers its criteria. An eval run is never merged and keeps its record.
func staleGate(run *Run, t *Task) bool {
	g := run.LastGate
	return !run.Eval && t != nil && g != nil && g.TaskDigest != "" && g.TaskDigest != taskDigest(t)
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
	pr, err := r.prView(run)
	if err != nil {
		run.MergeHold = err.Error() // nothing acts on the old result while the PR cannot be read
		return true
	}
	if pr.State != "OPEN" {
		return false
	}
	for _, j := range run.Judges {
		r.Close(j)
	}
	run.LastGate, run.JudgeHead, run.HeldApproval, run.TierApproved = nil, "", nil, ""
	run.Proven, run.Manual, run.MergeHold = 0, 0, ""
	run.History = append(run.History, fmt.Sprintf("round %d: %s", run.Round, staleGateWhy))
	_ = r.Store.Event(r.actor(), "task", run.Task, "run-gate-invalidated", staleGateWhy)
	_ = r.Log.Emit("gate.invalidated", run, Event{Data: map[string]any{"why": staleGateWhy, "pr": run.PRURL, "head": run.Head}})
	r.resumeAs(run, "resume", "The task changed after your gate pass, so that pass and any verdict on it no longer count. Meet the "+
		"current text below, add an entry to .hivemill/evidence.json for every criterion, run /code-review, rewrite "+
		".hivemill/findings.json, "+pushAndStop+".\n\nSpec:\n"+strings.TrimSpace(t.Spec)+"\n\nAcceptance criteria:\n"+
		strings.TrimSpace(t.Acceptance))
	return true
}

// unrerun lists the cmd: and test: criteria that have no passing gate rerun record for head.
func (r *Runner) unrerun(run *Run, crit []Criterion, head string) []int {
	passed := map[int]string{}
	if g := run.LastGate; g != nil && r.gateCovers(run, g.Head, head) {
		for _, x := range g.Reruns {
			if x.OK != nil && *x.OK {
				passed[x.ID] = x.Kind
			}
		}
	}
	var out []int
	for _, c := range crit {
		if (c.Kind == "cmd" || c.Kind == "test") && passed[c.ID] != c.Kind {
			out = append(out, c.ID)
		}
	}
	return out
}

// gateCovers reports whether a gate record of the head gated speaks for head: the same commit, or head only adds
// git's own merges of the base branch to it (the runner's refresh), as the gate accepts for a review.
func (r *Runner) gateCovers(run *Run, gated, head string) bool {
	if gated == "" || head == "" {
		return false
	}
	if gated == head {
		return true
	}
	wt := run.coordWT()
	if wt == "" {
		return false
	}
	r.Tools.Git(wt, "fetch", "-q", "origin", run.Base, run.Branch)
	return onlyBaseMerges(place{r: r}, wt, run.Base, gated, head)
}

// markUnproven overrides the judge on the criteria in ids: without a rerun record none of them is proven.
func markUnproven(v *Verdict, ids []int) {
	for _, a := range v.CriteriaAssessed {
		if n, err := strconv.Atoi(fmt.Sprint(a["id"])); err == nil && slices.Contains(ids, n) {
			a["proven"], a["note"] = false, "no gate rerun record on the judged head"
		}
	}
}

func unrerunWhy(ids []int) string {
	s := make([]string, len(ids))
	for i, n := range ids {
		s[i] = strconv.Itoa(n)
	}
	return "no passing gate rerun on this head for criteria " + strings.Join(s, ", ") + ": record every criterion in " +
		".hivemill/evidence.json, run /code-review and rewrite .hivemill/findings.json so the gate reruns them"
}

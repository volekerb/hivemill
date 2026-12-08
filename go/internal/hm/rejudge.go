package hm

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"time"
)

// A judge REJECT about the PR title or body alone is fixed without a commit: no new findings are written, so no gate
// runs and the run would stay working. Here the gate record of the unchanged head is reused, the checks that read the PR
// text run again, and the head goes back to a judge. Anything else takes the full gate as before.

// prTextDigest identifies the PR text a judge read.
func prTextDigest(pr *PR) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(pr.Title+"\x00"+pr.Body)))
}

// bodyOnlyGate is the gate record of a rejected round whose only change is the PR text, with the PR-text checks run on
// the new text (Problems empty = pass). It is nil when anything else holds: the session wrote findings or blocked.md,
// the head or the tracked files changed, the task text changed, the PR is not open on the rejected head, or its title
// and body are the ones the judge rejected (the same submission never gets a second verdict).
func (r *Runner) bodyOnlyGate(run *Run) *GateRecord {
	g := run.LastGate
	if run.Eval || run.State != Working || run.RejectedHead == "" || g == nil || g.Head != run.RejectedHead || len(g.Problems) > 0 {
		return nil
	}
	at := r.at(run)
	for _, f := range []string{"findings.json", "blocked.md"} {
		if _, err := at.read(filepath.Join(run.Worktree, ".hivemill", f)); err == nil {
			return nil
		}
	}
	rc, head, _ := at.git(run.Worktree, "rev-parse", "HEAD")
	if rc != 0 || head != run.RejectedHead {
		return nil
	}
	if rc, dirty, _ := at.git(run.Worktree, "status", "--porcelain", "--untracked-files=no"); rc != 0 || dirty != "" {
		return nil
	}
	t, err := r.Store.Task(run.Task)
	if err != nil || g.TaskDigest != taskDigest(t) {
		return nil
	}
	pr, err := PRView(r.Tools, run.PRURL)
	if err != nil || pr.State != "OPEN" || pr.HeadRefOid != head || prTextDigest(pr) == run.RejectedText {
		return nil
	}
	run.pr, run.prRead = pr, true
	rec := *g
	rec.Checks = maps.Clone(g.Checks)
	if rec.Checks == nil {
		rec.Checks = map[string]string{}
	}
	add := func(name string, ok bool, note string) {
		rec.Checks[name] = note
		if !ok {
			rec.Problems = append(rec.Problems, name+": "+note)
		}
	}
	dropped := rec.TestsBase >= 0 && rec.TestsHead >= 0 && rec.TestsHead < rec.TestsBase
	if probs := BodyProblems(pr.Body, dropped); len(probs) > 0 {
		add("body", false, strings.Join(probs, "; "))
	} else {
		add("body", true, "follows docs/pr-descriptions.md")
	}
	ok, note := false, ""
	if run.cloned() {
		err = r.syncMirror(run, head)
	}
	if err != nil {
		note = err.Error()
	} else {
		ok, note = r.publicText(run.Repo, run.coordWT(), run.Base, pr)
	}
	add("public-text", ok, note)
	return &rec
}

// rejudge passes a body-only record: the run is gated on the same head, so the normal path reads CI and starts a new
// judge, whose verdict supersedes the REJECT.
func (r *Runner) rejudge(run *Run, rec *GateRecord, sid string) {
	run.State, run.Head, run.Gated, run.LastGate = Gated, rec.Head, nowISO(), rec
	run.LastBlock, run.IdleSince, run.RejectedHead, run.RejectedText = "", "", "", ""
	run.History = append(run.History, fmt.Sprintf("round %d: only the PR text changed after the REJECT: same head to the judge", run.Round))
	_ = r.Store.TaskStatus(run.Task, "in_review", "")
	_ = r.Store.Event(r.actor(), "task", run.Task, "run-gate-pass", map[string]any{"head": rec.Head, "round": run.Round, "body_only": true})
	_ = r.Log.Emit("gate.passed", run, Event{Session: sid, Role: "task", Data: map[string]any{"head": rec.Head,
		"round": run.Round, "reruns": rec.Reruns, "tier": rec.Tier, "body_only": true}})
}

// rejudgeFinished is the same for a session that finished without a Stop hook result (idle, or gone): it reports
// whether it moved the run on. A record with problems is left to the nudge or the relaunch, whose stop blocks on them.
func (r *Runner) rejudgeFinished(run *Run) bool {
	rec := r.bodyOnlyGate(run)
	if rec == nil {
		return false
	}
	if r.holdNotRun(run, rec, "", "") {
		return true
	}
	if len(rec.Problems) > 0 {
		return false
	}
	r.rejudge(run, rec, "")
	return true
}

// stoppedBusy reports whether a session that just stopped still waits for a background job or an agent of its own. The
// stop itself wrote the transcript, so only writes after now count as activity.
func (r *Runner) stoppedBusy(run *Run) bool {
	return r.backgroundBusy(run, time.Now()) || r.workflowBusy(run, time.Now().Add(-time.Minute))
}

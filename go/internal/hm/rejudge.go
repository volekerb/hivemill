package hm

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"strings"
	"time"
)

// A judge REJECT about the PR title or body alone is fixed without a commit: no new findings are written, so no gate
// runs and the run would stay working. Here the gate record of the unchanged head is reused, the checks that read the PR
// text run again, and the head goes back to a judge. Anything else takes the full gate as before.

// treeDigest identifies what a worktree holds beyond its HEAD, without the factory's own folder: the changed and
// untracked files by name and content, so an edit or a new file inside an untracked folder changes it too. ok is false
// when git could not tell.
func (p place) treeDigest(dir string) (digest string, ok bool) {
	paths := []string{"--", ".", ":(exclude).hivemill"}
	rc, status, _ := p.git(dir, append([]string{"status", "--porcelain", "-z", "--untracked-files=all"}, paths...)...)
	if rc != 0 {
		return "", false
	}
	rc, diff, _ := p.git(dir, append([]string{"diff", "--binary", "HEAD"}, paths...)...)
	if rc != 0 {
		return "", false
	}
	var untracked []string
	for _, e := range strings.Split(status, "\x00") {
		if name, ok := strings.CutPrefix(e, "?? "); ok {
			untracked = append(untracked, name)
		}
	}
	blobs := ""
	if len(untracked) > 0 {
		// A failed hash cannot establish unchanged contents. Keep the ordinary
		// gate path available instead of reusing evidence from filenames alone.
		if rc, blobs, _ = p.git(dir, append([]string{"hash-object", "--"}, untracked...)...); rc != 0 {
			return "", false
		}
		// hash-object follows symlinks and omits executable bits. Include Git's
		// literal file identity as well, so equal bytes at a different link target
		// or a changed executable mode cannot reuse the old gate.
		for _, name := range untracked {
			rc, delta, _ := p.git(dir, "diff", "--no-index", "--binary", "--no-ext-diff", "--no-textconv", "--", "/dev/null", name)
			if rc != 0 && rc != 1 { // diff exits 1 for a successfully observed difference
				return "", false
			}
			blobs += "\x00" + delta
		}
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(status+"\x00"+diff+"\x00"+blobs))), true
}

// prTextDigest identifies the PR text a judge read.
func prTextDigest(pr *PR) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(pr.Title+"\x00"+pr.Body)))
}

// rejudgeable reports whether a REJECT of head can be answered by a new PR text alone: the run's gate record passed
// exactly that head. Not after a base refresh moved the head past its record, and never for an eval run.
func rejudgeable(run *Run, head string) bool {
	g := run.LastGate
	return !run.Eval && head != "" && g != nil && g.Head == head && g.WorktreeDigest != "" && len(g.Problems) == 0
}

// bodyOnlyGate is the gate record of a rejected round whose only change is the PR text, with the PR-text checks run on
// the new text (Problems empty = pass). It is nil when anything else holds: the session wrote findings or blocked.md,
// the head or the files changed since the REJECT (untracked ones count), the task text changed, the PR is not open on
// the rejected head, or its title and body are the ones the judge rejected (the same submission never gets a second
// verdict). undecided: what decides it could not be read (the worktree, the task, the PR or the mirror), or the commits fail the public-text check that passed at the gate; a later stop or
// pass decides it.
func (r *Runner) bodyOnlyGate(run *Run) (rec *GateRecord, undecided bool) {
	g := run.LastGate
	if run.State != Working || !rejudgeable(run, run.RejectedHead) {
		return nil, false
	}
	// a read that fails is undecided, not a mismatch: a network blip must not turn a valid text fix into a stall
	at := r.at(run)
	for _, f := range []string{"findings.json", "blocked.md"} {
		// only a file that is surely absent counts as absent: a failed read of another machine must not hide one
		if _, err := at.read(filepath.Join(run.Worktree, ".hivemill", f)); err == nil {
			return nil, false
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, true
		}
	}
	rc, head, _ := at.git(run.Worktree, "rev-parse", "HEAD")
	if rc != 0 || head != run.RejectedHead {
		return nil, rc != 0
	}
	// a new or edited file may be a fix that is not committed yet; the ones the REJECT round already had are allowed
	if tree, ok := at.treeDigest(run.Worktree); !ok || tree != run.RejectedTree || tree != g.WorktreeDigest {
		return nil, !ok
	}
	t, err := r.Store.Task(run.Task)
	if err != nil {
		return nil, true
	}
	if g.TaskDigest != taskDigest(t) {
		return nil, false
	}
	pr, err := PRView(r.Tools, run.PRURL)
	if err != nil {
		return nil, true
	}
	if pr.State != "OPEN" || pr.HeadRefOid != head || prTextDigest(pr) == run.RejectedText {
		return nil, false
	}
	if run.cloned() {
		release := r.holdGate(run) // the mirror is busy, as during a gate
		err := r.syncMirror(run, head)
		defer release()
		if err != nil {
			// undecided, not a fault of the text: the session is not told to edit it
			r.printf("%s: body-only re-judge: %v\n", run.Task, err)
			return nil, true
		}
	}
	// the commits passed this check at the gate: a failure now (the config, the terms, the scan) is not the text's fault,
	// so the session is not told to edit it
	if ok, note := r.publicText(run.Repo, run.coordWT(), run.Base, nil); !ok {
		r.printf("%s: body-only re-judge: public-text without the PR text: %s\n", run.Task, note)
		return nil, true
	}
	run.pr, run.prRead = pr, true
	rec = new(GateRecord)
	*rec = *g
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
		add("body", false, bodyBlock(probs, pr.Title))
	} else {
		add("body", true, "follows docs/pr-descriptions.md")
	}
	ok, note := r.publicText(run.Repo, run.coordWT(), run.Base, pr)
	add("public-text", ok, note)
	return rec, false
}

// rejudge passes a body-only record: the run is gated on the same head, so the normal path reads CI and starts a new
// judge, whose verdict supersedes the REJECT.
func (r *Runner) rejudge(run *Run, rec *GateRecord, sid string) {
	r.endCIWait(run) // a new wait for the new judge: the old one's start and alert must not carry over
	run.State, run.Head, run.Gated, run.LastGate = Gated, rec.Head, nowISO(), rec
	run.LastBlock, run.IdleSince, run.RejectedHead, run.RejectedText, run.RejectedTree = "", "", "", "", ""
	run.History = append(run.History, fmt.Sprintf("round %d: only the PR text changed after the REJECT: same head to the judge", run.Round))
	_ = r.Store.TaskStatus(run.Task, "in_review", "")
	_ = r.Store.Event(r.actor(), "task", run.Task, "run-gate-pass", map[string]any{"head": rec.Head, "round": run.Round, "body_only": true})
	_ = r.Log.Emit("gate.passed", run, Event{Session: sid, Role: "task", Data: map[string]any{"head": rec.Head,
		"round": run.Round, "reruns": rec.Reruns, "tier": rec.Tier, "body_only": true}})
}

// rejudgeFinished is the same for a session that went idle without a Stop hook result: it reports
// whether it moved the run on, whether a body-only change waits for a check that could not run, and what the new PR
// text still fails. Failing text is left to the nudge or the relaunch.
func (r *Runner) rejudgeFinished(run *Run) (moved, undecided bool, problems []string) {
	rec, undecided := r.bodyOnlyGate(run)
	if rec == nil {
		return false, undecided, nil
	}
	if r.holdNotRun(run, rec, "", "") {
		return true, false, nil
	}
	if len(rec.Problems) > 0 {
		return false, false, rec.Problems
	}
	r.rejudge(run, rec, "")
	return true, false, nil
}

// stoppedBusy reports whether a session that just stopped still waits for a background job or an agent of its own, or
// that cannot be read. The stop itself wrote the transcript, so its own recent write does not count; nothing is held
// from inside the hook.
func (r *Runner) stoppedBusy(run *Run) bool {
	_, limit := r.projectGate(run.Project)
	if limit <= 0 {
		limit = time.Hour
	}
	busy, observed := r.backgroundObserved(run, time.Time{}, time.Now().Add(-limit))
	return busy || !observed || r.workflowBusy(run, time.Now().Add(-time.Minute))
}

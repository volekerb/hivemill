package hm

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// externalHeadRejected is a working run sent back after a REJECT of headA, whose idle session's clone is at clone and PR at prHead.
func externalHeadRejected(t *testing.T, clone, prHead string) (*localCIFake, []Terminal) {
	t.Helper()
	f := newLocalCIFake(t, "none", "make test")
	f.clone, f.prHead = clone, prHead
	f.run.State, f.run.Round, f.run.JudgeHead, f.run.RescuedHead = Working, 2, headA, headA
	if err := f.s.Verdict(f.run.Task, f.run.PRURL, headA, "fail", "no", "judge"); err != nil {
		t.Fatal(err)
	}
	// without a .git the pass recreates the clone and does nothing else
	if err := os.MkdirAll(filepath.Join(f.run.Worktree, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := f.s.PutRun(f.run); err != nil {
		t.Fatal(err)
	}
	return f, []Terminal{{Name: f.run.Agent, State: "live", Status: "idle"}}
}

func advance(t *testing.T, f *localCIFake, list []Terminal) *Run {
	t.Helper()
	if _, err := f.r.Advance(f.run.Task, list, true); err != nil {
		t.Fatal(err)
	}
	run, err := f.s.Run(f.run.Task)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func TestWorkingRunFollowsExternallyPushedHead(t *testing.T) {
	headB := strings.Repeat("b", 40)
	f, list := externalHeadRejected(t, headB, headB)
	// the session stopped minutes ago: its recent transcript must not hold the head back
	if err := f.s.AddSession(Session{Task: f.run.Task, Role: "task", SID: "sid-1", Agent: f.run.Agent}); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(f.r.Env.UserHome, ".claude", "projects", "p", "sid-1.jsonl")
	if err := os.MkdirAll(filepath.Dir(log), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(log, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stopped := time.Now().Add(-3 * time.Minute)
	if err := os.Chtimes(log, stopped, stopped); err != nil {
		t.Fatal(err)
	}
	run := advance(t, f, list)
	if run.State != Gated || run.Head != headB || run.LastGate == nil || run.LastGate.Head != headB {
		t.Fatalf("run %s head %.9s gate %+v (%s)", run.State, run.Head, run.LastGate, run.FailReason)
	}
	if len(f.gateAt) != 1 || f.gateAt[0] != headB {
		t.Fatalf("local CI runs %v", f.gateAt)
	}
	if events(t, f.r, "run.head_followed") != 1 {
		t.Error("no run.head_followed event")
	}
}

func TestWorkingRunWaitsForABusySessionAndAGateBlock(t *testing.T) {
	headB := strings.Repeat("b", 40)
	f, list := externalHeadRejected(t, headB, headB)
	list[0].Status = "working"
	if run := advance(t, f, list); run.State != Working || len(f.gateAt) != 0 {
		t.Fatalf("busy session: run %s, local CI %v", run.State, f.gateAt)
	}
	list[0].Status = "idle"
	run, _ := f.s.Run(f.run.Task)
	run.HookStarted = nowISO()
	if err := f.s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	if run = advance(t, f, list); run.State != Working || len(f.gateAt) != 0 {
		t.Fatalf("running gate hook: run %s, local CI %v", run.State, f.gateAt)
	}
	run.HookStarted = ""
	run.BlockHead = headB
	if err := f.s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	if run := advance(t, f, list); run.State != Working || len(f.gateAt) != 0 {
		t.Fatalf("blocked head: run %s, local CI %v", run.State, f.gateAt)
	}
}

// a released keep-draft PR is ready, but a head pushed after the release has had no handoff
func TestWorkingRunKeepDraftHeadNotFollowed(t *testing.T) {
	headB := strings.Repeat("b", 40)
	f, list := externalHeadRejected(t, headB, headB)
	if _, err := f.s.db.Exec(`UPDATE tasks SET spec=? WHERE id=?`, "keep-draft: yes", f.run.Task); err != nil {
		t.Fatal(err)
	}
	if run := advance(t, f, list); run.State != Working || len(f.gateAt) != 0 {
		t.Fatalf("run %s, local CI %v", run.State, f.gateAt)
	}
}

// regateMovedHead would not send such a head back, so it would reach the judge with no gate or review on it
func TestWorkingRunManualOnlyTaskNotFollowed(t *testing.T) {
	headB := strings.Repeat("b", 40)
	f, list := externalHeadRejected(t, headB, headB)
	if _, err := f.s.db.Exec(`UPDATE tasks SET acceptance=? WHERE id=?`, "1. manual: look at it", f.run.Task); err != nil {
		t.Fatal(err)
	}
	if run := advance(t, f, list); run.State != Working || len(f.gateAt) != 0 {
		t.Fatalf("run %s, local CI %v", run.State, f.gateAt)
	}
}

func TestWorkingRunSameHeadNoGateRetry(t *testing.T) {
	f, list := externalHeadRejected(t, headA, headA)
	for range 3 {
		if run := advance(t, f, list); run.State != Working || run.Round != 2 || run.Diverged != "" {
			t.Fatalf("run %s round %d %q", run.State, run.Round, run.Diverged)
		}
	}
	if len(f.gateAt) != 0 || len(f.r.ciJobs()) != 0 {
		t.Fatalf("local CI started: %v", f.gateAt)
	}
}

func TestWorkingRunFollowStillRequiresGate(t *testing.T) {
	headB := strings.Repeat("b", 40)
	f, list := externalHeadRejected(t, headB, headB)
	run := advance(t, f, list)
	if run.State != Gated || run.LastGate == nil || len(run.LastGate.Problems) == 0 || len(run.LastGate.Reruns) != 0 {
		t.Fatalf("following the head invented a passing gate: %+v", run.LastGate)
	}
	// Even successful local CI cannot stand in for the missing per-task gate.
	run.CI = nil
	if err := f.s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	run = advance(t, f, list)
	if run.State != Working || run.Round != 3 || len(run.Judges) != 0 {
		t.Fatalf("missing gate did not return to the worker before judging: state %s round %d judges %v", run.State, run.Round, run.Judges)
	}
}

func TestWorkingRunDivergedHeadReported(t *testing.T) {
	headB, headC := strings.Repeat("b", 40), strings.Repeat("c", 40)
	f, list := externalHeadRejected(t, headC, headB)
	git := f.r.Tools.Git
	f.r.Tools.Git = func(dir string, args ...string) (int, string, string) {
		if args[0] == "merge-base" {
			return 1, "", "" // headB is not in headC
		}
		return git(dir, args...)
	}
	run := advance(t, f, list)
	if run.State != Working || run.Head != headA || len(f.gateAt) != 0 {
		t.Fatalf("run %s head %.9s, local CI %v", run.State, run.Head, f.gateAt)
	}
	var out bytes.Buffer
	f.r.Out = &out
	if err := f.r.Status(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "does not hold PR head "+headB[:12]) {
		t.Fatalf("status %q", out.String())
	}
	f.clone = headA // back at the judged head with the PR there: nothing to report
	f.prHead = headA
	if run := advance(t, f, list); run.Diverged != "" {
		t.Errorf("stale divergence %q", run.Diverged)
	}
}

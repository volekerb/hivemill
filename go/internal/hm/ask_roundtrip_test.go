package hm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The owner-question round trips: a hold or a failure asks, an answer comes back, and the next pass acts on it with
// the real runner code on a temp store and a fake PR host.

// heldAsk is the one open question filed for run.
func heldAsk(t *testing.T, s *SQLite, run *Run) Ask {
	t.Helper()
	asks, err := s.Asks("open")
	if err != nil {
		t.Fatal(err)
	}
	var got []Ask
	for _, a := range asks {
		if a.Ref == heldRef(run) {
			got = append(got, a)
		}
	}
	if len(got) != 1 {
		t.Fatalf("open questions for %s: %+v (all %+v)", heldRef(run), got, asks)
	}
	return got[0]
}

func TestAskRoundTripJudgeHoldApprove(t *testing.T) {
	f := flowRunner(t)
	f.base = []string{baseNode("m0", "COMPLETED", "SUCCESS")}
	f.judged(t, 1, "2026-11-26T10:00:00Z", "zz.txt")
	run := f.run(t, 1)
	run.State = Judged
	run.JudgeHead = run.Head
	run.Dispatched = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	run.Verdicts = []Verdict{{Verdict: VerdictHold, Reasons: []string{"zz-test the spec leaves the retry count open"}, Head: run.Head,
		TS: "2026-11-26T10:00:00Z"}}
	f.put(t, run)
	if err := f.s.Verdict(run.Task, run.PRURL, run.Head, "fail", "HOLD: zz-test the spec leaves the retry count open", "task-judge"); err != nil {
		t.Fatal(err)
	}

	// pass 1: the judge HOLD holds the run; the planner wake's syncHeldAsks files the question
	f.pass(t)
	run = f.run(t, 1)
	if run.State != Held || !strings.HasPrefix(run.MergeHold, "judge HOLD: ") {
		t.Fatalf("state %s, hold %q, want a judge HOLD", run.State, run.MergeHold)
	}
	f.r.syncHeldAsks()
	a := heldAsk(t, f.s, run)
	if !strings.Contains(a.Question, "approved") {
		t.Fatalf("the question does not say how to approve: %q", a.Question)
	}
	if n := len(f.ghCalls("pr merge")); n != 0 {
		t.Fatalf("merged before an answer: %d", n)
	}

	// the planner answers for the owner
	f.r.Env.Actor = PlannerName
	if err := f.r.AskClose(a.ID, true, "approved, the retry count is the planner's call"); err != nil {
		t.Fatal(err)
	}
	f.r.Env.Actor = ""

	// the next passes read the approval and merge the judged head
	for i := 0; i < 3 && f.run(t, 1).State != Merged; i++ {
		f.pass(t)
	}
	run = f.run(t, 1)
	merges := f.ghCalls("pr merge")
	if run.State != Merged || len(merges) != 1 {
		t.Fatalf("state %s, hold %q, merges %v", run.State, run.MergeHold, merges)
	}
	if !strings.Contains(merges[0], "--match-head-commit "+run.JudgeHead) {
		t.Fatalf("merge %q is not pinned to the judged head %s", merges[0], run.JudgeHead)
	}
}

func TestAskRoundTripRetryNote(t *testing.T) {
	r, s, _, hc := cloneRunner(t)
	if err := r.Start("T-0001"); err != nil {
		t.Fatal(err)
	}
	run1, err := s.Run("T-0001")
	if err != nil || run1 == nil {
		t.Fatal(run1, err)
	}
	branch := run1.Branch
	// the session pushed work, then the run failed
	if err := os.WriteFile(filepath.Join(run1.Worktree, "marker.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, run1.Worktree, "add", "marker.txt")
	mustGit(t, run1.Worktree, "-c", "user.name=zz", "-c", "user.email=1+zz@users.noreply.github.com", "commit", "-qm", "work")
	mustGit(t, run1.Worktree, "push", "-q", "origin", "HEAD:"+branch)
	run1.Dispatched = time.Now().Add(-time.Hour).Format(time.RFC3339) // the retry's run is a new dispatch
	r.fail(run1, "stalled: idle")
	if got, _ := s.Run("T-0001"); got.State != Failed {
		t.Fatalf("state %s, want failed", got.State)
	}

	const note = "zz-test the proof needs the marker file"
	if out, err := r.Retry("T-0001", note); err != nil || !strings.Contains(out, "attempt 2") {
		t.Fatalf("retry: %q %v", out, err)
	}
	*hc = nil
	if err := r.Pass(true); err != nil {
		t.Fatal(err)
	}
	run2, err := s.Run("T-0001")
	if err != nil || run2 == nil || run2.Dispatched == run1.Dispatched {
		t.Fatalf("no new run: %+v %v", run2, err)
	}
	if run2.State != Working || run2.Branch != branch {
		t.Fatalf("state %s, branch %q, want working on %q", run2.State, run2.Branch, branch)
	}
	if got := mustGit(t, run2.Worktree, "branch", "--show-current"); got != branch {
		t.Fatalf("worktree on %q, want %q", got, branch)
	}
	if _, err := os.Stat(filepath.Join(run2.Worktree, "marker.txt")); err != nil {
		t.Fatalf("the retry lost the pushed work: %v", err)
	}
	kick := ""
	for _, c := range *hc {
		if strings.HasPrefix(c, "send "+run2.Agent+" ") {
			kick = c
		}
	}
	if b, err := os.ReadFile(filepath.Join(run2.Worktree, kickoffFile)); err == nil { // a long kickoff goes to a file
		kick += string(b)
	}
	if !strings.Contains(kick, note) || !strings.Contains(kick, branch) {
		t.Fatalf("the kickoff lacks the note or the branch:\n%s", kick)
	}
}

func TestAskRoundTripT3ApproveViaBoss(t *testing.T) {
	c := newLimitHold(t)
	if err := c.s.AgentLive(BossName, BossName, BossName, "", "", "claude-opus-5-5", "sid-1", "/tmp", "{}"); err != nil {
		t.Fatal(err)
	}
	if err := c.s.SetMeta("boss_sid", "sid-1"); err != nil {
		t.Fatal(err)
	}
	a, err := c.s.Ask(c.ask)
	if err != nil {
		t.Fatal(err)
	}
	approve := fmt.Sprintf("approve %d", c.ask)
	if !strings.Contains(a.Question, `"`+approve+`"`) {
		t.Fatalf("the T3 question does not ask for %q: %q", approve, a.Question)
	}

	// the owner types "a": the boss quotes it, and the approval is refused
	now := time.Now()
	c.r.Env.Actor = BossName
	bossPrompt(t, c.r, "sid-1", "a", now)
	if err := c.r.AcceptOwnerWords("a", now); err != nil {
		t.Fatal(err)
	}
	if err := c.r.AskClose(c.ask, true, "approved, the owner chose a"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), approve) {
		t.Fatalf("owner words %q approved a T3 hold: %v", "a", err)
	}
	c.r.OwnerWords, c.r.OwnerWordsSHA = "", ""
	c.r.Env.Actor = ""
	if c.run, err = c.s.Run(c.run.Task); err != nil || c.run == nil { // the stored run: a refused answer writes nothing
		t.Fatal(c.run, err)
	}
	c.r.checkHeld(c.run)
	c.r.Merge(c.run)
	if c.run.State != Held || len(c.merges) != 0 {
		t.Fatalf("state %s, merges %d: the refused words moved the hold", c.run.State, len(c.merges))
	}
	if got, _ := c.s.Ask(c.ask); got.Status != "open" {
		t.Fatalf("question %+v, want still open", got)
	}

	// the owner types "approve N": the boss records it and the run merges
	c.r.Env.Actor = BossName
	bossPrompt(t, c.r, "sid-1", approve, now.Add(time.Second))
	if err := c.r.AcceptOwnerWords(approve, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := c.r.AskClose(c.ask, true, "approved"); err != nil {
		t.Fatal(err)
	}
	c.r.OwnerWords, c.r.OwnerWordsSHA = "", ""
	c.r.Env.Actor = ""
	if got, _ := c.s.Ask(c.ask); got.Status != "answered" || got.AnsweredBy != "owner" || !strings.Contains(got.Answer, approve) {
		t.Fatalf("answer %+v, want the owner's words via the boss", got)
	}
	c.r.checkHeld(c.run)
	if c.run.State != Merging || c.run.HeldApproval == nil {
		t.Fatalf("state %s, approval %+v", c.run.State, c.run.HeldApproval)
	}
	c.r.Merge(c.run)
	if c.run.State != Merged || len(c.merges) != 1 {
		t.Fatalf("state %s, hold %q, merges %d", c.run.State, c.run.MergeHold, len(c.merges))
	}
}

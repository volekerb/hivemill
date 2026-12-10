package hm

import (
	"strings"
	"testing"
)

// headReviewCalls wraps the git and gh tools of a review runner and records every call that could push to, delete or
// close a branch or a PR.
func headReviewCalls(r *Runner) *[]string {
	var bad []string
	g, gh := r.Tools.Git, r.Tools.GH
	r.Tools.Git = func(repo string, args ...string) (int, string, string) {
		line := strings.Join(args, " ")
		if args[0] == "push" || (args[0] == "branch" && (strings.Contains(line, "-d") || strings.Contains(line, "-D"))) ||
			args[0] == "commit" || args[0] == "reset" {
			bad = append(bad, "git "+line)
		}
		return g(repo, args...)
	}
	r.Tools.GH = func(dir string, args ...string) (int, string, string) {
		line := strings.Join(args, " ")
		if strings.HasPrefix(line, "pr close") || strings.HasPrefix(line, "pr merge") || strings.Contains(line, "--delete-branch") ||
			strings.Contains(line, "DELETE") {
			bad = append(bad, "gh "+line)
		}
		return gh(dir, args...)
	}
	return &bad
}

// The failed run's history and attempt count stay: the review adds a round, not a reset.
func TestHeadReviewKeepsHistoryAndAttempts(t *testing.T) {
	r, s, _ := reviewRunner(t, "OPEN")
	old := mustRun(t, s)
	old.History, old.JudgeRounds, old.GateBlocksTotal = []string{"round 1: judge REJECT: x", "round 2: gate blocked"}, 2, 3
	if err := s.PutRun(old); err != nil {
		t.Fatal(err)
	}
	if err := r.saveRetry("T-0001", retryMark{N: 2, Note: "n"}); err != nil {
		t.Fatal(err)
	}
	before := s.Meta(retryKey("T-0001"))
	if _, err := r.TaskReview("T-0001", reviewHead); err != nil {
		t.Fatal(err)
	}
	run := mustRun(t, s)
	if len(run.History) != 3 || run.History[0] != "round 1: judge REJECT: x" || run.History[1] != "round 2: gate blocked" {
		t.Errorf("history %q", run.History)
	}
	if run.Round != 3 || run.JudgeRounds != 2 || run.GateBlocksTotal != 3 {
		t.Errorf("round %d, judge rounds %d, gate blocks %d", run.Round, run.JudgeRounds, run.GateBlocksTotal)
	}
	if s.Meta(retryKey("T-0001")) != before || r.retryMark("T-0001").N != 2 {
		t.Errorf("retry mark changed")
	}
}

// No coding session starts and nothing is pushed or committed to the branch.
func TestHeadReviewNoWorkerNoPush(t *testing.T) {
	r, s, terminals := reviewRunner(t, "OPEN")
	bad := headReviewCalls(r)
	if _, err := r.TaskReview("T-0001", reviewHead); err != nil {
		t.Fatal(err)
	}
	if run := mustRun(t, s); *terminals != 0 || len(run.Judges) != 0 {
		t.Errorf("terminal calls %d", *terminals)
	}
	if len(*bad) != 0 {
		t.Errorf("the review wrote to the branch: %v", *bad)
	}
}

// A verdict is stored for the head it judged: it does not read as a verdict of a later head.
func TestHeadReviewVerdictBoundToHead(t *testing.T) {
	r, s, _ := reviewRunner(t, "OPEN")
	if _, err := r.TaskReview("T-0001", reviewHead); err != nil {
		t.Fatal(err)
	}
	run := mustRun(t, s)
	if run.Head != reviewHead || run.LastGate == nil || run.LastGate.Head != reviewHead {
		t.Fatalf("the gate ran on %+v", run.LastGate)
	}
	run.JudgeHead, run.Judges = run.Head, []string{"j"}
	if err := r.RecordVerdict(run, &Verdict{Verdict: "MERGE"}, "sid", "j"); err != nil {
		t.Fatal(err)
	}
	if v, _, err := s.LaneVerdict("T-0001", reviewHead); err != nil || v != "pass" {
		t.Errorf("verdict on the judged head: %q %v", v, err)
	}
	if v, _, _ := s.LaneVerdict("T-0001", strings.Repeat("b", 40)); v == "pass" {
		t.Error("a push after the verdict must void it")
	}
	d := Decide(MergeInput{PRState: "OPEN", Head: strings.Repeat("b", 40), LaneVerdict: "", Tier: "T1", CI: "green"})
	if d.Action != "rejudge" {
		t.Errorf("a moved head is judged again: %+v", d)
	}
}

// The branch and the PR stay, on a pass, on a fail and on a refusal.
func TestHeadReviewNeverDeletesBranch(t *testing.T) {
	r, s, _ := reviewRunner(t, "OPEN")
	bad := headReviewCalls(r)
	if _, err := r.TaskReview("T-0001", reviewHead); err != nil {
		t.Fatal(err)
	}
	run := mustRun(t, s)
	run.JudgeHead, run.Judges = run.Head, []string{"j"}
	if err := r.RecordVerdict(run, &Verdict{Verdict: "REJECT", Reasons: []string{"no"}}, "sid", "j"); err != nil {
		t.Fatal(err)
	}
	r.judged(run)
	r2, _, _ := reviewRunner(t, "OPEN")
	bad2 := headReviewCalls(r2)
	r2.reviewGate = func(x *Run) *GateRecord { return &GateRecord{Head: x.Head, Problems: []string{"ci: red"}} }
	if _, err := r2.TaskReview("T-0001", reviewHead); err == nil {
		t.Error("gate problems: want a refusal")
	}
	if len(*bad2) != 0 {
		t.Errorf("a refused review touched the branch: %v", *bad2)
	}
	if len(*bad) != 0 {
		t.Errorf("branch or PR touched: %v", *bad)
	}
}

// A T3 hard limit (rules a-d) and a tier hold keep their authority: the review brings no approval with it.
func TestHeadReviewKeepsHoldsAndT3Authority(t *testing.T) {
	r, s, _ := reviewRunner(t, "OPEN")
	old := mustRun(t, s)
	old.State, old.MergeHold, old.TierApproved, old.OwnerMerge = Held, "tier T3 is above "+MaxMechTier+"; the owner merges", "x", "owner words"
	old.HeldApproval = &HeldApproval{}
	if err := s.PutRun(old); err != nil {
		t.Fatal(err)
	}
	r.reviewGate = func(run *Run) *GateRecord {
		return &GateRecord{Head: run.Head, Tier: "T3", Checks: map[string]string{}}
	}
	if _, err := r.TaskReview("T-0001", reviewHead); err != nil {
		t.Fatal(err)
	}
	run := mustRun(t, s)
	if run.Tier != "T3" || run.TierApproved != "" || run.OwnerMerge != "" || run.HeldApproval != nil || run.Unattended {
		t.Errorf("a review carried an approval: %+v", run)
	}
	d := Decide(MergeInput{PRState: "OPEN", Mergeable: "MERGEABLE", Head: reviewHead, LaneVerdict: "pass", CI: "green", Tier: "T3",
		IdentityOK: true, PublicTextOK: true, MergeClean: true})
	if d.Action == "merge" {
		t.Errorf("a T3 head merges without the owner: %+v", d)
	}
	// a held run of a T3 hard limit or a tier hold is never rejudged by a moved head: only its owner settles it
	for _, hold := range []string{limitHoldPrefix + "a) FILE: why", "tier T3 is above " + MaxMechTier + "; the owner merges"} {
		h := &Run{Task: "T-0001", State: Held, JudgeHead: strings.Repeat("c", 40), Head: strings.Repeat("c", 40), MergeHold: hold}
		if r.rejudgeMovedHold(h, reviewHead) || h.State != Held || h.MergeHold != hold {
			t.Errorf("hold %q was released: %+v", hold, h)
		}
	}
}

// The runner's one-merge-at-a-time order is unchanged: a reviewed run waits behind the run that holds its repo's slot,
// and the review itself takes no slot and merges nothing.
func TestHeadReviewSingleMergeOrder(t *testing.T) {
	r, s, _ := reviewRunner(t, "OPEN")
	bad := headReviewCalls(r)
	_ = s.PutRun(&Run{Task: "T-0009", Repo: "zz-test/www", State: Merging})
	if err := s.SetMeta("refresh_slot:zz-test/www", "T-0009 "+nowISO()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.TaskReview("T-0001", reviewHead); err != nil {
		t.Fatal(err)
	}
	if got := s.Meta("refresh_slot:zz-test/www"); !strings.HasPrefix(got, "T-0009 ") {
		t.Errorf("the review took the slot: %q", got)
	}
	run := mustRun(t, s)
	if st, _, _ := s.TaskState("T-0001"); st != "in_review" {
		t.Errorf("task status %q", st)
	}
	if run.State != Gated {
		t.Errorf("state %s: the review only gates, the pass judges and the merge step merges", run.State)
	}
	if h := r.refreshHolder(run); h != "T-0009" {
		t.Errorf("slot holder %q", h)
	}
	if len(*bad) != 0 {
		t.Errorf("a merge or push at review: %v", *bad)
	}
}

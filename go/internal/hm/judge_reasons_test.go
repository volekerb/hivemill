package hm

import (
	"strings"
	"testing"
	"time"
)

// longReason is a judge reason of n characters that ends in its own last word.
func longReason(i, n int) string {
	last := " lastword" + string(rune('A'+i))
	return strings.Repeat(string(rune('a'+i)), n-len(last)) + last
}

// A judge HOLD with three reasons of 900 characters each keeps all of them in the run, files one question that names
// the status command, and an approval still matches the hold.
func TestJudgeHoldKeepsFullReasons(t *testing.T) {
	t.Parallel()
	f := newT3On(t, t3Base, t3Clean)
	run := f.run
	run.State, run.JudgeHead = Merging, run.Head
	run.Dispatched = time.Now().Add(-time.Hour).Format(time.RFC3339)
	reasons := []string{longReason(0, 900), longReason(1, 900), longReason(2, 900)}
	run.Verdicts = append(run.Verdicts, Verdict{Verdict: VerdictHold, Reasons: reasons, Head: run.Head})
	f.r.judged(run)
	if run.State != Held {
		t.Fatalf("state %s, want held", run.State)
	}
	if len(run.HoldReasons) != 3 {
		t.Fatalf("kept %d reasons, want 3", len(run.HoldReasons))
	}
	for i, why := range run.HoldReasons {
		if why != reasons[i] {
			t.Fatalf("reason %d cut to %d characters", i+1, len(why))
		}
	}
	// the hold keeps its short text, as before
	if want := "judge HOLD: " + truncate(strings.Join(reasons, "; "), 500); run.MergeHold != want {
		t.Fatalf("hold text changed: %d characters", len(run.MergeHold))
	}
	if h := run.History[len(run.History)-1]; !strings.HasSuffix(h, "(full reasons: hivemill run status "+run.Task+")") {
		t.Fatalf("history line does not name the status command: %q", h[len(h)-80:])
	}
	putRuns(t, f.s, run)
	if err := f.s.Verdict(run.Task, run.PRURL, run.Head, "fail", "HOLD", "judge"); err != nil {
		t.Fatal(err)
	}
	f.r.syncHeldAsks()
	f.r.syncHeldAsks() // a second pass asks nothing more
	a := openAsk(t, f.s)
	if !strings.HasSuffix(a.Question, "full reasons: hivemill run status "+run.Task) {
		t.Fatalf("question does not end with the status command: %q", a.Question[len(a.Question)-120:])
	}
	if strings.Contains(a.Question, "lastwordB") {
		t.Fatal("the question carries the whole reasons")
	}
	got, err := f.r.Store.Run(run.Task)
	if err != nil || got == nil || len(got.HoldReasons) != 3 || got.HoldReasons[2] != reasons[2] {
		t.Fatalf("the stored run lost its reasons: %v", err)
	}
	if why := digestWhy(got); !strings.HasSuffix(why, "(full reasons: hivemill run status "+run.Task+")") {
		t.Fatalf("digest line does not name the status command: %q", why)
	}
	f.r.Env.Actor = "" // the owner answers
	if err := f.r.AskClose(a.ID, true, "approved"); err != nil {
		t.Fatal(err)
	}
	f.r.approveHeld(got, got.Head)
	if got.State != Merging {
		t.Fatalf("the approval does not match the hold: %s %q", got.State, got.MergeHold)
	}
}

// Reasons count only for the hold text they wrote: a run held on another judge HOLD, or on another kind of hold, shows none.
func TestJudgeHoldReasonsMatchTheHold(t *testing.T) {
	t.Parallel()
	r2 := []string{"round two reason"}
	run := &Run{MergeHold: "judge HOLD: round one reason", HoldReasons: r2,
		Verdicts: []Verdict{{Verdict: VerdictHold, Reasons: []string{"round one reason"}}, {Verdict: VerdictHold, Reasons: r2}}}
	if got := JudgeHoldReasons(run); len(got) != 1 || got[0] != "round one reason" {
		t.Fatalf("reasons of another hold: %q", got)
	}
	run.MergeHold += "; held again: question #3 no longer approves the hold"
	if got := JudgeHoldReasons(run); len(got) != 1 || got[0] != "round one reason" {
		t.Fatalf("an overrule note hides the reasons: %q", got)
	}
	run.Verdicts = nil
	if got := JudgeHoldReasons(run); got != nil {
		t.Fatalf("reasons of another hold: %q", got)
	}
	run.MergeHold, run.HoldReasons = "T3 hard limits: guard path", []string{"T3 hard limits: guard path"}
	if got := JudgeHoldReasons(run); got != nil {
		t.Fatalf("reasons on a T3 hold: %q", got)
	}
}

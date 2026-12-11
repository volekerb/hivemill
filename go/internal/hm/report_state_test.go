package hm

import (
	"strings"
	"testing"
)

// TestReportAndRunStatusAgreeOnHeldRuns: report takes each row's state from the run `run status` prints, so a hold
// the owner approved, or a failure whose PR later merged, does not read held: owner or FAIL once the run moved on.
func TestReportAndRunStatusAgreeOnHeldRuns(t *testing.T) {
	r, s := testRunner(t, "")
	cases := []struct {
		task, state, event, want string
	}{
		{"T-0101", Merging, "run.held", "open"},
		{"T-0102", Merged, "run.held", "merged"},
		{"T-0103", Merging, "task.failed", "open"},
		{"T-0104", Merged, "task.failed", "merged"},
		{"T-0105", Held, "run.held", "held: owner"},
		{"T-0106", Failed, "task.failed", "FAIL: x"},
		{"T-0107", Held, "task.failed", "held: owner"},
		{"T-0108", Failed, "run.held", "FAIL: repaired"}, // failed without a task.failed event
		{"T-0109", Cancelled, "run.held", "cancelled"},   // reaped without a task.cancelled event
		{"T-0110", Working, "task.cancelled", "open"},    // a cancelled run retried
		{"T-0111", Merging, "pr.reverted", "open"},       // a reverted task dispatched again
		{"T-0112", Failed, "pr.merged", "merged"},        // a merged outcome stays the log's
		{"T-0113", Failed, "task.failed", "FAIL: repaired"},
		{"T-0114", Cancelled, "release.failed", "FAIL: release"}, // a release outcome stays the log's
		{"T-0115", Merged, "release.started", "open"},
		{"T-0116", Evaluated, "run.held", "eval: pass"},
		{"T-0117", Working, "eval.done", "open"},                              // an eval task dispatched again
		{"T-0118", Merged, "release.failed,task.dispatched", "merged"},        // a release, then a normal run
		{"T-0119", Merged, "pr.merged,task.failed", "merged"},                 // merged again: the run's time counts
		{"T-0120", Reverted, "pr.merged", "reverted"},                         // the pr.reverted line is missing
		{"T-0121", Failed, "pr.merged,task.dispatched", "FAIL: failed"},       // a later attempt failed
		{"T-0122", Failed, "task.failed,task.dispatched", "FAIL: failed"},     // not the older attempt's reason
		{"T-0123", Failed, "task.failed,eval.done", "eval: failed: no judge"}, // a failed eval stays an eval row
		{"T-0124", Failed, "eval.done,task.dispatched", "FAIL: gate blocked"}, // an eval, then a normal run that failed
	}
	for _, c := range cases {
		run := &Run{Task: c.task, Goal: "G-001", Project: "www", State: c.state}
		if c.state == Merged {
			run.Merged = "2026-12-10T12:00:00Z"
		}
		switch c.task {
		case "T-0108", "T-0113": // T-0113: the log's reason is an older failure's
			run.FailReason = "repaired"
		case "T-0116":
			run.Outcome = "eval: pass"
		case "T-0119":
			run.Merged = "2099-01-01T00:00:00Z"
		case "T-0123":
			run.Eval, run.Outcome = true, "eval: failed: no judge"
		case "T-0124":
			run.Outcome, run.FailReason = "failed", "gate blocked"
		}
		if err := s.PutRun(run); err != nil {
			t.Fatal(err)
		}
		if err := r.Log.Emit("task.dispatched", run, Event{Data: map[string]any{"eval": c.task == "T-0123" || c.task == "T-0124"}}); err != nil {
			t.Fatal(err)
		}
		for _, ev := range strings.Split(c.event, ",") {
			if err := r.Log.Emit(ev, run, Event{Data: map[string]any{"reason": "x", "why": "release", "outcome": "judge PASS"}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	rows, err := r.ReportRows()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Row{}
	for _, x := range rows {
		got[x.Task] = x
	}
	for _, c := range cases {
		x, ok := got[c.task]
		if !ok {
			t.Fatalf("%s: no report row", c.task)
		}
		if x.Outcome != c.want {
			t.Errorf("%s (run %s, log %s): report says %q, want %q", c.task, c.state, c.event, x.Outcome, c.want)
		}
		if (c.state == Merging || c.state == Merged) && (x.Outcome == "held: owner" || strings.HasPrefix(x.Outcome, "FAIL")) {
			t.Errorf("%s: a %s run reads %q in report", c.task, c.state, x.Outcome)
		}
	}
	if x := got["T-0102"]; x.HoursToMerge == nil {
		t.Errorf("a merged run with no pr.merged event has no hours to merge: %+v", x)
	}
	if h := got["T-0119"].HoursToMerge; h == nil || *h < 1000 {
		t.Errorf("hours to merge do not come from the run's merge time: %v", h)
	}
	if got["T-0124"].Eval || !got["T-0123"].Eval {
		t.Errorf("the eval flag is not the latest dispatch's: T-0123 %v, T-0124 %v", got["T-0123"].Eval, got["T-0124"].Eval)
	}
	if n := Summarise(rows).Merged; n != 5 {
		t.Errorf("merged count %d, want 5", n)
	}
}

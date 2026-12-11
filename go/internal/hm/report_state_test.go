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
		}
		if err := s.PutRun(run); err != nil {
			t.Fatal(err)
		}
		if err := r.Log.Emit("task.dispatched", run, Event{}); err != nil {
			t.Fatal(err)
		}
		if err := r.Log.Emit(c.event, run, Event{Data: map[string]any{"reason": "x", "why": "release"}}); err != nil {
			t.Fatal(err)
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
	if n := Summarise(rows).Merged; n != 3 {
		t.Errorf("merged count %d, want 3", n)
	}
}

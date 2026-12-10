package hm

import (
	"testing"
	"time"
)

// The flow report's first-try rate is FirstTryRate itself: the same days and project give Home's and Quality's number.
func TestFlowReportFirstTryMatches(t *testing.T) {
	day := time.Now().UTC().Format("2006-01-02")
	var evs []Event
	for _, id := range []string{"T-1", "T-2", "T-3"} {
		evs = append(evs, qualityTask(day, id, "alpha", true)...)
	}
	evs = append(evs, qualityTask(day, "T-4", "alpha", true, "judge.verdict")...) // a REJECT: not first try
	evs = append(evs, qualityTask(day, "T-5", "beta", true, "judge.verdict")...)
	o := BuildObs(evs, ObsFilter{}, "", nil, time.Now())
	for _, p := range []string{"", "alpha", "beta"} {
		rep := o.FlowReport(7, p)
		if want := o.FirstTryRate(7, p); rep.FirstTry != want || rep.Rate != want.Text() {
			t.Errorf("project %q: %+v %s, want %+v %s", p, rep.FirstTry, rep.Rate, want, want.Text())
		}
	}
	if rep := o.FlowReport(7, "alpha"); rep.Rate != "75%" || rep.Definition != FirstTryDefinition {
		t.Errorf("alpha: %+v", rep)
	}
}

// A hold runs from run.held to the run's next approval, merge, cancel or failure; reasons group by the text before the
// first colon; a second run.held before any release continues the first hold.
func TestFlowReportHoldHours(t *testing.T) {
	now := time.Now().UTC()
	at := func(h float64) string { return now.Add(time.Duration(-h * float64(time.Hour))).Format(time.RFC3339) }
	held := func(ts, task, why string) Event {
		return ev(ts, "run.held", task, "G-1", "alpha", "", "", map[string]any{"why": why})
	}
	evs := []Event{
		held(at(10), "T-1", "T3 hard limits: rule a"),
		ev(at(8), "run.approved", "T-1", "G-1", "alpha", "", "", nil), // 2h
		held(at(7), "T-2", "T3 hard limits: rule c"),
		held(at(6), "T-2", "T3 hard limits: rule c again"),         // still the same hold
		ev(at(1), "pr.merged", "T-2", "G-1", "alpha", "", "", nil), // 6h
		held(at(9), "T-3", "T3 hard limits: rule b"),
		ev(at(5), "task.cancelled", "T-3", "G-1", "alpha", "", "", nil), // 4h
		held(at(5), "T-4", "gate infrastructure failure: go test timed out"),
		ev(at(2), "task.failed", "T-4", "G-1", "alpha", "", "", nil),  // 3h
		ev(at(1), "run.approved", "T-5", "G-1", "alpha", "", "", nil), // no hold: ignored
		held(at(3), "T-6", "refresh limit reached"),
		ev(at(2), "run.approved", "T-6", "G-1", "alpha", "", "", nil), // 1h
		ev(at(4), "run.held", "T-8", "G-1", "beta", "", "", map[string]any{"why": "T3 hard limits: other project"}),
		held(at(24*10), "T-7", "T3 hard limits: old"), // started before the window
		ev(at(24*9), "run.approved", "T-7", "G-1", "alpha", "", "", nil),
	}
	o := BuildObs(evs, ObsFilter{}, "", nil, now)
	rep := o.FlowReport(7, "alpha")
	got := map[string]HoldReason{}
	for _, h := range rep.Holds {
		got[h.Reason] = h
	}
	if len(rep.Holds) != 3 || rep.Holds[0].Reason != "T3 hard limits" {
		t.Fatalf("holds %+v", rep.Holds)
	}
	if h := got["T3 hard limits"]; h.Count != 3 || h.Open != 0 || h.Hours != 12 || h.MedianHours != 4 {
		t.Errorf("T3 %+v, want 3 holds, 12h, median 4h", h)
	}
	if h := got["gate infrastructure failure"]; h.Count != 1 || h.Hours != 3 || h.MedianHours != 3 {
		t.Errorf("gate %+v", h)
	}
	if h := got["refresh limit reached"]; h.Count != 1 || h.Hours != 1 {
		t.Errorf("refresh %+v", h)
	}
	if beta := o.FlowReport(7, "beta"); len(beta.Holds) != 1 || beta.Holds[0].Open != 1 {
		t.Errorf("beta holds %+v", beta.Holds)
	}
}

// A hold nobody has released yet counts up to now and is marked open.
func TestFlowReportOpenHold(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	evs := []Event{
		ev(now.Add(-30*time.Hour).Format(time.RFC3339), "run.held", "T-1", "G-1", "alpha", "", "", map[string]any{"why": "refresh limit reached: 3 refreshes"}),
		ev(now.Add(-20*time.Hour).Format(time.RFC3339), "ci.red", "T-1", "G-1", "alpha", "", "", nil), // not a release
	}
	rep := BuildObs(evs, ObsFilter{}, "", nil, now).FlowReport(7, "")
	if len(rep.Holds) != 1 {
		t.Fatalf("holds %+v", rep.Holds)
	}
	if h := rep.Holds[0]; h.Reason != "refresh limit reached" || h.Count != 1 || h.Open != 1 || h.Hours != 30 || h.MedianHours != 30 {
		t.Errorf("open hold %+v, want 30h open", h)
	}
}

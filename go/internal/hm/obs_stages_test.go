package hm

import (
	"net/url"
	"testing"
	"time"
)

// stagesTask builds one task from events the way the console does, for Flow (flowOf) and Investigate (buildTrace).
func stagesTask(t *testing.T, evs []Event, now time.Time) *ObsTask {
	t.Helper()
	for i := range evs {
		evs[i].Machine = "box-a"
	}
	o := BuildObs(evs, ObsFilter{}, "box-a", nil, now)
	task := o.Tasks[TaskKey("box-a", "T-8")]
	if task == nil {
		t.Fatalf("no task: %v", o.Tasks)
	}
	return task
}

func investigationLanes(task *ObsTask, now time.Time) map[string]int64 {
	p := &obsPage{Task: task, Sel: url.Values{}, Theme: "light", Days: 30}
	v := buildInvestigation(p, &TraceV1{Trace: buildTrace(task)}, now)
	out := map[string]int64{}
	for _, l := range v.Lanes {
		out[l.Class] = l.Sec
	}
	return out
}

// One stage machine: after the owner approves a held run, Flow and Investigate both count merge, not held, and a
// judge prompt starts the judge stage on both pages before the judge session starts.
func TestFlowAndInvestigateShareStages(t *testing.T) {
	day := "2026-11-20"
	ts := func(h string) string { return day + "T" + h + ":00Z" }
	evs := []Event{
		ev(ts("01:00"), "task.dispatched", "T-8", "G-1", "www", "", "", nil),
		ev(ts("01:30"), "gate.passed", "T-8", "G-1", "www", "s-t", "task", nil),
		ev(ts("01:40"), "prompt.sent", "T-8", "G-1", "www", "s-j", "judge", map[string]any{"kind": "judge"}),
		ev(ts("01:45"), "session.started", "T-8", "G-1", "www", "s-j", "judge", nil),
		ev(ts("02:00"), "judge.verdict", "T-8", "G-1", "www", "s-j", "judge",
			map[string]any{"verdict": "MERGE", "reasons": []any{"no reason to reject"}}),
		ev(ts("02:10"), "run.held", "T-8", "G-1", "www", "", "", map[string]any{"why": "risky"}),
		ev(ts("03:10"), "run.approved", "T-8", "G-1", "www", "", "", nil),
		ev(ts("04:10"), "pr.merged", "T-8", "G-1", "www", "", "", nil),
	}
	now, _ := time.Parse(time.RFC3339, ts("05:00"))
	task := stagesTask(t, evs, now)
	f := flowOf(task, now)
	inv := investigationLanes(task, now)
	want := map[string]int64{"build": 1800, "ci": 600, "judge": 1200, "merge": 600 + 3600, "held": 3600}
	for st, sec := range want {
		if got := f.Seconds[flowStage(st)]; got != sec {
			t.Errorf("flow %s: %d s, want %d (%+v)", st, got, sec, f.Seconds)
		}
		if inv[st] != sec {
			t.Errorf("investigate %s: %d s, want %d (%+v)", st, inv[st], sec, inv)
		}
	}
	if f.Stage != "" || f.Total != 3*3600+600 {
		t.Errorf("merged after 3h10m: %+v", f)
	}
	rv := runView(&TraceV1{Trace: buildTrace(task)}, now)
	for _, ph := range rv.Phases {
		if sec, ok := want[stageOfPhase(ph.Name)]; ok && ph.Sec != sec {
			t.Errorf("run view %s: %d s, want %d", ph.Name, ph.Sec, sec)
		}
	}
}

func stageOfPhase(name string) string {
	for k, v := range phaseNames {
		if v == name {
			return k
		}
	}
	return ""
}

// A run still held counts held up to now, and its age is from the hold on both pages.
func TestFlowHeldOpenAndCIAge(t *testing.T) {
	day := "2026-11-20"
	ts := func(h string) string { return day + "T" + h + ":00Z" }
	evs := []Event{
		ev(ts("01:00"), "task.dispatched", "T-8", "G-1", "www", "", "", nil),
		ev(ts("01:30"), "gate.passed", "T-8", "G-1", "www", "s-t", "task", nil),
		ev(ts("02:00"), "ci.red", "T-8", "G-1", "www", "", "", map[string]any{"failed": []any{"go"}}),
		ev(ts("02:30"), "ci.red", "T-8", "G-1", "www", "", "", map[string]any{"failed": []any{"go"}}),
	}
	now, _ := time.Parse(time.RFC3339, ts("03:00"))
	f := flowOf(stagesTask(t, evs, now), now)
	// The CI age runs from entering CI (as on the run view), not from the latest red run.
	if f.Stage != "ci" || f.AgeSec != 5400 || f.Seconds["ci"] != 5400 || f.Seconds["dispatched"] != 1800 {
		t.Errorf("ci repair loop: %+v", f)
	}
	evs = append(evs[:2:2], ev(ts("02:00"), "run.held", "T-8", "G-1", "www", "", "", nil))
	task := stagesTask(t, evs, now)
	f = flowOf(task, now)
	if f.Stage != "held" || f.AgeSec != 3600 || f.Seconds["held"] != 3600 || investigationLanes(task, now)["held"] != 3600 {
		t.Errorf("held now: %+v", f)
	}
}

// The verdict decides a reject, not the words of its reasons.
func TestJudgeRejectedReadsVerdictOnly(t *testing.T) {
	cases := map[string]bool{"judge REJECT: tests missing": true, "judge REJECT": true,
		"judge MERGE: nothing to reject": false, "judge MERGE": false}
	for summary, want := range cases {
		if got := judgeRejected(TraceStep{Kind: "judge.verdict", Summary: summary}); got != want {
			t.Errorf("%q: %v, want %v", summary, got, want)
		}
	}
}

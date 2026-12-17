package hm

import (
	"encoding/json"
	"testing"
	"time"
)

func TestObsFinishedAndDecisionOnlyRowsAreNotLive(t *testing.T) {
	r, db := testRunner(t, "")
	emptyObsTranscripts(t, r)
	r.Log.Machine = "box-a"
	now := time.Now().UTC().Truncate(time.Second)
	old := now.Add(-72 * time.Hour).Format(time.RFC3339)
	writeEvents(t, r.Log.Path,
		ev(old, "task.dispatched", "T-1", "", "www", "", "", nil),
		ev(old, "gate.passed", "T-1", "", "www", "", "", nil),
		ev(old, "boss.decision", "T-2", "", "www", "", "", nil),
		ev(old, "boss.decision", "T-2", "", "www", "", "", nil))
	if err := db.PutRun(&Run{Task: "T-1", State: Merged, Merged: old}); err != nil {
		t.Fatal(err)
	}
	var resp struct{ Page NowPage }
	if err := json.Unmarshal([]byte(pageBody(t, r, "/api/obs/now")), &resp); err != nil {
		t.Fatal(err)
	}
	p := resp.Page
	if p.Running == nil || p.Held == nil || len(p.Running)+len(p.Held) != 0 {
		t.Fatalf("want two empty lists, got %+v and %+v", p.Running, p.Held)
	}
	for _, row := range p.Portfolio {
		if row.Active != 0 {
			t.Fatalf("stale portfolio: %+v", row)
		}
	}
	if sum, _ := getSummary(t, r); sum.Counts != (SummaryCounts{}) || sum.NeedKinds["stuck"] != 0 {
		t.Fatalf("stale summary: %+v, %v", sum.Counts, sum.NeedKinds)
	}
	o, err := r.LoadObs(ObsFilter{}, true, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(o.BuildFlow(7, "").Stuck) != 0 || o.Tasks["box-a/T-1"].Row.Outcome != "merged" || len(o.Tasks["box-a/T-1"].Events) != 2 {
		t.Fatal("expected the original trace and a finished task")
	}
}

func TestObsRunSnapshotRetriesHoldsAndCurrentCI(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	r, db := summaryRunnerAt(t, now)
	at := now.Add(-5 * time.Minute).Format(time.RFC3339)
	for _, x := range []Run{
		{Task: "T-3", State: Merging, Head: "abc", Flow: &FlowState{Head: "abc", State: FlowCIQueued, Since: at}},
		{Task: "T-4", State: Merging, Flow: &FlowState{State: FlowMergeReady, Since: at}},
		{Task: "T-5", State: Working, Dispatched: at},
		{Task: "T-6", State: Held, HeldAt: at, MergeHold: "needs approval", Project: "other", Machine: "box-b"},
		{Task: "T-7", State: Working, Eval: true},
	} {
		if err := db.PutRun(&x); err != nil {
			t.Fatal(err)
		}
	}
	b := boardOfAt(t, r, "/api/obs/v1/board", now)
	// T-1 and T-2 are event-only fixtures, T-5 is no longer failed.
	if b.col("working").Count != 2 || b.col("ci").Count != 2 || b.col("merge").Count != 1 || b.col("held").Count != 1 || b.Done.Failed != 0 {
		t.Fatalf("board: %+v", b.Columns)
	}
	if c := b.col("held").Groups[0].Cards[0]; c.Task != "T-6" || c.Note != "needs approval" || c.AgeSec != 300 {
		t.Fatalf("missing held record: %+v", c)
	}
	sum, _ := getSummary(t, r)
	if sum.Counts != (SummaryCounts{Working: 2, CI: 2, Merge: 1, Held: 1}) || sum.NeedKinds["failed"] != 0 {
		t.Fatalf("summary: %+v, %v", sum.Counts, sum.NeedKinds)
	}
	o, err := r.LoadObs(ObsFilter{}, true, now)
	if err != nil {
		t.Fatal(err)
	}
	if ci := flowOf(o.Tasks["box-a/T-3"], now); ci.Stage != "ci" || ci.AgeSec != 300 || ci.Seconds["merge"] != 375*60 || ci.Total != 400*60 {
		t.Fatalf("CI clock: %+v", ci)
	}
	if p := o.BuildNow(1, "other", "box-a", nil, false, nil); len(p.Running) != 0 || len(p.Held) != 1 {
		t.Fatal("incorrect project filter")
	}
}

func TestObsLocalRunDoesNotOverridePulledTaskOrBypassFilter(t *testing.T) {
	r, db := testRunner(t, "")
	r.Log.Machine = "box-a"
	if err := db.PutRun(&Run{Task: "T-1", State: Held, Machine: "box-b", MergeHold: "local"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	e := ev(now.Format(time.RFC3339), "task.dispatched", "T-1", "", "www", "", "", nil)
	e.Machine = "box-b"
	full := BuildObs([]Event{e}, ObsFilter{}, "box-a", nil, now)
	filtered := BuildObs([]Event{e}, ObsFilter{Machine: "box-a"}, "box-a", nil, now)
	if err := r.reconcileObs(filtered, full); err != nil {
		t.Fatal(err)
	}
	if len(filtered.Tasks) != 0 || len(full.Tasks) != 2 || full.Tasks["box-b/T-1"].Row.Outcome != "open" {
		t.Fatal("local run leaked into another scope")
	}
}

func TestObsProofFromAnotherWriterIsResourceUsageOnly(t *testing.T) {
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	at := now.Add(-time.Hour).Format(time.RFC3339)
	end := ev(at, "pr.merged", "T-1", "", "www", "", "", nil)
	proof := ev(at, "gate.proof_run", "T-1", "", "www", "", "", map[string]any{"machine": "local", "seconds": 90.0})
	end.Machine, proof.Machine = "box-a", "box-b"
	o := BuildObs([]Event{proof, end}, ObsFilter{}, "box-a", nil, now)
	p := o.BuildNow(1, "", "box-a", nil, false, nil)
	if len(p.Running) != 0 || len(o.Tasks) != 1 || o.Tasks["box-a/T-1"].Row.Outcome != "merged" {
		t.Fatal("proof-only writer counted as a running task")
	}
	for _, m := range p.Machines {
		if m.Machine == "box-b" && m.Proofs == 1 && m.ProofMin == 1.5 {
			return
		}
	}
	t.Fatalf("missing proof time: %+v", p.Machines)
}

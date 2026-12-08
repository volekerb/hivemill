package hm

import "testing"

func TestHandoffDoesNotApproveChangedExternalCriteria(t *testing.T) {
	f := newT3(t, t3Clean)
	holdDraft(t, f, true)
	parkedRun(t, f)
	f.r.Env.Actor = PlannerName
	if err := f.r.Handoff("T-0001"); err != nil {
		t.Fatal(err)
	}
	run, err := f.s.Run("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec(`UPDATE tasks SET acceptance=? WHERE id='T-0001'`, "1. manual: [external] the reviewer ran QA on the final head\n2. manual: [external] independent compatibility check"); err != nil {
		t.Fatal(err)
	}
	task, err := f.s.Task("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	pending, err := f.r.externalPending(run, Criteria(task.Acceptance), run.Head)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) == 0 {
		t.Fatal("new external criterion inherited a review of the old task contract")
	}
}

func TestHandoffRefusesChangedContractBeforeRelease(t *testing.T) {
	f := newT3(t, t3Clean)
	readies := holdDraft(t, f, true)
	parkedRun(t, f)
	if _, err := f.s.db.Exec(`UPDATE tasks SET acceptance=? WHERE id='T-0001'`, "1. manual: [external] new review required"); err != nil {
		t.Fatal(err)
	}
	f.r.Env.Actor = PlannerName
	if err := f.r.Handoff("T-0001"); err == nil {
		t.Fatal("released a changed contract without a fresh gate")
	}
	if len(*readies) != 0 {
		t.Fatal("marked PR ready before verifying the task contract")
	}
	run, err := f.s.Run("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	if run.State != Held || run.Released != "" {
		t.Fatalf("changed contract released: %+v", run)
	}
}

func TestHandoffLegacyReleaseNeedsReview(t *testing.T) {
	f := newT3(t, t3Clean)
	holdDraft(t, f, true)
	f.run.Released = f.run.Head
	ok, err := f.r.released(f.run, f.run.Head)
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("legacy release without a contract fingerprint satisfied external review")
	}
}

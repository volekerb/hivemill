package hm

import "testing"

func TestHeldSyncKeepsQuestionsOnReadFailure(t *testing.T) {
	r, s, run := landRunner(t, "OPEN", landHead)
	run.State, run.MergeHold = Held, "gate blocked 2 times in round 1: missing proof"
	putRuns(t, s, run)
	r.gateHeldAsk(s, run, run.MergeHold)
	a := openAsk(t, s)
	if _, err := s.db.Exec(`UPDATE hm_runs SET data='{' WHERE task=?`, run.Task); err != nil {
		t.Fatal(err)
	}
	r.syncHeldAsks()
	got, err := s.Ask(a.ID)
	if err != nil || got.Status != "open" {
		t.Fatalf("read failure withdrew question: %+v %v", got, err)
	}
}

func TestHeldSyncKeepsGateHoldQuestion(t *testing.T) {
	r, s, run := landRunner(t, "OPEN", landHead)
	run.GateBlocks = 2
	r.gateCapped(run, []string{"affected: tests failed"}, 3)
	a := openAsk(t, s)
	for range 2 {
		r.syncHeldAsks()
	}
	got, err := s.Ask(a.ID)
	if err != nil || got.Status != "open" || got.Question != a.Question {
		t.Fatalf("gate hold question changed: %+v %v", got, err)
	}
}

func TestGateHoldDoesNotCloseBeforeDurableSave(t *testing.T) {
	r, s, run := landRunner(t, "OPEN", landHead)
	run.Agent = "claude-task-t-0001"
	putRuns(t, s, run)
	if _, err := s.db.Exec(`CREATE TRIGGER refuse_hold BEFORE UPDATE ON hm_runs BEGIN SELECT RAISE(FAIL, 'test write failure'); END`); err != nil {
		t.Fatal(err)
	}
	calls := 0
	r.Tools.HC = func(...string) (int, string, string) { calls++; return 0, "", "" }
	r.gateHold(run, "gate blocked 2 times in round 1: missing proof")
	if calls != 0 {
		t.Fatalf("closed session after failed save: %d calls", calls)
	}
	asks, err := s.Asks("open")
	if err != nil || len(asks) != 0 {
		t.Fatalf("published undurable hold: %+v %v", asks, err)
	}
	saved, err := s.Run(run.Task)
	if err != nil || saved.State != Working {
		t.Fatalf("unexpected saved state: %+v %v", saved, err)
	}
}

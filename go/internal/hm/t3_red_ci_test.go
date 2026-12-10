package hm

import (
	"strings"
	"testing"
)

// T-2467: a red CI on a T3 run goes back to the task session, whatever the other limits' approval says.
func TestT3RedCIResumesWorkerKeepsApproval(t *testing.T) {
	t.Parallel()
	guard := map[string]string{"go/internal/hm/merguard.go": "package hm\n"}
	for name, change := range map[string]map[string]string{"no other limit": t3Clean, "approved limit f": guard} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newT3(t, change)
			f.ci = "FAILURE"
			sent := conflictSession(f)
			if len(change) == len(guard) {
				f.run.HeldApproval = &HeldApproval{Head: f.run.Head, Hold: limitHoldPrefix + "f) go/internal/hm/merguard.go: changes the merge guard"}
			}
			round := f.run.Round
			f.r.Merge(f.run)
			if f.run.State != Working || f.run.Round != round+1 || len(f.merges) != 0 {
				t.Fatalf("state %s (%s), round %d, merges %v", f.run.State, f.run.MergeHold, f.run.Round, f.merges)
			}
			if asks, _ := f.s.Asks("open"); len(asks) != 0 || f.alerts != 0 {
				t.Errorf("owner asks %+v, alerts %d", asks, f.alerts)
			}
			if len(*sent) != 1 || !strings.Contains((*sent)[0], "CI is red on your PR: unit") {
				t.Fatalf("prompts %q", *sent)
			}
			if len(change) == len(guard) && f.run.HeldApproval == nil {
				t.Error("the approval was dropped")
			}
		})
	}
}

func TestReaskSameHeadNamesDecisionReason(t *testing.T) {
	t.Parallel()
	hold := limitHoldPrefix + "f) go/internal/hm/merguard.go: changes the merge guard"
	r, run, _, _ := conflictHeld(t, hold, "approved")
	s, err := r.sq()
	if err != nil {
		t.Fatal(err)
	}
	asks, _ := s.Asks("answered")
	if len(asks) != 1 {
		t.Fatalf("asks %+v", asks)
	}
	if _, err := s.db.Exec(`UPDATE hm_asks SET approved_head=? WHERE id=?`, landHead, asks[0].ID); err != nil {
		t.Fatal(err)
	}
	ha := &HeldApproval{Head: landHead, Hold: hold, Ask: asks[0].ID}
	const why = "the merge decision is resume: " + ciRed
	r.afterApproval(run, landHead, ha, why, false, false)
	var got string
	for _, e := range eventsOf(t, r, "ask.superseded") {
		got, _ = e.Data["why"].(string)
	}
	if got != why {
		t.Errorf("superseded why %q, want %q", got, why)
	}
	// another head keeps the old wording
}

func TestLimitENamesLocalGateFailure(t *testing.T) {
	t.Parallel()
	c := &LocalCI{Head: "abc", RC: 2, Tail: "ok  pkg\n--- FAIL: TestReapExactTaskRound (0.10s)\n--- FAIL: TestLater (0.1s)\nFAIL"}
	if got, want := localGateWhy(c, "abc"), "local gate_cmd exit 2: TestReapExactTaskRound"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := localGateWhy(&LocalCI{Head: "abc", RC: 1, Tail: "boom"}, "abc"); got != "local gate_cmd exit 1" {
		t.Errorf("got %q", got)
	}
	if !isCILimit(Limit{Rule: "e", Why: localGateWhy(c, "abc")}) || isCILimit(conflictLimit) {
		t.Error("isCILimit")
	}
}

// ci_gate none: the red result is the local gate's, and its log tail goes to the session
func TestT3RedLocalGateResumesWorkerWithTail(t *testing.T) {
	t.Parallel()
	f := newT3(t, map[string]string{"go/internal/hm/merguard.go": "package hm\n"})
	if _, err := f.s.db.Exec(`ALTER TABLE projects ADD COLUMN gate_cmd TEXT NOT NULL DEFAULT ''`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec(`ALTER TABLE projects ADD COLUMN gate_timeout_s INTEGER NOT NULL DEFAULT 3600`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec(`UPDATE projects SET gate_cmd='make test', ci_gate='none' WHERE id='www'`); err != nil {
		t.Fatal(err)
	}
	sent := conflictSession(f)
	f.run.LocalCI = &LocalCI{Cmd: "make test", LimitS: 3600, Head: f.run.Head, RC: 1, Tail: "--- FAIL: TestZZTiming (0.1s)\nFAIL"}
	f.run.HeldApproval = &HeldApproval{Head: f.run.Head, Hold: limitHoldPrefix + "f) go/internal/hm/merguard.go: changes the merge guard"}
	f.r.Merge(f.run)
	if f.run.State != Working || len(f.merges) != 0 || f.run.HeldApproval == nil {
		t.Fatalf("state %s (%s), approval %v", f.run.State, f.run.MergeHold, f.run.HeldApproval)
	}
	if asks, _ := f.s.Asks("open"); len(asks) != 0 || f.alerts != 0 {
		t.Errorf("owner asks %+v, alerts %d", asks, f.alerts)
	}
	if len(*sent) != 1 || !strings.Contains((*sent)[0], "--- FAIL: TestZZTiming") || !strings.Contains((*sent)[0], "gate_cmd exit 1") {
		t.Fatalf("prompts %q", *sent)
	}
}

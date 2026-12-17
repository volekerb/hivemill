package hm

import (
	"fmt"
	"strings"
	"testing"
)

func TestEvalFailsWithoutGatedHead(t *testing.T) {
	for _, gate := range []*GateRecord{nil, {}} {
		f := newJudgeOnlyFake(t, "none", true)
		f.run.LastGate = gate
		f.r.gated(f.run)
		if len(f.run.Judges) != 0 || f.run.JudgeHead != "" || len(f.sent) != 0 {
			t.Fatalf("judged an ungated head: state %s, judges %v, prompts %q", f.run.State, f.run.Judges, f.sent)
		}
		if f.run.State != Evaluated && f.run.State != Failed || !strings.Contains(f.run.FailReason, "no gated head") {
			t.Fatalf("state %s, reason %q", f.run.State, f.run.FailReason)
		}
	}
}

func TestEvalUnknownMergeabilityWaits(t *testing.T) {
	for _, ciGate := range []string{"none", "pr"} {
		t.Run(ciGate, func(t *testing.T) {
			f := newJudgeOnlyFake(t, ciGate, true)
			f.run.CI = &CIWait{Head: headA, Since: 1, Conflict: 1} // conflicting before, long past ci_timeout_s
			f.mergeable = "UNKNOWN"
			f.checks = `[{"__typename":"CheckRun","name":"unit","status":"COMPLETED","conclusion":"SUCCESS"}]`
			f.r.gated(f.run)
			if f.run.State != Gated || len(f.run.Judges) != 0 || len(f.sent) != 0 || ciGate == "none" && !strings.Contains(f.run.MergeHold, "mergeable UNKNOWN") {
				t.Fatalf("state %s (%s), hold %q, judges %v, prompts %q", f.run.State, f.run.FailReason, f.run.MergeHold, f.run.Judges, f.sent)
			}
			// PR checks: green but not settled yet, so it waits as pending; a current CONFLICTING read starts the conflict path
			f.mergeable, f.run.CI.Polled = "CONFLICTING", 0
			f.r.gated(f.run)
			f.judged(t, "CONFLICTING with main")
		})
	}
}

func TestEvalConflictDeadlineLocalCIPending(t *testing.T) {
	f := newJudgeOnlyFake(t, "none", true)
	dir := t.TempDir()
	cmd := fmt.Sprintf(`i=0; while [ ! -f %s/go ] && [ $i -lt 1200 ]; do sleep 0.05; i=$((i+1)); done`, dir)
	if _, err := f.s.db.Exec(`UPDATE projects SET gate_cmd=? WHERE id='www'`, cmd); err != nil {
		t.Fatal(err)
	}
	f.r.Tools.Detach = detach
	if err := f.s.PutRun(f.run); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, j := range f.r.ciJobs() {
			f.r.dropCIJob(j)
		}
	})
	f.mergeable = "CONFLICTING"
	f.r.gated(f.run) // the conflict wait starts; local CI runs
	if f.run.State != Gated || len(f.run.Judges) != 0 || !strings.HasPrefix(f.run.MergeHold, "local CI ") {
		t.Fatalf("state %s (%s), hold %q, judges %v", f.run.State, f.run.FailReason, f.run.MergeHold, f.run.Judges)
	}
	f.run.CI.Conflict, f.run.CI.Polled = 1, 0 // past ci_timeout_s, local CI still pending
	f.r.gated(f.run)
	f.judged(t, "local CI pending after")
	f.judged(t, "CONFLICTING with main")
	if j := f.r.localJobOf(f.run.Task, headA); j != nil {
		t.Fatalf("the local CI job still runs after the judge started: %+v", j)
	}
}

func TestTimeoutNoteKeepsFailedRows(t *testing.T) {
	f := newJudgeOnlyFake(t, "pr", true)
	f.mergeable = "CONFLICTING"
	f.checks = `[{"__typename":"CheckRun","name":"unit","status":"COMPLETED","conclusion":"FAILURE"},` +
		`{"__typename":"CheckRun","name":"lint","status":"COMPLETED","conclusion":"SUCCESS"},` +
		`{"__typename":"CheckRun","name":"e2e","status":"IN_PROGRESS","conclusion":""}]`
	f.r.gated(f.run)
	if f.run.State != Gated || len(f.run.Judges) != 0 {
		t.Fatalf("state %s, judges %v", f.run.State, f.run.Judges)
	}
	f.run.CI.Conflict, f.run.CI.Polled = 1, 0
	f.r.gated(f.run)
	f.judged(t, "pending after")
	f.judged(t, "failed checks: unit")
	if b := f.run.CINote; strings.Contains(b, "lint") || strings.Contains(b, "e2e") {
		t.Fatalf("note names a check that did not fail: %q", b)
	}
}

package hm

import (
	"testing"
	"time"
)

func TestIdleCheckExcludesOnlyWaitingWork(t *testing.T) {
	for _, state := range []string{"in_review", "owner", "gated", "merging", "held"} {
		t.Run(state, func(t *testing.T) {
			r, s, _ := plannerRunner(t, "")
			blockerAdd(t, s, "in_progress", "[]")
			now := time.Now()
			old := now.Add(-3 * time.Hour).Format(time.RFC3339)
			tallyExec(t, s, "UPDATE goals SET created=?", old)
			switch state {
			case "in_review":
				tallyExec(t, s, "UPDATE tasks SET status='in_review'")
			case "owner":
				tallyExec(t, s, "UPDATE tasks SET status='blocked',waits='owner'")
			default:
				if err := s.PutRun(&Run{Task: "T-0001", Goal: "G-001", Project: "www", State: state, Dispatched: old}); err != nil {
					t.Fatal(err)
				}
			}
			if got := r.idleCheck(s, now); got != nil {
				t.Fatalf("waiting work reported idle: %+v", got)
			}
			// One task needing a worker makes genuine starvation observable again.
			blockerAdd(t, s, "todo", "[]")
			if got := r.idleCheck(s, now); got == nil {
				t.Fatal("waiting task masked undispatched work")
			}
		})
	}
}

func TestIdleCheckWaitingGoalDoesNotMaskUnplannedGoal(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	blockerAdd(t, s, "in_progress", "[]")
	now := time.Now()
	tallyExec(t, s, "UPDATE goals SET created=?", now.Add(-3*time.Hour).Format(time.RFC3339))
	tallyExec(t, s, "UPDATE tasks SET status='in_review'")
	tallyExec(t, s, "INSERT INTO goals(id,title,status,project_id,created,updated) VALUES('G-002','unplanned','active','www',?,'t')", now.Add(-3*time.Hour).Format(time.RFC3339))
	if got := r.idleCheck(s, now); got == nil {
		t.Fatal("unplanned goal hidden")
	}
}

func TestIdleCheckDoesNotHideFailedRunBehindReviewStatus(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	blockerAdd(t, s, "in_review", "[]")
	now := time.Now()
	old := now.Add(-3 * time.Hour).Format(time.RFC3339)
	tallyExec(t, s, "UPDATE goals SET created=?", old)
	if err := s.PutRun(&Run{Task: "T-0001", Goal: "G-001", Project: "www", State: Failed, Dispatched: old}); err != nil {
		t.Fatal(err)
	}
	if got := r.idleCheck(s, now); got == nil {
		t.Fatal("failed run hidden by task status")
	}
	tallyExec(t, s, "ALTER TABLE tasks RENAME TO unavailable_tasks")
	if waiting, err := s.onlyWaitingGoals(nil); err == nil || waiting {
		t.Fatal("unreadable tasks treated as waiting", waiting, err)
	}
}

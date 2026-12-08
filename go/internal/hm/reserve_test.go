package hm

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// reservedFailed is a task whose run failed past the drop grace, with its PR still open.
func reservedFailed(t *testing.T) (*Runner, *SQLite, *fakePRs, *Run) {
	t.Helper()
	r, s := testRunner(t, "")
	pr := openPRof(1, "factory/t-0001")
	f := newFakePRs(r, pr)
	run := endedRun("T-0001", Failed, pr.URL, time.Hour)
	putRuns(t, s, run)
	setStatus(t, s, "T-0001", "blocked")
	return r, s, f, run
}

func TestFailedRunCleanupSkipsReservedTaskPR(t *testing.T) {
	r, s, f, run := reservedFailed(t)
	if err := r.Reserve("T-0001", "finished by hand"); err != nil {
		t.Fatal(err)
	}
	r.sweepPRs()
	if _, _, err := r.closePR(run, "superseded", ""); err != nil {
		t.Fatal(err)
	}
	setStatus(t, s, "T-0001", "cancelled")
	task, err := s.Task("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	if closed, err := r.CloseTaskPR(task); err != nil || closed != "" {
		t.Fatalf("CloseTaskPR: %q %v", closed, err)
	}
	if len(f.did("close")) != 0 {
		t.Fatalf("closed a reserved task's PR: %v", f.calls)
	}
}

func TestCleanKeepsReservedWorktree(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	f.exec(t, `UPDATE tasks SET status='blocked'`)
	putRuns(t, f.s, endedRun("T-0001", Failed, "", 30*24*time.Hour))
	if err := f.r.Reserve("T-0001", "finished by hand"); err != nil {
		t.Fatal(err)
	}
	f.wantKept(t, "reserved for an outside owner: finished by hand")
}

func TestReservedTaskNotDispatched(t *testing.T) {
	r, s, _ := queueFixture(t)
	if err := r.Reserve("T-0001", ""); !errors.Is(err, ErrRefused) {
		t.Fatalf("reserve without a reason: %v", err)
	}
	if err := r.Reserve("T-0001", "finished\nby  hand"); err != nil {
		t.Fatal(err)
	}
	if got := r.Reservation("T-0001"); got != "finished by hand" {
		t.Fatalf("reservation = %q", got)
	}
	refused := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "reserved for an outside owner") {
			t.Fatalf("%s: %v", what, err)
		}
	}
	ready, blocked, err := r.Queue([]string{"www"})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range ready {
		if x.ID == "T-0001" {
			t.Fatal("a reserved task is startable")
		}
	}
	found := false
	for _, x := range blocked {
		found = found || x.Task.ID == "T-0001" && strings.Contains(x.Reason, "reserved")
	}
	if !found {
		t.Fatalf("no reason for the reserved task: %+v", blocked)
	}
	refused("start", r.Start("T-0001"))
	putRuns(t, s, endedRun("T-0001", Failed, "", time.Hour))
	setStatus(t, s, "T-0001", "blocked")
	_, err = r.Retry("T-0001", "")
	refused("retry", err)
	_, err = r.Requeue("T-0001", "")
	refused("requeue", err)
	done, err := s.DoneTasks()
	if err != nil || done["T-0001"] {
		t.Fatalf("dependents must keep waiting: %v %v", done, err)
	}
}

func TestUnreserveRestoresCleanup(t *testing.T) {
	r, s, f, _ := reservedFailed(t)
	if err := r.Unreserve("T-0001"); !errors.Is(err, ErrRefused) {
		t.Fatalf("unreserve of a free task: %v", err)
	}
	if err := r.Reserve("T-0001", "finished by hand"); err != nil {
		t.Fatal(err)
	}
	r.sweepPRs()
	if err := r.Unreserve("T-0001"); err != nil {
		t.Fatal(err)
	}
	r.sweepPRs()
	if len(f.did("close")) != 1 {
		t.Fatalf("PR not closed after unreserve: %v", f.calls)
	}
	setStatus(t, s, "T-0001", "todo")
	if why := r.reservedWork("T-0001"); why != "" {
		t.Fatalf("still held back from dispatch: %s", why)
	}

	c := newCleanFix(t)
	c.exec(t, `UPDATE tasks SET status='blocked'`)
	putRuns(t, c.s, endedRun("T-0001", Failed, "", 30*24*time.Hour))
	if err := c.r.Reserve("T-0001", "finished by hand"); err != nil {
		t.Fatal(err)
	}
	c.clean(t, false)
	if err := c.r.Unreserve("T-0001"); err != nil {
		t.Fatal(err)
	}
	c.clean(t, false)
	if exists(c.wt) {
		t.Fatal("worktree kept after unreserve")
	}
}

// A reservation covers the origin and the re-files of the reserved task, and no run of them may be at work.
func TestReservationCoversRefiles(t *testing.T) {
	r, s, _ := queueFixture(t)
	refile, err := s.AddTask("G-001", "zz-test task again", "spec", "1. works - cmd:true => exit 0", "todo", "[]", 1, "T-0001")
	if err != nil {
		t.Fatal(err)
	}
	goal, err := r.Store.Task("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	putRuns(t, s, &Run{Task: refile, State: Working, Repo: goal.GHRepo, Branch: "factory/t-0001"})
	if err := r.Reserve("T-0001", "by hand"); err == nil || !strings.Contains(err.Error(), "active run") {
		t.Fatalf("reserve while the re-file runs: %v", err)
	}
	putRuns(t, s, &Run{Task: refile, State: Failed, Repo: goal.GHRepo, Branch: "factory/t-0001"})
	for _, reserved := range []string{"T-0001", refile} {
		if err := r.Reserve(reserved, "by hand"); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"T-0001", refile} {
			if r.reservedWork(id) == "" {
				t.Errorf("%s reserved: %s is not covered", reserved, id)
			}
		}
		if err := r.Unreserve(reserved); err != nil {
			t.Fatal(err)
		}
	}
	if why := r.reservedWork(refile); why != "" {
		t.Errorf("after unreserve: %s", why)
	}
}

func TestReservedHeldRunIgnoresAnswers(t *testing.T) {
	r, _, run, sent, list := answerFixture(t, "change the title")
	if err := r.Reserve(run.Task, "by hand"); err != nil {
		t.Fatal(err)
	}
	r.answerHeld(run, list, true)
	if run.State != Held || len(*sent) != 0 {
		t.Fatal(run.State, *sent)
	}
	if err := r.Unreserve(run.Task); err != nil {
		t.Fatal(err)
	}
	r.answerHeld(run, list, true)
	if run.State != Working || len(*sent) != 1 {
		t.Fatal(run.State, *sent)
	}
}

func TestReservedHeldRunIsNotMergedOnApproval(t *testing.T) {
	r, _, run := held(t, landHead, "Approved, ship it")
	if err := r.Reserve(run.Task, "by hand"); err != nil {
		t.Fatal(err)
	}
	r.checkHeld(run)
	if run.State != Held {
		t.Fatal(run.State)
	}
	if err := r.Unreserve(run.Task); err != nil {
		t.Fatal(err)
	}
	r.checkHeld(run)
	if run.State != Merging {
		t.Fatal(run.State)
	}
}

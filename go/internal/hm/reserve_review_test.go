package hm

import (
	"errors"
	"strings"
	"testing"
)

func TestReservedTaskRefusesOwnerMerge(t *testing.T) {
	c := newLimitHold(t)
	if err := c.r.Reserve(c.run.Task, "outside review"); err != nil {
		t.Fatal(err)
	}
	_, err := bossMerge(c)
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("reserved owner merge: %v", err)
	}
	if len(c.merges) != 0 {
		t.Fatal("reserved work was merged by the runner")
	}
}

func TestReservedTaskRefusesHandoff(t *testing.T) {
	f := newT3(t, t3Clean)
	readies := holdDraft(t, f, true)
	parkedRun(t, f)
	if err := f.r.Reserve(f.run.Task, "outside review"); err != nil {
		t.Fatal(err)
	}
	if err := f.r.Handoff(f.run.Task); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("reserved handoff: %v", err)
	}
	if len(*readies) != 0 {
		t.Fatal("reserved PR was marked ready")
	}
}

func TestReservationRefusesLiveRelease(t *testing.T) {
	for _, state := range []string{releaseQueued, releaseRunning} {
		t.Run(state, func(t *testing.T) {
			r, s := testRunner(t, "owner")
			id, err := s.AddReleaseTask("G-001", "release", "", "todo", "[]", 1)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.SetRelease(id, state, ""); err != nil {
				t.Fatal(err)
			}
			if err := r.Reserve(id, "outside review"); !errors.Is(err, ErrRefused) {
				t.Fatalf("reserved live release: %v", err)
			}
			if r.Reservation(id) != "" {
				t.Fatal("live release was reserved")
			}
		})
	}
}

func TestReservationProtectsNeverRunBranch(t *testing.T) {
	r, s := testRunner(t, "")
	task, err := s.Task("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Reserve(task.ID, "outside review"); err != nil {
		t.Fatal(err)
	}
	got, err := r.reservedPR("T-0099", task.GHRepo, taskBranch(task), "https://github.com/zz-test/www/pull/42")
	if err != nil || got != task.ID {
		t.Fatalf("unprotected never-run branch: %q %v", got, err)
	}
}

func TestReservationProtectsReplacementPR(t *testing.T) {
	r, s := testRunner(t, "")
	stale, replacement := openPRof(10, "factory/t-0001"), openPRof(11, "factory/t-0001")
	stale.State = "MERGED"
	f := newFakePRs(r, stale, replacement)
	run := endedRun("T-0001", Cancelled, stale.URL, 0)
	putRuns(t, s, run)
	cancelTask(t, s, run.Task)
	other, err := s.AddTask("G-001", "outside work", "spec", "1. cmd:true => exit 0", "todo", "[]", 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.TaskPR(other, replacement.URL, ""); err != nil {
		t.Fatal(err)
	}
	if err := r.Reserve(other, "outside review"); err != nil {
		t.Fatal(err)
	}
	if _, closed, err := r.closePR(run, "cancelled", ""); err != nil || closed != "" {
		t.Fatalf("closed reserved replacement: %q %v", closed, err)
	}
	if len(f.did("close")) != 0 {
		t.Fatal("reserved replacement PR was closed")
	}
}

func TestReservedReleaseCannotStart(t *testing.T) {
	g := newReleaseRig(t, "", "exit 0\n")
	if err := g.r.Reserve(g.task, "outside review"); err != nil {
		t.Fatal(err)
	}
	task, err := g.s.Task(g.task)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.r.startRelease(task); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("reserved release start: %v", err)
	}
}

func TestReservationCoversSiblingRefiles(t *testing.T) {
	r, s, _ := queueFixture(t)
	add := func() string {
		id, err := s.AddTask("G-001", "refiled work", "spec", "1. cmd:true => exit 0", "todo", "[]", 1, "T-0001")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first, second := add(), add()
	if err := r.Reserve(first, "outside review"); err != nil {
		t.Fatal(err)
	}
	if why := r.reservedWork(second); why == "" {
		t.Fatal("sibling re-file can start while the shared work is reserved")
	}
}

package hm

import (
	"slices"
	"strings"
	"testing"
)

// 2026-12-09: main stayed red for 25 h while direct pushes moved it; every move refreshed every waiting run.

// A red main holds a run that is behind main instead of refreshing it; the named fix task still refreshes.
func TestDecideRedMainHoldsBeforeRefresh(t *testing.T) {
	in := MergeInput{PRState: "OPEN", Mergeable: "MERGEABLE", MergeClean: true, CI: "green", Behind: true, RedMain: true,
		MainCI: true, Tier: "T1", LaneVerdict: "pass", IdentityOK: true}
	if d := Decide(in); d.Action != "hold" || !strings.Contains(d.Why, "main is red") {
		t.Fatalf("behind on a red main: %+v", d)
	}
	fix := in
	fix.FixTask = true
	if d := Decide(fix); d.Action != "refresh" {
		t.Fatalf("the red-main fix task: %+v", d)
	}
	green := in
	green.RedMain = false
	if d := Decide(green); d.Action != "refresh" {
		t.Fatalf("behind on a green main: %+v", d)
	}
}

// A red main that moves without a runner merge is tested again at the new head, once, and a green result clears it.
func TestMainCIRequeuesWhenMainMovesWhileRed(t *testing.T) {
	f := newLocalCIFake(t, "none", "make test")
	f.gateRC = 2
	f.mergeRun("8", headC)
	f.r.sweepLocalCI()
	if _, red := f.s.RedMain("zz-test/www"); !red {
		t.Fatal("main is not red")
	}
	runs := len(f.gateAt)
	f.r.sweepLocalCI() // main has not moved: nothing new runs
	if len(f.gateAt) != runs {
		t.Fatalf("an unmoved red main ran again: %v", f.gateAt)
	}
	f.clone, f.gateRC = headD, 0 // a direct push to main
	f.r.sweepLocalCI()
	f.r.sweepLocalCI()
	if !slices.Contains(f.gateAt, headD) {
		t.Fatalf("the moved main head was not tested: %v", f.gateAt)
	}
	if m, _ := f.r.readMainCI("www"); m.Tested != headD {
		t.Fatalf("tested %q", m.Tested)
	}
	n := len(f.gateAt)
	f.r.sweepLocalCI()
	if len(f.gateAt) != n {
		t.Fatalf("the same head ran twice: %v", f.gateAt)
	}
}

// A green main that moves by a direct push is left alone: only a red main asks for the extra run.
func TestMainCIGreenMainMovedIsNotRequeued(t *testing.T) {
	f := newLocalCIFake(t, "none", "make test")
	f.mergeRun("7", headA)
	f.r.sweepLocalCI()
	n := len(f.gateAt)
	f.clone = headD
	f.r.sweepLocalCI()
	if len(f.gateAt) != n {
		t.Fatalf("a green main ran again: %v", f.gateAt)
	}
}

// Exit 75 (the gate could not test) runs once more at the same head before main is called red.
func TestMainCIInfraExitRechecksOnce(t *testing.T) {
	f := newLocalCIFake(t, "none", "make test")
	f.gateRC = 75
	f.mergeRun("8", headC)
	f.r.sweepLocalCI()
	f.r.sweepLocalCI()
	if c := strings.Count(strings.Join(f.gateAt, ","), headC); c != 2 {
		t.Fatalf("runs at the head: %d (%v)", c, f.gateAt)
	}
	if _, red := f.s.RedMain("zz-test/www"); !red {
		t.Fatal("a second exit 75 is a result: main is red")
	}
	// a pass that fails right away (exit 2) is a result at once
	g := newLocalCIFake(t, "none", "make test")
	g.gateRC = 2
	g.mergeRun("8", headC)
	g.r.sweepLocalCI()
	if c := strings.Count(strings.Join(g.gateAt, ","), headC); c != 1 {
		t.Fatalf("an ordinary failure ran %d times", c)
	}
}

// A PR gate that exits 75 runs once more at the same head before the run is held for the owner.
func TestPRGateInfraExitRequeuesOnce(t *testing.T) {
	j := &ciJob{Task: "T-0001", Head: headA}
	r, _ := testRunner(t, "")
	j.Dir = t.TempDir()
	if !r.requeueTimedOut(j, 75) || j.InfraRetries != 1 || !j.Started.IsZero() || j.Reason != ciInfraRequeued {
		t.Fatalf("first exit 75 not re-queued: %+v", j)
	}
	if r.requeueTimedOut(j, 75) {
		t.Fatal("a second exit 75 is a result")
	}
	if r.requeueTimedOut(&ciJob{Task: "T-0002", Head: headA, Dir: t.TempDir()}, 1) {
		t.Fatal("an ordinary failure was re-queued")
	}
}

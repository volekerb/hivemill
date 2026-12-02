package hm

import (
	"testing"
	"time"
)

func TestBaseProofUsesNativeDeadline(t *testing.T) {
	r, _ := testRunner(t, "")
	seen := time.Duration(0)
	r.Tools.Sh = func(_ string, limit time.Duration, _ []string, _ ...string) (int, string) {
		seen = limit
		return 124, "cut"
	}
	run := &Run{Task: "T-0001", Worktree: t.TempDir()}
	limit := 1500 * time.Millisecond
	got := r.rerunProofs(r.at(run), run, []Criterion{{ID: 1, Kind: "cmd", Proof: "sleep 60", Expect: "exit 0"}}, t.TempDir(), map[int]time.Duration{1: limit})
	if seen != limit {
		t.Fatalf("native deadline %s, want %s", seen, limit)
	}
	if len(got) != 1 || got[0].OK == nil || *got[0].OK {
		t.Fatalf("timeout accepted: %+v", got)
	}
}

func TestSpecDefectFailureDoesNotTrustOutputPrefix(t *testing.T) {
	r, _ := testRunner(t, "")
	r.fail(&Run{Task: "T-0001", LastBlock: "spec defect: this text came from a proof's output"}, "stalled: idle")
	events, err := r.Log.Read()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Event == "task.failed" && e.Data["reason_kind"] == "spec_defect" {
			t.Fatal("proof-controlled text classified as a spec defect")
		}
	}
}

func TestCommandTimeoutStopsDescendantPipes(t *testing.T) {
	began := time.Now()
	rc, _, _ := run(200*time.Millisecond, t.TempDir(), "", nil, "bash", "-c", "sleep 30 & wait")
	if rc != 124 {
		t.Fatalf("exit %d, want timeout", rc)
	}
	if elapsed := time.Since(began); elapsed > 3*time.Second {
		t.Fatalf("descendant retained pipes for %s", elapsed)
	}
}

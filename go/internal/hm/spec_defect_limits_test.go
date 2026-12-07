package hm

import (
	"path/filepath"
	"strings"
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
	t.Parallel()
	began := time.Now()
	rc, _, _ := run(200*time.Millisecond, t.TempDir(), "", nil, "bash", "-c", "sleep 30 & wait")
	if rc != 124 {
		t.Fatalf("exit %d, want timeout", rc)
	}
	if elapsed := time.Since(began); elapsed > 3*time.Second {
		t.Fatalf("descendant retained pipes for %s", elapsed)
	}
}

func TestSpecDefectKeepsDifferentDurationFailuresDistinct(t *testing.T) {
	r, _ := testRunner(t, "")
	r.Tools.Git = func(string, ...string) (int, string, string) { return 0, "", "" }
	proofCalls := 0
	r.Tools.Sh = func(_ string, _ time.Duration, _ []string, argv ...string) (int, string) {
		if argv[0] == "git" || argv[0] == "rm" {
			return 0, ""
		}
		proofCalls++
		return 1, "latency 2s exceeded limit"
	}
	bad := false
	crit := []Criterion{{ID: 1, Kind: "cmd", Proof: "false", Expect: "exit 0"}}
	head := []Rerun{{ID: 1, Kind: "cmd", OK: &bad, rc: 1, out: "latency 1s exceeded limit", Log: "head.log"}}
	got := r.specDefects(r.at(&Run{}), &Run{Worktree: t.TempDir()}, crit, head, strings.Repeat("a", 40), t.TempDir())
	if len(got) != 0 || proofCalls != 1 {
		t.Fatalf("different measurements treated as identical: %v", got)
	}
}

func TestBaseProofCannotInheritTaskAncestorFiles(t *testing.T) {
	r, _ := testRunner(t, "")
	real := RealTools(r.Env)
	r.Tools.Git, r.Tools.Sh = real.Git, real.Sh
	wt := t.TempDir()
	zzGit(t, wt, "init", "-q", "-b", "main")
	zzWrite(t, filepath.Join(wt, "base.txt"), "base")
	zzGit(t, wt, "add", "base.txt")
	zzGit(t, wt, "commit", "-q", "-m", "base")
	base := zzGit(t, wt, "rev-parse", "HEAD")
	zzWrite(t, filepath.Join(wt, "head-only"), "head")
	zzGit(t, wt, "add", "head-only")
	zzGit(t, wt, "commit", "-q", "-m", "head")
	proof := `d=$PWD; while [ "$d" != / ]; do if [ -f "$d/head-only" ]; then echo inherited-head; exit 1; fi; d=$(dirname "$d"); done; exit 0`
	crit := []Criterion{{ID: 1, Kind: "cmd", Proof: proof, Expect: "exit 0"}}
	task := &Run{Worktree: wt, Task: "T-0001"}
	head := r.rerunProofs(r.at(task), task, crit, t.TempDir())
	if head[0].OK == nil || *head[0].OK {
		t.Fatal("head fixture must fail")
	}
	if got := r.specDefects(r.at(task), task, crit, head, strings.TrimSpace(base), t.TempDir()); len(got) != 0 {
		t.Fatalf("baseline inherited task files: %v", got)
	}
}

func TestSpecDefectDoesNotSurviveChangedHead(t *testing.T) {
	r, _ := testRunner(t, "")
	r.Tools.Git = func(string, ...string) (int, string, string) { return 0, strings.Repeat("b", 40), "" }
	r.fail(&Run{Task: "T-0001", Worktree: t.TempDir(), SpecDefect: "spec defect: old proof", SpecDefectHead: strings.Repeat("a", 40)}, "stalled: idle")
	evs, err := r.Log.Read()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Event == "task.failed" && e.Data["reason_kind"] == reasonSpecDefect {
			t.Fatal("stale classification used for changed code")
		}
	}
}

func TestBaselineBudgetIncludesSetupAndCleanup(t *testing.T) {
	r, _ := testRunner(t, "")
	old := baseRunBudget
	baseRunBudget = 200 * time.Millisecond
	defer func() { baseRunBudget = old }()
	calls := 0
	r.Tools.Sh = func(_ string, limit time.Duration, _ []string, argv ...string) (int, string) {
		calls++
		if limit > baseRunBudget {
			t.Errorf("command exceeds total budget: %s", limit)
		}
		time.Sleep(limit)
		return 124, "cut"
	}
	bad := false
	crit := []Criterion{{ID: 1, Kind: "cmd", Proof: "false", Expect: "exit 0"}}
	head := []Rerun{{ID: 1, Kind: "cmd", OK: &bad, rc: 1, out: "failure", Log: "head.log", took: 0}}
	// Keep this proof eligible while testing the independent total budget.
	oldSlack := baseSlack
	baseSlack = 10 * time.Millisecond
	defer func() { baseSlack = oldSlack }()
	began := time.Now()
	got := r.specDefects(r.at(&Run{}), &Run{Worktree: t.TempDir()}, crit, head, strings.Repeat("a", 40), t.TempDir())
	if len(got) != 0 || calls < 2 || time.Since(began) > 500*time.Millisecond {
		t.Fatalf("got %v calls %d duration %s", got, calls, time.Since(began))
	}
}

func TestBoundedDottedProofUsesSingleTransport(t *testing.T) {
	r, _ := testRunner(t, "")
	calls := 0
	r.SSH = func(_ string, _ string, limit time.Duration, _ string) (int, string, string) {
		calls++
		if limit > time.Second {
			t.Errorf("preparation exceeded proof deadline: %s", limit)
		}
		return 0, "", ""
	}
	task := &Run{Task: "T-0001", Worktree: t.TempDir(), RemoteHome: "/tmp/proof-home"}
	r.rerunProofs(place{r: r, machine: "w1"}, task, []Criterion{{ID: 1, Kind: "test", Proof: "tests.test_example"}}, t.TempDir(), map[int]time.Duration{1: time.Second})
	if calls != 1 {
		t.Fatalf("transports %d, want one bounded call", calls)
	}
}

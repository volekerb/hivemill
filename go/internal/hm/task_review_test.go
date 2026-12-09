package hm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const reviewHead = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// reviewRunner has an open PR whose head is reviewHead, a git that accepts the clone steps, and a task with a failed
// run in a worktree that exists.
func reviewRunner(t *testing.T, prState string) (*Runner, *SQLite, *int) {
	r, s, _ := evalRunner(t, prState, false)
	terminals := 0
	r.reviewGate = func(run *Run) *GateRecord {
		return &GateRecord{Head: run.Head, Tier: "low", Checks: map[string]string{}}
	}
	g := r.Tools.Git
	r.Tools.Git = func(repo string, args ...string) (int, string, string) {
		switch args[0] {
		case "fetch", "checkout", "status", "merge-base":
			return 0, "", ""
		}
		return g(repo, args...)
	}
	r.Tools.HC = func(args ...string) (int, string, string) {
		terminals++
		return 0, `{"terminals": []}`, ""
	}
	_, _ = s.db.Exec(`UPDATE tasks SET acceptance='1. x - cmd:true => exit 0'`)
	_ = s.PutRun(&Run{Task: "T-0001", Goal: "G-001", Project: "www", Repo: "zz-test/www", Base: "main", Branch: "factory/t-0001",
		State: Failed, Round: 2, Worktree: t.TempDir(), Dispatched: "2026-12-01T00:00:00Z"})
	return r, s, &terminals
}

func TestTaskReviewRunsGateAndJudgeWithoutWorker(t *testing.T) {
	r, s, terminals := reviewRunner(t, "OPEN")
	if _, err := r.TaskReview("T-0001", reviewHead); err != nil {
		t.Fatal(err)
	}
	run := mustRun(t, s)
	if run.State != Gated || run.Eval || run.LastGate == nil || run.Head != reviewHead || run.Round != 3 {
		t.Fatalf("run %+v", run)
	}
	if *terminals != 0 {
		t.Errorf("no worker session: %d terminal calls", *terminals)
	}
	// the judge's verdict is a normal one: a row is written and the merge path takes it
	run.JudgeHead, run.Judges = run.Head, []string{"j"}
	if err := r.RecordVerdict(run, &Verdict{Verdict: "MERGE"}, "sid", "j"); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = s.db.QueryRow(`SELECT count(*) FROM verdicts WHERE task_id='T-0001'`).Scan(&n)
	if n != 1 || run.State != Judged {
		t.Errorf("verdict rows %d, state %s", n, run.State)
	}
	r.judged(run)
	if run.State != Merging {
		t.Errorf("a MERGE verdict goes to the merge step, got %s", run.State)
	}
}

func TestTaskReviewRefusesMismatch(t *testing.T) {
	r, s, _ := reviewRunner(t, "OPEN")
	if _, err := r.TaskReview("T-0001", strings.Repeat("b", 40)); err == nil || !strings.Contains(err.Error(), "PR head") {
		t.Errorf("a different head is refused: %v", err)
	}
	if _, err := r.TaskReview("T-0001", "abc"); err == nil {
		t.Error("a short sha is refused")
	}
	if got := mustRun(t, s); got.State != Failed {
		t.Errorf("a refusal leaves the run alone: %s", got.State)
	}
	r4, _, _ := reviewRunner(t, "OPEN")
	r4.reviewGate = func(run *Run) *GateRecord { return &GateRecord{Head: run.Head, Problems: []string{"ci: red"}} }
	if _, err := r4.TaskReview("T-0001", reviewHead); err == nil || !strings.Contains(err.Error(), "ci: red") {
		t.Errorf("gate problems refuse the review: %v", err)
	}
	r2, _, _ := reviewRunner(t, "CLOSED")
	if _, err := r2.TaskReview("T-0001", reviewHead); err == nil || !strings.Contains(err.Error(), "not open") {
		t.Errorf("a PR that is not open is refused: %v", err)
	}
	r3, s3, _ := reviewRunner(t, "OPEN")
	run := mustRun(t, s3)
	run.State = Working
	_ = s3.PutRun(run)
	if _, err := r3.TaskReview("T-0001", reviewHead); err == nil || !strings.Contains(err.Error(), "already has a run") {
		t.Errorf("an active run is refused: %v", err)
	}
}

func TestTaskReviewKeepsRetryCount(t *testing.T) {
	r, s, _ := reviewRunner(t, "OPEN")
	if err := r.saveRetry("T-0001", retryMark{N: 2, Note: "n"}); err != nil {
		t.Fatal(err)
	}
	before := s.Meta(retryKey("T-0001"))
	if _, err := r.TaskReview("T-0001", reviewHead); err != nil {
		t.Fatal(err)
	}
	if after := s.Meta(retryKey("T-0001")); after != before || r.retryMark("T-0001").N != 2 {
		t.Errorf("retry mark changed: %q -> %q", before, after)
	}
	// the merge path accepts the verdict with its normal checks: a MERGE on this run reaches the merge step
	run := mustRun(t, s)
	run.State, run.Verdicts = Judged, []Verdict{{Verdict: "MERGE"}}
	r.judged(run)
	if run.State != Merging {
		t.Errorf("state %s", run.State)
	}
}

func TestTaskReviewPreservesUnfinishedWork(t *testing.T) {
	for _, mode := range []string{"tracked", "untracked", "unreadable", "local commits"} {
		t.Run(mode, func(t *testing.T) {
			r, s, _ := reviewRunner(t, "OPEN")
			git := r.Tools.Git
			mutated := false
			r.Tools.Git = func(dir string, args ...string) (int, string, string) {
				if args[0] == "status" {
					switch mode {
					case "tracked":
						return 0, " M source.go", ""
					case "untracked":
						return 0, "?? notes.txt", ""
					case "unreadable":
						return 1, "", "unavailable"
					}
				}
				if args[0] == "merge-base" && mode == "local commits" {
					return 1, "", ""
				}
				if args[0] == "checkout" {
					mutated = true
				}
				return git(dir, args...)
			}
			if _, err := r.TaskReview("T-0001", reviewHead); err == nil {
				t.Fatal("unsafe review accepted")
			}
			if mutated || mustRun(t, s).State != Failed {
				t.Fatal("refusal changed worktree or run")
			}
		})
	}
}

func TestTaskReviewArchivesPriorEvidence(t *testing.T) {
	r, s, _ := reviewRunner(t, "OPEN")
	run := mustRun(t, s)
	old := filepath.Join(run.Worktree, ".hivemill")
	if err := os.MkdirAll(old, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "evidence.json"), []byte("prior evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.TaskReview("T-0001", reviewHead); err != nil {
		t.Fatal(err)
	}
	paths, err := filepath.Glob(filepath.Join(r.Env.StateDir(), "runs", "T-0001", "review-artifacts-*", ".hivemill", "evidence.json"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("archive %v: %v", paths, err)
	}
	if data, err := os.ReadFile(paths[0]); err != nil || string(data) != "prior evidence" {
		t.Fatalf("lost evidence: %q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(old, "evidence.json")); !os.IsNotExist(err) {
		t.Fatal("prior evidence reused by new gate")
	}
}

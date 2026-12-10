package hm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// reviewFixture is a gated run on a real clone, with a project review command that is set by each test. The command
// appends one line to .hivemill/review-count per run and writes its environment to .hivemill/review-env.
type reviewFix struct {
	r    *Runner
	s    *SQLite
	run  *Run
	wt   string
	git  func(...string) string
	head string
}

func newReviewFix(t *testing.T) *reviewFix {
	t.Helper()
	r, s := testRunner(t, "claude-task-t-0001")
	wt, git, _ := requiredRepo(t, r, nil)
	r.Tools.Sh = RealTools(r.Env).Sh
	r.Env.Actor = "owner"
	run := requiredRun(wt)
	run.State, run.PRURL = Gated, "https://github.com/zz-test/www/pull/7"
	run.Head = git("rev-parse", "HEAD")
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	return &reviewFix{r: r, s: s, run: run, wt: wt, git: git, head: run.Head}
}

func (f *reviewFix) set(t *testing.T, body string) {
	t.Helper()
	cmd := `mkdir -p .hivemill; echo run >> .hivemill/review-count; echo "$HIVEMILL_PR $HIVEMILL_HEAD $HIVEMILL_BASE $HIVEMILL_TASK" > .hivemill/review-env; ` + body
	if err := f.r.SetProjectReview("www", cmd); err != nil {
		t.Fatal(err)
	}
}

func (f *reviewFix) runs() int {
	b, _ := os.ReadFile(filepath.Join(f.wt, ".hivemill", "review-count"))
	return strings.Count(string(b), "run")
}

func TestReviewStageAbsentByDefault(t *testing.T) {
	f := newReviewFix(t)
	if f.r.reviewStage(f.run) || f.run.Review != nil || f.run.Flow != nil {
		t.Fatalf("a project without a review command has no stage: %+v", f.run.Review)
	}
}

func TestReviewPassRunsOncePerHeadWithItsEnvironment(t *testing.T) {
	f := newReviewFix(t)
	f.set(t, "exit 0")
	if f.r.reviewStage(f.run) || f.run.Review == nil || f.run.Review.State != reviewPass || f.run.Review.Head != f.head {
		t.Fatalf("pass: %+v", f.run.Review)
	}
	b, _ := os.ReadFile(filepath.Join(f.wt, ".hivemill", "review-env"))
	if got, want := strings.TrimSpace(string(b)), "7 "+f.head+" main T-0001"; got != want {
		t.Errorf("environment %q, want %q", got, want)
	}
	if f.r.reviewStage(f.run) || f.runs() != 1 {
		t.Errorf("a head with a passing review is not reviewed again: %d runs", f.runs())
	}
	// a new head with its own diff is reviewed anew
	f.git("commit", "-q", "--allow-empty", "-m", "more")
	f.run.Head = f.git("rev-parse", "HEAD")
	if f.r.reviewStage(f.run) || f.runs() != 2 {
		t.Errorf("a changed head is reviewed again: %d runs", f.runs())
	}
}

func TestReviewCarriesOverABaseOnlyMerge(t *testing.T) {
	f := newReviewFix(t)
	f.set(t, "exit 0")
	if f.r.reviewStage(f.run) {
		t.Fatal("pass expected")
	}
	f.git("checkout", "-q", "-b", "side", "origin/main")
	if err := os.WriteFile(filepath.Join(f.wt, "other"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.git("add", "other")
	f.git("commit", "-q", "-m", "main moves")
	f.git("update-ref", "refs/remotes/origin/main", "HEAD")
	f.git("checkout", "-q", "main")
	f.git("merge", "-q", "--no-edit", "side")
	f.run.Head = f.git("rev-parse", "HEAD")
	if f.r.reviewStage(f.run) || f.runs() != 1 || f.run.Review.Head != f.run.Head {
		t.Fatalf("a head that only merged the base in carries the review: %d runs, %+v", f.runs(), f.run.Review)
	}
}

func TestReviewChangesRequestedGoesBackToTheWorker(t *testing.T) {
	f := newReviewFix(t)
	f.set(t, "echo 'rename foo to bar'; exit 10")
	round := f.run.Round
	if !f.r.reviewStage(f.run) || f.run.State != Working || f.run.Round != round+1 || f.run.JudgeRounds != 1 {
		t.Fatalf("state %s round %d judge rounds %d", f.run.State, f.run.Round, f.run.JudgeRounds)
	}
	if f.run.Review.State != reviewChanges || !strings.Contains(strings.Join(f.run.History, "\n"), "review changes requested: rename foo to bar") {
		t.Errorf("history %v review %+v", f.run.History, f.run.Review)
	}
	if !strings.Contains(f.run.Unsent+strings.Join(f.run.History, ""), "rename foo to bar") {
		t.Errorf("the output tail reaches the worker")
	}
	// the same round limit as a judge REJECT
	f2 := newReviewFix(t)
	f2.set(t, "exit 10")
	f2.run.JudgeRounds = cfgInt(f2.r.Store, "judge_rounds_max") - 1
	if !f2.r.reviewStage(f2.run) || f2.run.State != Failed || !strings.HasPrefix(f2.run.FailReason, "review changes requested") {
		t.Errorf("the round limit fails the run: %s %q", f2.run.State, f2.run.FailReason)
	}
}

func TestReviewInfrastructureFailureRetriedOnceThenHeld(t *testing.T) {
	for name, body := range map[string]string{"exit": "exit 3", "timeout": "sleep 20"} {
		t.Run(name, func(t *testing.T) {
			f := newReviewFix(t)
			f.set(t, body)
			if err := f.s.SetCfg("review_timeout_s", "1"); err != nil {
				t.Fatal(err)
			}
			if !f.r.reviewStage(f.run) || f.run.State != Gated || !strings.Contains(f.run.MergeHold, "retried next pass") || f.run.Review.State != reviewRetry {
				t.Fatalf("first failure: %s %q %+v", f.run.State, f.run.MergeHold, f.run.Review)
			}
			if !f.r.reviewStage(f.run) || f.run.State != Held || !strings.HasPrefix(f.run.MergeHold, gateInfraFailure) || f.run.Review.State != reviewInfra {
				t.Fatalf("second failure: %s %q %+v", f.run.State, f.run.MergeHold, f.run.Review)
			}
			if f.runs() != 2 || !infraHeld(f.run) || waiting(f.run) {
				t.Errorf("ran %d times; infra hold %v", f.runs(), infraHeld(f.run))
			}
		})
	}
}

func TestReviewWaitIsVisibleWhileItRuns(t *testing.T) {
	f := newReviewFix(t)
	f.set(t, "exit 0")
	var seen *Run
	sh := f.r.Tools.Sh
	f.r.Tools.Sh = func(dir string, d time.Duration, env []string, argv ...string) (int, string) {
		if len(argv) > 0 && argv[0] == "bash" && strings.Contains(strings.Join(argv, " "), "review-count") {
			seen, _ = f.s.Run("T-0001")
		}
		return sh(dir, d, env, argv...)
	}
	f.r.reviewStage(f.run)
	if seen == nil || seen.Review == nil || seen.Review.State != reviewRunning || seen.Review.Since == "" || seen.Flow == nil || seen.Flow.State != FlowReview {
		t.Fatalf("the saved run while the command runs: %+v", seen)
	}
	if f.run.Flow != nil {
		t.Errorf("the flow ends with the review: %+v", f.run.Flow)
	}
	tr := &ObsTask{Events: []Event{{TS: "2026-12-10T10:00:00Z", Event: "pr.flow", Data: map[string]any{"state": FlowReview}}}}
	if st, note := obsTaskState(tr, time.Now(), false); st != "review" || !strings.Contains(note, "2026-12-10T10:00:00Z") {
		t.Errorf("task list state %s %q", st, note)
	}
	tr.Events = append(tr.Events, Event{TS: "2026-12-10T10:30:00Z", Event: "pr.flow", Data: map[string]any{"state": ""}})
	if st, _ := obsTaskState(tr, time.Now(), false); st == "review" {
		t.Error("the review ended")
	}
}

func TestProjectReviewIsOwnerReserved(t *testing.T) {
	r, _ := testRunner(t, "")
	r.Env.Actor = "some-agent"
	if err := r.SetProjectReview("www", "true"); err == nil || !strings.Contains(err.Error(), "owner") {
		t.Fatalf("an agent sets the review command: %v", err)
	}
	r.Env.Actor = "owner"
	if err := r.SetProjectReview("www", "true"); err != nil {
		t.Fatal(err)
	}
	if cmd, _ := r.readReviewCmd("www"); cmd != "true" {
		t.Errorf("stored %q", cmd)
	}
	if err := r.SetProjectReview("www", ""); err != nil {
		t.Fatal(err)
	}
	if cmd, _ := r.readReviewCmd("www"); cmd != "" {
		t.Errorf("cleared %q", cmd)
	}
	if err := r.SetProjectReview("nope", "true"); err == nil {
		t.Error("an unknown project")
	}
}

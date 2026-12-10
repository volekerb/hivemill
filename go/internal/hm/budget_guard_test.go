package hm

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// sends records the text of every hc send to a session.
func sends(r *Runner) *[]string {
	var out []string
	r.Tools.HC = func(args ...string) (int, string, string) {
		if args[0] == "send" {
			out = append(out, args[len(args)-1])
		}
		return 0, "", ""
	}
	return &out
}

// The task session is warned once at 50% and once at 75% of the task's limit; the run keeps what it sent, so a reload
// (a runner restart) sends nothing again, and a run that is already past both gets only the later one.
func TestBudgetWarnOnceAt50And75(t *testing.T) {
	r, s, run := spentBeforeRetry(t)
	spent := SessionCosts(r.Env.UserHome, []string{"previous"})["previous"]
	limit := func(pct float64) {
		t.Helper()
		if err := s.SetCfg("task_budget_usd", fmt.Sprintf("%.4f", spent*100/pct)); err != nil {
			t.Fatal(err)
		}
	}
	run.Agent, run.Branch = "zz-test-agent", "factory/t-0001"
	putRuns(t, s, run)
	sent := sends(r)

	limit(40) // under 50%: nothing
	if r.overBudget(run) || len(*sent) != 0 {
		t.Fatalf("under 50%%: %v", *sent)
	}
	limit(60)
	if r.overBudget(run) || len(*sent) != 1 || !strings.Contains((*sent)[0], "open or update the PR") || run.BudgetWarnPct != 50 {
		t.Fatalf("at 60%%: %v %d", *sent, run.BudgetWarnPct)
	}
	// a restart: the run is read back from the store
	again, err := s.Run(run.Task)
	if err != nil || again.BudgetWarnPct != 50 {
		t.Fatalf("the warning was not saved: %v %+v", err, again)
	}
	if r.overBudget(again) || len(*sent) != 1 {
		t.Fatalf("the 50%% warning was sent again: %v", *sent)
	}
	limit(80)
	if r.overBudget(again) || len(*sent) != 2 || !strings.Contains((*sent)[1], "Wrap up") || again.BudgetWarnPct != 75 {
		t.Fatalf("at 80%%: %v", *sent)
	}
	again, _ = s.Run(run.Task)
	if r.overBudget(again) || len(*sent) != 2 {
		t.Fatalf("the 75%% warning was sent again: %v", *sent)
	}
	if n := events(t, r, "run.budget_warn"); n != 2 {
		t.Errorf("%d run.budget_warn events", n)
	}

	// a new run already past both thresholds gets the later warning only
	fresh := *run
	fresh.BudgetWarnPct = 0
	if r.overBudget(&fresh) || len(*sent) != 3 || !strings.Contains((*sent)[2], "Wrap up") || fresh.BudgetWarnPct != 75 {
		t.Fatalf("past both: %v", *sent)
	}
	// off: no warning; a run that is not working is not warned
	if err := s.SetCfg("budget_warn_pct", "off"); err != nil {
		t.Fatal(err)
	}
	fresh.BudgetWarnPct = 0
	if r.overBudget(&fresh) || len(*sent) != 3 {
		t.Fatalf("off still warned: %v", *sent)
	}
	if err := s.SetCfg("budget_warn_pct", "50,75"); err != nil {
		t.Fatal(err)
	}
	fresh.State = Judging
	if r.overBudget(&fresh) || len(*sent) != 3 {
		t.Fatalf("a judging run was warned: %v", *sent)
	}
	// the hard stop stays at 100%
	fresh.State = Working
	limit(110)
	if !r.overBudget(&fresh) || fresh.State != Failed || fresh.FailKind != reasonBudget {
		t.Fatalf("over the limit: %s %q %q", fresh.State, fresh.FailReason, fresh.FailKind)
	}
}

// A budget failure keeps its PR open as a draft with a comment naming the spend and the limit: no gh pr close. The
// next run marks it ready again, and a later cancel of the task still closes it.
func TestBudgetFailKeepsPR(t *testing.T) {
	r, s := testRunner(t, "")
	pr := openPRof(1, "factory/t-0001")
	f := newFakePRs(r, pr)
	run := endedRun("T-0001", Failed, pr.URL, 31*time.Minute)
	run.FailReason, run.FailKind = "budget: task sessions across attempts cost an estimated $5.20, over task_budget_usd $5.00", reasonBudget
	putRuns(t, s, run)
	setStatus(t, s, "T-0001", "blocked")
	r.sweepPRs()
	r.sweepPRs()
	if c := f.did("close"); len(c) != 0 {
		t.Fatalf("a budget failure closed its PR: %v", c)
	}
	ready, comment := f.did("ready"), f.did("comment")
	if len(ready) != 1 || !strings.Contains(ready[0], "--undo") || len(comment) != 1 {
		t.Fatalf("want one draft and one comment: %v", f.calls)
	}
	var body string
	for i, c := range f.calls {
		if c[1] == "comment" {
			body = f.inputs[i]
		}
	}
	if !strings.Contains(body, "kept this PR open as a draft") || !strings.Contains(body, "over its limit of $5.00 (task_budget_usd)") ||
		!strings.Contains(body, "hivemill task budget T-0001 USD") {
		t.Fatalf("comment %q", body)
	}
	if n := events(t, r, "pr.closed"); n != 0 {
		t.Errorf("%d pr.closed events", n)
	}

	// the next run of the task marks the PR ready again, once
	f.prs[pr.URL].IsDraft = true
	task, _ := s.Task("T-0001")
	if err := r.undoBudgetDraft(&Run{Task: "T-0001", PRURL: pr.URL}, task); err != nil {
		t.Fatal(err)
	}
	if ready := f.did("ready"); len(ready) != 2 || strings.Contains(ready[1], "--undo") || s.Meta(budgetDraftKey+pr.URL) != "" {
		t.Fatalf("not marked ready: %v", ready)
	}
	if err := r.undoBudgetDraft(&Run{Task: "T-0001", PRURL: pr.URL}, task); err != nil || len(f.did("ready")) != 2 {
		t.Fatalf("marked ready twice: %v %v", err, f.calls)
	}

	// another failure kind is closed as before; a cancel closes a kept PR
	cancelTask(t, s, "T-0001")
	r.sweepPRs()
	if c := f.did("close"); len(c) != 1 || !strings.Contains(c[0], "T-0001 was cancelled") {
		t.Fatalf("cancel did not close the kept PR: %v", f.calls)
	}
}

// A retry needs retry_min_headroom_pct of the task's limit left; a raise of the task's budget restores it.
func TestRetryRefusedUnderHeadroomUntilBudgetRaise(t *testing.T) {
	r, s := spentTasks(t) // $18.30 spent
	if err := s.SetCfg("retry_min_headroom_pct", "33"); err != nil {
		t.Fatal(err)
	}
	setBudget(t, r) // $25: $6.70 left, 26.8%
	_, err := r.Retry("T-0001", "again")
	if err == nil || !strings.Contains(err.Error(), "under retry_min_headroom_pct 33%") ||
		!strings.Contains(err.Error(), "hivemill task budget T-0001 USD") {
		t.Fatal("retry without headroom", err)
	}
	if x, _ := s.Task("T-0001"); x.Status == "todo" || r.retryMark("T-0001").N != 0 {
		t.Fatal("the refusal changed the retry state")
	}
	r.OwnerWords = "raise T-0001's budget to $30"
	if err := r.SetTaskBudget("T-0001", 30); err != nil { // $11.70 left, 39%
		t.Fatal(err)
	}
	if _, err := r.Retry("T-0001", "again"); err != nil {
		t.Fatal("a raise did not restore headroom", err)
	}
	// off: only the hard limit refuses
	if err := s.SetCfg("retry_min_headroom_pct", "off"); err != nil {
		t.Fatal(err)
	}
	if why := r.retryHeadroomReason("T-0002"); why != "" {
		t.Fatal("off still refused", why)
	}
}

// judgeSpent adds a judge session to T-0001 that costs as much as its coding session ("previous").
func judgeSpent(t *testing.T, r *Runner, s *SQLite) float64 {
	t.Helper()
	dir := filepath.Join(r.Env.UserHome, ".claude", "projects", "fixture")
	b, err := os.ReadFile(filepath.Join(dir, "previous.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "judged.jsonl"), []byte(strings.ReplaceAll(string(b), `"r1"`, `"r9"`)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.AddSession(Session{SID: "judged", Task: "T-0001", Role: "judge", Agent: "claude-task-judge-t-0001-r1", Started: nowISO()}); err != nil {
		t.Fatal(err)
	}
	return SessionCosts(r.Env.UserHome, []string{"judged"})["judged"]
}

// The judge's sessions do not count against the task's coding limit.
func TestJudgeCostNotCountedAgainstCodingLimit(t *testing.T) {
	r, s, run := spentBeforeRetry(t)
	coding := SessionCosts(r.Env.UserHome, []string{"previous"})["previous"]
	judge := judgeSpent(t, r, s)
	if judge <= 0 {
		t.Fatal("no judge cost in the fixture")
	}
	if err := s.SetCfg("task_budget_usd", fmt.Sprintf("%.2f", coding+judge/2)); err != nil { // under coding, over coding+judge
		t.Fatal(err)
	}
	if why := r.taskBudgetReason(run.Task); why != "" {
		t.Fatal("judge cost counted against the coding limit:", why)
	}
	if r.overBudget(run) || run.State != Working {
		t.Fatalf("the run failed on judge cost: %s %q", run.State, run.FailReason)
	}
	if sp := r.taskSpendOf(run.Task); sp.Coding != coding || sp.Judge != judge {
		t.Fatalf("spend split %+v, want coding %.2f judge %.2f", sp, coding, judge)
	}
}

// Past judge_budget_usd no further judge starts: the run is held for the owner with the reason, and asked about.
func TestJudgeBudgetStopsFurtherJudges(t *testing.T) {
	r, s, run := spentBeforeRetry(t)
	if err := s.SetCfg("task_budget_usd", "off"); err != nil {
		t.Fatal(err)
	}
	judge := judgeSpent(t, r, s)
	var launched []string
	r.Tools.HC = func(args ...string) (int, string, string) {
		launched = append(launched, strings.Join(args, " "))
		return 0, "", ""
	}
	run.State, run.Agent, run.PRURL, run.Head = Gated, "zz-test-agent", "https://github.com/zz-test/www/pull/1", landHead
	run.Repo, run.Branch, run.Worktree = "zz-test/www", "factory/t-0001", t.TempDir()
	putRuns(t, s, run)
	if err := s.SetCfg("judge_budget_usd", fmt.Sprintf("%.2f", judge*2)); err != nil {
		t.Fatal(err)
	}
	if why := r.judgeBudgetReason(run.Task); why != "" {
		t.Fatal("under the judge budget:", why)
	}
	if err := s.SetCfg("judge_budget_usd", fmt.Sprintf("%.2f", judge/2)); err != nil {
		t.Fatal(err)
	}
	if err := r.StartJudge(run); err != nil {
		t.Fatal(err)
	}
	if run.State != Held || !strings.HasPrefix(run.MergeHold, "judge budget: ") || len(run.Judges) != 0 || run.JudgeHead != "" {
		t.Fatalf("judge started or no hold: %s %q %v", run.State, run.MergeHold, run.Judges)
	}
	for _, c := range launched {
		if strings.Contains(c, "judge") && !strings.HasPrefix(c, "close") && !strings.HasPrefix(c, "kill") {
			t.Fatalf("a judge session was started: %v", launched)
		}
	}
	var q string
	if err := s.db.QueryRow(`SELECT question FROM hm_asks WHERE task='T-0001' AND status='open'`).Scan(&q); err != nil ||
		!strings.Contains(q, "judge_budget_usd") {
		t.Fatalf("no owner question: %v %q", err, q)
	}
	if saved, _ := s.Run(run.Task); saved.State != Held {
		t.Fatalf("hold not saved: %s", saved.State)
	}
	// a second call starts nothing
	if err := r.StartJudge(run); err != nil || len(run.Judges) != 0 || run.State != Held {
		t.Fatalf("second start: %v %v %s", err, run.Judges, run.State)
	}
	// off: no judge budget
	if err := s.SetCfg("judge_budget_usd", "off"); err != nil {
		t.Fatal(err)
	}
	if why := r.judgeBudgetReason(run.Task); why != "" {
		t.Fatal("off still limits the judge:", why)
	}
}

// The kickoff names the task's limit in dollars and asks for a pushed branch before half of it, for the global cap and
// for a task's own, higher budget.
func TestKickoffNamesBudgetCap(t *testing.T) {
	r, s, _ := spentBeforeRetry(t) // the task has an estimated $10 spent already
	if err := s.SetCfg("task_budget_usd", "100"); err != nil {
		t.Fatal(err)
	}
	got := r.kickoffBudgetNote("T-0001")
	for _, w := range []string{"$100.00", "before half of it ($50.00)", "open the PR", "later rounds continue that branch"} {
		if !strings.Contains(got, w) {
			t.Errorf("global cap: %q lacks %q", got, w)
		}
	}
	r.OwnerWords = "raise T-0001's budget to $200"
	if err := r.SetTaskBudget("T-0001", 200); err != nil {
		t.Fatal(err)
	}
	got = r.kickoffBudgetNote("T-0001")
	for _, w := range []string{"$200.00", "before half of it ($100.00)", "open the PR"} {
		if !strings.Contains(got, w) {
			t.Errorf("task override: %q lacks %q", got, w)
		}
	}
	// a retry whose earlier rounds already spent half is told to push now
	r2, s2, _ := spentBeforeRetry(t)
	if err := s2.SetCfg("task_budget_usd", "15"); err != nil {
		t.Fatal(err)
	}
	got = r2.kickoffBudgetNote("T-0001")
	if !strings.Contains(got, "$15.00") || !strings.Contains(got, "open the PR now") || strings.Contains(got, "before half") {
		t.Errorf("past half: %q", got)
	}
}

package hm

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// extendFixture is a task whose one session spent S (a stop 5% over the limit L = S/1.05) in a working run with a branch.
func extendFixture(t *testing.T) (*Runner, *SQLite, *Run, float64) {
	t.Helper()
	r, s, run := spentBeforeRetry(t)
	spent := SessionCosts(r.Env.UserHome, []string{"previous"})["previous"]
	run.Branch, run.Repo = "factory/t-0001", "zz-test/www"
	putRuns(t, s, run)
	set := func(k, v string) {
		t.Helper()
		if err := s.SetCfg(k, v); err != nil {
			t.Fatal(err)
		}
	}
	set("task_budget_usd", strconv.FormatFloat(spent/1.05, 'f', 4, 64))
	set("budget_auto_week_usd", "1000")
	set("budget_auto_ceiling_usd", "1000")
	return r, s, run, spent / 1.05
}

func TestAutoExtensionGrantedWithPR(t *testing.T) {
	r, s, run, limit := extendFixture(t)
	if !r.overBudget(run) || run.State != Failed || !strings.HasPrefix(run.FailReason, "budget: ") {
		t.Fatalf("not stopped on budget: %s %q", run.State, run.FailReason)
	}
	b := r.TaskBudgetOf("T-0001")
	if b == nil || b.By != autoByRunner || b.USD < limit*1.499 || b.USD > limit*1.501 {
		t.Fatalf("budget after the extension: %+v (limit %.4f)", b, limit)
	}
	if used, _ := r.autoExtendUsed(time.Now().Add(-time.Hour)); used < limit*0.499 || used > limit*0.501 {
		t.Fatalf("envelope used %.4f", used)
	}
	// the retry paid for by the extension runs although the headroom rule alone would refuse it
	if why := r.retryHeadroomReason("T-0001"); why == "" {
		t.Fatal("fixture: the headroom rule should refuse this retry without the exemption")
	}
	r.autoExtendRetry("T-0001")
	if task, _ := s.Task("T-0001"); task.Status != "todo" || r.retryMark("T-0001").N != 1 {
		t.Fatalf("not retried in place: %s %+v", task.Status, r.retryMark("T-0001"))
	}
	if !strings.Contains(r.TaskBudgetLine("T-0001"), "raised automatically") {
		t.Fatal(r.TaskBudgetLine("T-0001"))
	}
	// the digest and the boss brief list it
	ds, err := r.BossDecisions(time.Now().Add(-time.Hour))
	if err != nil || len(ds) != 1 || ds[0].Kind != bossKindAutoBudget || !strings.Contains(ds[0].Line(), "runner auto budget extension T-0001") {
		t.Fatalf("decisions: %+v %v", ds, err)
	}
	// a second budget stop is as today: no second extension, and the reason says so
	again, err := s.Run("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	again.State, again.Branch, again.Repo = Working, run.Branch, run.Repo
	dir := filepath.Join(r.Env.UserHome, ".claude", "projects", "fixture")
	body, _ := os.ReadFile(filepath.Join(dir, "previous.jsonl"))
	body = []byte(strings.NewReplacer(`"r1"`, `"r2"`, `"m1"`, `"m2"`).Replace(string(body)))
	if err := os.WriteFile(filepath.Join(dir, "second.jsonl"), body, 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.AddSession(Session{SID: "second", Task: "T-0001", Role: "task", Agent: "new", Started: nowISO()}); err != nil {
		t.Fatal(err)
	}
	putRuns(t, s, again)
	if !r.overBudget(again) || again.State != Failed || !strings.Contains(again.FailReason, "already had its one automatic extension") {
		t.Fatalf("second stop: %s %q", again.State, again.FailReason)
	}
	if b := r.TaskBudgetOf("T-0001"); b.USD > limit*1.501 {
		t.Fatalf("a second extension was granted: %+v", b)
	}
}

func TestAutoExtensionRefusedWithoutPR(t *testing.T) {
	r, _, run, limit := extendFixture(t)
	r.Tools.GH = func(string, ...string) (int, string, string) { return 0, "", "" }
	if !r.overBudget(run) || run.State != Failed || !strings.Contains(run.FailReason, "split the task into smaller tasks or re-plan it") {
		t.Fatalf("no PR: %s %q", run.State, run.FailReason)
	}
	if b := r.TaskBudgetOf("T-0001"); b != nil {
		t.Fatalf("budget raised without a PR: %+v (limit %.2f)", b, limit)
	}
	if r.Store.Meta(autoRetryKey+"T-0001") != "" {
		t.Fatal("a retry is pending")
	}
}

func TestAutoExtensionOffAndEnvelope(t *testing.T) {
	// 0 = off: the stop is exactly as before (no extension, no added text)
	r, s, run, _ := extendFixture(t)
	if err := s.SetCfg("budget_auto_week_usd", "0"); err != nil {
		t.Fatal(err)
	}
	if !r.overBudget(run) || strings.Contains(run.FailReason, "automatic") || strings.Contains(run.FailReason, "split") || r.TaskBudgetOf("T-0001") != nil {
		t.Fatalf("off: %q", run.FailReason)
	}
	// spent: other extensions of the week used the envelope; one older than 7 days does not count
	r, s, run, limit := extendFixture(t)
	if err := s.SetCfg("budget_auto_week_usd", strconv.FormatFloat(limit*0.6, 'f', 4, 64)); err != nil { // needs 0.5 limit
		t.Fatal(err)
	}
	if err := r.Log.Emit(autoExtendEvent, &Run{Task: "T-0002"}, Event{Data: map[string]any{"added": limit * 0.2, "by": autoByRunner}}); err != nil {
		t.Fatal(err)
	}
	if !r.overBudget(run) || !strings.Contains(run.FailReason, "weekly envelope") || r.TaskBudgetOf("T-0001") != nil {
		t.Fatalf("envelope spent: %q", run.FailReason)
	}
}

func TestAutoExtensionNeverAboveCeiling(t *testing.T) {
	r, s, run, limit := extendFixture(t)
	if err := s.SetCfg("budget_auto_ceiling_usd", strconv.FormatFloat(limit*1.2, 'f', 4, 64)); err != nil {
		t.Fatal(err)
	}
	// a 50% raise is cut at the ceiling, and the retry it paid for is not refused by the headroom rule
	if !r.overBudget(run) {
		t.Fatal("not stopped")
	}
	b := r.TaskBudgetOf("T-0001")
	if b == nil || b.USD > limit*1.2+0.01 || b.USD < limit*1.19 {
		t.Fatalf("clipped extension: %+v", b)
	}
	r.autoExtendRetry("T-0001")
	if task, _ := s.Task("T-0001"); task.Status != "todo" {
		t.Fatalf("retry after a clipped extension: %s", task.Status)
	}
	// a task already at the ceiling gets none
	r, s, run, limit = extendFixture(t)
	if err := s.SetCfg("budget_auto_ceiling_usd", strconv.FormatFloat(limit, 'f', 4, 64)); err != nil {
		t.Fatal(err)
	}
	if !r.overBudget(run) || !strings.Contains(run.FailReason, "budget_auto_ceiling_usd") || r.TaskBudgetOf("T-0001") != nil {
		t.Fatalf("at the ceiling: %q", run.FailReason)
	}
}

func TestAutoExtensionKeysAreOwnerOnly(t *testing.T) {
	for _, k := range []string{"budget_auto_week_usd", "budget_auto_extend_pct", "budget_auto_ceiling_usd"} {
		if !BossConfigReserved(k) {
			t.Errorf("%s is not reserved from the boss", k)
		}
		if why := PlannerConfigRefused([]string{k, "100"}); why == "" {
			t.Errorf("the planner may set %s", k)
		}
	}
}

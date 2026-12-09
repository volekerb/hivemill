package hm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// spentTasks is T-0001 and T-0002, both failed after an estimated $18.30, with task_budget_usd 18.
func spentTasks(t *testing.T) (*Runner, *SQLite) {
	t.Helper()
	r, s := testRunner(t, "")
	if _, err := s.db.Exec(`INSERT INTO tasks(id,goal_id,title,spec,acceptance,status) VALUES('T-0002','G-001','other','spec','1. x - cmd:true => 0','in_progress')`); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCfg("task_budget_usd", "18"); err != nil {
		t.Fatal(err)
	}
	// these tests are about the hard limit and the override; the retry headroom is tested in budget_guard_test.go
	if err := s.SetCfg("retry_min_headroom_pct", "off"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(r.Env.UserHome, ".claude", "projects", "fixture")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(sid string, tokens int) {
		line := fmt.Sprintf(`{"type":"assistant","timestamp":"2026-11-27T10:00:00Z","requestId":"%s","message":{"id":"%s","model":"claude-sonnet-5-5","usage":{"output_tokens":%d}}}`, sid, sid, tokens)
		if err := os.WriteFile(filepath.Join(dir, sid+".jsonl"), []byte(line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("probe", 1000000)
	perMillion := SessionCosts(r.Env.UserHome, []string{"probe"})["probe"]
	if perMillion <= 0 {
		t.Fatal("no price for the fixture model")
	}
	for _, id := range []string{"T-0001", "T-0002"} {
		write("s-"+id, int(18.30/perMillion*1e6))
		if err := s.AddSession(Session{SID: "s-" + id, Task: id, Role: "task", Agent: id, Started: time.Now().Format(time.RFC3339)}); err != nil {
			t.Fatal(err)
		}
		if err := s.PutRun(&Run{Task: id, Goal: "G-001", Project: "www", State: Failed, Dispatched: time.Now().Format(time.RFC3339)}); err != nil {
			t.Fatal(err)
		}
	}
	return r, s
}

func setBudget(t *testing.T, r *Runner) {
	t.Helper()
	r.OwnerWords = "raise T-0001's budget to $25"
	if err := r.SetTaskBudget("T-0001", 25); err != nil {
		t.Fatal(err)
	}
}

// test_task_budget_override_allows_only_that_task
func TestTaskBudgetOverrideAllowsOnlyThatTask(t *testing.T) {
	r, s := spentTasks(t)
	setBudget(t, r)
	if _, err := r.Retry("T-0001", "again"); err != nil {
		t.Fatal("the raised task may not retry", err)
	}
	if r.overBudget(&Run{Task: "T-0001", State: Working}) {
		t.Fatal("the mid-run stop ignored the task's own budget")
	}
	if _, err := r.Retry("T-0002", "again"); err == nil || !strings.Contains(err.Error(), "$18.30, over task_budget_usd $18.00") {
		t.Fatal("another task was not stopped", err)
	}
	if got := s.Cfg("task_budget_usd"); got != "18" {
		t.Fatal("global limit changed", got)
	}
	if err := s.SetCfg("task_budget_usd", "40"); err != nil {
		t.Fatal(err)
	}
	if limit, own, _ := r.taskLimit("T-0001"); limit != 40 || own != nil {
		t.Fatal("an override lowered the limit", limit)
	}
	for _, usd := range []float64{40, 25, -1} {
		if err := r.SetTaskBudget("T-0001", usd); err == nil {
			t.Fatal("accepted an amount that raises nothing", usd)
		}
	}
	if err := s.SetCfg("task_budget_usd", "18"); err != nil {
		t.Fatal(err)
	}
	r.OwnerWords = "owner decision"
	if err := r.SetTaskBudget("T-0001", 20); err == nil {
		t.Fatal("a second budget lowered the first")
	}
	if err := r.SetTaskBudget("T-0002", 18.2); err != nil {
		t.Fatal(err)
	}
	if why := r.taskBudgetReason("T-0002"); !strings.Contains(why, "the task's own budget $18.20") {
		t.Fatal("spend over the task's own budget not stopped", why)
	}
}

// test_task_budget_override_keeps_cost_history
func TestTaskBudgetOverrideKeepsCostHistory(t *testing.T) {
	r, s := spentTasks(t)
	history := func() string {
		sess, err := s.Sessions("T-0001")
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(sess, SessionCosts(r.Env.UserHome, []string{"s-T-0001"}))
	}
	before := history()
	setBudget(t, r)
	if after := history(); after != before {
		t.Fatalf("history changed: %s -> %s", before, after)
	}
}

// test_task_budget_override_emits_event_and_alert
func TestTaskBudgetOverrideEmitsEventAndAlert(t *testing.T) {
	r, s := spentTasks(t)
	setBudget(t, r)
	var detail string
	if err := s.db.QueryRow(`SELECT detail FROM events WHERE entity_id='T-0001' AND action='budget'`).Scan(&detail); err != nil || !strings.Contains(detail, "$25.00") {
		t.Fatal("no event", detail, err)
	}
	for path, want := range map[string]string{r.Log.Path: `"task.budget"`, r.Env.AlertLog(): "hivemill-task-budget: T-0001 budget set to $25.00"} {
		if b, err := os.ReadFile(path); err != nil || !strings.Contains(string(b), want) {
			t.Fatalf("%s lacks %s: %s %v", path, want, b, err)
		}
	}
}

// test_usage_halt_ignores_task_budget_override
func TestUsageHaltIgnoresTaskBudgetOverride(t *testing.T) {
	r, _ := spentTasks(t)
	setBudget(t, r)
	if _, err := r.Retry("T-0001", "again"); err != nil {
		t.Fatal(err)
	}
	reading := fmt.Sprintf(`{"five_hour_pct": "10", "seven_day_pct": "96", "updated_at": %d}`, time.Now().Unix())
	if err := os.WriteFile(filepath.Join(r.Env.UserHome, ".claude", "usage-limits.json"), []byte(reading), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.Start("T-0001"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "7d at 96%") {
		t.Fatal("the weekly usage halt did not stop the task", err)
	}
}

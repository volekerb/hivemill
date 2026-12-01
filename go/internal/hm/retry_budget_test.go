package hm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func spentBeforeRetry(t *testing.T) (*Runner, *SQLite, *Run) {
	t.Helper()
	r, s := testRunner(t, "")
	now := time.Now()
	run := &Run{Task: "T-0001", Goal: "G-001", Project: "www", State: Working, Dispatched: now.Format(time.RFC3339)}
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCfg("task_budget_usd", "1"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddSession(Session{SID: "previous", Task: run.Task, Role: "task", Agent: "old", Started: now.Add(-time.Hour).Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(r.Env.UserHome, ".claude", "projects", "fixture")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "previous.jsonl"), []byte(`{"type":"assistant","timestamp":"2026-11-27T10:00:00Z","requestId":"r1","message":{"id":"m1","model":"claude-sonnet-5-5","usage":{"input_tokens":10,"output_tokens":1000000}}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if cost := SessionCosts(r.Env.UserHome, []string{"previous"})["previous"]; cost <= 1 {
		t.Fatalf("fixture estimate %.4f must exceed cap", cost)
	}
	return r, s, run
}

func TestTaskBudgetIncludesPreviousAttempts(t *testing.T) {
	r, _, run := spentBeforeRetry(t)
	if !r.overBudget(run) || run.State != Failed || !strings.Contains(run.FailReason, "budget") {
		t.Fatal("previous attempt ignored", run.State, run.FailReason)
	}
}

func TestTaskBudgetRefusesRestartBeforeLaunch(t *testing.T) {
	r, s, run := spentBeforeRetry(t)
	run.State = Failed
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	launched := false
	r.Tools.HC = func(...string) (int, string, string) { launched = true; return 0, "{}", "" }
	if err := r.Start(run.Task); err == nil || !strings.Contains(err.Error(), "task_budget_usd") {
		t.Fatal("spent task started", err)
	}
	if launched {
		t.Fatal("consulted session tools before refusing spent task")
	}
}

func TestTaskBudgetOverrideAndTaskIsolation(t *testing.T) {
	r, s, _ := spentBeforeRetry(t)
	if why := r.taskBudgetReason("T-9999"); why != "" {
		t.Fatal("another task charged", why)
	}
	if err := s.SetCfg("task_budget_usd", "100"); err != nil {
		t.Fatal(err)
	}
	if why := r.taskBudgetReason("T-0001"); why != "" {
		t.Fatal("raised budget did not unblock", why)
	}
	if err := s.SetCfg("task_budget_usd", "off"); err != nil {
		t.Fatal(err)
	}
	if why := r.taskBudgetReason("T-0001"); why != "" {
		t.Fatal(why)
	}
}

func TestTaskBudgetRefusesRetryWithoutConsumingAttempt(t *testing.T) {
	r, s, run := spentBeforeRetry(t)
	run.State = Failed
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	before, _ := s.Task(run.Task)
	if _, err := r.Retry(run.Task, "try again"); err == nil || !strings.Contains(err.Error(), "task_budget_usd") {
		t.Fatal(err)
	}
	after, _ := s.Task(run.Task)
	if after.Status != before.Status || r.retryMark(run.Task).N != 0 {
		t.Fatal("refusal changed retry state", after.Status, r.retryMark(run.Task))
	}
}

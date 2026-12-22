package hm

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestModelDefaults56: the task model is Sonnet 5.6; the risk, planner and boss models are Opus 5.6.
func TestModelDefaults56(t *testing.T) {
	for key, want := range map[string]string{
		"model":         "claude-sonnet-5-6",
		"risk_model":    "claude-opus-5-6",
		"planner_model": "claude-opus-5-6",
		"boss_model":    "claude-opus-5-6",
	} {
		if got := Defaults[key]; got != want {
			t.Errorf("Defaults[%s] = %q, want %q", key, got, want)
		}
	}
}

// Test56SessionCountsTowardTaskBudget: a session on a 5.6 model has a nonzero transcript cost, and that cost is the
// coding spend the task budget check reads.
func Test56SessionCountsTowardTaskBudget(t *testing.T) {
	for i, model := range []string{"claude-opus-5-6", "claude-sonnet-5-6"} {
		t.Run(model, func(t *testing.T) {
			r, s := testRunner(t, "")
			dir := filepath.Join(r.Env.UserHome, ".claude", "projects", "fixture")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			sid := fmt.Sprintf("s56-%d", i)
			line := fmt.Sprintf(`{"type":"assistant","timestamp":"2026-12-22T10:00:00Z","requestId":"r-%s","message":{"id":"m-%s","model":"%s","usage":{"input_tokens":1000,"output_tokens":1000000}}}`, sid, sid, model)
			if err := os.WriteFile(filepath.Join(dir, sid+".jsonl"), []byte(line+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			cost := SessionCosts(r.Env.UserHome, []string{sid})[sid]
			if cost <= 0 {
				t.Fatalf("%s session cost = %v, want > 0", model, cost)
			}
			if err := s.AddSession(Session{SID: sid, Task: "T-0001", Role: "task", Agent: "T-0001", Model: model, Started: time.Now().Format(time.RFC3339)}); err != nil {
				t.Fatal(err)
			}
			sp := r.taskSpendOf("T-0001")
			if sp.err != nil {
				t.Fatal(sp.err)
			}
			if sp.Coding != cost || sp.Judge != 0 {
				t.Fatalf("task spend = %+v, want coding %v", sp, cost)
			}
			if err := s.SetCfg("task_budget_usd", fmt.Sprintf("%g", cost/2)); err != nil {
				t.Fatal(err)
			}
			if err := s.SetCfg("retry_min_headroom_pct", "off"); err != nil {
				t.Fatal(err)
			}
			if why := r.taskBudgetReason("T-0001"); why == "" {
				t.Fatalf("a %s session over the task budget did not stop the task", model)
			}
		})
	}
}

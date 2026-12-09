package main

import (
	"strings"
	"testing"
)

// The boss's own decisions (owner 2026-12-09): no owner words, a reason, the owner informed.
func TestBossBudgetOwnDecision(t *testing.T) {
	c, db := standingCLI(t)
	if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES('boss','boss','live')"); err != nil {
		t.Fatal(err)
	}
	cfg := func(k string) string {
		var v string
		_ = db.QueryRow("SELECT value FROM hm_config WHERE key=?", k).Scan(&v)
		return v
	}
	decisions := func() int {
		var n int
		if err := db.QueryRow("SELECT count(*) FROM events WHERE action='boss-decision' AND actor='boss'").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	refused := func(want string, args ...string) {
		t.Helper()
		before := cfg("task_budget_usd")
		code, _, errs := c.run("", args...)
		if code != 3 || !strings.Contains(errs, want) {
			t.Fatalf("%v: exit %d %q, want 3 with %q", args, code, errs, want)
		}
		if cfg("task_budget_usd") != before {
			t.Fatalf("%v: a refused call changed task_budget_usd", args)
		}
	}
	c.ok("config", "boss_budget_max_usd", "30") // the owner's ceiling (the default is 40)
	t.Setenv("FACTORY_AGENT", "boss")
	c.run(`{"session_id":"sid-1"}`, "run", "hook-session")

	// owner words that do not name the key or value still do not fit, and point at --reason
	c.run(`{"session_id":"sid-1","prompt":"change boss settings to control budget, set it on your own"}`, "boss", "hook")
	refused("--reason", "config", "task_budget_usd", "18", "--owner-words", "change boss settings to control budget, set it on your own")
	// at or below boss_budget_max_usd (30 here): no owner words, a reason, an alert
	c.ok("config", "task_budget_usd", "18", "--reason", "the queue's tasks need longer sessions")
	if cfg("task_budget_usd") != "18" || decisions() != 1 {
		t.Fatalf("task_budget_usd %q, decisions %d", cfg("task_budget_usd"), decisions())
	}
	c.ok("config", "task_budget_usd", "30", "--reason=at the ceiling")
	if cfg("task_budget_usd") != "30" || decisions() != 2 {
		t.Fatalf("task_budget_usd %q, decisions %d", cfg("task_budget_usd"), decisions())
	}
	var alert string
	if err := db.QueryRow("SELECT detail FROM events WHERE action='boss-decision' ORDER BY id DESC LIMIT 1").Scan(&alert); err != nil ||
		alert != "boss set task_budget_usd 18 -> 30: at the ceiling" {
		t.Fatalf("decision text %q %v", alert, err)
	}
	// above the ceiling, off, or without a reason: the owner's words as before
	refused("boss_budget_max_usd", "config", "task_budget_usd", "31", "--reason", "x")
	refused("is the owner's", "config", "task_budget_usd", "off", "--reason", "x")
	refused("is the owner's", "config", "task_budget_usd", "0", "--reason", "x")
	refused("--reason", "config", "task_budget_usd", "20")
	// the ceiling itself and the other budgets stay the owner's
	refused("is the owner's", "config", "boss_budget_max_usd", "100", "--reason", "x")
	refused("is the owner's", "config", "weekly_budget_usd", "10", "--reason", "x")
	refused("is the owner's", "config", "project_daily_budget_usd", "10", "--reason", "x")
	// lowering is always allowed, also from above the ceiling
	t.Setenv("FACTORY_AGENT", "")
	c.ok("config", "task_budget_usd", "50")
	t.Setenv("FACTORY_AGENT", "boss")
	c.ok("config", "task_budget_usd", "40", "--reason", "lower")
	if cfg("task_budget_usd") != "40" {
		t.Fatal(cfg("task_budget_usd"))
	}
	c.ok("config", "task_budget_usd", "5", "--reason", "back to normal")

	// one task's budget up to the ceiling
	out := c.ok("task", "budget", "T-0001", "25", "--reason", "a long migration")
	if !strings.Contains(out, `T-0001 budget: $25.00 per-task, set by boss, reason: "a long migration"`) {
		t.Fatal(out)
	}
	if code, _, errs := c.run("", "task", "budget", "T-0002", "31", "--reason", "x"); code != 3 || !strings.Contains(errs, "boss_budget_max_usd") {
		t.Fatalf("task budget above the ceiling: %d %s", code, errs)
	}
	// the planner sets no budget, with or without a reason
	t.Setenv("FACTORY_AGENT", "planner")
	if code, _, _ := c.run("", "config", "task_budget_usd", "18", "--reason", "x"); code == 0 {
		t.Fatal("the planner set task_budget_usd")
	}
	if code, _, _ := c.run("", "task", "budget", "T-0002", "18", "--reason", "x"); code == 0 {
		t.Fatal("the planner set a task budget")
	}
}

func TestBossMergeOwnDecisionCLI(t *testing.T) {
	c, db := standingCLI(t)
	if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES('boss','boss','live')"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_AGENT", "boss")
	if code, _, errs := c.run("", "merge", "T-0001"); code != 3 || !strings.Contains(errs, "--owner-words") || !strings.Contains(errs, "--reason") {
		t.Fatalf("without words or reason: %d %s", code, errs)
	}
	// with a reason the gate lets it through to the runner (which has no run here)
	if code, _, errs := c.run("", "merge", "T-0001", "--reason", "evidence checked"); code == 3 || !strings.Contains(errs, "no run for T-0001") {
		t.Fatalf("with a reason: %d %s", code, errs)
	}
	t.Setenv("FACTORY_AGENT", "planner")
	if code, _, errs := c.run("", "merge", "T-0001", "--reason", "evidence checked"); code != 3 {
		t.Fatalf("planner merge: %d %s", code, errs)
	}
}

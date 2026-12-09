package main

import (
	"fmt"
	"strings"
	"testing"
)

// test_task_budget_override_requires_owner_words
func TestTaskBudgetOverrideRequiresOwnerWords(t *testing.T) {
	c, db := standingCLI(t)
	c.ok("config", "task_budget_usd", "18")
	if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES('boss','boss','live')"); err != nil {
		t.Fatal(err)
	}
	const ask = "raise T-0001's budget to $25"
	refused := func(stderr string, args ...string) {
		t.Helper()
		code, _, errs := c.run("", append([]string{"task", "budget", "T-0001"}, args...)...)
		if code != 3 || !strings.Contains(errs, stderr) {
			t.Fatalf("%v: exit %d %q, want 3 with %q", args, code, errs, stderr)
		}
		var n int
		if err := db.QueryRow("SELECT count(*) FROM hm_task_budget").Scan(&n); err != nil || n != 0 {
			t.Fatal("a refused call set a budget", args, n, err)
		}
	}
	refused("needs --owner-words", "25")
	refused("needs --owner-words", "25", "--owner-words", "  ")
	for _, role := range []string{"planner", "director", "task"} {
		t.Setenv("FACTORY_AGENT", role)
		refused("", "25")
		refused("", "25", "--owner-words", ask)
	}
	t.Setenv("FACTORY_AGENT", "boss")
	c.run(`{"session_id":"sid-1"}`, "run", "hook-session")
	say := func(prompt string) {
		c.run(fmt.Sprintf(`{"session_id":"sid-1","prompt":%q}`, prompt), "boss", "hook")
	}
	refused("is the owner's", "25")
	refused("", "25", "--owner-words", ask) // never typed by the owner
	for words, why := range map[string]string{
		"do not raise T-0001's budget to $25": "not just a request",
		"raise T-0002's budget to $25":        "name T-0002",
		"raise T-0001's budget to $20":        "name $20",
	} {
		say(words)
		refused(why, "25", "--owner-words", words)
	}
	say("do not raise T-0001's budget to $25")
	refused("whole latest message", "25", "--owner-words", ask)
	say(ask + strings.Repeat(" ", 2000) + "no, wait")
	refused("too long", "25", "--owner-words", ask)
	const low = "raise T-0001's budget to $18" // not a raise: refused before the owner is told anything
	say(low)
	if code, _, errs := c.run("", "task", "budget", "T-0001", "18", "--owner-words", low); code != 1 || !strings.Contains(errs, "only raises") {
		t.Fatal("not a raise", code, errs)
	}
	say("I typed this already " + ask) // a lead-in that cannot turn the request around; the boss quotes the request
	out := c.ok("task", "budget", "T-0001", "25", "--owner-words", ask)
	if !strings.Contains(out, "T-0001 budget: $25.00 per-task, set by owner (via boss)") {
		t.Fatal(out)
	}
	// one message sets one budget, also after the owner's own later raise
	t.Setenv("FACTORY_AGENT", "")
	c.ok("task", "budget", "T-0001", "40", "--owner-words", "raise it to 40")
	if code, _, errs := c.run("", "task", "budget", "T-0001", "30", "--owner-words", "x"); code != 1 || !strings.Contains(errs, "only raises") {
		t.Fatal("a raise lowered the limit", code, errs)
	}
	t.Setenv("FACTORY_AGENT", "boss")
	code, _, errs := c.run("", "task", "budget", "T-0001", "25", "--owner-words", ask)
	if code != 3 || !strings.Contains(errs, "already used") {
		t.Fatal("a spent message was used again", code, errs)
	}
}

// test_task_budget_override_shown_in_status
func TestTaskBudgetOverrideShownInStatus(t *testing.T) {
	c, db := standingCLI(t)
	c.ok("config", "task_budget_usd", "18")
	for _, id := range []string{"T-0001", "T-0002"} {
		if _, err := db.Exec("INSERT INTO hm_runs(task,state,data,updated) VALUES(?,'failed',?,'')", id,
			fmt.Sprintf(`{"task":%q,"state":"failed"}`, id)); err != nil {
			t.Fatal(err)
		}
	}
	c.ok("task", "budget", "T-0001", "$25", "--owner-words", "raise T-0001's budget to $25")
	own := `budget: $25.00 per-task, set by owner, owner words: "raise T-0001's budget to $25"`
	global := "budget: $18.00 global (task_budget_usd)"
	for _, verb := range [][]string{{"task", "show"}, {"run", "status"}} {
		for id, want := range map[string]string{"T-0001": own, "T-0002": global} {
			if out := c.ok(verb[0], verb[1], id); !strings.Contains(out, want) {
				t.Fatalf("%v %s lacks %q: %s", verb, id, want, out)
			}
		}
	}
	if out := c.ok("run", "status"); strings.Count(out, "budget:") != 1 || !strings.Contains(out, own) {
		t.Fatal(out)
	}
}

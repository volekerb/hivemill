package main

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestBossResumeNeedsOwnerWords(t *testing.T) {
	c, home := standalone(t)
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, role := range []string{"boss", "planner"} {
		if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES(?,?,'live')", role, role); err != nil {
			t.Fatal(err)
		}
	}
	drain := func() string {
		var v string
		_ = db.QueryRow("SELECT value FROM hm_config WHERE key='meta:drain'").Scan(&v)
		return v
	}
	t.Setenv("FACTORY_AGENT", "boss")
	c.ok("drain")
	if code, _, errs := c.run("", "resume"); code != 3 || !strings.Contains(errs, "--owner-words") {
		t.Fatalf("resume without the owner's words: %d %s", code, errs)
	}
	if code, _, errs := c.run("", "resume", "--owner-words", "please resume the factory"); code != 3 || !strings.Contains(errs, "not in what the owner typed") {
		t.Fatalf("resume on words the owner never typed: %d %s", code, errs)
	}
	// the owner types in the boss pane: the SessionStart hook names the session, the prompt hook records the words
	c.run(`{"session_id":"sid-1"}`, "run", "hook-session")
	if code, out, _ := c.run(`{"session_id":"sid-1","hook_event_name":"UserPromptSubmit","prompt":"OK, please resume the factory now"}`, "boss", "hook"); code != 0 || !strings.Contains(out, "additionalContext") {
		t.Fatalf("boss hook: %d %s", code, out)
	}
	if code, _, errs := c.run("", "resume", "--owner-words", "please resume the factory"); code != 0 {
		t.Fatalf("resume with the owner's words: %d %s", code, errs)
	}
	if drain() == "on" {
		t.Fatal("resume with the owner's words left the drain on")
	}
	// the same gate holds the owner-reserved config keys and the boss commands
	if code, _, _ := c.run("", "config", "max_seven_day_pct", "99"); code != 3 {
		t.Fatalf("boss set the usage halt without the owner's words: %d", code)
	}
	if code, _, _ := c.run("", "config", "max_concurrent", "3"); code != 0 {
		t.Fatalf("boss could not set a queue knob: %d", code)
	}
	if _, _, errs := c.run("", "upstream", "status", "T-0001"); strings.Contains(errs, "only the planner or the owner") {
		t.Fatalf("boss refused upstream: %s", errs)
	}
	if code, _, _ := c.run("", "boss", "start"); code != 3 {
		t.Fatalf("boss started a boss: %d", code)
	}
	// only the boss carries the owner's words
	t.Setenv("FACTORY_AGENT", "planner")
	if code, _, errs := c.run("", "ask", "list", "--owner-words", "please resume the factory"); code != 3 || !strings.Contains(errs, "the boss's") {
		t.Fatalf("planner with --owner-words: %d %s", code, errs)
	}
	t.Setenv("FACTORY_AGENT", "boss")
	if out := c.ok("brief"); !strings.Contains(out, "state: drain off") {
		t.Fatalf("brief: %q", out)
	}
}

func TestBossOwnerWordsBoundToCommand(t *testing.T) {
	for _, c := range []struct {
		args  []string
		words string
		ok    bool
	}{
		{[]string{"resume"}, "what's open in the queue?", false},
		{[]string{"resume"}, "ok, resume the factory", true},
		{[]string{"release", "promote"}, "looks good to me", false},
		{[]string{"release", "promote"}, "promote the release", true},
		{[]string{"task", "requeue", "T-0001"}, "that one looks fine", false},
		{[]string{"task", "requeue", "T-0001"}, "requeue T-0001", true},
		{[]string{"config", "max_seven_day_pct", "90"}, "please resume the factory", false},
		{[]string{"config", "max_seven_day_pct", "90"}, "set the weekly cap to 90", true},
		{[]string{"project", "gate", "app"}, "investigate why the app is slow", false},
		{[]string{"project", "gate", "app"}, "the gate makes me happy", false},
		{[]string{"project", "gate", "app"}, "change the gate of app-web", false},
		{[]string{"project", "gate", "app"}, "Change the gate of app.", true},
		{[]string{"project", "gate", "app"}, "change the gate of app.web", false},
		{[]string{"project", "gate", "app"}, "change the gate of web.app", false},
		{[]string{"project", "gate", "app"}, "change the gate of app. Thanks", true},
		{[]string{"project", "gate", "app.web"}, "change the gate of app.web", true},
		{[]string{"project", "gate", "gate-svc"}, "how is gate-svc doing?", false},
		{[]string{"project", "gate", "gate-svc"}, "Look at gate-svc. gate-svc keeps failing", false},
		{[]string{"project", "gate", "gate-svc"}, "change the gate of gate-svc", true},
		{[]string{"project", "checks", "app", "--check", "make lint"}, "change the gate of app", false},
		{[]string{"project", "checks", "app", "--check", "make lint"}, "set the required checks of app", true},
		{[]string{"project", "checks", "app", "--check", "make lint"}, "the CI checks of app keep failing", false},
		{[]string{"project", "checks", "app", "--check", "make lint"}, "the required checks of app keep failing", false},
		{[]string{"project", "checks", "app", "--clear"}, "clear the required checks of app", true},
		{[]string{"project", "checks", "app", "--clear=false", "--check", "true"}, "clear the required checks of app", false},
		{[]string{"project", "checks", "app", "--clear"}, "add make lint to the required checks of app", false},
		{[]string{"project", "checks", "app", "--check", "--clear", "--check", "rm -rf x"}, "clear the required checks of app", false},
		{[]string{"project", "checks", "app", "--clear"}, "it's clear the required checks of app are slow", false},
		{[]string{"project", "checks", "app", "--check", "make lint"}, "what did the last update to the required checks of app do?", false},
		{[]string{"project", "checks", "app", "--check", "make lint"}, "OK, add make lint to the required checks of app", true},
		{[]string{"project", "checks", "app", "--check", "make lint"}, "the required checks of app make every build slow", false},
		{[]string{"project", "checks", "app", "--clear"}, "please don't remove the required checks of app", false},
		{[]string{"project", "checks", "app", "--check", "make lint"}, "the required checks of app don't add anything", false},
	} {
		if got := ownerWordsFit(c.args, c.words) == ""; got != c.ok {
			t.Errorf("%v %q: fit %v, want %v", c.args, c.words, got, c.ok)
		}
	}
	c, home := standalone(t)
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES('boss','boss','live')"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_AGENT", "boss")
	c.ok("drain")
	c.run(`{"session_id":"sid-1"}`, "run", "hook-session")
	c.run(`{"session_id":"sid-1","prompt":"what's open in the queue?"}`, "boss", "hook")
	if code, _, errs := c.run("", "resume", "--owner-words", "what's open in the queue?"); code != 3 || !strings.Contains(errs, "say it explicitly") {
		t.Fatalf("resume on an unrelated quote: %d %s", code, errs)
	}
	c.run(`{"session_id":"sid-1","prompt":"set max_seven_day_pct to 90"}`, "boss", "hook")
	if code, _, errs := c.run("", "config", "max_seven_day_pct", "90", "--owner-words", "set max_seven_day_pct to 90"); code != 0 {
		t.Fatalf("config on the owner's words: %d %s", code, errs)
	}
}

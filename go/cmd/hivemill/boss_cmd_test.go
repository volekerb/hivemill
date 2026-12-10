package main

import (
	"database/sql"
	"encoding/json"
	"os"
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
	for _, k := range []string{"budget_auto_week_usd", "budget_auto_extend_pct", "budget_auto_ceiling_usd"} {
		if code, _, _ := c.run("", "config", k, "100"); code != 3 {
			t.Fatalf("boss set %s without the owner's words: %d", k, code)
		}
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

// gateRetryFixture is a factory with T-0001 held on a timed-out local gate at an open PR's head and a boss agent. say
// has the owner type a message in the boss pane; take reads T-0001's run state and puts a retried run back on hold.
func gateRetryFixture(t *testing.T) (c cli, db *sql.DB, say func(string), take func() string) {
	t.Helper()
	c, home := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "gate retry fixture")
	c.ok("task", "add", "--goal", "G-001", "--title", "gate retry fixture", "--spec", "s", "--acceptance", "1. works - cmd:true => exit 0")
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, role := range []string{"boss", "planner"} {
		if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES(?,?,'live')", role, role); err != nil {
			t.Fatal(err)
		}
	}
	head := strings.Repeat("a", 40)
	held := `{"Task":"T-0001","Project":"www","State":"held","PRURL":"https://github.com/zz-test/www/pull/1","LocalCI":{"head":"` + head + `","rc":124,"tail":"","timed_out":true}}`
	reset := func() {
		if _, err := db.Exec("INSERT OR REPLACE INTO hm_runs(task,state,data,updated) VALUES('T-0001','held',?,'now')", held); err != nil {
			t.Fatal(err)
		}
	}
	reset()
	bin := t.TempDir()
	gh := "#!/bin/sh\n[ \"$1 $2\" = 'pr view' ] || exit 99\nprintf '{\"number\":1,\"state\":\"OPEN\",\"headRefOid\":\"" + head + "\"}\\n'\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(gh), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FACTORY_AGENT", "boss")
	c.run(`{"session_id":"sid-1"}`, "run", "hook-session")
	say = func(said string) {
		t.Helper()
		in, _ := json.Marshal(map[string]string{"session_id": "sid-1", "hook_event_name": "UserPromptSubmit", "prompt": said})
		if code, out, _ := c.run(string(in), "boss", "hook"); code != 0 || !strings.Contains(out, "additionalContext") {
			t.Fatalf("boss hook: %d %s", code, out)
		}
	}
	take = func() string {
		var v string
		_ = db.QueryRow("SELECT state FROM hm_runs WHERE task='T-0001'").Scan(&v)
		if v == "gated" {
			reset()
		}
		return v
	}
	return c, db, say, take
}

func TestBossGateRetryWithOwnerWords(t *testing.T) {
	c, db, say, take := gateRetryFixture(t)
	for _, words := range []string{"gate retry T-0001", "please retry the gate of t-0001."} {
		say("OK, " + words)
		if code, _, errs := c.run("", "gate", "retry", "t-0001", "--owner-words", words); code != 0 {
			t.Fatalf("boss gate retry on %q: %d %s", words, code, errs)
		}
		var status string
		if err := db.QueryRow("SELECT status FROM tasks WHERE id='T-0001'").Scan(&status); err != nil || status != "in_review" {
			t.Fatalf("on %q the task is %q: %v", words, status, err)
		}
		if s := take(); s != "gated" {
			t.Fatalf("on %q the gate was not retried: %s", words, s)
		}
		// one message, one retry: the gate timed out again, and the boss may not retry it on the same words
		if code, _, errs := c.run("", "gate", "retry", "T-0001", "--owner-words", words); code != 3 || !strings.Contains(errs, "already used") {
			t.Fatalf("second retry on %q: %d %s", words, code, errs)
		}
	}
}

func TestBossGateRetryNeedsOwnerWords(t *testing.T) {
	c, _, say, take := gateRetryFixture(t)
	say("gate retry T-0001")
	if code, _, errs := c.run("", "gate", "retry", "T-0001"); code != 3 || !strings.Contains(errs, "gate retry T-0001 is the owner's") {
		t.Fatalf("boss gate retry without the owner's words: %d %s", code, errs)
	}
	if code, _, errs := c.run("", "gate", "retry", "T-0001", "--owner-words", "retry the gate of T-0001 now"); code != 3 || !strings.Contains(errs, "not in what the owner typed") {
		t.Fatalf("boss gate retry on words the owner never typed: %d %s", code, errs)
	}
	say("thanks")
	if code, _, errs := c.run("", "gate", "retry", "T-0001", "--owner-words", "gate retry T-0001"); code != 3 || !strings.Contains(errs, "typed again") {
		t.Fatalf("boss gate retry on words the owner typed before another message: %d %s", code, errs)
	}
	if s := take(); s != "held" {
		t.Fatalf("a refused retry changed the run: %s", s)
	}
}

// TestBossGateRetryOwnReason: the boss retries a held gate on its own with --reason, once per head; the planner may not.
func TestBossGateRetryOwnReason(t *testing.T) {
	c, _, _, take := gateRetryFixture(t)
	t.Setenv("FACTORY_AGENT", "planner")
	if code, _, _ := c.run("", "gate", "retry", "T-0001", "--reason", "runner out of disk"); code == 0 {
		t.Fatal("the planner retried a gate")
	}
	t.Setenv("FACTORY_AGENT", "boss")
	if code, _, errs := c.run("", "gate", "retry", "T-0001", "--reason", "runner out of disk"); code != 0 {
		t.Fatalf("boss gate retry with --reason: %d %s", code, errs)
	}
	if s := take(); s != "gated" {
		t.Fatalf("the gate was not retried: %s", s)
	}
	if code, _, errs := c.run("", "gate", "retry", "T-0001", "--reason=again"); code != 3 || !strings.Contains(errs, "already retried") {
		t.Fatalf("second boss retry of one head: %d %s", code, errs)
	}
}

func TestBossGateRetryWordsNameTask(t *testing.T) {
	c, _, say, take := gateRetryFixture(t)
	for _, words := range []string{"gate retry T-0002", "gate retry T-00012", "look at the gate of T-0001", "the gate of T-0001 timed out again", "retry T-0001 T-0002"} {
		say(words)
		if code, _, errs := c.run("", "gate", "retry", "T-0001", "--owner-words", words); code != 3 || !strings.Contains(errs, "do not ask for this command") {
			t.Fatalf("boss gate retry of T-0001 on %q: %d %s", words, code, errs)
		}
	}
	// the quote is a part of the message: the whole message must ask for this retry
	for _, said := range []string{"retry the gate of T-0001 and T-0002", "don't retry the gate of T-0001 yet"} {
		say(said)
		if code, _, errs := c.run("", "gate", "retry", "T-0001", "--owner-words", "retry the gate of T-0001"); code != 3 || !strings.Contains(errs, "whole message") {
			t.Fatalf("boss gate retry of T-0001 quoted from %q: %d %s", said, code, errs)
		}
	}
	if s := take(); s != "held" {
		t.Fatalf("a refused retry changed the run: %s", s)
	}
	for _, c := range []struct {
		id, words string
		ok        bool
	}{
		{"T-0001", "gate retry T-0001", true},
		{"T-0001", "retry the gate of T-0001", true},
		{"t-0001", "OK, please retry the gate of t-0001.", true},
		{"T-0001", "rerun T-0001's checks", true},
		{"T-0001", "please requeue T-0001", false},
		{"T-0001", "retry T-0001", false},
		{"T-0001", "cancel the gate retry of T-0001", false},
		{"T-0001", "the gate retry of T-0001 failed again", false},
		{"T-0001", "T-0001: retry or drop it?", false},
		{"T-0001", "gate retry T-0002", false},
		{"T-0001", "gate retry T-00012", false},
		{"T-0001", "gate retry XT-0001", false},
		{"T-0001", "gate retry T-0001 and T-0002", false},
		{"T-0001", "retry T-0001,T-0002", false},
		{"T-0001", "retry T-0002 T-0001", false},
		{"T-0001", "gate retry", false},
		{"T-0001", "the gate of T-0001 timed out again", false},
		{"T-0001", "don't retry the gate of T-0001", false},
		{"T-0001", "what happened to the gate of T-0001?", false},
	} {
		if got := ownerWordsFit([]string{"gate", "retry", c.id}, c.words) == ""; got != c.ok {
			t.Errorf("gate retry %s on %q: fits %v, want %v", c.id, c.words, got, c.ok)
		}
	}
}

func TestOwnerWordsFitProjectReview(t *testing.T) {
	args := []string{"project", "review", "www", "--cmd", "true"}
	if why := ownerWordsFit(args, "set the review command of www"); why != "" {
		t.Errorf("words that ask for it: %s", why)
	}
	for _, words := range []string{"change the gate of www", "don't set the review of www", "set the review of app"} {
		if ownerWordsFit(args, words) == "" {
			t.Errorf("%q must not set the review command", words)
		}
	}
}

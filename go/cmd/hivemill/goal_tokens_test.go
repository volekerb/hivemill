package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoalTokensCachedCLI(t *testing.T) {
	c, home := standalone(t)
	c.ok("project", "add", "sample", "--repo", "example/sample", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "sample", "--title", "goal")
	if out := c.ok("goal", "tokens", "G-001"); !strings.Contains(out, "no tally yet") {
		t.Fatal(out)
	}
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	raw := `{"computed_at":"2026-11-01T10:00:00Z","goals":{"G-001":{"input":100,"output":20,"cache_read":5000,"cache_write_5m":7,"cache_write_1h":3,"estimated_usd":0.125,"unpriced_requests":1}},"unattributed":{"input":42}}`
	if _, err := db.Exec("INSERT INTO hm_config(key,value) VALUES('meta:goal_token_snapshot',?)", raw); err != nil {
		t.Fatal(err)
	}
	out := c.ok("goal", "tokens", "G-001")
	for _, want := range []string{"G-001 tally: 130 tokens", "cache_read: 5000 (printed apart", "cache_write_5m: 7", "cache_write_1h: 3", "model-priced estimate: $0.125000 (1 unpriced requests)", "unattributed: 42 tokens", "cached 2026-11-01"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %s", want, out)
		}
	}
	if code, _, _ := c.run("", "goal", "tokens", "G-999"); code == 0 {
		t.Fatal("unknown goal accepted")
	}
	for _, args := range [][]string{{"goal", "tokens"}, {"goal", "tokens", "G-001", "extra"}} {
		if code, _, _ := c.run("", args...); code != 2 {
			t.Fatal(args, code)
		}
	}
	if _, err := db.Exec("UPDATE goals SET org='cursor' WHERE id='G-001'"); err != nil {
		t.Fatal(err)
	}
	if out := c.ok("goal", "tokens", "G-001"); !strings.Contains(out, "agent-hours") || strings.Contains(out, "tally:") {
		t.Fatal(out)
	}
	if _, err := db.Exec("UPDATE goals SET org='claude' WHERE id='G-001'; UPDATE hm_config SET value='invalid' WHERE key='meta:goal_token_snapshot'"); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := c.run("", "goal", "tokens", "G-001"); code == 0 {
		t.Fatal("corrupt cache accepted")
	}
}

func TestGoalTokensCostCLI(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	c, home := standalone(t)
	c.ok("project", "add", "sample", "--repo", "example/sample", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "sample", "--title", "goal")
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO tasks(id,goal_id,title,spec,acceptance,status,created,updated) VALUES('T-0001','G-001','t','spec','1. x - cmd:true => 0','todo','2026-11-01T10:00:00Z','2026-11-01T10:00:00Z');
		INSERT INTO hm_sessions(sid,task,role,started) VALUES('s1','T-0001','task','2026-11-01T10:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if out := c.ok("goal", "tokens", "G-001"); !strings.Contains(out, "no tally yet") {
		t.Fatal("an unpriced session is no tally:", out)
	}
	line := `{"type":"assistant","timestamp":"2026-11-01T10:00:00Z","requestId":"r1","message":{"id":"m1","model":"claude-sonnet-5-5","usage":{"input_tokens":1000000,"output_tokens":0}}}`
	p := filepath.Join(user, ".claude", "projects", "p", "s1.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := c.ok("goal", "tokens", "G-001")
	for _, want := range []string{"G-001 cost: $", "from 1 priced sessions", "  T-0001: $", "(1 of 1 sessions priced)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %s", want, out)
		}
	}
	if strings.Contains(out, "no tally yet") || strings.Contains(out, "cost: $0.00") {
		t.Fatal(out)
	}
}

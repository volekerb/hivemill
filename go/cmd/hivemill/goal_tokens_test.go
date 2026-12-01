package main

import (
	"database/sql"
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

package main

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoalTokenLimitCLI(t *testing.T) {
	c, home := standalone(t)
	c.ok("project", "add", "sample", "--repo", "example/sample", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "sample", "--title", "goal")
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, role := range []string{"director", "lead"} {
		if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES(?,?,'live')", role, role); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("FACTORY_AGENT", "director")
	c.ok("goal", "edit", "G-001", "--token-limit", "5000")
	if out := c.ok("goal", "show", "G-001"); !strings.Contains(out, "token limit: 5000 tokens (advisory)") {
		t.Fatal(out)
	}
	t.Setenv("FACTORY_AGENT", "lead")
	if code, _, _ := c.run("", "goal", "edit", "G-001", "--token-limit", "9"); code != 3 {
		t.Fatal("lead authorized", code)
	}
	var n int
	if err := db.QueryRow("SELECT token_limit FROM goals WHERE id='G-001'").Scan(&n); err != nil || n != 5000 {
		t.Fatal(n, err)
	}
	t.Setenv("FACTORY_AGENT", "director")
	for _, args := range [][]string{{"goal", "edit", "G-001"}, {"goal", "edit", "G-001", "--token-limit", "-1"}, {"goal", "edit", "G-001", "--token-limit", "bad"}} {
		if code, _, _ := c.run("", args...); code != 2 {
			t.Fatal(args, code)
		}
	}
	c.ok("goal", "edit", "G-001", "--token-limit", "0")
	if out := c.ok("goal", "show", "G-001"); strings.Contains(out, "token limit") {
		t.Fatal(out)
	}
}

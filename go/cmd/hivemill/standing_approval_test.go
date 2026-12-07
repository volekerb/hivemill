package main

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func standingCLI(t *testing.T) (cli, *sql.DB) {
	t.Helper()
	c, home := standalone(t)
	c.ok("project", "add", "sample", "--repo", "example/sample", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "sample", "--title", "goal")
	for _, title := range []string{"one", "two", "three"} {
		c.ok("task", "add", "--goal", "G-001", "--title", title, "--spec", "spec", "--acceptance", "1. passes - cmd:true => exit 0")
	}
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, role := range []string{"planner", "task", "director"} {
		if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES(?,?,'live')", role, role); err != nil {
			t.Fatal(err)
		}
	}
	return c, db
}

func TestStandingApprovalRecordCLI(t *testing.T) {
	c, _ := standingCLI(t)
	words := "I approve the G-001 chain T-0001,T-0002 once"
	out := c.ok("goal", "approve", "G-001", "--tasks", "T-0001,t-0002", "--words", words)
	if !strings.Contains(out, "standing approval #1 recorded for G-001: T-0001,T-0002 (by owner)") {
		t.Fatal(out)
	}
	show := c.ok("goal", "show", "G-001")
	if !strings.Contains(show, "Standing approvals (1):") || !strings.Contains(show, `#1 T-0001,T-0002 by owner at `) || !strings.Contains(show, `"`+words+`"`) {
		t.Fatal(show)
	}
	for _, args := range [][]string{
		{"goal", "approve", "G-001", "--tasks", "T-0001"},              // no words
		{"goal", "approve", "G-001", "--words", "approve"},             // no tasks
		{"goal", "approve", "--tasks", "T-0001", "--words", "approve"}, // no goal
	} {
		if code, _, _ := c.run("", args...); code != 2 {
			t.Fatal(args, code)
		}
	}
	if code, _, errs := c.run("", "goal", "approve", "G-001", "--tasks", "T-0404", "--words", "approve"); code != 3 || !strings.Contains(errs, "no task T-0404") {
		t.Fatal(code, errs)
	}
}

func TestStandingApprovalOwnerOnlyCLI(t *testing.T) {
	c, db := standingCLI(t)
	for _, actor := range []string{"planner", "task", "director"} {
		t.Setenv("FACTORY_AGENT", actor)
		code, _, errs := c.run("", "goal", "approve", "G-001", "--tasks", "T-0001", "--words", "approve G-001 T-0001")
		if code != 3 || errs == "" || (actor == "director" && !strings.Contains(errs, "owner's alone")) {
			t.Fatalf("%s: exit %d %q", actor, code, errs)
		}
	}
	t.Setenv("FACTORY_AGENT", "planner") // the planner may read it
	if out := c.ok("goal", "show", "G-001"); strings.Contains(out, "Standing approvals") {
		t.Fatal(out)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM hm_standing_approvals").Scan(&n); err != nil || n != 0 {
		t.Fatalf("a refused caller wrote %d records (%v)", n, err)
	}
}

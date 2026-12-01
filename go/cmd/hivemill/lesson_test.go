package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLessonCLIReadsWithoutChangingRecords(t *testing.T) {
	c, home := standalone(t)
	if code, out, err := c.run("", "lesson", "list", "--json"); code != 0 || strings.TrimSpace(out) != "[]" {
		t.Fatalf("fresh: %d %s %s", code, out, err)
	}
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fixture, err := os.ReadFile("../../internal/hm/testdata/lessons.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(string(fixture)); err != nil {
		t.Fatal(err)
	}
	for _, actor := range []string{"owner", "fixture-worker", "fixture-planner"} {
		role := "coder"
		if actor == "fixture-planner" {
			role = "planner"
		}
		if _, err = db.Exec("INSERT OR REPLACE INTO agents(name,role,status) VALUES(?,?,'live')", actor, role); err != nil {
			t.Fatal(err)
		}
		t.Setenv("FACTORY_AGENT", actor)
		for _, args := range [][]string{{"lesson", "show", "L-001"}, {"lesson", "show", "L-001", "--json"}, {"lesson", "list", "--status", "verified", "--role", "qa", "--json"}} {
			code, out, errs := c.run("", args...)
			if code != 0 || !strings.Contains(out, "Keep failures visible") {
				t.Fatalf("%s %v: %d %s %s", actor, args, code, out, errs)
			}
		}
		if actor != "owner" {
			if code, _, _ := c.run("", "lesson", "verify", "L-001"); code != 3 {
				t.Fatal("worker mutation allowed", actor, code)
			}
		}
	}
	var status string
	var recurrence int
	if err = db.QueryRow("SELECT status,recurrences FROM lessons WHERE id='L-001'").Scan(&status, &recurrence); err != nil || status != "verified" || recurrence != 2 {
		t.Fatal("record changed", status, recurrence, err)
	}
}

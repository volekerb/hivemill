package main

import (
	"database/sql"
	"factory/go/internal/hm"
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

func TestLessonCLIChangesAndTextInputs(t *testing.T) {
	c, home := standalone(t)
	code, out, errs := c.run("rule from stdin", "lesson", "add", "--title", "A lesson", "--roles", "all", "--rule-file", "-")
	if code != 0 || strings.TrimSpace(out) != "L-001" {
		t.Fatalf("add %d %s %s", code, out, errs)
	}
	c.ok("lesson", "edit", "L-001", "--what", "observed", "--source", "M1")
	if code, _, _ := c.run("x", "lesson", "edit", "L-001", "--what-file", "-", "--rule-file", "-"); code == 0 {
		t.Fatal("double stdin accepted")
	}
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("UPDATE lessons SET status='applied' WHERE id='L-001'"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "evidence.txt")
	if err = os.WriteFile(path, []byte("verified by observation"), 0600); err != nil {
		t.Fatal(err)
	}
	c.ok("lesson", "verify", "L-001", "--evidence-file", path)
	c.ok("lesson", "reopen", "L-001", "--reason", "repeat", "--source", "M2")
	var status, rule, sources string
	var recurrence int
	if err = db.QueryRow("SELECT status,rule,sources,recurrences FROM lessons WHERE id='L-001'").Scan(&status, &rule, &sources, &recurrence); err != nil || status != "open" || rule != "rule from stdin" || sources != "M1,M2" || recurrence != 1 {
		t.Fatal(status, rule, sources, recurrence, err)
	}
	if _, err = db.Exec("INSERT INTO agents(name,role,status) VALUES('fixture-lead','lead','live')"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_AGENT", "fixture-lead")
	c.ok("lesson", "edit", "L-001", "--title", "Revised")
	if code, _, _ := c.run("", "lesson", "verify", "L-001", "--evidence", "x"); code != 3 {
		t.Fatal("lead verification not refused", code)
	}
}

func TestLessonCLILinkApplyUsesMergeEvidence(t *testing.T) {
	c, home := standalone(t)
	c.ok("project", "add", "www", "--repo", "example/project", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "goal")
	c.ok("task", "add", "--goal", "G-001", "--title", "task", "--spec", "spec", "--acceptance", "1. proof - cmd:true => exit 0")
	c.ok("lesson", "add", "--title", "lesson", "--roles", "all", "--rule", "rule")
	c.ok("lesson", "link", "L-001", "--task", "T-0001", "--via", "cli")
	if code, _, _ := c.run("", "lesson", "apply", "L-001"); code == 0 {
		t.Fatal("unmerged task applied")
	}
	s, err := hm.OpenSQLite(filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.PutRun(&hm.Run{Task: "T-0001", State: hm.Merged, PRURL: "https://github.com/example/project/pull/12", Merged: "2026-12-01T10:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	c.ok("lesson", "apply", "L-001", "--note", "confirmed merge")
	c.ok("lesson", "verify", "L-001", "--evidence", "observed")
	d, err := s.Lesson("L-001")
	if err != nil || d.Status != "verified" || d.LinkCount != 1 {
		t.Fatal(d, err)
	}
}

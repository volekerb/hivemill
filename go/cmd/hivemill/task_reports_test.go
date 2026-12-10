package main

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// T-2307: a task session runs the read-only reports the worker guard admits, and never their side-effect flags or a
// mutating subcommand.
func TestTaskSessionReadOnlyReports(t *testing.T) {
	c, home := standalone(t)
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	t.Setenv("FACTORY_AGENT", "owner")
	c.ok("project", "add", "sample", "--repo", "example/sample", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "sample", "--title", "goal")
	for _, role := range []string{"task", "coder"} {
		if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES(?,?,'live')", role, role); err != nil {
			t.Fatal(err)
		}
		t.Setenv("FACTORY_AGENT", role)
		for _, args := range [][]string{
			{"report"}, {"waste"}, {"waste", "--since", "7d"}, {"digest", "--json"}, {"spend", "polling"},
			{"run", "status"}, {"goal", "show", "G-001"}, {"goal", "tokens", "G-001"},
		} {
			if code, out, errs := c.run("", args...); code != 0 {
				t.Errorf("%s %v: code %d %s %s", role, args, code, out, errs)
			}
		}
		for _, args := range [][]string{
			{"waste", "--alert"}, {"digest", "--send"}, {"digest", "-send=true"}, {"goal", "close", "G-001"},
			{"goal", "new", "--project", "sample", "--title", "x"}, {"run", "stop", "T-0001"}, {"drain"},
			{"branches", "prune"}, {"branches"}, // T-2406: only branches audit is admitted
		} {
			if code, _, errs := c.run("", args...); code != 3 || !strings.Contains(errs, "is for the owner or the director") {
				t.Errorf("%s %v: code %d %s", role, args, code, errs)
			}
		}
	}
	// T-2406: the owner admitted the read-only branches audit (it needs a reachable remote, so only the gate is run here)
	if !taskReadOnly([]string{"branches", "audit"}) || taskReadOnly([]string{"branches", "prune"}) {
		t.Error("taskReadOnly must admit branches audit and no other branches form")
	}
}

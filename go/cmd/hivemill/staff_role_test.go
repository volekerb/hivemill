package main

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestStaffRoleCannotOperateFactory(t *testing.T) {
	c, home := standalone(t)
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES('fixture-staff','staff-engineer','live')"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_AGENT", "fixture-staff")
	for _, args := range [][]string{
		{"config", "max_concurrent", "99"}, {"goal", "new", "--title", "forbidden"},
		{"task", "add", "--goal", "G-001", "--title", "forbidden", "--spec", "x"},
		{"run", "T-0001"}, {"retry", "T-0001"}, {"planner", "start"},
		{"verdict", "T-0001", "--pass"}, {"judge", "T-0001", "--merge"}, {"spawn", "coder"},
	} {
		if code, _, errs := c.run("", args...); code != 3 {
			t.Fatalf("%v: %d %s", args, code, errs)
		}
	}
	var n int
	for _, query := range []string{"SELECT count(*) FROM goals WHERE title='forbidden'", "SELECT count(*) FROM tasks WHERE title='forbidden'", "SELECT count(*) FROM config WHERE key='max_concurrent' AND value='99'"} {
		if err := db.QueryRow(query).Scan(&n); err != nil || n != 0 {
			t.Fatal("denied command changed state", n, err)
		}
	}
}

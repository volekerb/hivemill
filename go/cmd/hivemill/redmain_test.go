package main

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestRedMainFixCLI(t *testing.T) {
	c, home := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "fixture")
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`INSERT INTO tasks(id,goal_id,title,status,created,updated) VALUES('T-0001','G-001','fix','todo','t','t')`,
		`INSERT INTO config(key,value) VALUES('red_main:zz-test/www','{"sha":"abc"}')`,
	} {
		if _, err = db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	out := c.ok("redmain", "fix", "ZZ-TEST/WWW", "t-0001")
	if !strings.Contains(out, "T-0001 may merge") {
		t.Fatal(out)
	}
	var task string
	if err = db.QueryRow(`SELECT json_extract(value,'$.task') FROM config WHERE key='red_main:zz-test/www'`).Scan(&task); err != nil || task != "T-0001" {
		t.Fatal(task, err)
	}
	if code, _, _ := c.run("", "redmain", "fix", "zz-test/www"); code != 2 {
		t.Fatal(code)
	}
	if code, _, _ := c.run("", "redmain", "fix", "zz-test/www", "T-9999"); code != 3 {
		t.Fatal(code)
	}
}

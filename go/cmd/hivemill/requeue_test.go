package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestTaskRequeueCLI(t *testing.T) {
	c, home := standalone(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "fixture")
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`INSERT INTO tasks(id,goal_id,title,spec,acceptance,status,created,updated) VALUES('T-0001','G-001','fixture','spec','1. works - cmd:true => exit 0','cancelled','t','t')`); err != nil {
		t.Fatal(err)
	}
	c.ok("task", "requeue", "t-0001", "--note", "resume after repair")
	var note string
	if err = db.QueryRow(`SELECT json_extract(value,'$.note') FROM hm_config WHERE key='meta:retry:T-0001'`).Scan(&note); err != nil || note != "resume after repair" {
		t.Fatal(note, err)
	}
	var status string
	if err = db.QueryRow("SELECT status FROM tasks WHERE id='T-0001'").Scan(&status); err != nil || status != "todo" {
		t.Fatal(status, err)
	}
	if code, _, _ := c.run("", "task", "requeue"); code != 2 {
		t.Fatal(code)
	}
}

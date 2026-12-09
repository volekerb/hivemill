package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"factory/go/internal/hm"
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

func TestTaskAddRefileRefusesMergedPR(t *testing.T) {
	c, s, _ := runFixture(t)
	bin := t.TempDir()
	script := `#!/bin/sh
case "$2" in
list) echo https://github.com/zz-test/www/pull/7 ;;
view) echo '{"number":7,"state":"MERGED"}' ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	putRun(t, s, &hm.Run{Task: "T-0001", State: hm.Failed})
	code, _, errs := c.run("", "task", "add", "--goal", "G-001", "--title", "again", "--spec", "s",
		"--acceptance", "1. a - cmd:true => exit 0", "--refile-of", "T-0001")
	if code != 3 || !strings.Contains(errs, "PR #7 already merged: reconcile the task to done, do not retry") {
		t.Fatalf("exit %d %q", code, errs)
	}
	if ts, err := s.Tasks("G-001", ""); err != nil || len(ts) != 2 {
		t.Fatalf("a refused re-file added a task: %d %v", len(ts), err)
	}
}

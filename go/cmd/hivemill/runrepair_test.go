package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func repairCommand(t *testing.T, home, actor string, args ...string) (int, string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = []string{runMainEnv + "=1", "FACTORY_HOME=" + home, "FACTORY_AGENT=" + actor, "PATH=" + os.Getenv("PATH")}
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return exit.ExitCode(), string(out)
}

func TestRunRepairCLIRequiresStoppedDaemonAndOwner(t *testing.T) {
	c, home := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "repair fixture")
	c.ok("task", "add", "--goal", "G-001", "--title", "repair fixture", "--spec", "s", "--acceptance", "1. works - cmd:true => exit 0")
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	bad := `{"Task":"T-0001","State":"working","Round":2,"History":["` + "secret-sentinel\x00tail"
	if _, err := db.Exec("INSERT INTO hm_runs(task,state,data,updated) VALUES('T-0001','working',?,'broken')", bad); err != nil {
		t.Fatal(err)
	}
	run := func(actor string, args ...string) (int, string) {
		t.Helper()
		return repairCommand(t, home, actor, args...)
	}
	for _, actor := range []string{"task", "planner", "director", "boss"} {
		if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES(?,?,'live')", actor, actor); err != nil {
			t.Fatal(err)
		}
		if code, out := run(actor, "run", "repair", "T-0001"); code != 3 || strings.Contains(out, "secret-sentinel") {
			t.Fatalf("actor %s: exit %d %s", actor, code, out)
		}
	}
	locks := filepath.Join(home, "state", "hivemill", "locks")
	if err := os.MkdirAll(locks, 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := os.OpenFile(filepath.Join(locks, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := syscall.Flock(int(l.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if code, out := run("owner", "run", "repair", "T-0001", "--dry-run"); code != 3 || !strings.Contains(out, "stop the daemon") {
		t.Fatalf("held daemon lock: exit %d %s", code, out)
	}
	if err := syscall.Flock(int(l.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if code, out := run("owner", "run", "repair", "T-0001", "--dry-run"); code != 0 || !strings.Contains(out, "dry run: would repair") || strings.Contains(out, "secret-sentinel") {
		t.Fatalf("dry run: exit %d %s", code, out)
	}
	var saved string
	if err := db.QueryRow("SELECT data FROM hm_runs WHERE task='T-0001'").Scan(&saved); err != nil || saved != bad {
		t.Fatal("dry run changed the row", err)
	}
	if code, out := run("owner", "run", "repair", "T-0001"); code != 0 || !strings.Contains(out, "repaired T-0001") {
		t.Fatalf("owner repair: exit %d %s", code, out)
	}
	if code, out := run("owner", "run", "repair", "T-0001"); code != 3 || !strings.Contains(out, "already decodes") {
		t.Fatalf("healthy row: exit %d %s", code, out)
	}
	if code, out := run("planner", "task", "retry", "T-0001"); code != 3 || !strings.Contains(out, "explicit owner retry") {
		t.Fatalf("planner retry: exit %d %s", code, out)
	}
	bin := t.TempDir()
	gh := filepath.Join(bin, "gh")
	if err := os.WriteFile(gh, []byte("#!/bin/sh\n[ \"$1 $2\" = 'pr list' ] || exit 99\nprintf 'CLOSED\\n'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if code, out := run("owner", "task", "retry", "T-0001"); code != 3 || !strings.Contains(out, "CLOSED") {
		t.Fatalf("retry of closed PR: exit %d %s", code, out)
	}
	if err := os.WriteFile(gh, []byte("#!/bin/sh\n[ \"$1 $2\" = 'pr list' ] || exit 99\nprintf 'OPEN\\n'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if code, out := run("owner", "task", "retry", "T-0001"); code != 0 || !strings.Contains(out, "retried: attempt") {
		t.Fatalf("owner retry: exit %d %s", code, out)
	}
	var status string
	var pending int
	if err := db.QueryRow("SELECT status FROM tasks WHERE id='T-0001'").Scan(&status); err != nil || status != "todo" {
		t.Fatal("owner retry did not queue the existing task", status, err)
	}
	if err := db.QueryRow("SELECT coalesce(json_extract(data,'$.RepairPending'),0) FROM hm_runs WHERE task='T-0001'").Scan(&pending); err != nil || pending != 0 {
		t.Fatal("owner retry did not clear the repair hold", pending, err)
	}
	if _, err := os.Stat(filepath.Join(home, "factory.db")); !os.IsNotExist(err) {
		t.Fatal("repair created a legacy-path database", err)
	}
	if code, out := run("owner", "run", "repair", "T-0001", "--unknown"); code != 2 || !strings.Contains(out, "usage:") {
		t.Fatalf("unexpected option: exit %d %s", code, out)
	}
}

func TestRunRepairCLIMissingDatabaseDoesNotCreateOne(t *testing.T) {
	home := t.TempDir()
	if code, out := repairCommand(t, home, "owner", "run", "repair", "T-0001"); code != 3 || !strings.Contains(out, "existing database") {
		t.Fatalf("missing database: exit %d %s", code, out)
	}
	for _, path := range []string{"factory.db", "db/factory.db"} {
		if _, err := os.Stat(filepath.Join(home, path)); !os.IsNotExist(err) {
			t.Fatal("repair created an empty replacement database", path, err)
		}
	}
}

func TestRunRepairCLIVerifiesPullRequestIdentity(t *testing.T) {
	for _, scenario := range []string{"open", "merged", "wrong-number", "wrong-repo", "wrong-branch", "fork", "missing-merge-commit"} {
		t.Run(scenario, func(t *testing.T) {
			c, home := standalone(t)
			c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
			c.ok("goal", "new", "--project", "www", "--title", "repair fixture")
			c.ok("task", "add", "--goal", "G-001", "--title", "repair fixture", "--spec", "s", "--acceptance", "1. works - cmd:true => exit 0")
			db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			bad := `{"Task":"T-0001","State":"ci","PRURL":"https://github.com/zz-test/www/pull/41","History":[` + "\x00tail"
			if _, err := db.Exec("INSERT INTO hm_runs(task,state,data,updated) VALUES('T-0001','ci',?,'broken')", bad); err != nil {
				t.Fatal(err)
			}
			pr := map[string]any{"number": 41, "state": "OPEN", "isCrossRepository": false, "headRefName": "factory/t-0001", "url": "https://github.com/zz-test/www/pull/41"}
			switch scenario {
			case "merged", "missing-merge-commit":
				pr["state"], pr["mergedAt"] = "MERGED", "2026-01-02T01:00:00Z"
				if scenario == "merged" {
					pr["mergeCommit"] = map[string]string{"oid": strings.Repeat("b", 40)}
				}
			case "wrong-number":
				pr["number"] = 42
			case "wrong-repo":
				pr["url"] = "https://github.com/zz-test/other/pull/41"
			case "wrong-branch":
				pr["headRefName"] = "factory/t-0002"
			case "fork":
				pr["isCrossRepository"] = true
			}
			payload, err := json.Marshal(pr)
			if err != nil {
				t.Fatal(err)
			}
			bin := t.TempDir()
			stub := "#!/bin/sh\n[ \"$1 $2\" = 'pr view' ] || exit 99\nprintf '%s\\n' '" + string(payload) + "'\n"
			if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(stub), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			code, out := repairCommand(t, home, "owner", "run", "repair", "T-0001")
			var saved string
			if err := db.QueryRow("SELECT data FROM hm_runs WHERE task='T-0001'").Scan(&saved); err != nil {
				t.Fatal(err)
			}
			accepted := scenario == "open" || scenario == "merged"
			if !accepted {
				if code != 3 || saved != bad {
					t.Fatalf("unverified PR changed the row: exit %d %s", code, out)
				}
				return
			}
			if code != 0 {
				t.Fatalf("verified PR refused: exit %d %s", code, out)
			}
			var status string
			if err := db.QueryRow("SELECT status FROM tasks WHERE id='T-0001'").Scan(&status); err != nil {
				t.Fatal(err)
			}
			want := "blocked"
			if scenario == "merged" {
				want = "done"
			}
			if status != want || saved == bad {
				t.Fatal("verified PR did not settle the recovered task", status)
			}
		})
	}
}

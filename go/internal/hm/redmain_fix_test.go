package hm

import (
	"encoding/json"
	"testing"
)

func TestRedMainFixPermissionsAndAtomicAudit(t *testing.T) {
	r, s := testRunner(t, "owner")
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	seed := `{"sha":"abc","by":"main_ci","since":"before","task":"T-0002"}`
	exec("INSERT INTO config(key,value) VALUES('red_main:zz-test/www',?)", seed)
	for _, role := range []string{"boss", "director", "planner", "task", "coder", "lead", "researcher", "judge"} {
		exec("INSERT INTO agents(name,role,status) VALUES(?,?,'live')", role, role)
		r.Env.Actor = role
		err := r.NameRedMainFix("ZZ-TEST/WWW", "T-0001")
		if (err == nil) != (role == "boss" || role == "director") {
			t.Fatalf("%s: %v", role, err)
		}
	}
	r.Env.AgentSession = true
	for _, actor := range []string{"owner", ""} {
		r.Env.Actor = actor
		if r.NameRedMainFix("zz-test/www", "T-0001") == nil {
			t.Fatal("session claimed owner")
		}
	}
	r.Env.AgentSession = false
	r.Env.Actor = "owner"
	exec("UPDATE config SET value=? WHERE key='red_main:zz-test/www'", seed)
	exec("CREATE TRIGGER reject_fix BEFORE INSERT ON events WHEN NEW.action='red-main-fix-task' BEGIN SELECT RAISE(ABORT,'audit unavailable'); END")
	if r.NameRedMainFix("zz-test/www", "T-0001") == nil {
		t.Fatal("audit failure allowed mutation")
	}
	if s.FactoryCfg("red_main:zz-test/www") != seed {
		t.Fatal("audit failure did not roll back")
	}
	exec("DROP TRIGGER reject_fix")
	if err := r.NameRedMainFix("zz-test/www", "T-0001"); err != nil {
		t.Fatal(err)
	}
	st, red := s.RedMain("zz-test/www")
	if !red || st["task"] != "T-0001" || st["sha"] != "abc" || st["since"] != "before" || st["by"] != "main_ci" {
		t.Fatal(st)
	}
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM events WHERE entity='redmain' AND action='red-main-fix-task'").Scan(&n); err != nil || n != 3 {
		t.Fatal(n, err)
	}
}

func TestRedMainFixInvalidTargetsPreserveFreeze(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, slug, task, record, change string }{
		{"unknown task", "zz-test/www", "T-9999", `{"sha":"a"}`, ""},
		{"wrong repo", "zz-test/other", "T-0001", `{"sha":"a"}`, ""},
		{"done", "zz-test/www", "T-0001", `{"sha":"a"}`, "UPDATE tasks SET status='done'"},
		{"cancelled", "zz-test/www", "T-0001", `{"sha":"a"}`, "UPDATE tasks SET status='cancelled'"},
		{"corrupt", "zz-test/www", "T-0001", `{`, ""},
		{"null", "zz-test/www", "T-0001", `null`, ""},
		{"empty", "zz-test/www", "T-0001", `{}`, ""},
		{"bad slug", "zz-test/www?x", "T-0001", `{"sha":"a"}`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, s := testRunner(t, "owner")
			if _, err := s.db.Exec("INSERT INTO config(key,value) VALUES(?,?)", "red_main:"+c.slug, c.record); err != nil {
				t.Fatal(err)
			}
			if c.change != "" {
				if _, err := s.db.Exec(c.change); err != nil {
					t.Fatal(err)
				}
			}
			if r.NameRedMainFix(c.slug, c.task) == nil {
				t.Fatal("invalid target accepted")
			}
			if got := s.FactoryCfg("red_main:" + c.slug); got != c.record {
				t.Fatal(got)
			}
		})
	}
	r, s := testRunner(t, "owner")
	if r.NameRedMainFix("zz-test/www", "T-0001") == nil {
		t.Fatal("created absent freeze")
	}
	st, _ := s.RedMain("zz-test/www")
	b, _ := json.Marshal(st)
	if string(b) != "null" {
		t.Fatal(string(b))
	}
}

package main

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigCurrentValuesAndReadOnlyListing(t *testing.T) {
	c, home := standalone(t)
	c.ok("config", "max_concurrent", "1")
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	snapshot := func() string {
		t.Helper()
		var native, factory string
		for _, q := range []struct {
			table  string
			target *string
		}{{"hm_config", &native}, {"config", &factory}} {
			if err := db.QueryRow("SELECT json_group_array(json_object('key',key,'value',value)) FROM (SELECT key,value FROM " + q.table + " ORDER BY key)").Scan(q.target); err != nil {
				t.Fatal(err)
			}
		}
		return native + factory
	}
	before := snapshot()
	out := c.ok("config")
	for _, want := range []string{"max_concurrent=1\n", "local_ci_jobs=1\n", "goal_token_tally_s=0\n", "alert_cmd=\n"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in listing", want)
		}
	}
	if out := c.ok("config", "max_concurrent"); out != "1\n" {
		t.Fatal(out)
	}
	if out := c.ok("config", "local_ci_jobs"); out != "1\n" {
		t.Fatal(out)
	}
	if after := snapshot(); after != before {
		t.Fatal("config read changed stored values")
	}
	if code, _, errs := c.run("", "config", "zz_unknown_setting", "1"); code == 0 || !strings.Contains(errs, "unknown key") {
		t.Fatal(code, errs)
	}
	if after := snapshot(); after != before {
		t.Fatal("unknown-key rejection changed config")
	}
}

func TestConfigMutationRequiresPrivilegedRole(t *testing.T) {
	c, home := standalone(t)
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, role := range []string{"task", "coder", "planner", "lead", "director", "boss"} {
		if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES(?,?,'live')", role, role); err != nil {
			t.Fatal(err)
		}
		t.Setenv("FACTORY_AGENT", "owner")
		c.ok("config", "max_concurrent", "2")
		t.Setenv("FACTORY_AGENT", role)
		code, _, errs := c.run("", "config", "max_concurrent", "7")
		privileged := role == "director" || role == "boss" || role == "planner" // the planner has the old boss authority over config
		if privileged && code != 0 || !privileged && code != 3 {
			t.Fatalf("%s: code=%d %s", role, code, errs)
		}
		var value string
		if err := db.QueryRow("SELECT value FROM hm_config WHERE key='max_concurrent'").Scan(&value); err != nil {
			t.Fatal(err)
		}
		want := "2"
		if privileged {
			want = "7"
		}
		if value != want {
			t.Fatalf("%s changed config to %q, want %q", role, value, want)
		}
	}
}

func TestDailyUsageConfigOwnerOnly(t *testing.T) {
	c, home := standalone(t)
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, role := range []string{"planner", "director", "boss", "coder"} {
		if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES(?,?,'live')", role, role); err != nil {
			t.Fatal(err)
		}
		t.Setenv("FACTORY_AGENT", role)
		for _, kv := range [][2]string{{"max_day_pct", "10"}, {"day_start_hour", "9"}} {
			if code, _, errs := c.run("", "config", kv[0], kv[1]); code != 3 {
				t.Fatalf("%s: %d %s", role, code, errs)
			}
		}
	}
	t.Setenv("FACTORY_AGENT", "owner")
	c.ok("config", "max_day_pct", "10")
	if got := c.ok("config", "max_day_pct"); got != "10\n" {
		t.Fatal(got)
	}
	if code, _, _ := c.run("", "config", "max_day_pct", "NaN"); code == 0 {
		t.Fatal("NaN accepted")
	}
	if got := c.ok("config", "max_day_pct"); got != "10\n" {
		t.Fatal("invalid write replaced cap", got)
	}
}

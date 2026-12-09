package main

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"factory/go/internal/hm"
)

// gateHome is a standalone home with project www (gate "make test"), used from the owner's plain shell.
func gateHome(t *testing.T) (cli, string, func() string) {
	t.Helper()
	c, home := standalone(t)
	t.Setenv("FACTORY_AGENT", "")
	t.Setenv("CLAUDECODE", "")
	checkout, _ := gitCheckout(t) // the boss's gate changes pass their dry run in a fresh clone
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", checkout, "--gate", "make test")
	return c, home, func() string { return c.ok("project", "list") }
}

func TestProjectGateReplaces(t *testing.T) {
	c, _, list := gateHome(t)
	c.ok("project", "gate", "www", "--no-check", "--gate", "pnpm build", "--gate", "pnpm test")
	if out := list(); !strings.Contains(out, `gate "pnpm build && pnpm test"`) {
		t.Fatal(out)
	}
	c.ok("project", "gate", "www", "--no-check", "--gate=make check")
	if out := list(); !strings.Contains(out, `gate "make check"`) {
		t.Fatal(out)
	}
}

func TestProjectGateRefusals(t *testing.T) {
	c, home, _ := gateHome(t)
	refused := func(why string, args ...string) {
		t.Helper()
		if code, _, errs := c.run("", args...); code == 0 || !strings.Contains(errs, why) {
			t.Errorf("%v: %d %q, want %q", args, code, errs, why)
		}
		if out := gateOf(t, home); out != "make test" {
			t.Errorf("%v changed the gate to %q", args, out)
		}
	}
	refused("no project nope", "project", "gate", "nope", "--gate", "true")
	refused("empty gate", "project", "gate", "www")
	refused("empty gate", "project", "gate", "www", "--gate", "  ")
	refused("empty gate", "project", "gate", "www", "--gate", "true", "--gate", "")
	refused("usage:", "project", "gate", "www", "true")

	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, role := range []string{"boss", "director", "planner"} {
		if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES(?,?,'live')", role, role); err != nil {
			t.Fatal(err)
		}
		t.Setenv("FACTORY_AGENT", role)
		why := "--owner-words"
		if role == "planner" {
			why = "the planner may run"
		}
		refused(why, "project", "gate", "www", "--gate", "true")
	}
	t.Setenv("FACTORY_AGENT", "") // an unnamed agent session is not the owner's shell
	t.Setenv("CLAUDECODE", "1")
	refused("--owner-words", "project", "gate", "www", "--gate", "true")

	t.Setenv("FACTORY_AGENT", "boss")
	refused("not in what the owner typed", "project", "gate", "www", "--gate", "true", "--owner-words", "change the gate of www")
	c.run(`{"session_id":"sid-1"}`, "run", "hook-session")
	c.run(`{"session_id":"sid-1","hook_event_name":"UserPromptSubmit","prompt":"looks fine. Change the gate of www to true"}`, "boss", "hook")
	refused("do not ask for this command", "project", "gate", "www", "--gate", "true", "--owner-words", "looks fine")
	if code, _, errs := c.run("", "project", "gate", "www", "--gate", "true", "--owner-words", "change the gate of www"); code != 0 {
		t.Fatalf("boss with the owner's words: %d %s", code, errs)
	}
	if got := gateOf(t, home); got != "true" {
		t.Fatalf("gate %q", got)
	}
}

// gateOf reads www's gate_cmd from the DB, whoever the current actor is.
func gateOf(t *testing.T, home string) string {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var cmd string
	if err := db.QueryRow("SELECT gate_cmd FROM projects WHERE id='www'").Scan(&cmd); err != nil {
		t.Fatal(err)
	}
	return cmd
}

func TestProjectGateEvent(t *testing.T) {
	c, home, _ := gateHome(t)
	events := func() (out []string) {
		_ = filepath.WalkDir(home, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.Name() == "events.jsonl" {
				b, _ := os.ReadFile(p)
				for _, l := range strings.Split(string(b), "\n") {
					if strings.Contains(l, `"project.gate_changed"`) {
						out = append(out, l)
					}
				}
			}
			return nil
		})
		return out
	}
	c.run("", "project", "gate", "www", "--gate", "")
	if got := events(); len(got) != 0 {
		t.Fatalf("a refused change emitted %v", got)
	}
	c.ok("project", "gate", "www", "--no-check", "--gate", "make build", "--gate", "make lint")
	got := events()
	if len(got) != 1 {
		t.Fatalf("events %v", got)
	}
	var e hm.Event
	if err := json.Unmarshal([]byte(got[0]), &e); err != nil {
		t.Fatal(err)
	}
	if e.Project != "www" || e.Data["old"] != "make test" || e.Data["new"] != "make build && make lint" {
		t.Errorf("%s", got[0])
	}
}

// Shell payloads belong to the gate-change audit, not the owner notification feed.
func TestProjectGateAlertOmitsPayload(t *testing.T) {
	c, home, _ := gateHome(t)
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES('boss','boss','live')"); err != nil {
		t.Fatal(err)
	}
	c.ok("config", "alert_cmd", "true")
	t.Setenv("FACTORY_AGENT", "boss")
	c.run(`{"session_id":"sid-1"}`, "run", "hook-session")
	c.run(`{"session_id":"sid-1","hook_event_name":"UserPromptSubmit","prompt":"change the gate of www"}`, "boss", "hook")
	const payload = "echo synthetic-private-payload"
	c.ok("project", "gate", "www", "--gate", payload, "--owner-words", "change the gate of www")
	b, err := os.ReadFile(filepath.Join(home, "logs", "alerts.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "hivemill project gate www") || strings.Contains(string(b), payload) {
		t.Fatalf("unexpected owner alert: %s", b)
	}
	found := false
	err = filepath.WalkDir(home, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() != "events.jsonl" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(b), "\n") {
			if !strings.Contains(line, `"boss.owner_words"`) {
				continue
			}
			found = true
			if strings.Contains(line, payload) || !strings.Contains(line, `"command":"project gate www"`) {
				t.Errorf("unexpected approval audit: %s", line)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("missing owner approval audit")
	}
	if got := gateOf(t, home); got != payload {
		t.Fatalf("gate payload changed: %q", got)
	}
}

// `project checks` sets and clears a project's required checks from the owner's shell; an agent is refused.
func TestProjectChecksSetsAndClears(t *testing.T) {
	c, home, _ := gateHome(t)
	c.ok("project", "checks", "www", "--check", "make build", "--check", "make bot-build")
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cmds := func() string {
		var s string
		if err := db.QueryRow(`SELECT required_cmds FROM projects WHERE id='www'`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if got := cmds(); got != "make build\nmake bot-build" {
		t.Fatalf("checks %q", got)
	}
	for _, args := range [][]string{{"project", "checks", "www"}, {"project", "checks", "www", "--clear", "--check", "x"}, {"project", "checks", "nope", "--check", "x"}} {
		if code, _, _ := c.run("", args...); code == 0 {
			t.Errorf("%v: accepted", args)
		}
	}
	t.Setenv("FACTORY_AGENT", "claude-task-t-0001")
	if code, _, errs := c.run("", "project", "checks", "www", "--clear"); code == 0 || !strings.Contains(errs, "owner") {
		t.Errorf("an agent clears the checks: %d %q", code, errs)
	}
	t.Setenv("FACTORY_AGENT", "")
	c.ok("project", "checks", "www", "--clear")
	if got := cmds(); got != "" {
		t.Errorf("cleared checks %q", got)
	}
}

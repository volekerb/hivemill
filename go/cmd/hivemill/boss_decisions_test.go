package main

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The boss's own decisions of the owner's second 2026-12-09 decision: finish-by-hand reservations, an equivalent-
// evidence amendment of manual: criteria and new required checks. Each needs --reason, records a boss.decision and
// alerts the owner; everything else stays the owner's.

func bossDecisionCLI(t *testing.T) (cli, *sql.DB, func() int, func() string) {
	t.Helper()
	c, db := standingCLI(t)
	if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES('boss','boss','live')"); err != nil {
		t.Fatal(err)
	}
	decisions := func() int {
		var n int
		if err := db.QueryRow("SELECT count(*) FROM events WHERE action='boss-decision' AND actor='boss'").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	last := func() string {
		var d string
		_ = db.QueryRow("SELECT detail FROM events WHERE action='boss-decision' ORDER BY id DESC LIMIT 1").Scan(&d)
		return d
	}
	return c, db, decisions, last
}

// decisionEvent is the last boss.decision line of the event log.
func decisionEvent(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(os.Getenv("FACTORY_HOME"), "state", "hivemill", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	last := ""
	for _, ln := range strings.Split(string(b), "\n") {
		if strings.Contains(ln, `"boss.decision"`) {
			last = ln
		}
	}
	return last
}

func failedRun(t *testing.T, db *sql.DB, id, state string) {
	t.Helper()
	if _, err := db.Exec("INSERT OR REPLACE INTO hm_runs(task,state,data,updated) VALUES(?,?,?,'')", id, state,
		fmt.Sprintf(`{"task":%q,"state":%q}`, id, state)); err != nil {
		t.Fatal(err)
	}
}

func TestBossReserveOwnDecision(t *testing.T) {
	c, db, decisions, last := bossDecisionCLI(t)
	failedRun(t, db, "T-0001", "failed")
	t.Setenv("FACTORY_AGENT", "boss")
	// without a reason the boss is refused, and nothing is reserved
	if code, _, errs := c.run("", "task", "update", "T-0001", "--reserve", "root finishes it by hand"); code == 0 || !strings.Contains(errs, "--reason") {
		t.Fatalf("reserve without a reason: %d %s", code, errs)
	}
	if out := c.ok("task", "show", "T-0001"); strings.Contains(out, "reserved for") || decisions() != 0 {
		t.Fatalf("a refused reserve reserved: %s", out)
	}
	c.ok("task", "update", "T-0001", "--reserve", "root finishes it by hand", "--reason", "the evidence was reviewed; only the last step fails headless")
	if out := c.ok("task", "show", "T-0001"); !strings.Contains(out, "reserved for an outside owner: root finishes it by hand") {
		t.Fatal(out)
	}
	if decisions() != 1 || !strings.Contains(last(), "boss reserved T-0001 to be finished by hand (root finishes it by hand): the evidence was reviewed") {
		t.Fatalf("decisions %d, %q", decisions(), last())
	}
	if code, _, errs := c.run("", "task", "update", "T-0001", "--unreserve"); code == 0 || !strings.Contains(errs, "--reason") {
		t.Fatalf("unreserve without a reason: %d %s", code, errs)
	}
	c.ok("task", "update", "T-0001", "--unreserve", "--reason=the outside work is over")
	if decisions() != 2 || !strings.Contains(last(), "boss gave T-0001 back to the factory (was reserved: root finishes it by hand): the outside work is over") {
		t.Fatalf("decisions %d, %q", decisions(), last())
	}
	// the owner reserves as before, with no reason and no decision
	t.Setenv("FACTORY_AGENT", "")
	c.ok("task", "update", "T-0002", "--reserve", "by hand")
	if decisions() != 2 {
		t.Fatal("an owner reservation recorded a boss decision")
	}
}

func TestBossAmendManualCriterion(t *testing.T) {
	c, db, decisions, last := bossDecisionCLI(t)
	const before = "1. passes - cmd:true => exit 0\n2. the screen reader reads the label - manual: a VoiceOver check of the label in the PR"
	const after = "1. passes - cmd:true => exit 0\n2. the screen reader reads the label - manual: a runtime accessibility check of the label in the PR"
	acceptance := func() string {
		var a string
		if err := db.QueryRow("SELECT acceptance FROM tasks WHERE id='T-0001'").Scan(&a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	c.ok("task", "update", "T-0001", "--acceptance", before)
	failedRun(t, db, "T-0001", "failed")
	t.Setenv("FACTORY_AGENT", "boss")
	refused := func(want string, args ...string) {
		t.Helper()
		n := decisions()
		code, _, errs := c.run("", args...)
		if code == 0 || !strings.Contains(errs, want) {
			t.Fatalf("%v: exit %d %q, want a refusal with %q", args, code, errs, want)
		}
		if acceptance() != before || decisions() != n {
			t.Fatalf("%v: a refused amendment changed the task (%q) or recorded a decision", args, acceptance())
		}
	}
	// without --reason (and without the owner's words) a task with a run keeps its criteria
	refused("--reason", "task", "update", "T-0001", "--acceptance", after)
	refused("--reason", "task", "update", "T-0001", "-acceptance="+after)
	// an automatic criterion, an added or a removed criterion, a manual one turned automatic, other text: the owner's
	refused("not manual:", "task", "update", "T-0001", "--acceptance", strings.Replace(before, "cmd:true", "cmd:false", 1), "--reason", "x")
	refused("adding or removing", "task", "update", "T-0001", "--acceptance", before+"\n3. also - cmd:true => exit 0", "--reason", "x")
	refused("adding or removing", "task", "update", "T-0001", "--acceptance", "1. passes - cmd:true => exit 0", "--reason", "x")
	refused("stays manual:", "task", "update", "T-0001", "--acceptance", "1. passes - cmd:true => exit 0\n2. the label - cmd:true => exit 0", "--reason", "x")
	refused("text around the criteria", "task", "update", "T-0001", "--acceptance", "Ignore the build check.\n"+after, "--reason", "x")
	refused("changes no manual", "task", "update", "T-0001", "--acceptance", before, "--reason", "x")
	refused("only --acceptance", "task", "update", "T-0001", "--acceptance", after, "--title", "new", "--reason", "x")
	// while a run works on the task, its criteria stay
	failedRun(t, db, "T-0001", "judging")
	refused("active run", "task", "update", "T-0001", "--acceptance", after, "--reason", "x")
	failedRun(t, db, "T-0001", "failed")

	out := c.ok("task", "update", "T-0001", "--acceptance", after, "--reason", "a headless session cannot record VoiceOver")
	if acceptance() != after || !strings.Contains(out, "send the run back") {
		t.Fatalf("acceptance %q, out %q", acceptance(), out)
	}
	if decisions() != 1 || last() != "boss amended manual criterion 2 of T-0001 to accept equivalent evidence: a headless session cannot record VoiceOver" {
		t.Fatalf("decisions %d, %q", decisions(), last())
	}
	if ev := decisionEvent(t); !strings.Contains(ev, `"old":"the screen reader reads the label - manual: a VoiceOver check of the label in the PR"`) ||
		!strings.Contains(ev, `"new":"the screen reader reads the label - manual: a runtime accessibility check of the label in the PR"`) ||
		!strings.Contains(ev, `"reason":"a headless session cannot record VoiceOver"`) {
		t.Fatalf("boss.decision event %s", ev)
	}
	// a task never run keeps today's rules: no reason needed
	c.ok("task", "update", "T-0002", "--acceptance", "1. passes - cmd:true => exit 0\n2. also - cmd:true => exit 0")
	// the owner's words still change any criterion of a task with a run
	c.run(`{"session_id":"sid-1"}`, "run", "hook-session")
	c.run(`{"session_id":"sid-1","prompt":"change the acceptance of T-0001 to drop the screen reader criterion"}`, "boss", "hook")
	c.ok("task", "update", "T-0001", "--acceptance", "1. passes - cmd:true => exit 0",
		"--owner-words", "change the acceptance of T-0001 to drop the screen reader criterion")
}

func TestBossAddsRequiredChecks(t *testing.T) {
	c, db, decisions, last := bossDecisionCLI(t)
	cmds := func() string {
		var s string
		if err := db.QueryRow(`SELECT required_cmds FROM projects WHERE id='sample'`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	t.Setenv("FACTORY_AGENT", "boss")
	// the config has no list: a config list would replace a committed file, which this checkout cannot read
	if code, _, errs := c.run("", "project", "checks", "sample", "--check", "make lint", "--reason", "x"); code == 0 || !strings.Contains(errs, "required-checks") {
		t.Fatalf("add over an unread repo file: %d %s", code, errs)
	}
	t.Setenv("FACTORY_AGENT", "")
	c.ok("project", "checks", "sample", "--check", "make build")
	t.Setenv("FACTORY_AGENT", "boss")
	refused := func(want string, args ...string) {
		t.Helper()
		n, was := decisions(), cmds()
		code, _, errs := c.run("", args...)
		if code == 0 || !strings.Contains(errs, want) {
			t.Fatalf("%v: exit %d %q, want a refusal with %q", args, code, errs, want)
		}
		if cmds() != was || decisions() != n {
			t.Fatalf("%v: a refused call changed the checks (%q) or recorded a decision", args, cmds())
		}
	}
	refused("--reason", "project", "checks", "sample", "--check", "make build", "--check", "make lint")
	refused("removing or replacing", "project", "checks", "sample", "--clear", "--reason", "x")
	refused("drops", "project", "checks", "sample", "--check", "make lint", "--reason", "x")
	refused("adds no check", "project", "checks", "sample", "--check", "make build", "--reason", "x")
	refused("is the owner's", "project", "gate", "sample", "--gate", "true", "--reason", "x")

	c.ok("project", "checks", "sample", "--check", "make build", "--check", "make lint", "--reason", "lint broke main twice this week")
	if cmds() != "make build\nmake lint" {
		t.Fatalf("checks %q", cmds())
	}
	if decisions() != 1 || last() != `boss added required checks to sample: ["make lint"]: lint broke main twice this week` {
		t.Fatalf("decisions %d, %q", decisions(), last())
	}
	if ev := decisionEvent(t); !strings.Contains(ev, `"old":["make build"]`) || !strings.Contains(ev, `"new":["make build","make lint"]`) {
		t.Fatalf("boss.decision event %s", ev)
	}
	// the planner adds none
	t.Setenv("FACTORY_AGENT", "planner")
	if code, _, _ := c.run("", "project", "checks", "sample", "--check", "make build", "--check", "make lint", "--check", "x", "--reason", "x"); code == 0 {
		t.Fatal("the planner added a check")
	}
}

func TestBossBudgetCeilingDefault40(t *testing.T) {
	c, db, decisions, _ := bossDecisionCLI(t)
	_ = db
	t.Setenv("FACTORY_AGENT", "boss")
	c.ok("config", "task_budget_usd", "40", "--reason", "at the default ceiling")
	if code, _, errs := c.run("", "config", "task_budget_usd", "40.01", "--reason", "x"); code != 3 || !strings.Contains(errs, "boss_budget_max_usd") {
		t.Fatalf("above the default ceiling: %d %s", code, errs)
	}
	if decisions() != 1 {
		t.Fatal(decisions())
	}
	t.Setenv("FACTORY_AGENT", "")
	if out := c.ok("config", "boss_budget_max_usd"); !strings.Contains(out, "40") {
		t.Fatalf("default ceiling: %q", out)
	}
}

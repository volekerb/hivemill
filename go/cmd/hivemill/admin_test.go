package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"factory/go/internal/hm"
)

type cli struct {
	t *testing.T
}

func (c cli) run(stdin string, args ...string) (int, string, string) {
	c.t.Helper()
	var out, errb bytes.Buffer
	code := Main(args, strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

func (c cli) ok(args ...string) string {
	c.t.Helper()
	code, out, errs := c.run("", args...)
	if code != 0 {
		c.t.Fatalf("%v: exit %d\n%s%s", args, code, out, errs)
	}
	return out
}

func standalone(t *testing.T) (cli, string) {
	home := filepath.Join(t.TempDir(), "hivemill")
	t.Setenv("FACTORY_HOME", home)
	t.Setenv("FACTORY_AGENT", "")
	t.Setenv("CLAUDECODE", "") // the owner's shell, also when the tests run inside a Claude Code session
	c := cli{t}
	c.ok("init", "--home", home)
	return c, home
}

func TestInitThenProjectGoalTask(t *testing.T) {
	c, home := standalone(t)
	if out := c.ok("init"); !strings.Contains(out, "checked "+filepath.Join(home, "db", "factory.db")) {
		t.Errorf("second init: %q", out)
	}
	if out := c.ok("init"); !strings.Contains(out, "the boss chat opens in Herdr tab hivemill/boss") {
		t.Errorf("init does not say where the boss chat opens: %q", out)
	}
	repo := t.TempDir()
	if code, _, errs := c.run("", "project", "add", "www", "--repo", "not a repo", "--path", repo); code != 2 || !strings.Contains(errs, "OWNER/NAME") {
		t.Errorf("bad --repo: exit %d %q", code, errs)
	}
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", repo, "--gate", "make test", "--gate", "make lint")
	if out := c.ok("project", "list"); !strings.Contains(out, `www zz-test/www `+repo+` base main gate "make test && make lint"`) {
		t.Errorf("project list: %q", out)
	}
	if code, _, _ := c.run("", "project", "add", "www", "--repo", "zz-test/www", "--path", repo); code != 3 {
		t.Errorf("duplicate project: exit %d, want 3", code)
	}
	if out := c.ok("goal", "new", "--project", "www", "--title", "zz-test goal"); !strings.HasPrefix(out, "G-001 active in www") {
		t.Errorf("goal new: %q", out)
	}
	if out := c.ok("goal", "list"); !strings.Contains(out, "G-001 active") {
		t.Errorf("goal list: %q", out)
	}

	// a criterion without a proof is refused, with the reason, and nothing is stored
	code, _, errs := c.run("", "task", "add", "--goal", "G-001", "--title", "zz-test task", "--spec", "do it", "--acceptance", "1. it works")
	if code != 3 || !strings.Contains(errs, "criterion 1 names no proof") || !strings.Contains(errs, "spec gate FAIL") {
		t.Errorf("unlinted task: exit %d %q", code, errs)
	}
	if out := c.ok("task", "list"); out != "" {
		t.Errorf("refused task was stored: %q", out)
	}
	// --draft stores it as draft
	if out := c.ok("task", "add", "--goal", "G-001", "--title", "zz-test draft", "--acceptance", "1. it works", "--draft"); !strings.Contains(out, "T-0001 draft in G-001") {
		t.Errorf("draft: %q", out)
	}
	// promoting the draft re-lints and is refused
	if code, _, errs := c.run("", "task", "update", "T-0001", "--status", "todo"); code != 3 || !strings.Contains(errs, "names no proof") {
		t.Errorf("promote unlinted draft: exit %d %q", code, errs)
	}
	c.ok("task", "update", "T-0001", "--status", "todo", "--spec", "do it", "--acceptance", "1. it works - cmd:true => exit 0")
	if out := c.ok("task", "show", "T-0001"); !strings.Contains(out, "T-0001 todo") || !strings.Contains(out, "spec gate PASS (1 criteria)") {
		t.Errorf("show: %q", out)
	}
	// acceptance from stdin
	code, out, errs := c.run("1. a - cmd:true => exit 0\n2. b - manual:the owner looks\n", "task", "add", "--goal", "G-001", "--title", "two",
		"--spec", "s", "--acceptance-file", "-", "--depends", "t-0001")
	if code != 0 || !strings.Contains(out, "T-0002 todo") || !strings.Contains(out, "spec gate PASS (2 criteria)") {
		t.Errorf("stdin task: exit %d %q %q", code, out, errs)
	}
	if out := c.ok("task", "show", "T-0002"); !strings.Contains(out, `depends ["T-0001"]`) {
		t.Errorf("depends: %q", out)
	}
	// a reservation stands alone and shows in task show and run status
	if code, _, _ := c.run("", "task", "update", "T-0002", "--reserve", "by hand", "--status", "blocked"); code != 2 {
		t.Errorf("reserve with another change: exit %d, want 2", code)
	}
	c.ok("task", "update", "T-0002", "--reserve", "by hand")
	if out := c.ok("task", "show", "T-0002"); !strings.Contains(out, "reserved for an outside owner: by hand") {
		t.Errorf("reserved show: %q", out)
	}
	if _, out, _ := c.run("", "run", "status", "T-0002"); !strings.Contains(out, "reserved for an outside owner: by hand") {
		t.Errorf("reserved run status: %q", out)
	}
	c.ok("task", "update", "T-0002", "--unreserve")
	if out := c.ok("task", "show", "T-0002"); strings.Contains(out, "reserved for") {
		t.Errorf("unreserved show: %q", out)
	}
	// breaking the criteria of a todo task is refused
	if code, _, _ := c.run("", "task", "update", "T-0002", "--acceptance", "1. nothing"); code != 3 {
		t.Errorf("unlinted update: exit %d, want 3", code)
	}
	if code, _, _ := c.run("", "goal", "close", "G-001"); code != 3 {
		t.Errorf("close with open tasks: exit %d, want 3", code)
	}
	c.ok("task", "cancel", "T-0001")
	c.ok("task", "cancel", "T-0002")
	if out := c.ok("task", "list", "--status", "cancelled"); strings.Count(out, "cancelled") != 2 {
		t.Errorf("cancelled: %q", out)
	}
	c.ok("goal", "close", "G-001")
	if out := c.ok("goal", "show", "G-001"); !strings.HasPrefix(out, "G-001 done") {
		t.Errorf("goal show: %q", out)
	}
}

// A session may read tasks, never change them: the gate re-runs the proofs stored in the task row.
func TestSessionsCannotChangeTasks(t *testing.T) {
	c, _ := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "g")
	c.ok("task", "add", "--goal", "G-001", "--title", "t", "--spec", "s", "--acceptance", "1. a - cmd:true => exit 0")
	t.Setenv("FACTORY_AGENT", "claude-coder-t-0001-a7")
	for _, args := range [][]string{{"task", "update", "T-0001", "--acceptance", "1. x - cmd:true => exit 0"}, {"task", "cancel", "T-0001"},
		{"task", "add", "--goal", "G-001", "--title", "x", "--spec", "s", "--acceptance", "1. a - cmd:true => exit 0"}, {"goal", "close", "G-001"},
		{"project", "list"}, {"config", "model", "claude-opus-5-5"}} {
		if code, _, _ := c.run("", args...); code != 3 {
			t.Errorf("%v as a session: exit %d, want 3", args, code)
		}
	}
	for _, args := range [][]string{{"task", "lint", "T-0001"}, {"task", "show", "T-0001"}, {"task", "list"}} {
		if code, out, errs := c.run("", args...); code != 0 {
			t.Errorf("%v as a session: exit %d %q %q", args, code, out, errs)
		}
	}
}

func TestTaskListQueueFlags(t *testing.T) {
	c, _ := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "g")
	c.ok("config", "projects", "www")
	acc := "1. a - cmd:true => exit 0"
	c.ok("task", "add", "--goal", "G-001", "--title", "first", "--spec", "s", "--acceptance", acc)
	c.ok("task", "add", "--goal", "G-001", "--title", "second", "--spec", "s", "--acceptance", acc, "--depends", "T-0001")
	if out := c.ok("task", "list", "--startable"); out != "T-0001 G-001 first\n" {
		t.Errorf("startable: %q", out)
	}
	if out := c.ok("task", "list", "--blocked"); out != "T-0002 G-001 second: deps: T-0001 (todo)\n" {
		t.Errorf("blocked: %q", out)
	}
	for _, args := range [][]string{{"--startable", "--blocked"}, {"--blocked", "--goal", "G-001"}, {"--startable", "--status", "todo"}} {
		if code, _, _ := c.run("", append([]string{"task", "list"}, args...)...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
}

func TestTaskLintAll(t *testing.T) {
	c, home := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "g")
	whole := "1. a - cmd:go test ./... => exit 0"
	if code, _, errs := c.run("", "task", "add", "--goal", "G-001", "--title", "t", "--spec", "s", "--acceptance", whole); code != 3 || !strings.Contains(errs, "name the packages") {
		t.Errorf("add: exit %d %q", code, errs)
	}
	c.ok("task", "add", "--goal", "G-001", "--title", "ok", "--spec", "s", "--acceptance", "1. a - cmd:true => exit 0")
	if out := c.ok("task", "lint", "--all"); !strings.Contains(out, "0 of 1 ") {
		t.Errorf("clean: %q", out)
	}
	c.ok("task", "add", "--goal", "G-001", "--title", "d", "--acceptance", whole, "--draft")
	code, out, _ := c.run("", "task", "lint", "--all")
	if code != 1 || !strings.Contains(out, "T-0002 draft: criterion 1: name the packages") || strings.Contains(out, "T-0001") {
		t.Errorf("offenders: exit %d %q", code, out)
	}
	if code, _, _ := c.run("", "task", "update", "T-0002", "--status", "todo"); code != 3 {
		t.Errorf("promote a draft offender: exit %d, want 3", code)
	}
	c.ok("task", "update", "T-0002", "--status", "cancelled")
	if code, _, _ := c.run("", "task", "update", "T-0002", "--status", "todo"); code != 3 {
		t.Errorf("promote through cancelled: exit %d, want 3", code)
	}
	c.ok("task", "update", "T-0002", "--status", "draft")
	if code, _, _ := c.run("", "task", "update", "T-0001", "--acceptance", whole); code != 3 {
		t.Errorf("new offending criteria: exit %d, want 3", code)
	}
	// A task filed before the rule keeps its criteria and may still change status.
	s, err := hm.OpenSQLite(filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.UpdateTask("T-0001", map[string]any{"acceptance": whole}); err != nil {
		t.Fatal(err)
	}
	c.ok("task", "update", "T-0001", "--status", "blocked")
	c.ok("task", "update", "T-0001", "--status", "todo")
}

// `task lint` warns about the manual criteria the owner checks at merge and still passes; `task add` asks the owner
// once about them, and an update with the same set asks nothing.
func TestTaskLintWarnsManual(t *testing.T) {
	c, _ := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "g")
	acc := "1. a - cmd:true => exit 0\n2. b - cmd:true => exit 0\n3. looks right - manual: the owner judges taste\n" +
		"4. signed off - manual: [external] the partner reviews it"
	if out := c.ok("task", "add", "--goal", "G-001", "--title", "t", "--spec", "s", "--acceptance", acc); !strings.Contains(out, "asked the owner (#1)") {
		t.Errorf("add: %q", out)
	}
	code, out, errs := c.run("", "task", "lint", "T-0001")
	if code != 0 || !strings.Contains(out, "spec gate PASS") || !strings.Contains(errs, "warning: 1 manual criteria") ||
		!strings.Contains(errs, "3. looks right") || strings.Contains(errs, "signed off") {
		t.Errorf("lint: exit %d %q %q", code, out, errs)
	}
	if out := c.ok("task", "update", "T-0001", "--acceptance", strings.Replace(acc, "cmd:true", "cmd:true ", 1)); strings.Contains(out, "asked the owner") {
		t.Errorf("same manual set asked again: %q", out)
	}
	c.ok("task", "add", "--goal", "G-001", "--title", "plain", "--spec", "s", "--acceptance", "1. a - cmd:true => exit 0")
	if code, _, errs := c.run("", "task", "lint", "T-0002"); code != 0 || strings.Contains(errs, "manual") {
		t.Errorf("lint without manual criteria: exit %d %q", code, errs)
	}
}

func TestConfigRefusesFableModels(t *testing.T) {
	c, _ := standalone(t)
	if code, _, errs := c.run("", "config", "model", "claude-fable-5"); code == 0 || !strings.Contains(errs, "never Fable") {
		t.Errorf("fable model: exit %d %q", code, errs)
	}
	c.ok("config", "risk_model", "claude-opus-5-5")
}

func TestLaunchdDaemonPlist(t *testing.T) {
	c, home := standalone(t)
	out := filepath.Join(t.TempDir(), "hivemill.daemon.plist")
	c.ok("launchd", "daemon", "--home", home, "--out", out)
	b, _ := os.ReadFile(out)
	for _, want := range []string{"<string>" + home + "</string>", home + "/logs/hivemill.daemon.log", "/opt/homebrew/bin"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("plist lacks %q:\n%s", want, b)
		}
	}
}

func TestGoalStatus(t *testing.T) {
	c, _ := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "g")
	if out := c.ok("goal", "status", "G-001", "blocked"); out != "G-001 blocked\n" {
		t.Errorf("blocked: %q", out)
	}
	if out := c.ok("goal", "show", "G-001"); !strings.HasPrefix(out, "G-001 blocked") {
		t.Errorf("show: %q", out)
	}
	if out := c.ok("goal", "status", "G-001", "active"); out != "G-001 active\n" {
		t.Errorf("active: %q", out)
	}
	if code, _, errs := c.run("", "goal", "status", "G-001", "bogus"); code != 2 || !strings.Contains(errs, "unknown goal status") {
		t.Errorf("unknown status: exit %d %q", code, errs)
	}
	if code, _, errs := c.run("", "goal", "status", "G-099", "blocked"); code != 2 || !strings.Contains(errs, "unknown goal") {
		t.Errorf("unknown goal: exit %d %q", code, errs)
	}
	c.ok("task", "add", "--goal", "G-001", "--title", "x", "--spec", "s", "--acceptance", "1. a - cmd:true => exit 0")
	if code, _, _ := c.run("", "goal", "status", "G-001", "done"); code != 3 {
		t.Errorf("done with open tasks: exit %d, want 3", code)
	}
	c.ok("task", "cancel", "T-0001")
	if out := c.ok("goal", "status", "G-001", "Cancelled"); out != "G-001 cancelled\n" {
		t.Errorf("cancelled: %q", out)
	}
	if code, _, _ := c.run("", "goal", "status", "G-001"); code != 2 {
		t.Errorf("missing status: exit %d, want 2", code)
	}
}

func TestGuardExportCommand(t *testing.T) {
	c, home := standalone(t)
	p := filepath.Join(home, "run", "guard-export.json")
	_ = os.Remove(p)
	c.ok("guard", "export")
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("guard export wrote nothing: %v", err)
	}
	if code, _, errs := c.run("", "guard", "export", "x"); code != 2 || !strings.Contains(errs, "usage: hivemill guard export") {
		t.Errorf("extra argument: exit %d %q", code, errs)
	}
}

// The real round trip: back up one home, then check it from another; the two reads run as subprocesses.
func TestStandbyCheckCLI(t *testing.T) {
	c, home := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "zz-test goal")
	c.ok("backup")
	c, _ = standalone(t)
	t.Setenv(runMainEnv, "1")
	out := c.ok("standby", "check", "--from", filepath.Join(home, "state", "hivemill", "backups"))
	if !strings.HasPrefix(out, "OK: factory-") || !strings.Contains(out, "snapshot age ") {
		t.Errorf("standby check: %q", out)
	}
	if code, _, errs := c.run("", "standby", "check", "--from", t.TempDir()); code == 0 || !strings.Contains(errs, "no factory-") {
		t.Errorf("empty dir: exit %d %q", code, errs)
	}
	for _, args := range [][]string{{"standby", "check"}, {"daemon", "--bogus"}} {
		if code, _, _ := c.run("", args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
}

func TestTaskAddRefileOf(t *testing.T) {
	c, _ := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "zz-test goal")
	add := []string{"task", "add", "--goal", "G-001", "--title", "t", "--spec", "s", "--acceptance", "1. a - cmd:true => exit 0"}
	c.ok(add...)
	c.ok(append(add, "--depends", "T-0001")...)
	for _, bad := range []string{"nope", "T-0099"} {
		if code, _, errs := c.run("", append(add, "--refile-of", bad)...); code == 0 || !strings.Contains(errs, "--refile-of") {
			t.Errorf("--refile-of %s: exit %d %q", bad, code, errs)
		}
	}
	if code, _, errs := c.run("", append(add, "--refile-of", "T-0001", "--depends", "T-0001")...); code != 3 {
		t.Errorf("depends on the re-filed task: exit %d %q", code, errs)
	}
	if code, _, errs := c.run("", append(add, "--refile-of", "T-0001", "--depends", "T-0002")...); code != 3 {
		t.Errorf("depends through another task: exit %d %q", code, errs)
	}
	c.ok("project", "add", "api", "--repo", "zz-test/api", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "api", "--title", "zz-test other")
	if code, _, errs := c.run("", "task", "add", "--goal", "G-002", "--title", "t", "--spec", "s", "--acceptance",
		"1. a - cmd:true => exit 0", "--refile-of", "T-0001"); code != 3 {
		t.Errorf("another project: exit %d %q", code, errs)
	}
	c.ok(append(add, "--refile-of", "t-0001")...) // T-0003
	c.ok("task", "cancel", "T-0001")
	if out := c.ok("task", "show", "T-0002"); !strings.Contains(out, `depends ["T-0003"]`) {
		t.Errorf("after cancel: %q", out)
	}
}

// runFixture files two tasks in a fresh home and returns the store and event log the runner of that home uses.
func runFixture(t *testing.T) (cli, *hm.SQLite, hm.Log) {
	c, home := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "zz-test goal")
	for _, title := range []string{"one", "two"} {
		c.ok("task", "add", "--goal", "G-001", "--title", title, "--spec", "s", "--acceptance", "1. a - cmd:true => exit 0")
	}
	s, err := hm.OpenSQLite(filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return c, s, hm.Log{Path: filepath.Join(hm.LoadEnv().StateDir(), "events.jsonl")}
}

func putRun(t *testing.T, s *hm.SQLite, run *hm.Run) {
	t.Helper()
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
}

func block(t *testing.T, l hm.Log, task string, problems ...string) {
	t.Helper()
	if err := l.Emit("gate.blocked", &hm.Run{Task: task}, hm.Event{Data: map[string]any{"problems": problems}}); err != nil {
		t.Fatal(err)
	}
}

func TestTaskShowFailReasonAndLastGateBlock(t *testing.T) {
	c, s, l := runFixture(t)
	run := &hm.Run{Task: "T-0001", State: hm.Failed, Round: 1, Dispatched: time.Now().Add(-time.Minute).Format(time.RFC3339)}
	putRun(t, s, run)
	if out := c.ok("task", "show", "T-0001"); !strings.HasSuffix(out, "run: failed, round 1, no PR\n") {
		t.Errorf("no reason, no block: %q", out)
	}

	run.FailReason = "gate blocked 3 times\nin round 1: " + strings.Repeat("x", 900)
	putRun(t, s, run)
	block(t, l, "T-0001", "older problem")
	block(t, l, "T-0001", "criterion 1: exit 1\n\x1b[31mbo\x1b]8;;https://zz.test\x07om\x1b]8;;\x1b\\\x1b[0m\a "+strings.Repeat("y", 900), "no evidence")
	block(t, l, "T-0002", "another task's problem")
	out := c.ok("task", "show", "T-0001")
	_, tail, _ := strings.Cut(out, "run: failed, round 1, no PR\n")
	lines := strings.Split(strings.TrimSuffix(tail, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("want a fail and a gate block line: %q", tail)
	}
	if !strings.HasPrefix(lines[0], "fail: gate blocked 3 times in round 1: xxx") || len(lines[0]) != len("fail: ")+600+len("...") {
		t.Errorf("fail line (%d bytes): %q", len(lines[0]), lines[0])
	}
	if !strings.HasPrefix(lines[1], "last gate block: ") || !strings.Contains(lines[1], " criterion 1: exit 1 boom yyy") ||
		!strings.HasSuffix(lines[1], "y...; no evidence") {
		t.Errorf("gate block line: %q", lines[1])
	}

	// a retried task keeps its id: the earlier attempt's blocks are not this run's
	run.Dispatched, run.FailReason = time.Now().Add(time.Hour).Format(time.RFC3339), ""
	putRun(t, s, run)
	if out := c.ok("task", "show", "T-0001"); strings.Contains(out, "last gate block") || strings.Contains(out, "fail: ") {
		t.Errorf("earlier attempt shown: %q", out)
	}
}

func TestRunStatusOfOneRun(t *testing.T) {
	c, s, _ := runFixture(t)
	putRun(t, s, &hm.Run{Task: "T-0001", State: hm.Failed, Round: 1, GateBlocksTotal: 3, FailReason: "gate blocked 3 times"})
	putRun(t, s, &hm.Run{Task: "T-0002", State: hm.Merging, Round: 2, PRURL: "https://github.com/zz-test/www/pull/7",
		Machine: "box-a", MergeHold: "zz-test hold"})
	if out := c.ok("run", "status", "t-0001"); out != "T-0001 failed round 1 blocks 3 judge 0 ci 0 on local no PR\nfail: gate blocked 3 times\nbudget: $5.00 global (task_budget_usd)\n" {
		t.Errorf("failed run: %q", out)
	}
	if out := c.ok("run", "status", "T-0002"); out != "T-0002 merging round 2 blocks 0 judge 0 ci 0 on box-a https://github.com/zz-test/www/pull/7\nhold: zz-test hold\nbudget: $5.00 global (task_budget_usd)\n" {
		t.Errorf("run with a PR: %q", out)
	}
	putRun(t, s, &hm.Run{Task: "T-0002", State: hm.Held, Round: 1, Flow: &hm.FlowState{State: "zz-held", Since: time.Now().Format(time.RFC3339), BudgetS: 600}})
	if out := c.ok("run", "status", "T-0002"); !strings.Contains(out, "no PR zz-held 0/10\n") {
		t.Errorf("held run: %q", out)
	}
	if out := c.ok("run", "status"); !strings.Contains(out, "T-0001") || !strings.Contains(out, "T-0002") {
		t.Errorf("listing: %q", out)
	}
	if code, out, errs := c.run("", "run", "status", "T-0099"); code != 2 || out != "" || !strings.Contains(errs, "no run for T-0099") {
		t.Errorf("unknown run: exit %d %q %q", code, out, errs)
	}
	if code, _, _ := c.run("", "run", "status", "T-0001", "extra"); code != 2 {
		t.Errorf("bad id: exit %d, want 2", code)
	}
}

func TestGateProblemsBounded(t *testing.T) {
	for _, n := range []int{0, 1, 2, 6, 1000} {
		problems := make([]string, n)
		for i := range problems {
			problems[i] = strings.Repeat("界", 900)
		}
		got := gateProblems(problems)
		if len(got) > 600 || !utf8.ValidString(got) {
			t.Fatalf("%d problems: %d bytes, valid=%v", n, len(got), utf8.ValidString(got))
		}
		if n > 6 && !strings.Contains(got, "994 more") {
			t.Fatalf("missing omitted count: %q", got)
		}
	}
}

func TestReleaseManualClosureRecordsTerminalEvent(t *testing.T) {
	for _, status := range []string{"done", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			c, s, log := runFixture(t)
			id, err := s.AddReleaseTask("G-001", "release", "", "blocked", "[]", 1)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.SetRelease(id, "failed", ""); err != nil {
				t.Fatal(err)
			}
			c.ok("task", "update", id, "--status", status)
			events, err := log.Read()
			if err != nil {
				t.Fatal(err)
			}
			want := "release.closed"
			if status == "cancelled" {
				want = "task.cancelled"
			}
			found := false
			for _, e := range events {
				if e.TaskID == id && e.Event == "release.done" {
					t.Fatal("manual closure claimed a verified upload")
				}
				if e.TaskID == id && e.Event == want && e.Data["manual"] == true {
					found = true
				}
			}
			if !found {
				t.Fatalf("missing %s event", want)
			}
		})
	}
}

func TestTaskDependsOnGoal(t *testing.T) {
	c, _ := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "release")
	c.ok("goal", "new", "--project", "www", "--title", "follow-on")
	c.ok("config", "projects", "www")
	acc := "1. a - cmd:true => exit 0"
	add := []string{"task", "add", "--goal", "G-002", "--title", "after", "--spec", "s", "--acceptance", acc, "--depends"}

	for dep, want := range map[string]string{"G-999": "no goal G-999", "G-002": "own goal"} {
		if code, _, errs := c.run("", append(add, dep)...); code != 3 || !strings.Contains(errs, want) {
			t.Errorf("add --depends %s: exit %d %q, want 3 with %q", dep, code, errs, want)
		}
	}
	c.ok(append(add, "g-001")...)
	if code, _, errs := c.run("", "task", "update", "T-0001", "--depends", "G-999"); code != 3 || !strings.Contains(errs, "no goal G-999") {
		t.Errorf("update --depends G-999: exit %d %q", code, errs)
	}

	if out := c.ok("task", "list", "--startable"); out != "" {
		t.Errorf("startable while the goal is active: %q", out)
	}
	if out := c.ok("task", "list", "--blocked"); out != "T-0001 G-002 after: deps: G-001 (active)\n" {
		t.Errorf("blocked: %q", out)
	}
	for _, cmd := range []string{"show", "lint"} {
		if out := c.ok("task", cmd, "T-0001"); !strings.Contains(out, "depends on goal G-001 (active): release\n") {
			t.Errorf("task %s: %q", cmd, out)
		}
	}

	c.ok("goal", "status", "G-001", "done")
	if out := c.ok("task", "list", "--startable"); out != "T-0001 G-002 after\n" {
		t.Errorf("startable once the goal is done: %q", out)
	}
	if out := c.ok("task", "list", "--blocked"); out != "" {
		t.Errorf("blocked once the goal is done: %q", out)
	}

	c.ok("goal", "status", "G-001", "cancelled")
	if out := c.ok("task", "list", "--blocked"); out != "T-0001 G-002 after: deps: G-001 cancelled\n" {
		t.Errorf("blocked by a cancelled goal: %q", out)
	}
}

func TestTaskDependsCycleThroughGoal(t *testing.T) {
	c, _ := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "a")
	c.ok("goal", "new", "--project", "www", "--title", "b")
	acc := "1. a - cmd:true => exit 0"
	add := func(goal string, more ...string) []string {
		return append([]string{"task", "add", "--goal", goal, "--title", "t", "--spec", "s", "--acceptance", acc}, more...)
	}
	c.ok(add("G-001", "--depends", "G-002")...)
	for _, dep := range []string{"G-001", "T-0001"} {
		if code, _, errs := c.run("", add("G-002", "--depends", dep)...); code != 3 || !strings.Contains(errs, "could never start") {
			t.Errorf("add --depends %s: exit %d %q", dep, code, errs)
		}
	}
	c.ok(add("G-002")...)
	if code, _, errs := c.run("", "task", "update", "T-0002", "--depends", "G-001"); code != 3 || !strings.Contains(errs, "could never start") {
		t.Errorf("update: exit %d %q", code, errs)
	}
}

func TestTaskDependsCycleThroughGoalOnTaskDep(t *testing.T) {
	c, _ := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	for _, g := range []string{"a", "b", "c"} {
		c.ok("goal", "new", "--project", "www", "--title", g)
	}
	acc := "1. a - cmd:true => exit 0"
	add := func(goal string, more ...string) []string {
		return append([]string{"task", "add", "--goal", goal, "--title", "t", "--spec", "s", "--acceptance", acc}, more...)
	}
	c.ok(add("G-001")...)
	c.ok(add("G-003", "--depends", "T-0001")...)
	c.ok(add("G-002", "--depends", "G-003")...)
	// T-0003 waits on G-003, whose open task T-0002 waits on T-0001: T-0001 may not wait on T-0003
	if code, _, errs := c.run("", "task", "update", "T-0001", "--depends", "T-0003"); code != 3 || !strings.Contains(errs, "could never start") {
		t.Errorf("update --depends T-0003: exit %d %q", code, errs)
	}
}

func TestTaskDependsCancelledGoal(t *testing.T) {
	c, _ := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "a")
	c.ok("goal", "new", "--project", "www", "--title", "c")
	c.ok("goal", "status", "G-002", "cancelled")
	acc := "1. a - cmd:true => exit 0"
	if code, _, errs := c.run("", "task", "add", "--goal", "G-001", "--title", "t", "--spec", "s", "--acceptance", acc, "--depends", "G-002"); code != 3 ||
		!strings.Contains(errs, "cancelled") {
		t.Errorf("--depends a cancelled goal: exit %d %q", code, errs)
	}
}

// A cancelled task inside a goal can be reopened, so a dep on that goal through it still counts as a cycle.
func TestTaskDependsCycleThroughCancelledTaskInGoal(t *testing.T) {
	c, _ := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "a")
	c.ok("goal", "new", "--project", "www", "--title", "b")
	acc := "1. a - cmd:true => exit 0"
	c.ok("task", "add", "--goal", "G-001", "--title", "ta", "--spec", "s", "--acceptance", acc)
	c.ok("task", "add", "--goal", "G-002", "--title", "tb", "--spec", "s", "--acceptance", acc, "--depends", "T-0001")
	c.ok("task", "cancel", "T-0002")
	if code, _, errs := c.run("", "task", "update", "T-0001", "--depends", "G-002"); code != 3 || !strings.Contains(errs, "could never start") {
		t.Errorf("--depends a goal whose cancelled task waits on this one: exit %d %q", code, errs)
	}
}

// A re-file may wait on the goal that holds the cancelled task it replaces: the goal does not wait on it through a dep.
func TestTaskRefileDependsOnGoalOfCancelled(t *testing.T) {
	c, _ := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "a")
	c.ok("goal", "new", "--project", "www", "--title", "b")
	acc := "1. a - cmd:true => exit 0"
	c.ok("task", "add", "--goal", "G-002", "--title", "tb", "--spec", "s", "--acceptance", acc)
	c.ok("task", "add", "--goal", "G-002", "--title", "tc", "--spec", "s", "--acceptance", acc)
	c.ok("task", "cancel", "T-0001")
	c.ok("task", "add", "--goal", "G-001", "--title", "ta", "--spec", "s", "--acceptance", acc, "--refile-of", "T-0001", "--depends", "G-002")
	// A failed task still holds its goal open, so a re-file of it may not wait on that goal.
	c.ok("task", "update", "T-0002", "--status", "blocked")
	if code, _, errs := c.run("", "task", "add", "--goal", "G-001", "--title", "td", "--spec", "s", "--acceptance", acc, "--refile-of", "T-0002",
		"--depends", "G-002"); code != 3 || !strings.Contains(errs, "files again") {
		t.Errorf("re-file of a failed task waiting on its goal: exit %d %q", code, errs)
	}
}

func TestLintReportRejectsUnrunnableTestProof(t *testing.T) {
	var b strings.Builder
	probs := lintReport(&b, func(k string) string { return hm.Defaults[k] }, "T-1", "spec", "1. x - test:TestHeavyWrapperAllowsBuilds", t.TempDir())
	if len(probs) != 1 || !strings.Contains(b.String(), "spec gate FAIL") ||
		!strings.Contains(probs[0], "-run TestHeavyWrapperAllowsBuilds -count=1") {
		t.Fatalf("%v\n%s", probs, b.String())
	}
}

func TestUnrunnableProofAtTaskFilingBoundaries(t *testing.T) {
	c, _ := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "g")
	bad := "1. works - test:TestProof"
	add := []string{"task", "add", "--goal", "G-001", "--title", "proof", "--spec", "s", "--acceptance", bad}
	if code, _, errs := c.run("", add...); code != 3 || !strings.Contains(errs, "criterion 1") || !strings.Contains(errs, "set -o pipefail") {
		t.Fatalf("add: %d %s", code, errs)
	}
	if out := c.ok("task", "list"); out != "" {
		t.Fatalf("refused task persisted: %s", out)
	}
	c.ok(append(add, "--draft")...)
	if code, out, _ := c.run("", "task", "lint", "T-0001"); code == 0 || !strings.Contains(out, "Go test name") {
		t.Fatalf("lint: %d %s", code, out)
	}
	if code, out, _ := c.run("", "task", "lint", "--all"); code == 0 || !strings.Contains(out, "T-0001 draft: criterion 1") {
		t.Fatalf("lint all: %d %s", code, out)
	}
	if code, _, _ := c.run("", "task", "update", "T-0001", "--status", "todo"); code != 3 {
		t.Fatalf("promotion accepted: %d", code)
	}
	c.ok("task", "update", "T-0001", "--status", "todo", "--acceptance", "1. works - test:pnpm test")
	if code, _, _ := c.run("", "task", "update", "T-0001", "--acceptance", bad); code != 3 {
		t.Fatalf("invalid update accepted: %d", code)
	}
	if out := c.ok("task", "show", "T-0001"); !strings.Contains(out, "test:pnpm test") {
		t.Fatalf("failed update changed criteria: %s", out)
	}
}

// T-2341: a literal dollar sign in a cmd: proof is refused at task add, update and lint, with the grep -F form.
func TestLiteralDollarProofAtTaskFilingBoundaries(t *testing.T) {
	c, _ := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "g")
	bad := `1. works - cmd: cd go && go test ./internal/hm/ -run '^TestProof$' -count=1 -v => exit 0`
	form := `go test ./PKG/ -run TestProof -count=1 -v 2>&1 | grep -F -- "--- PASS: TestProof ("`
	add := []string{"task", "add", "--goal", "G-001", "--title", "proof", "--spec", "s", "--acceptance", bad}
	if code, _, errs := c.run("", add...); code != 3 || !strings.Contains(errs, "criterion 1") || !strings.Contains(errs, form) {
		t.Fatalf("add: %d %s", code, errs)
	}
	c.ok(append(add, "--draft")...)
	if code, out, _ := c.run("", "task", "lint", "T-0001"); code == 0 || !strings.Contains(out, "literal dollar sign") {
		t.Fatalf("lint: %d %s", code, out)
	}
	if code, out, _ := c.run("", "task", "lint", "--all"); code == 0 || !strings.Contains(out, "T-0001 draft: criterion 1") {
		t.Fatalf("lint all: %d %s", code, out)
	}
	good := "1. works - cmd: " + strings.Replace(form, "./PKG/", "./internal/hm/", 1) + " => exit 0"
	c.ok("task", "update", "T-0001", "--status", "todo", "--acceptance", good)
	if code, _, errs := c.run("", "task", "update", "T-0001", "--acceptance", bad); code != 3 || !strings.Contains(errs, form) {
		t.Fatalf("update: %d %s", code, errs)
	}
}

func TestInheritedReservationShown(t *testing.T) {
	c, _ := standalone(t)
	c.ok("project", "add", "www", "--repo", "zz-test/www", "--path", t.TempDir())
	c.ok("goal", "new", "--project", "www", "--title", "review")
	c.ok("task", "add", "--goal", "G-001", "--title", "original", "--spec", "spec", "--acceptance", "1. cmd:true => exit 0")
	c.ok("task", "add", "--goal", "G-001", "--title", "refile", "--spec", "spec", "--acceptance", "1. cmd:true => exit 0", "--refile-of", "T-0001")
	c.ok("task", "update", "T-0002", "--reserve", "outside review")
	for _, args := range [][]string{{"task", "show", "T-0001"}, {"run", "status", "T-0001"}} {
		_, out, errs := c.run("", args...)
		if !strings.Contains(out, "T-0002") || !strings.Contains(out, "reserved for an outside owner: outside review") {
			t.Fatalf("%v: missing inherited reservation: %s %s", args, out, errs)
		}
	}
}

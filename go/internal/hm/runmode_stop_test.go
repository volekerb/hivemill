package hm

// L-059: a stop rule that held on a local run did not hold on a worker's clone or after an outside handoff. Every stop
// rule is run here in every run mode, through Runner.Advance, with real git and real processes.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	stopLocal   = "local worktree"
	stopShared  = "shared machine"
	stopClone   = "remote clone"
	stopHandoff = "outside handoff"
)

// stopModes are the run modes. constant is the machine mode (clonemachine.go) a row of the mode stands for.
var stopModes = []struct{ name, constant string }{
	{stopLocal, ""},
	{stopShared, "modeShared"},
	{stopClone, "modeClone"},
	{stopHandoff, ""},
}

const (
	rulePush     = "push before stop"
	ruleReap     = "process reap"
	ruleBudget   = "budget stop"
	ruleCombined = "combined budget stop"
	ruleTime     = "time stop"
)

// stopRules are the stop rules. guard is the check of Runner.Advance that stops a run for the rule; the push and the
// reap are what a stop does.
var stopRules = []struct{ name, guard string }{
	{rulePush, ""},
	{ruleReap, ""},
	{ruleBudget, "overBudget"},
	{ruleCombined, ""}, // the combined and coding limits share overBudget
	{ruleTime, "workingExpired"},
}

// stopTable has one row for each rule in each mode: trigger is what stops the run ("budget", "combined" or "time").
var stopTable = []struct{ rule, mode, trigger string }{
	{rulePush, stopLocal, "budget"}, {rulePush, stopLocal, "time"},
	{rulePush, stopShared, "budget"}, {rulePush, stopShared, "time"},
	{rulePush, stopClone, "budget"}, {rulePush, stopClone, "time"},
	{rulePush, stopHandoff, "budget"}, {rulePush, stopHandoff, "time"},
	{ruleReap, stopLocal, "budget"}, {ruleReap, stopLocal, "time"},
	{ruleReap, stopShared, "budget"}, {ruleReap, stopShared, "time"},
	{ruleReap, stopClone, "budget"}, {ruleReap, stopClone, "time"},
	{ruleReap, stopHandoff, "budget"}, {ruleReap, stopHandoff, "time"},
	{ruleBudget, stopLocal, "budget"},
	{ruleBudget, stopShared, "budget"},
	{ruleBudget, stopClone, "budget"},
	{ruleBudget, stopHandoff, "budget"},
	{ruleCombined, stopLocal, "combined"},
	{ruleCombined, stopShared, "combined"},
	{ruleCombined, stopClone, "combined"},
	{ruleCombined, stopHandoff, "combined"},
	{ruleTime, stopLocal, "time"},
	{ruleTime, stopShared, "time"},
	{ruleTime, stopClone, "time"},
	{ruleTime, stopHandoff, "time"},
}

// stopCase is a working run of one mode whose worker has a commit that is not on origin yet.
type stopCase struct {
	r            *Runner
	s            *SQLite
	run          *Run
	origin, head string
	atKill       string // origin's branch when the session was killed
	killed       bool
}

func originBranch(origin string) string {
	rc, out, _ := runCmd(origin, "rev-parse", "-q", "--verify", "refs/heads/factory/t-0001")
	if rc != 0 {
		return ""
	}
	return out
}

func newStopCase(t *testing.T, mode string) *stopCase {
	t.Helper()
	r, _ := publicTextCase(t, "", "cfg.txt", "clean") // the public-text guard's terms on the coordinator
	s, err := r.sq()
	if err != nil {
		t.Fatal(err)
	}
	r.Log.Path = filepath.Join(t.TempDir(), "events.jsonl")
	c := &stopCase{r: r, s: s}
	r.Tools.Git = func(dir string, args ...string) (int, string, string) {
		rc, out, errs := run(time.Minute, "", "", nil, append([]string{"git", "-C", dir, "-c", "core.hooksPath=/dev/null"}, args...)...)
		return rc, strings.TrimSpace(out), strings.TrimSpace(errs)
	}
	r.Tools.HC = func(args ...string) (int, string, string) {
		switch args[0] {
		case "ls":
			terms := `{"name": "zz-test-agent", "state": "live", "status": "working"}`
			if c.killed {
				terms = ""
			}
			return 0, `{"machines": [{"name": "w1", "state": "connected"}], "terminals": [` + terms + `]}`, ""
		case "exec": // `hc exec --on w1 --timeout <s> <argv>`: the machine is this one
			return run(time.Minute, "", "", nil, args[5:]...)
		case "kill":
			if args[1] == "zz-test-agent" && !c.killed {
				c.killed, c.atKill = true, originBranch(c.origin)
			}
		}
		return 0, "{}", ""
	}
	r.Tools.GH = func(string, ...string) (int, string, string) { return 0, "", "" } // the branch has no PR yet
	m := newFakeRemote(t, r)
	for k, v := range map[string]string{"proc_reap_grace_s": "1", "run_max_working_min": "120"} {
		if err := s.SetCfg(k, v); err != nil {
			t.Fatal(err)
		}
	}

	root := t.TempDir()
	c.origin = filepath.Join(root, "origin.git")
	seed, wt := filepath.Join(root, "seed"), filepath.Join(root, "wt")
	mustGit(t, root, "init", "-q", "--bare", "-b", "main", c.origin)
	mustGit(t, root, "clone", "-q", c.origin, seed)
	mustGit(t, seed, "commit", "-q", "--allow-empty", "-m", "base")
	mustGit(t, seed, "push", "-q", "origin", "HEAD:main")
	c.run = &Run{Task: "T-0001", Goal: "G-001", Project: "www", Agent: "zz-test-agent", State: Working, Round: 1,
		Repo: "acme/app", Base: "main", Branch: "factory/t-0001", RoundStart: time.Now().Format(time.RFC3339)}
	switch mode {
	case stopShared:
		c.run.Machine = "w1" // the machine sees the coordinator's worktree path
	case stopClone:
		c.run.Machine, c.run.Mirror = "w1", filepath.Join(root, "mirror")
		mustGit(t, root, "clone", "-q", c.origin, c.run.Mirror)
		wt = filepath.Join(m.home, "wt")
	}
	if c.run.Machine != "" {
		if err := s.SetCfg("machine_w1_mode", map[string]string{stopShared: modeShared, stopClone: modeClone}[mode]); err != nil {
			t.Fatal(err)
		}
	}
	mustGit(t, root, "clone", "-q", c.origin, wt)
	c.run.Worktree = wt
	commit := func(name string) string {
		if err := os.WriteFile(filepath.Join(wt, name), []byte("clean\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		mustGit(t, wt, "add", "-A")
		mustGit(t, wt, "commit", "-q", "-m", name)
		return mustGit(t, wt, "rev-parse", "HEAD")
	}
	if mode == stopHandoff {
		handOff(t, c, commit("gated.txt"))
	} else {
		putRuns(t, s, c.run)
	}
	c.head = commit("work.txt")
	return c
}

// handOff takes the run through the keep-draft handoff: its gated head is parked, released by Handoff, and the run is
// then sent back to work, as a CI or judge round does.
func handOff(t *testing.T, c *stopCase, gated string) {
	t.Helper()
	mustGit(t, c.run.Worktree, "push", "-q", "origin", "HEAD:refs/heads/factory/t-0001")
	if _, err := c.s.db.Exec(`UPDATE tasks SET spec='keep-draft: yes' WHERE id='T-0001'`); err != nil {
		t.Fatal(err)
	}
	task, err := c.s.Task("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	c.run.PRURL = "https://github.com/acme/app/pull/1"
	c.run.LastGate = &GateRecord{TaskDigest: taskDigest(task)}
	c.r.Tools.GH = func(_ string, args ...string) (int, string, string) {
		if len(args) > 1 && args[0] == "pr" && args[1] == "view" {
			return 0, `{"state":"OPEN","isDraft":true,"headRefOid":"` + gated + `"}`, ""
		}
		return 0, "", ""
	}
	putRuns(t, c.s, c.run)
	c.r.parkHandoff(c.run, gated)
	if err := c.r.Handoff("T-0001"); err != nil {
		t.Fatal(err)
	}
	got, err := c.s.Run("T-0001")
	if err != nil || got.State != Gated || got.Released != gated {
		t.Fatalf("not released: %+v %v", got, err)
	}
	got.State, got.Agent, got.RoundStart = Working, "zz-test-agent", time.Now().Format(time.RFC3339)
	c.run, c.killed, c.atKill = got, false, ""
	putRuns(t, c.s, got)
}

// stop makes the rule's condition true and runs one pass of the run.
func (c *stopCase) stop(t *testing.T, trigger string) {
	t.Helper()
	switch trigger {
	case "budget":
		dir := filepath.Join(c.r.Env.UserHome, ".claude", "projects", "fixture")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "spent.jsonl"), []byte(`{"type":"assistant","timestamp":"2026-12-07T10:00:00Z","requestId":"r1","message":{"id":"m1","model":"claude-sonnet-5-5","usage":{"input_tokens":10,"output_tokens":1000000}}}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := c.s.AddSession(Session{SID: "spent", Task: c.run.Task, Role: "task", Agent: "zz-test-agent",
			Started: time.Now().Format(time.RFC3339)}); err != nil {
			t.Fatal(err)
		}
		if err := c.s.SetCfg("task_budget_usd", "1"); err != nil {
			t.Fatal(err)
		}
	case "combined":
		if err := c.s.SetCfg(totalBudgetKey, "4"); err != nil {
			t.Fatal(err)
		}
		for _, role := range []string{"task", "judge"} {
			if err := c.s.AddSession(Session{SID: role, Task: c.run.Task, Role: role, Started: nowISO()}); err != nil {
				t.Fatal(err)
			}
			budgetTranscript(t, c.r, role, role, 200000)
		}
	case "time":
		c.run.RoundStart = time.Now().Add(-200 * time.Minute).Format(time.RFC3339)
		putRuns(t, c.s, c.run)
	default:
		t.Fatalf("unknown trigger %q", trigger)
	}
	if st, err := c.r.Advance(c.run.Task, liveList("zz-test-agent"), true); err != nil || st != Failed {
		got, _ := c.s.Run(c.run.Task)
		t.Fatalf("%s stop: %s %v %+v", trigger, st, err, got)
	}
}

func TestStopRulesEveryRunMode(t *testing.T) {
	reason := map[string]string{"budget": "budget: ", "combined": totalStopPrefix + " $4 reached", "time": "timed out: "}
	for _, row := range stopTable {
		t.Run(row.rule+"/"+row.mode+"/"+row.trigger, func(t *testing.T) {
			c := newStopCase(t, row.mode)
			switch row.rule {
			case rulePush:
				c.stop(t, row.trigger)
				if got := originBranch(c.origin); got != c.head || c.atKill != c.head {
					t.Fatalf("origin's branch at the kill %q and after %q, want %s", c.atKill, got, c.head)
				}
			case ruleReap:
				if c.run.Machine != "" && runtime.GOOS != "linux" {
					t.Skip("a session machine's processes are found through /proc")
				}
				left := startFake(t, c.run.Worktree, &syscall.SysProcAttr{Setsid: true}, marked("T-0001"))
				other := startFake(t, c.run.Worktree, &syscall.SysProcAttr{Setsid: true}, marked("T-00011"))
				later := startFake(t, c.run.Worktree, &syscall.SysProcAttr{Setsid: true},
					append(os.Environ(), runMarkerVar+"=T-0001/2"))
				c.stop(t, row.trigger)
				if !left.ended(5 * time.Second) {
					t.Fatal("the run's detached process still runs")
				}
				if other.ended(300*time.Millisecond) || later.ended(0) {
					t.Fatal("a process of another task or a later round was killed")
				}
				if ev := reapEvents(t, c.r); len(ev) != 1 || !strings.Contains(ev[0], strconv.Itoa(left.cmd.Process.Pid)) {
					t.Fatalf("run.reaped events: %v", ev)
				}
			case ruleBudget, ruleCombined, ruleTime:
				c.stop(t, row.trigger)
				if row.rule == ruleCombined && c.atKill != c.head {
					t.Fatalf("combined budget killed before push: origin %q, want %s", c.atKill, c.head)
				}
				got, err := c.s.Run(c.run.Task)
				if err != nil || got.State != Failed || !strings.HasPrefix(got.FailReason, reason[row.trigger]) ||
					strings.Contains(got.FailReason, "not pushed") || !c.killed {
					t.Fatalf("killed %v, run: %+v %v", c.killed, got, err)
				}
			default:
				t.Fatalf("no check for the rule %q", row.rule)
			}
		})
	}
}

// A run failed from its own gate hook can die before it reaps. On a session machine the marker launchTask wrote makes
// the next pass reap it, and a reap that another process holds refuses a new attempt.
func TestStopReapOnMachineLeftToNextPass(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("a session machine's processes are found through /proc")
	}
	for _, mode := range []string{stopShared, stopClone} {
		t.Run(mode, func(t *testing.T) {
			c := newStopCase(t, mode)
			left := startFake(t, c.run.Worktree, &syscall.SysProcAttr{Setsid: true}, marked("T-0001"))
			pending := c.r.procFile("T-0001") + machineExt
			if err := os.MkdirAll(c.r.procDir(), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := touchGroups(pending); err != nil {
				t.Fatal(err)
			}
			c.run.State = Failed
			putRuns(t, c.s, c.run)

			unlock, ok := lockReap(c.r.procDir(), "T-0001"+machineExt)
			if !ok {
				t.Fatal("no lock")
			}
			old := reapWaitMax
			reapWaitMax = 0
			defer func() { reapWaitMax = old }()
			if c.r.reapAttempt(c.run) || left.ended(0) {
				t.Fatal("a new attempt did not wait for the reap in flight")
			}
			unlock()

			c.r.reapEnded("ended")
			if !left.ended(5 * time.Second) {
				t.Fatal("the next pass left the process running")
			}
			if _, err := os.Stat(pending); !os.IsNotExist(err) {
				t.Fatalf("the marker stays: %v", err)
			}
		})
	}
}

// A new machine mode, a new stop check in Runner.Advance, or a rule or mode without its rows fails here.
func TestStopRulesTableCoversAllModes(t *testing.T) {
	rows := map[[2]string]bool{}
	for _, row := range stopTable {
		rows[[2]string{row.rule, row.mode}] = true
	}
	for _, rule := range stopRules {
		for _, mode := range stopModes {
			if !rows[[2]string{rule.name, mode.name}] {
				t.Errorf("no row for %q in mode %q", rule.name, mode.name)
			}
		}
	}
	if len(rows) != len(stopRules)*len(stopModes) {
		t.Errorf("the table has a rule or a mode that is not listed: %v", rows)
	}

	modes, guards := stopSource(t)
	var haveModes, haveGuards []string
	for _, m := range stopModes {
		if m.constant != "" {
			haveModes = append(haveModes, m.constant)
		}
	}
	for _, r := range stopRules {
		if r.guard != "" {
			haveGuards = append(haveGuards, r.guard)
		}
	}
	for _, c := range []struct {
		what       string
		code, have []string
	}{{"machine modes", modes, haveModes}, {"stop checks of Runner.Advance", guards, haveGuards}} {
		slices.Sort(c.code)
		slices.Sort(c.have)
		if !slices.Equal(c.code, c.have) {
			t.Errorf("%s in the code %v, in the table %v: add its rows", c.what, c.code, c.have)
		}
	}
}

// stopSource reads the package: its mode* constants, and the checks that end a pass of Runner.Advance before it
// reconciles the run.
func stopSource(t *testing.T) (modes, guards []string) {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					if v, ok := spec.(*ast.ValueSpec); ok && d.Tok == token.CONST {
						for _, n := range v.Names {
							if len(n.Name) > 4 && strings.HasPrefix(n.Name, "mode") && ast.IsExported(n.Name[4:]) {
								modes = append(modes, n.Name)
							}
						}
					}
				}
			case *ast.FuncDecl:
				if d.Name.Name != "Advance" || d.Recv == nil {
					continue
				}
				for _, stmt := range d.Body.List {
					check, ok := stmt.(*ast.IfStmt)
					if !ok {
						continue
					}
					var calls []string
					ast.Inspect(check.Cond, func(n ast.Node) bool {
						if call, ok := n.(*ast.CallExpr); ok {
							if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
								if x, ok := sel.X.(*ast.Ident); ok && x.Name == "r" {
									calls = append(calls, sel.Sel.Name)
								}
							}
						}
						return true
					})
					if slices.Contains(calls, "reconcile") {
						break
					}
					guards = append(guards, calls...)
				}
			}
		}
	}
	return modes, guards
}

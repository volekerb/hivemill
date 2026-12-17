package hm

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// requiredRepo is a real git clone for run: origin/main holds base, HEAD one more commit. The runner's git is real
// except fetch.
func requiredRepo(t *testing.T, r *Runner, base map[string]string) (wt string, git func(...string) string, write func(string, string)) {
	t.Helper()
	real := RealTools(r.Env)
	wt = t.TempDir()
	git = func(args ...string) string {
		t.Helper()
		rc, out, errs := real.Git(wt, append([]string{"-c", "user.name=zz", "-c", "user.email=zz@users.noreply.github.com",
			"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
		if rc != 0 {
			t.Fatalf("git %v: %s", args, errs)
		}
		return strings.TrimSpace(out)
	}
	write = func(name, text string) {
		t.Helper()
		_ = os.MkdirAll(filepath.Dir(filepath.Join(wt, name)), 0o755)
		if err := os.WriteFile(filepath.Join(wt, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	write(".gitignore", ".hivemill/\n")
	write("state", "base\n")
	for name, text := range base {
		write(name, text)
	}
	git("add", "-A", "-f")
	git("commit", "-q", "-m", "base")
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	write("state", "head\n")
	git("commit", "-q", "-a", "-m", "head")
	r.Tools.Git = func(dir string, args ...string) (int, string, string) {
		if args[0] == "fetch" {
			return 0, "", ""
		}
		return real.Git(dir, args...)
	}
	return wt, git, write
}

func requiredRun(wt string) *Run {
	return &Run{Task: "T-0001", Goal: "G-001", Project: "www", Repo: "zz-test/www", Base: "main", Worktree: wt,
		Branch: "factory/t-0001", Agent: "claude-task-t-0001", State: Working, Round: 1}
}

// The project config holds the list (set owner-reserved), and it wins over the repo file.
func TestRequiredChecksFromConfig(t *testing.T) {
	r, _ := testRunner(t, "")
	wt, _, _ := requiredRepo(t, r, map[string]string{requiredChecksFile: "make repo-check\n"})
	run := requiredRun(wt)

	if err := r.SetProjectChecks("www", []string{"make build", "make bot-build"}); err != nil {
		t.Fatal(err)
	}
	checks, src, err := r.RequiredChecks(run)
	if err != nil || src != "config" || !slices.Equal(checks, []string{"make build", "make bot-build"}) {
		t.Fatalf("config checks: %q %q %v", checks, src, err)
	}
	evs, _ := r.Log.Read()
	if last := evs[len(evs)-1]; last.Event != "project.checks_changed" || last.Project != "www" {
		t.Errorf("the change is logged: %+v", last)
	}

	// an agent without the owner's words cannot change them; the owner can clear them and the repo file applies
	actor := r.Env.Actor
	r.Env.Actor = "claude-task-t-0001"
	if err := r.SetProjectChecks("www", nil); !errors.Is(err, ErrRefused) {
		t.Errorf("an agent clears the required checks: %v", err)
	}
	r.Env.Actor = actor
	if err := r.SetProjectChecks("nope", []string{"x"}); !errors.Is(err, ErrRefused) {
		t.Errorf("an unknown project: %v", err)
	}
	for _, bad := range []string{"  ", "# make build", "a\nb"} {
		if err := r.SetProjectChecks("www", []string{"make build", bad}); !errors.Is(err, ErrRefused) {
			t.Errorf("check %q: %v", bad, err)
		}
	}
	if err := r.SetProjectChecks("www", nil); err != nil {
		t.Fatal(err)
	}
	if checks, src, err := r.RequiredChecks(run); err != nil || src != "repo file" || !slices.Equal(checks, []string{"make repo-check"}) {
		t.Errorf("after clear the repo file applies: %q %q %v", checks, src, err)
	}
}

// The repo file on the base branch holds one command per line; a file only on the task's head is not the project's.
func TestRequiredChecksFromRepoFile(t *testing.T) {
	r, _ := testRunner(t, "")
	wt, git, write := requiredRepo(t, r, map[string]string{requiredChecksFile: "# root and bot builds\nmake build\n\n  make bot-build  \n"})
	run := requiredRun(wt)
	checks, src, err := r.RequiredChecks(run)
	if err != nil || src != "repo file" || !slices.Equal(checks, []string{"make build", "make bot-build"}) {
		t.Fatalf("repo file checks: %q %q %v", checks, src, err)
	}
	// the head deleting the file does not drop the base's checks
	git("rm", "-q", requiredChecksFile)
	git("commit", "-q", "-m", "drop checks")
	if checks, _, _ := r.RequiredChecks(run); len(checks) != 2 {
		t.Errorf("a task drops the project's checks: %q", checks)
	}

	// no file on the base: no required checks, also when the head adds one
	r2, _ := testRunner(t, "")
	wt2, git2, write2 := requiredRepo(t, r2, nil)
	write2(requiredChecksFile, "make build\n")
	git2("add", "-f", requiredChecksFile)
	git2("commit", "-q", "-m", "add checks")
	if checks, src, err := r2.RequiredChecks(requiredRun(wt2)); err != nil || len(checks) != 0 || src != "" {
		t.Errorf("no base file: %q %q %v", checks, src, err)
	}
	_ = write
}

// The gate runs each required check on the head itself: a failing one blocks and names the check, a passing one is
// recorded with its head and exit code. A project without checks gets no required record or check.
func TestGateRunsRequiredChecks(t *testing.T) {
	r, s := testRunner(t, "claude-task-t-0001")
	for _, q := range []string{
		`ALTER TABLE projects ADD COLUMN gate_cmd TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE projects ADD COLUMN gate_timeout_s INTEGER NOT NULL DEFAULT 60`,
		`UPDATE projects SET gate_cmd='true' WHERE id='www'`,
		`UPDATE tasks SET acceptance='1. passes - cmd:true => exit 0' WHERE id='T-0001'`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	fake := r.Tools
	wt, git, write := requiredRepo(t, r, nil)
	realGit := r.Tools.Git
	r.Tools = fake
	r.Tools.Git = realGit
	r.Tools.Sh = RealTools(r.Env).Sh
	write(".hivemill/findings.json", `{"findings": []}`)
	write(".hivemill/evidence.json", `{"criteria": [{"id": 1}]}`)
	run := requiredRun(wt)
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	head := git("rev-parse", "HEAD")

	rec := r.Gate(run)
	if rec.Required != nil || rec.Checks["required"] != "" {
		t.Errorf("no required checks, nothing recorded: %+v %q", rec.Required, rec.Checks["required"])
	}
	for _, p := range rec.Problems {
		if strings.HasPrefix(p, "required") {
			t.Errorf("a project without required checks is blocked by them: %q", p)
		}
	}

	r.Env.Actor = "owner"
	if err := r.SetProjectChecks("www", []string{"grep -q head state", "test -f built"}); err != nil {
		t.Fatal(err)
	}
	rec = r.Gate(run)
	var blocked string
	for _, p := range rec.Problems {
		if strings.HasPrefix(p, "required: ") {
			blocked = p
		}
	}
	if !strings.Contains(blocked, "required check `test -f built`") || !strings.Contains(blocked, "failed: exit 1") ||
		strings.Contains(blocked, "grep -q head state") {
		t.Errorf("the failing check blocks by name, the passing one does not: %q", blocked)
	}
	if len(rec.Required) != 2 || rec.Required[0].Head != head || rec.Required[0].OK == nil || !*rec.Required[0].OK ||
		rec.Required[1].OK == nil || *rec.Required[1].OK || rec.Required[1].RC != 1 {
		t.Fatalf("one record per check on the head with its exit code: %+v", rec.Required)
	}
	if b, err := os.ReadFile(filepath.Join(r.logDir(run), "gate.json")); err != nil || !strings.Contains(string(b), `"required"`) {
		t.Errorf("gate.json keeps the required records: %v", err)
	}

	// a check that no longer fits before the gate's deadline is not run and blocks; a check that rewrites a tracked file
	// leaves the tree as it found it
	runs := r.runRequiredChecks(r.at(run), run, []string{"echo changed > state", "grep -q head state", "exit 255"}, head, t.TempDir(), time.Now().Add(time.Hour), true, nil)
	if !*runs[0].OK || runs[1].OK == nil || !*runs[1].OK {
		t.Errorf("the next check runs on the head, not on what the last one wrote: %+v", runs)
	}
	// a check's own exit 255 is never taken for a lost ssh connection
	if runs[2].OK == nil || *runs[2].OK || runs[2].RC != 254 {
		t.Errorf("a check's own exit 255: %+v", runs[2])
	}
	if st := git("status", "--porcelain", "--untracked-files=no"); st != "" {
		t.Errorf("the checks leave the tree changed: %q", st)
	}
	runs = r.runRequiredChecks(r.at(run), run, []string{"true"}, head, t.TempDir(), time.Now().Add(10*time.Second), true, nil)
	if runs[0].OK != nil || !strings.Contains(strings.Join(requiredProblems([]string{"true"}, runs, head), ""), "waits for the next stop: the gate's time") {
		t.Errorf("a check past the deadline: %+v", runs)
	}
	// a pass on the same head is kept, not run again; a pass on another head is not
	yes := true
	prior := []RequiredRun{{Cmd: "false", Head: head, OK: &yes, Note: "exit 0"}, {Cmd: "exit 3", Head: "old", OK: &yes}}
	runs = r.runRequiredChecks(r.at(run), run, []string{"false", "exit 3"}, head, t.TempDir(), time.Now().Add(time.Hour), true, prior)
	if !*runs[0].OK || *runs[1].OK || runs[1].RC != 3 {
		t.Errorf("reuse of a pass on the head only: %+v", runs)
	}
	// a check the gate's deadline cut short is not finished: no result, and the next stop runs it again
	minRun := requiredMinRun
	requiredMinRun = 0
	runs = r.runRequiredChecks(r.at(run), run, []string{"exit 124", "sleep 9"}, head, t.TempDir(), time.Now().Add(1500*time.Millisecond), true, nil)
	requiredMinRun = minRun
	if runs[1].OK != nil || !strings.Contains(runs[1].Note, "cut short, runs again at the next stop: the gate's time in the Stop hook ran out") {
		t.Errorf("a check cut by the deadline: %+v", runs)
	}
	// a check that exits 124 itself, well before the limit, failed
	if runs[0].OK == nil || *runs[0].OK || runs[0].RC != 124 {
		t.Errorf("a check's own exit 124: %+v", runs)
	}
	// a tree with uncommitted changes is not the head: nothing runs on it, and no pass is kept for the head
	runs = r.runRequiredChecks(r.at(run), run, []string{"true"}, head, t.TempDir(), time.Now().Add(time.Hour), false, nil)
	if runs[0].OK != nil || runs[0].Note != "waits for the next stop: the tree has uncommitted changes" {
		t.Errorf("a dirty tree: %+v", runs)
	}
	// a tree that cannot be put back to the head is not the head either: the check waits
	r.Tools.Git = func(dir string, args ...string) (int, string, string) {
		if len(args) > 0 && args[0] == "reset" {
			return 128, "", "fatal: Unable to create index.lock"
		}
		return realGit(dir, args...)
	}
	write("state", "rewritten\n")
	runs = r.runRequiredChecks(r.at(run), run, []string{"true"}, head, t.TempDir(), time.Now().Add(time.Hour), true, nil)
	r.Tools.Git = realGit
	git("checkout", "--", "state")
	if runs[0].OK != nil || !strings.Contains(runs[0].Note, "could not be reset to the head") {
		t.Errorf("a tree that cannot be reset: %+v", runs)
	}

	write("built", "")
	rec = r.Gate(run)
	for _, p := range rec.Problems {
		if strings.HasPrefix(p, "required") {
			t.Errorf("both checks pass: %q", p)
		}
	}
	if !strings.Contains(rec.Checks["required"], "2 required checks (config) passed") || len(rec.Required) != 2 || !*rec.Required[1].OK {
		t.Errorf("a passing check is recorded: %q %+v", rec.Checks["required"], rec.Required)
	}
}

// The judge never starts on a head without a passing record of each required check, and its packet lists every check
// with the factory's result: a missing record is UNPROVEN, never passed by construction.
func TestJudgeNeedsRequiredCheckRecord(t *testing.T) {
	r, _ := testRunner(t, "")
	head := strings.Repeat("b", 40)
	run := requiredRun(t.TempDir())
	run.State, run.Head, run.PRURL = Gated, head, "https://github.com/zz-test/www/pull/1"

	// no required checks: as before
	if err := r.judgeRequiredChecks(run); err != nil {
		t.Errorf("no checks, no refusal: %v", err)
	}
	if p, err := r.Packet(run); err != nil || !strings.Contains(p, "- none: the project declares no required checks") {
		t.Errorf("packet without checks: %v", err)
	}

	if err := r.SetProjectChecks("www", []string{"make build", "make bot-build"}); err != nil {
		t.Fatal(err)
	}
	ok, bad := true, false
	pass := func(cmd, h string) RequiredRun { return RequiredRun{Cmd: cmd, Head: h, OK: &ok, Note: "exit 0"} }
	for _, c := range []struct {
		name string
		gate *GateRecord
		want []string // the packet lines, and the refusal names the first check without a pass
	}{
		{"no gate record (a rescued PR)", nil, []string{"`make build`: UNPROVEN", "`make bot-build`: UNPROVEN"}},
		{"only one check ran", &GateRecord{Required: []RequiredRun{pass("make build", head)}},
			[]string{"`make build`: PASS", "`make bot-build`: UNPROVEN"}},
		{"a pass on another head", &GateRecord{Required: []RequiredRun{pass("make build", "old"), pass("make bot-build", "old")}},
			[]string{"`make build`: UNPROVEN", "`make bot-build`: UNPROVEN"}},
		{"a failed check", &GateRecord{Required: []RequiredRun{pass("make build", head),
			{Cmd: "make bot-build", Head: head, OK: &bad, RC: 2, Note: "exit 2"}}},
			[]string{"`make build`: PASS", "`make bot-build`: FAIL (exit 2"}},
	} {
		run.LastGate = c.gate
		err := r.judgeRequiredChecks(run)
		if !errors.Is(err, errRequiredChecks) || !strings.Contains(err.Error(), "make bot-build") {
			t.Errorf("%s: the judge may start: %v", c.name, err)
		}
		p, perr := r.Packet(run)
		if perr != nil {
			t.Fatal(perr)
		}
		for _, w := range c.want {
			if !strings.Contains(p, w) {
				t.Errorf("%s: packet lacks %q:\n%s", c.name, w, p)
			}
		}
	}

	// StartJudge does not start the judge: the session goes back to make the gate run the checks on its head
	round := run.Round
	if err := r.StartJudge(run); err != nil || len(run.Judges) != 0 || run.State != Working || run.Round != round+1 {
		t.Errorf("a head without the records reaches the judge or fails: %v judges %v state %s round %d", err, run.Judges, run.State, run.Round)
	}
	if last := run.History[len(run.History)-1]; !strings.Contains(last, "back to the session before the judge") {
		t.Errorf("history: %q", last)
	}

	// a rejudged head with no session to send it back to is held for a decision: never judged, never failed
	agent := run.Agent
	run.Agent, run.State = "", Gated
	if err := r.StartJudge(run); err != nil || len(run.Judges) != 0 || run.State != Held {
		t.Errorf("a head without the records and no session: %v judges %v state %s", err, run.Judges, run.State)
	}
	run.Agent, run.State = agent, Gated

	task, err := r.Store.Task(run.Task)
	if err != nil {
		t.Fatal(err)
	}
	run.LastGate = &GateRecord{Head: head, TaskDigest: taskDigest(task),
		Reruns:   []Rerun{{ID: 1, Kind: "cmd", OK: &ok, Note: "exit 0"}},
		Required: []RequiredRun{pass("make build", head), pass("make bot-build", head)}}
	if err := r.judgeRequiredChecks(run); err != nil {
		t.Errorf("both passed on the head: %v", err)
	}
	if p, _ := r.Packet(run); !strings.Contains(p, "`make bot-build`: PASS (exit 0 on head bbbbbbbbbbbb)") || strings.Contains(p, "UNPROVEN") {
		t.Errorf("packet with both passing:\n%s", p)
	}

	// a list that cannot be read holds the run before the judge; the next pass tries again
	if err := r.SetProjectChecks("www", nil); err != nil {
		t.Fatal(err)
	}
	r.Tools.Git = func(string, ...string) (int, string, string) { return 128, "", "fatal: not a git repository" }
	run.State, run.LastGate = Gated, nil
	if err := r.StartJudge(run); err != nil || len(run.Judges) != 0 || run.State != Gated || !strings.HasPrefix(run.MergeHold, "the judge waits: cannot list") {
		t.Errorf("an unreadable list: %v judges %v state %s hold %q", err, run.Judges, run.State, run.MergeHold)
	}
}

// A run about to fail is not rescued to the judge when its project has required checks: the rescued head has no run of
// them, so it could not reach the judge.
func TestRescueOpenPRNotWithRequiredChecks(t *testing.T) {
	r, _, run := landRunner(t, "OPEN", landHead)
	r.Env.Actor = "owner"
	if err := r.SetProjectChecks("www", []string{"make build"}); err != nil {
		t.Fatal(err)
	}
	if stall(r, run); run.State != Failed {
		t.Errorf("run %s", run.State)
	}
}

func TestRequiredCheckPipelineFailure(t *testing.T) {
	r, _ := testRunner(t, "")
	r.Tools.Sh = RealTools(r.Env).Sh
	wt, git, _ := requiredRepo(t, r, nil)
	run := requiredRun(wt)
	head := git("rev-parse", "HEAD")
	checks := []string{"false | cat", "printf 'passed\\n' | grep -q passed"}
	runs := r.runRequiredChecks(r.at(run), run, checks, head, t.TempDir(), time.Now().Add(time.Hour), true, nil)
	if len(runs) != 2 || runs[0].OK == nil || *runs[0].OK || runs[0].RC == 0 {
		t.Fatalf("a successful output filter hid the failing required command: %+v", runs)
	}
	if runs[1].OK == nil || !*runs[1].OK {
		t.Fatalf("successful pipeline should pass: %+v", runs[1])
	}
}

func TestRequiredChecksUseWorkerDeadline(t *testing.T) {
	r, _ := testRunner(t, "")
	head := strings.Repeat("a", 40)
	checks := 0
	r.SSH = func(_ string, _ string, limit time.Duration, script string) (int, string, string) {
		if strings.Contains(script, "rev-parse") {
			return 0, head, ""
		}
		if strings.Contains(script, "status") {
			return 0, "", ""
		}
		checks++
		if !strings.Contains(script, "gate exec") || !strings.Contains(script, "required") {
			t.Errorf("check lacks native worker deadline: %s", script)
		}
		if limit > time.Minute {
			t.Errorf("check transport outlives deadline: %s", limit)
		}
		return 124, "", ""
	}
	task := &Run{Task: "T-0001", Worktree: "/tmp/check-tree", RemoteHome: "/tmp/check-home"}
	got := r.runRequiredChecks(place{r: r, machine: "w1"}, task, []string{"sleep 30"}, head, t.TempDir(), time.Now().Add(time.Minute), true, nil)
	if checks != 1 || len(got) != 1 || got[0].OK == nil || *got[0].OK || got[0].RC != 124 {
		t.Fatalf("worker timeout became success: checks=%d runs=%+v", checks, got)
	}
}

func TestMergeCannotSkipNewRequiredCheck(t *testing.T) {
	f := gatedOn(t, Merging)
	f.run.TierApproved = f.run.Head
	f.run.TierApproval = &HeldApproval{Head: f.run.Head, Hold: "tier T3 is above " + MaxMechTier + "; the owner merges", At: nowISO(), By: "owner"}
	if err := f.r.SetProjectChecks(f.run.Project, []string{"make newly-required-build"}); err != nil {
		t.Fatal(err)
	}
	f.r.Merge(f.run)
	if len(f.merges) != 0 {
		t.Fatalf("merged without executing the current required check: %v", f.merges)
	}
}

func TestMergeRequiredChecksMustMatchFinalHead(t *testing.T) {
	for _, current := range []bool{false, true} {
		t.Run(map[bool]string{false: "stale head", true: "current head"}[current], func(t *testing.T) {
			f := gatedOn(t, Merging)
			f.run.TierApproved = f.run.Head
			f.run.TierApproval = &HeldApproval{Head: f.run.Head, Hold: "tier T3 is above " + MaxMechTier + "; the owner merges", At: nowISO(), By: "owner"}
			command := "make required-build"
			if err := f.r.SetProjectChecks(f.run.Project, []string{command}); err != nil {
				t.Fatal(err)
			}
			head := strings.Repeat("b", 40)
			if current {
				head = f.run.Head
			}
			passed := true
			f.run.LastGate.Required = []RequiredRun{{Cmd: command, Head: head, OK: &passed, RC: 0}}
			f.r.Merge(f.run)
			if (len(f.merges) == 1) != current {
				t.Fatalf("current=%v merges=%v hold=%s", current, f.merges, f.run.MergeHold)
			}
		})
	}
}

func TestMissingRequiredMergeCheckResumesOrdinaryRun(t *testing.T) { missingRequiredResume(t, false) }

func TestResumeForGateNamesGateRerunWording(t *testing.T) { missingRequiredResume(t, true) }

func missingRequiredResume(t *testing.T, wording bool) {
	t.Helper()
	f := gatedOn(t, Merging)
	f.run.Agent = "claude-task-t-0001"
	var prompt string
	hc := f.r.Tools.HC
	f.r.Tools.HC = func(args ...string) (int, string, string) {
		if len(args) >= 3 && args[0] == "send" {
			prompt = args[2]
		}
		return hc(args...)
	}
	if err := f.r.SetProjectChecks(f.run.Project, []string{"make required-build"}); err != nil {
		t.Fatal(err)
	}
	f.r.Merge(f.run)
	for _, want := range []string{"/code-review", ".hivemill/findings.json", ".hivemill/evidence.json", "gate runs the required commands", "stopping without findings.json defers the gate"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("resume prompt omits gate handoff requirement %q", want)
		}
	}
	if wording && !strings.Contains(prompt, "the gate runs criterion N on this head") {
		t.Errorf("resume prompt omits the safe wording: %q", prompt)
	}
	if len(f.merges) != 0 || f.run.State != Working || f.run.LastGate != nil || f.run.JudgeHead != "" {
		t.Fatalf("missing evidence did not return to a fresh gate: state=%s merges=%v gate=%+v judge=%s", f.run.State, f.merges, f.run.LastGate, f.run.JudgeHead)
	}
}

// A configured build-slot wrapper prefixes every required check, and the recorded exit is the inner command's exit.
func TestGateRequiredChecksUseBuildSlotWrapper(t *testing.T) {
	r, s := testRunner(t, "claude-task-t-0001")
	r.Tools.Sh = RealTools(r.Env).Sh
	wt, git, _ := requiredRepo(t, r, nil)
	run := requiredRun(wt)
	head := git("rev-parse", "HEAD")

	dir := t.TempDir()
	trace := filepath.Join(dir, "trace")
	wrapper := filepath.Join(dir, "slot")
	script := "#!/bin/sh\necho \"slot $*\" >> " + trace + "\nexec \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	// no wrapper configured: checks run as before
	runs := r.runRequiredChecks(r.at(run), run, []string{"true"}, head, t.TempDir(), time.Now().Add(time.Hour), true, nil)
	if runs[0].OK == nil || !*runs[0].OK {
		t.Fatalf("no wrapper: %+v", runs)
	}
	if _, err := os.Stat(trace); err == nil {
		t.Fatal("the wrapper ran though none is configured")
	}

	if _, err := s.db.Exec(`INSERT OR REPLACE INTO hm_config(key,value) VALUES('build_slot_wrapper',?)`, wrapper); err != nil {
		t.Fatal(err)
	}
	runs = r.runRequiredChecks(r.at(run), run, []string{"true", "exit 3"}, head, t.TempDir(), time.Now().Add(time.Hour), true, nil)
	b, _ := os.ReadFile(trace)
	if strings.Count(string(b), "slot bash -o pipefail -c") != 2 {
		t.Errorf("each check runs through the wrapper: %q", b)
	}
	if runs[0].OK == nil || !*runs[0].OK || runs[0].RC != 0 {
		t.Errorf("a passing inner command: %+v", runs[0])
	}
	if runs[1].OK == nil || *runs[1].OK || runs[1].RC != 3 {
		t.Errorf("a failing inner command records its own nonzero exit: %+v", runs[1])
	}
}

func TestBuildSlotWrapperConfigKeyIsSettable(t *testing.T) {
	if _, ok := Defaults["build_slot_wrapper"]; !ok {
		t.Fatal("build_slot_wrapper is not a known config key")
	}
}

// build_slot_wrapper names a command every required check runs through, so only the owner sets it.
func TestBuildSlotWrapperIsOwnerReserved(t *testing.T) {
	if !BossConfigReserved("build_slot_wrapper") {
		t.Fatal("the boss without owner words must be refused build_slot_wrapper")
	}
	if !consoleReserved("build_slot_wrapper") || !consoleSecret("build_slot_wrapper") {
		t.Fatal("the console must refuse build_slot_wrapper and never show its value")
	}
}

package hm

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A proof that cannot pass is marked as the spec's fault: it exits 2 or 127, or fails the same way on the base commit.
// A task that fails on it says so in task.failed.
func TestGateSpecDefect(t *testing.T) {
	r, s := testRunner(t, "claude-task-t-0001")
	for _, query := range []string{
		`ALTER TABLE projects ADD COLUMN gate_cmd TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE projects ADD COLUMN gate_timeout_s INTEGER NOT NULL DEFAULT 60`,
	} {
		if _, err := s.db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	// This fixture runs real proofs, not the test binary as the affected CLI.
	if _, err := s.db.Exec(`UPDATE projects SET gate_cmd='true' WHERE id='www'`); err != nil {
		t.Fatal(err)
	}
	fake, real := r.Tools, RealTools(r.Env)
	wt := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		rc, out, errs := real.Git(wt, append([]string{"-c", "user.name=zz", "-c", "user.email=zz@users.noreply.github.com",
			"-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
		if rc != 0 {
			t.Fatalf("git %v: %s", args, errs)
		}
		return strings.TrimSpace(out)
	}
	write := func(name, text string) {
		t.Helper()
		_ = os.MkdirAll(filepath.Dir(filepath.Join(wt, name)), 0o755)
		if err := os.WriteFile(filepath.Join(wt, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	write(".gitignore", ".hivemill/\n")
	write("state", "base\n")
	git("add", "-A")
	git("commit", "-q", "-m", "base")
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	write("state", "head\n")
	git("commit", "-q", "-a", "-m", "head")
	write(".hivemill/findings.json", `{"findings": []}`)
	write(".hivemill/evidence.json", `{"criteria": [{"id": 1}, {"id": 2}, {"id": 3}, {"id": 4}, {"id": 5}]}`)
	r.Tools = fake
	r.Tools.Git = func(dir string, args ...string) (int, string, string) {
		if args[0] == "fetch" {
			return 0, "", ""
		}
		return real.Git(dir, args...)
	}
	r.Tools.Sh = real.Sh
	_, err := s.db.Exec(`UPDATE tasks SET acceptance=? WHERE id='T-0001'`, strings.Join([]string{
		"1. missing command - cmd:false-no-such-cmd => exit 0",
		"2. usage error - cmd:exit 2 => exit 0",
		"3. broken on the base too - cmd:echo broken in $PWD; exit 1 => exit 0",
		"4. the work broke it - cmd:cat state; grep -q base state => exit 0",
		"5. passes - cmd:true => exit 0",
	}, "\n"))
	if err != nil {
		t.Fatal(err)
	}
	run := &Run{Task: "T-0001", Goal: "G-001", Project: "www", Repo: "zz-test/www", Base: "main", Worktree: wt,
		Branch: "factory/t-0001", Agent: "claude-task-t-0001", State: Working, Round: 1}
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}

	rec := r.Gate(run)
	problem := func(id string) string {
		for _, p := range rec.Problems {
			if strings.Contains(p, "criterion "+id+" ") {
				return p
			}
		}
		return ""
	}
	for _, id := range []string{"1", "2", "3"} {
		if p := problem(id); !strings.HasPrefix(p, "spec defect:") {
			t.Errorf("criterion %s: want a spec defect, got %q", id, p)
		}
	}
	if p := problem("4"); p == "" || strings.HasPrefix(p, "spec defect:") {
		t.Errorf("criterion 4 passes on the base, so it is the work's failure: %q", p)
	}
	if p := problem("5"); p != "" {
		t.Errorf("criterion 5 passed: %q", p)
	}
	if len(rec.Problems) == 0 || !strings.HasPrefix(rec.Problems[0], "spec defect:") {
		t.Errorf("spec defects lead the problems: %q", rec.Problems)
	}
	if _, err := os.Stat(baseCheckout(wt)); !os.IsNotExist(err) || strings.Count(git("worktree", "list"), "\n") != 0 {
		t.Errorf("the base checkout is removed: %v %s", err, git("worktree", "list"))
	}

	// a checkout an interrupted gate left is gone before the proofs run; over the time budget nothing runs on the base
	if err := os.MkdirAll(baseCheckout(wt), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(baseCheckout(wt), "state"), []byte("left over\n"), 0600); err != nil {
		t.Fatal(err)
	}
	old := baseRunBudget
	baseRunBudget = 0
	rec = r.Gate(run)
	baseRunBudget = old
	if _, err := os.Stat(baseCheckout(wt)); !os.IsNotExist(err) {
		t.Errorf("a left over base checkout is removed: %v", err)
	}
	if p := problem("3"); p == "" || strings.HasPrefix(p, "spec defect:") {
		t.Errorf("over the budget, criterion 3 is not judged: %q", p)
	}

	failedKind := func() any {
		t.Helper()
		evs, err := r.Log.Read()
		if err != nil {
			t.Fatal(err)
		}
		last := evs[len(evs)-1]
		if last.Event != "task.failed" {
			t.Fatalf("last event %s", last.Event)
		}
		return last.Data["reason_kind"]
	}
	_ = s.SetCfg("gate_hold_blocks", "99") // this test pins the fail-at-cap path
	for i := 0; i < 3; i++ {
		var out bytes.Buffer
		if err := r.GateHook(strings.NewReader(`{}`), &out); err != nil {
			t.Fatal(err)
		}
	}
	if k := failedKind(); k != "spec_defect" {
		t.Errorf("reason_kind %v, want spec_defect", k)
	}
	for _, c := range []struct {
		block, reason string
		want          any
	}{
		{"spec defect: x", "stalled: idle", "spec_defect"},
		{"spec defect: x", "budget: over", nil},
		{"pr: no open PR\ncommitted: quotes spec defect: in passing", "gate blocked 3 times", nil},
	} {
		classified := ""
		if c.want != nil {
			classified = c.block
		}
		r.fail(&Run{Task: "T-0001", LastBlock: c.block, SpecDefect: classified, SpecDefectHead: git("rev-parse", "HEAD"), Worktree: wt}, c.reason)
		if k := failedKind(); k != c.want {
			t.Errorf("%q after %q: reason_kind %v, want %v", c.reason, c.block, k, c.want)
		}
		evs, _ := r.Log.Read()
		if reason, _ := evs[len(evs)-1].Data["reason"].(string); strings.Contains(reason, "; spec defect: x") != (c.want != nil) {
			t.Errorf("a tagged reason names the defect: %q", reason)
		}
	}

	// a proof that hangs on the base commit is cut there, and is then not a spec defect
	oldSlack := baseSlack
	baseSlack = time.Second
	defer func() { baseSlack = oldSlack }()
	began := time.Now()
	crit := []Criterion{{ID: 1, Kind: "cmd", Proof: "grep -q head state || sleep 60; exit 1", Expect: "exit 0"}}
	logs := t.TempDir()
	head := r.rerunProofs(r.at(run), run, crit, logs)
	if why := r.specDefects(r.at(run), run, crit, head, git("rev-parse", "HEAD~1"), logs); len(why) != 0 || time.Since(began) > 30*time.Second {
		t.Errorf("hang on the base: %v after %s", why, time.Since(began))
	}
}

// gateStops stops the task session n times on a gate with the same problems and returns the hook outputs.
func gateStops(t *testing.T, r *Runner, s *SQLite, n int) []string {
	t.Helper()
	run := &Run{Task: "T-0001", Goal: "G-001", Project: "www", Repo: "zz-test/www", Base: "main", Worktree: t.TempDir(),
		Branch: "factory/t-0001", Agent: "claude-task-t-0001", State: Working, Round: 1}
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(run.Worktree, ".hivemill"), 0o755)
	_ = os.WriteFile(filepath.Join(run.Worktree, ".hivemill", "findings.json"), []byte(`{"findings": []}`), 0o600)
	var outs []string
	for i := 0; i < n; i++ {
		var out bytes.Buffer
		if err := r.GateHook(strings.NewReader(`{"session_id":"s-1"}`), &out); err != nil {
			t.Fatal(err)
		}
		outs = append(outs, out.String())
	}
	return outs
}

// Two blocks on the same problems in one round hold the run for the boss: no third nudge.
func TestGateHoldsAfterTwoBlocks(t *testing.T) {
	r, s := testRunner(t, "claude-task-t-0001")
	if cfgInt(s, "gate_hold_blocks") != 2 || cfgInt(s, "gate_max_blocks") != 3 {
		t.Fatalf("defaults hold %d max %d", cfgInt(s, "gate_hold_blocks"), cfgInt(s, "gate_max_blocks"))
	}
	outs := gateStops(t, r, s, 3)
	if !strings.Contains(outs[0], `"decision":"block"`) || !strings.Contains(outs[0], "(1/2)") {
		t.Errorf("stop 1 is nudged: %q", outs[0])
	}
	if outs[1] != "" || outs[2] != "" {
		t.Errorf("no nudge after the hold: %q", outs[1:])
	}
	got, _ := s.Run("T-0001")
	if got.State != Held || got.GateBlocks != 2 || !strings.HasPrefix(got.MergeHold, "gate blocked 2 times in round 1: ") ||
		!strings.Contains(got.MergeHold, "uncommitted") {
		t.Errorf("run %s blocks %d hold %q", got.State, got.GateBlocks, got.MergeHold)
	}
	if events(t, r, "gate.blocked") != 2 || events(t, r, "run.held") != 1 || events(t, r, "task.failed") != 0 {
		t.Errorf("events: %d blocked, %d held, %d failed", events(t, r, "gate.blocked"), events(t, r, "run.held"), events(t, r, "task.failed"))
	}
	var status, waits string
	_ = s.db.QueryRow(`SELECT status, waits FROM tasks WHERE id='T-0001'`).Scan(&status, &waits)
	if status != "blocked" || waits != "owner" {
		t.Errorf("task %s/%s, want blocked/owner", status, waits)
	}
	asks, err := s.Asks("open")
	if err != nil || len(asks) != 1 || !strings.Contains(asks[0].Question, "answer with what to change") ||
		strings.Contains(asks[0].Question, "approved") {
		t.Errorf("held question %v: %+v", err, asks)
	}
}

// One block nudges the session as before.
func TestGateOneBlockNudges(t *testing.T) {
	r, s := testRunner(t, "claude-task-t-0001")
	outs := gateStops(t, r, s, 1)
	if !strings.Contains(outs[0], `"decision":"block"`) || !strings.Contains(outs[0], "Factory gate (1/2)") {
		t.Errorf("stop 1: %q", outs[0])
	}
	if got, _ := s.Run("T-0001"); got.State != Working || got.MergeHold != "" {
		t.Errorf("run %s hold %q", got.State, got.MergeHold)
	}
}

// gate_hold_blocks at or above gate_max_blocks keeps the fail at the cap.
func TestGateHoldAboveCapFailsAtCap(t *testing.T) {
	r, s := testRunner(t, "claude-task-t-0001")
	_ = s.SetCfg("gate_hold_blocks", "5")
	outs := gateStops(t, r, s, 3)
	for i, want := range []string{"(1/3)", "(2/3)"} {
		if !strings.Contains(outs[i], `"decision":"block"`) || !strings.Contains(outs[i], want) {
			t.Errorf("stop %d: %q", i+1, outs[i])
		}
	}
	got, _ := s.Run("T-0001")
	if outs[2] != "" || got.State != Failed || !strings.HasPrefix(got.FailReason, "gate blocked 3 times in round 1: ") ||
		events(t, r, "run.held") != 0 {
		t.Errorf("stop 3 %q: run %s %q", outs[2], got.State, got.FailReason)
	}
}

// A hold-count block whose only problem is the missing PR still rescues an open PR instead of holding the run.
func TestGateHoldRescuesNoPROnly(t *testing.T) {
	r, _, run := landRunner(t, "OPEN", landHead)
	run.GateBlocks = 2
	if !r.gateCapped(run, []string{noPRProblem + "factory/t-0001: push"}, 3) {
		t.Fatal("not capped at gate_hold_blocks")
	}
	if run.State != Gated || run.PRURL != landPR || run.MergeHold != "" || events(t, r, "run.rescued") != 1 || events(t, r, "run.held") != 0 {
		t.Errorf("run %s %q hold %q", run.State, run.PRURL, run.MergeHold)
	}
	// without an open PR to rescue, the run is held, and a stored PR of an earlier round (closed by now) is dropped
	r, _, run = landRunner(t, "OPEN", landHead)
	noOpenPR(r)
	run.GateBlocks, run.PRURL = 2, landPR
	if !r.gateCapped(run, []string{noPRProblem + "factory/t-0001: push"}, 3) || run.State != Held || run.PRURL != "" ||
		!strings.HasPrefix(run.MergeHold, "gate blocked 2 times in round 1: "+noPRProblem) {
		t.Errorf("run %s pr %q hold %q", run.State, run.PRURL, run.MergeHold)
	}
}

// A runner pass that filed the usual held question first (it offers an approval) gets the gate hold's wording.
func TestGateHoldRewordsAnEarlierHeldQuestion(t *testing.T) {
	r, s, run := landRunner(t, "OPEN", landHead)
	sq, err := r.sq()
	if err != nil {
		t.Fatal(err)
	}
	run.State = Held
	r.fileHeldAsk(sq, run, "gate blocked 2 times in round 1: x")
	run.State, run.GateBlocks = Working, 2
	if !r.gateCapped(run, []string{"affected: tests failed"}, 3) || run.State != Held {
		t.Fatalf("run %s", run.State)
	}
	asks, err := s.Asks("open")
	if err != nil || len(asks) != 1 || strings.Contains(asks[0].Question, "approved") ||
		!strings.Contains(asks[0].Question, "answer with what to change") {
		t.Errorf("held question %v: %+v", err, asks)
	}
}

// At gate_hold_blocks an eval run and a run with a spec defect are nudged on and fail at the cap; a held run keeps its
// open PR, and its earlier judged head is not the boss's to approve.
func TestGateHoldFallsBackToFail(t *testing.T) {
	for name, set := range map[string]func(run *Run){
		"eval run":    func(run *Run) { run.Eval, run.EvalMode = true, EvalFull },
		"spec defect": func(run *Run) { run.SpecDefect, run.SpecDefectHead = specDefect+" criterion 1: exit 127", landHead },
	} {
		r, _, run := landRunner(t, "OPEN", landHead)
		set(run)
		run.GateBlocks = 2
		if r.gateCapped(run, []string{"affected: tests failed"}, 3) || run.State != Working {
			t.Errorf("%s: at the hold count: run %s hold %q", name, run.State, run.MergeHold)
		}
		run.GateBlocks = 3
		if !r.gateCapped(run, []string{"affected: tests failed"}, 3) || run.State != Failed || run.MergeHold != "" {
			t.Errorf("%s: at the cap: run %s hold %q", name, run.State, run.MergeHold)
		}
	}
	r, s, run := landRunner(t, "OPEN", landHead)
	run.GateBlocks, run.JudgeHead = 2, landHead
	if !r.gateCapped(run, []string{"affected: tests failed"}, 3) || run.State != Held || run.PRURL != landPR {
		t.Errorf("run %s pr %q", run.State, run.PRURL)
	}
	if got, _ := s.Run(run.Task); got.State != Held || got.PRURL != landPR || got.Agent != run.Agent || got.JudgeHead != "" {
		t.Errorf("saved run %s pr %q agent %q judged %q", got.State, got.PRURL, got.Agent, got.JudgeHead)
	}
}

// T-2341: a cmd: proof the shell cannot run (a quote a mangled dollar sign leaves, a command that does not exist) fails
// the gate, even when its error message holds the expected text; one that ran still passes, and `=> exit N` is kept.
func TestCmdProofDollarNotSilentPass(t *testing.T) {
	r, _ := testRunner(t, "claude-task-t-0001")
	r.Tools.Sh = RealTools(r.Env).Sh
	run := &Run{Task: "T-0001", Worktree: t.TempDir()}
	crit := []Criterion{
		{ID: 1, Kind: "cmd", Proof: `go test ./x/ -run (^TestX$) -count=1`, Expect: "TestX"},
		{ID: 2, Kind: "cmd", Proof: `zz-no-such-proof-cmd -run TestX`, Expect: "zz-no-such-proof-cmd"},
		{ID: 3, Kind: "cmd", Proof: `go test ./x/ -run '^TestX$'' -count=1`, Expect: "exit 0"},
		{ID: 4, Kind: "cmd", Proof: `zz-no-such-proof-cmd`, Expect: "empty"},
		{ID: 5, Kind: "cmd", Proof: `echo '--- PASS: TestX'`, Expect: "--- PASS: TestX"},
		{ID: 6, Kind: "cmd", Proof: `zz-no-such-proof-cmd`, Expect: "exit 127"},
	}
	got := r.rerunProofs(r.at(run), run, crit, t.TempDir())
	if len(got) != len(crit) {
		t.Fatalf("%+v", got)
	}
	for i, x := range got {
		want := crit[i].ID >= 5
		if x.OK == nil || *x.OK != want {
			t.Errorf("criterion %d: ok %v, want %v (%s)", x.ID, x.OK != nil && *x.OK, want, x.Note)
		}
	}
	for _, i := range []int{0, 1} {
		if !strings.Contains(got[i].Note, "did not run") {
			t.Errorf("criterion %d: %q", got[i].ID, got[i].Note)
		}
	}
	// The proof as the remote shell got it may differ from the one filed (T-2328), and its bash may speak another
	// language or follow a transport banner: the untranslated "bash: -c: <line> N:" shape alone counts.
	localized := "bash: -c: Zeile 1: Syntaxfehler beim unerwarteten Symbol\nbash: -c: Zeile 1: `go test -run (^TestX)'\n"
	banner := "Warning: Permanently added the host key\n/usr/bin/bash: -c: line 1: syntax error near unexpected token `('\n" +
		"/usr/bin/bash: -c: line 1: `go test -run (^TestX)'\n"
	french := "bash: -c : ligne 1 : erreur de syntaxe\nbash: -c : ligne 1 : `go test -run (^TestX)'\n"
	eval := "bash: eval: line 1: syntax error near unexpected token `('\nbash: eval: line 1: `go test -run (^TestX)'\n"
	glued := "TestXbash: eval: line 1: syntax error near unexpected token `('\n"
	for _, text := range []string{localized, banner, french, eval, glued} {
		if !proofDidNotRun("TestX", 2, text) {
			t.Errorf("a syntax error passed: %q", text)
		}
		if !proofDidNotRun("exit 2", 2, text) {
			t.Errorf("a syntax error passed an exit 2 expectation: %q", text)
		}
	}
	if proofDidNotRun("exit 2", 2, "usage: hivemill") || proofDidNotRun("exit 127", 127, "") || proofDidNotRun("TestX", 2, "TestX") ||
		proofDidNotRun("usage", 2, "bash: line 1: cd: nope: No such file or directory\nusage: x\n") {
		t.Error("a proof that ran was counted as not run")
	}
	// Fail-closed: a script whose own bash -c fails with exit 2 cannot be told apart from the proof's shell.
	if !proofDidNotRun("3 problems", 2, "bash: -c: line 1: syntax error near unexpected token `('\n3 problems\n") {
		t.Error("a nested bash -c syntax error with exit 2 passed")
	}
}

func TestCmdProofPipelineCannotHideShellFailure(t *testing.T) {
	r, _ := testRunner(t, "claude-task-t-0001")
	r.Tools.Sh = RealTools(r.Env).Sh
	run := &Run{Task: "T-0001", Worktree: t.TempDir()}
	crit := []Criterion{
		{ID: 1, Kind: "cmd", Proof: `eval 'echo (' 2>&1 | cat`, Expect: "syntax error"},
		{ID: 2, Kind: "cmd", Proof: `zz-no-such-proof-command 2>&1 | cat`, Expect: "zz-no-such-proof-command"},
		{ID: 3, Kind: "cmd", Proof: `printf 'verified\n' | grep -F verified`, Expect: "verified"},
	}
	for _, x := range r.rerunProofs(r.at(run), run, crit, t.TempDir()) {
		want := x.ID == 3
		if x.OK == nil || *x.OK != want {
			t.Errorf("criterion %d accepted=%v, want %v (%s)", x.ID, x.OK != nil && *x.OK, want, x.Note)
		}
	}
}

// The gate-blocked question counts the automatic runs and calls them exhausted only when the re-queue was used.
func TestHeldAskStatesAutomaticRuns(t *testing.T) {
	for _, tc := range []struct {
		timeouts int
		want     string
		not      string
	}{{0, "ran this head 1 time(s) automatically.", "exhausted"}, {1, "ran this head 2 time(s) automatically. Automatic retries are exhausted.", ""}} {
		r, s, run := landRunner(t, "OPEN", landHead)
		sq, err := r.sq()
		if err != nil {
			t.Fatal(err)
		}
		run.State, run.LocalCI = Held, &LocalCI{Head: landHead, RC: 1, Blocked: "infra"}
		j := r.newCIJob(run, landHead, "true", time.Minute, r.logDir(run))
		j.Timeouts = tc.timeouts
		if err := r.saveCIJob(j); err != nil {
			t.Fatal(err)
		}
		r.fileHeldAsk(sq, run, "gate blocked")
		asks, err := s.Asks("open")
		if err != nil || len(asks) != 1 || !strings.Contains(asks[0].Question, tc.want) || (tc.not != "" && strings.Contains(asks[0].Question, tc.not)) {
			t.Errorf("timeouts %d: %v %+v", tc.timeouts, err, asks)
		}
	}
}

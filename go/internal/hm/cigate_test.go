package hm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var (
	headA = strings.Repeat("a", 40)
	headC = strings.Repeat("c", 40)
)

// localCIFake is a runner on project www with a gate_cmd, a recording gh and a clone whose HEAD follows checkouts.
type localCIFake struct {
	r        *Runner
	s        *SQLite
	run      *Run
	clone    string   // the task clone's HEAD
	gateHead string   // HEAD of the detached gate worktree
	gateDir  string   // its path while it exists
	moved    []string // checkouts in the task clone
	prHead   string   // the PR's head on GitHub
	checks   string   // statusCheckRollup of the PR
	gateRC   int      // gate_cmd exit code
	gateOut  string   // gate_cmd output, when set
	gateAt   []string // HEAD of the directory of each gate_cmd run
	gh       []string
	comments []string
}

func newLocalCIFake(t *testing.T, ciGate, gateCmd string) *localCIFake {
	t.Helper()
	r, s := testRunner(t, "")
	for _, q := range []string{
		`ALTER TABLE projects ADD COLUMN gate_cmd TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE projects ADD COLUMN gate_timeout_s INTEGER NOT NULL DEFAULT 3600`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`UPDATE projects SET gate_cmd=?, ci_gate=? WHERE id='www'`, gateCmd, ciGate); err != nil {
		t.Fatal(err)
	}
	f := &localCIFake{r: r, s: s, clone: headA, prHead: headA, checks: `[]`}
	r.Tools.Git = func(dir string, args ...string) (int, string, string) {
		switch args[0] {
		case "rev-parse":
			if dir == f.gateDir {
				return 0, f.gateHead, ""
			}
			return 0, f.clone, ""
		case "checkout":
			f.moved = append(f.moved, strings.Join(args, " "))
		case "worktree":
			switch args[1] {
			case "add":
				f.gateDir, f.gateHead = args[len(args)-2], args[len(args)-1]
			case "remove":
				f.gateDir = ""
			}
		}
		return 0, "", ""
	}
	r.Tools.Sh = func(dir string, _ time.Duration, _ []string, a ...string) (int, string) {
		if len(a) == 3 && a[2] == gateCmd {
			at := "outside the gate worktree: " + dir
			if dir == f.gateDir {
				at = f.gateHead
			}
			f.gateAt = append(f.gateAt, at)
			return f.gateRC, or(f.gateOut, "building\nzz-gate-output-line\n")
		}
		return 0, ""
	}
	r.Tools.GH = func(stdin string, args ...string) (int, string, string) {
		f.gh = append(f.gh, strings.Join(args, " "))
		switch {
		case len(args) > 1 && args[1] == "view":
			return 0, `{"number":1,"state":"OPEN","headRefOid":"` + f.prHead + `","isDraft":false,"mergeable":"MERGEABLE",` +
				`"statusCheckRollup":` + f.checks + `}`, ""
		case len(args) > 1 && args[1] == "comment":
			f.comments = append(f.comments, stdin)
		}
		return 0, "", ""
	}
	wt := t.TempDir()
	_ = os.MkdirAll(filepath.Join(wt, ".hivemill"), 0o755)
	f.run = &Run{Task: "T-0001", Goal: "G-001", Project: "www", Repo: "zz-test/www", Base: "main", Worktree: wt,
		Branch: "factory/t-0001", Agent: "claude-task-t-0001", State: Gated, Round: 1, Head: headA, LastGate: gatePassed(headA),
		PRURL: "https://github.com/zz-test/www/pull/1"}
	currentGateFixture(t, f.s, f.run)
	return f
}

func (f *localCIFake) factoryCfg(t *testing.T, key, value string) {
	t.Helper()
	if _, err := f.s.db.Exec(`INSERT OR REPLACE INTO config(key, value) VALUES(?, ?)`, key, value); err != nil {
		t.Fatal(err)
	}
}

func TestCIGateNoneSkipsChecks(t *testing.T) {
	f := newLocalCIFake(t, "none", "make test")
	f.factoryCfg(t, "required_checks", "build")
	// a PR check that failed is not read
	f.checks = `[{"__typename":"CheckRun","name":"other","status":"COMPLETED","conclusion":"FAILURE"}]`
	f.r.gated(f.run)
	if len(f.gateAt) != 1 || f.run.CIRounds != 0 || f.run.JudgeHead != headA {
		t.Fatalf("gate runs %v, ci rounds %d, judge head %q (%s)", f.gateAt, f.run.CIRounds, f.run.JudgeHead, f.run.FailReason)
	}
	_ = f.s.Verdict(f.run.Task, f.run.PRURL, headA, "pass", "ok", "judge")
	in, _, err := f.r.gatherMerge(f.run)
	if err != nil {
		t.Fatal(err)
	}
	if in.CI != "green" || len(in.MissingChecks) != 0 {
		t.Fatalf("ci %q missing %v", in.CI, in.MissingChecks)
	}
	// the other merge checks still decide
	in.Tier, in.IdentityOK, in.PublicTextOK, in.MainRun = "T1", true, true, "none"
	if d := Decide(in); d.Action != "merge" {
		t.Errorf("decision %+v", d)
	}
	in.IdentityOK = false
	if d := Decide(in); d.Action != "block" {
		t.Errorf("identity must still block: %+v", d)
	}
}

func TestCIGateNoneRerunsOnNewHead(t *testing.T) {
	f := newLocalCIFake(t, "none", "make test")
	f.run.LocalCI = &LocalCI{Head: headA}
	// before the judge: the PR head moved after the gate ran
	f.prHead, f.run.LastGate = headC, gatePassed(headC)
	currentGateFixture(t, f.s, f.run)
	f.r.gated(f.run)
	if strings.Join(f.gateAt, ",") != headC || f.run.LocalCI.Head != headC || f.run.JudgeHead != headC {
		t.Fatalf("gate runs %v, result %+v, judge head %q", f.gateAt, f.run.LocalCI, f.run.JudgeHead)
	}
	// gate_cmd never runs in the task clone and its worktree does not stay
	if len(f.moved) != 0 || f.gateDir != "" {
		t.Errorf("checkouts in the clone %v, gate worktree left %q", f.moved, f.gateDir)
	}
	// before the merge: a head without a result gets one, and nothing merges in that pass
	f.run.LocalCI, f.run.State, f.gateAt = &LocalCI{Head: headA}, Merging, nil
	_ = f.s.Verdict(f.run.Task, f.run.PRURL, headC, "pass", "ok", "judge")
	f.r.Merge(f.run)
	if strings.Join(f.gateAt, ",") != headC || f.run.LocalCI.Head != headC || f.run.State != Merging || merged(f.gh) {
		t.Fatalf("gate runs %v, result %+v, state %s, hold %q, gh %v", f.gateAt, f.run.LocalCI, f.run.State, f.run.MergeHold, f.gh)
	}
	// the same head is not run twice, and the dry run never runs it
	f.r.Merge(f.run)
	f.prHead = headA
	if _, d, err := f.r.MergeDecision(f.run); err != nil || len(f.gateAt) != 1 {
		t.Fatalf("gate runs %v, %+v %v", f.gateAt, d, err)
	}
	// red at merge time counts as a CI round too
	h := newLocalCIFake(t, "none", "make test")
	h.run.LocalCI, h.run.State, h.run.CIRounds = &LocalCI{Head: headA, RC: 2, Cmd: "make test", LimitS: 3600}, Merging, 99
	_ = h.s.Verdict(h.run.Task, h.run.PRURL, headA, "pass", "ok", "judge")
	h.r.Merge(h.run)
	if h.run.State != Failed || !strings.Contains(h.run.FailReason, "gate_cmd exit 2") {
		t.Errorf("merge: state %s %q hold %q", h.run.State, h.run.FailReason, h.run.MergeHold)
	}
	// a red result on the new head resumes the task session instead of judging
	g := newLocalCIFake(t, "none", "make test")
	g.gateRC, g.run.CIRounds = 2, 99
	g.r.gated(g.run)
	if g.run.State != Failed || !strings.Contains(g.run.FailReason, "gate_cmd exit 2") || len(g.run.Judges) != 0 {
		t.Errorf("state %s %q judges %v", g.run.State, g.run.FailReason, g.run.Judges)
	}
}

func TestCIGateNoneNeedsGateCmd(t *testing.T) {
	f := newLocalCIFake(t, "none", "")
	_, _ = f.s.db.Exec(`UPDATE tasks SET status='todo' WHERE id='T-0001'`)
	err := f.r.Start("T-0001")
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "no gate_cmd") {
		t.Fatalf("dispatch: %v", err)
	}
	if run, _ := f.s.Run("T-0001"); run != nil {
		t.Errorf("a refused task has no run: %+v", run)
	}
	// a run that exists already is never merged untested either
	rec := f.r.Gate(f.run)
	if !strings.Contains(strings.Join(rec.Problems, "\n"), "never merged untested") {
		t.Errorf("gate problems %q", rec.Problems)
	}
	f.r.gated(f.run)
	if f.run.State != Gated || !strings.Contains(f.run.MergeHold, "never merged untested") {
		t.Errorf("state %s hold %q", f.run.State, f.run.MergeHold)
	}
}

func TestCIGateNonePostsExitCode(t *testing.T) {
	f := newLocalCIFake(t, "none", "make test")
	terms := filepath.Join(t.TempDir(), "terms")
	_ = os.WriteFile(terms, []byte("zz-never-matches-term\n"), 0o600)
	f.factoryCfg(t, "scrub_terms_file", terms)
	f.run.State = Merging
	_ = f.s.Verdict(f.run.Task, f.run.PRURL, headA, "pass", "ok", "judge")
	f.run.JudgeHead = headA
	f.r.Merge(f.run)
	f.r.postLocalCI(f.run)
	if len(f.comments) != 1 {
		t.Fatalf("one comment per head, got %q", f.comments)
	}
	for _, want := range []string{"exit 0 on head " + headA, "    zz-gate-output-line"} {
		if !strings.Contains(f.comments[0], want) {
			t.Errorf("comment lacks %q: %q", want, f.comments[0])
		}
	}
	// a new head gets its own comment with its own exit code
	f.run.LocalCI = &LocalCI{Head: headC, RC: 3, Tail: "boom"}
	f.r.postLocalCI(f.run)
	if len(f.comments) != 2 || !strings.Contains(f.comments[1], "exit 3 on head "+headC) {
		t.Errorf("comments %q", f.comments)
	}
	// without the public-text guard the log stays off the PR, the exit code does not
	f.factoryCfg(t, "scrub_terms_file", "")
	t.Setenv("SCRUB_TERMS_FILE", "")
	f.run.LocalCI = &LocalCI{Head: headA, RC: 1, Tail: "unchecked-output"}
	f.r.postLocalCI(f.run)
	if c := f.comments[len(f.comments)-1]; !strings.Contains(c, "exit 1") || strings.Contains(c, "unchecked-output") {
		t.Errorf("comment %q", c)
	}
}

func TestCIGatePRUnchanged(t *testing.T) {
	for _, mode := range []string{"", "pr"} {
		f := newLocalCIFake(t, mode, "make test")
		f.factoryCfg(t, "required_checks", "build")
		f.r.gated(f.run)
		if f.run.State != Gated || len(f.run.Judges) != 0 || len(f.gateAt) != 0 || len(f.comments) != 0 {
			t.Fatalf("%q: no checks yet is pending: state %s, gate runs %v", mode, f.run.State, f.gateAt)
		}
		// a recorded local result does not stand in for the PR checks
		f.run.LocalCI = &LocalCI{Head: headA}
		in, _, err := f.r.gatherMerge(f.run)
		if err != nil || in.CI != "pending" || strings.Join(in.MissingChecks, ",") != "build" {
			t.Errorf("%q: ci %q missing %v %v", mode, in.CI, in.MissingChecks, err)
		}
	}
}

func TestCIGateNoneEdges(t *testing.T) {
	f := newLocalCIFake(t, "none", "make test")
	// eval kickoffs carry no step for opening a PR
	f.run.CINone = true
	task := &Task{ID: "T-0001"}
	if k := EvalReviewKickoff(f.run, task); strings.Contains(k, "open the PR") {
		t.Errorf("eval kickoff %q", k)
	}
	// one huge last line leaves a note, not an empty tail
	if got := f.r.commentTail(strings.Repeat("x", 10000)); !strings.Contains(got, "gate-cmd.log") {
		t.Errorf("tail %q", got)
	}
	// a killed gate_cmd is red, so ci_rounds_max bounds it
	f.gateRC = -1
	if err := f.r.localCI(f.run, headA); err != nil || f.run.LocalCI == nil || f.run.LocalCI.RC != -1 {
		t.Errorf("killed: %v %+v", err, f.run.LocalCI)
	}
	f.run.LocalCI = nil
	// a merged run is not cancelled by a late stop, and merge by hand only acts on a merging run
	f.run.State = Merged
	_ = f.s.PutRun(f.run)
	if err := f.r.Stop(f.run.Task); !errors.Is(err, ErrRefused) {
		t.Errorf("stop: %v", err)
	}
	if _, err := f.r.MergeTask(f.run.Task); !errors.Is(err, ErrRefused) {
		t.Errorf("merge: %v", err)
	}
	f.run.State = Gated
	// an override that cannot be read holds: no merge decision from the PR checks
	if _, err := f.s.db.Exec(`ALTER TABLE projects DROP COLUMN ci_gate`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.r.gatherMerge(f.run); err == nil {
		t.Error("gatherMerge decided without ci_gate")
	}
	f.r.gated(f.run)
	if f.run.State != Gated || len(f.run.Judges) != 0 || f.run.MergeHold == "" {
		t.Errorf("state %s hold %q", f.run.State, f.run.MergeHold)
	}
}

func TestCIGateProjectOverride(t *testing.T) {
	for _, c := range []struct {
		project, factory string
		none             bool
	}{
		{"", "", false},
		{"", "pr", false},
		{"", "none", true},
		{"", " None ", true},
		{"pr", "none", false},
		{"none", "pr", true},
		{"none", "", true},
	} {
		f := newLocalCIFake(t, c.project, "make test")
		f.factoryCfg(t, "judge_ci_gate", c.factory)
		if got := f.r.ciNone("www"); got != c.none {
			t.Errorf("project %q factory %q: none=%v", c.project, c.factory, got)
		}
	}
	// a factory DB from before the column gets it on open, with the factory key in charge
	f := newLocalCIFake(t, "", "make test")
	if _, err := f.s.db.Exec(`ALTER TABLE projects DROP COLUMN ci_gate`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := addCIGate(f.s.db); err != nil {
			t.Fatal(err)
		}
	}
	var v string
	if err := f.s.db.QueryRow(`SELECT ci_gate FROM projects WHERE id='www'`).Scan(&v); err != nil || v != "" {
		t.Errorf("ci_gate %q %v", v, err)
	}
}

func TestGateInfrastructureAndBaselineDoNotResumeCoder(t *testing.T) {
	for _, rc := range []int{75, 76} {
		t.Run(fmt.Sprint(rc), func(t *testing.T) {
			f := newLocalCIFake(t, "none", "gate")
			if err := f.s.PutRun(f.run); err != nil {
				t.Fatal(err)
			}
			f.gateRC = rc
			f.r.gated(f.run)
			if rc == 75 { // the first exit 75 runs once more at the same head; the second is the result
				if f.run.State == Held || f.run.LocalCI != nil {
					t.Fatalf("held on the first exit 75: %+v", f.run)
				}
				for i := 0; i < 4 && f.run.State != Held; i++ { // the passes that start and adopt the second run
					f.r.sweepLocalCI()
					if stored, err := f.s.Run(f.run.Task); err == nil && stored != nil {
						f.run = stored // the sweep recorded the second result on the stored run
					}
					f.r.gated(f.run)
				}
				if n := strings.Count(strings.Join(f.gateAt, ","), f.run.Head); n != 2 {
					t.Fatalf("gate runs at the head: %d (%v)", n, f.gateAt)
				}
			}
			if f.run.State != Held || f.run.CIRounds != 0 || f.run.LocalCI.Blocked == "" || len(f.run.Judges) != 0 || merged(f.gh) {
				t.Fatalf("infrastructure reached coder/judge/merge: %+v", f.run)
			}
		})
	}
}

// TestBaselineHoldTextNamesWayOut: a head held because main fails the same tests tells the owner the way out (fix main,
// then gate retry once) in its hold reason and its filed question, and names the failing tests.
func TestBaselineHoldTextNamesWayOut(t *testing.T) {
	f := newLocalCIFake(t, "none", "gate")
	// This public-log case must not depend on SCRUB_TERMS_FILE in the developer shell.
	publicTerms := filepath.Join(t.TempDir(), "public-terms.txt")
	if err := os.WriteFile(publicTerms, []byte("zz-flagged-term\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.factoryCfg(t, "scrub_terms_file", publicTerms)
	if err := f.s.PutRun(f.run); err != nil {
		t.Fatal(err)
	}
	f.gateRC = 76
	f.gateOut = "--- FAIL: TestMainBroken (0.01s)\n--- FAIL: TestOther/sub (0.00s)\n" + baselineMark + " 0123456789ab\n" +
		"--- FAIL: TestMainBroken (0.01s)\n--- FAIL: TestOther/sub (0.00s)\n--- FAIL: TestOnlyOnMain (0.00s)\n" +
		"gate: same named tests fail on main; no coder repair round\n"
	f.r.gated(f.run)
	if f.run.State != Held {
		t.Fatalf("not held: %+v", f.run)
	}
	way := "main fails the same tests: fix main in its own task, then gate retry once (the gate fetches the new main)"
	for _, name := range []string{"TestMainBroken", "TestOther/sub", way} {
		if !strings.Contains(f.run.MergeHold, name) {
			t.Errorf("hold reason %q lacks %q", f.run.MergeHold, name)
		}
	}
	if strings.Contains(f.run.MergeHold, "TestOnlyOnMain") {
		t.Errorf("hold reason names a test the head passes: %q", f.run.MergeHold)
	}
	if strings.Count(f.run.MergeHold, "TestMainBroken") != 1 {
		t.Errorf("hold reason repeats a test name: %q", f.run.MergeHold)
	}
	asks, err := f.s.Asks("open")
	if err != nil || len(asks) != 1 {
		t.Fatalf("asks %+v %v", asks, err)
	}
	q := asks[0].Question
	for _, name := range []string{"TestMainBroken", way, "hivemill gate retry"} {
		if !strings.Contains(q, name) {
			t.Errorf("question %q lacks %q", q, name)
		}
	}
	if strings.Contains(q, "Repair the gate infrastructure") {
		t.Errorf("baseline question asks for an infrastructure repair: %q", q)
	}
	// a log without test names still reads as a baseline failure
	if got := baselineBlocked("no test names here"); got != baselineFails {
		t.Errorf("baseline without names: %q", got)
	}
	if got := baselineBlocked("--- FAIL: ghp_notatest\n"); got != baselineFails {
		t.Errorf("a non-test name reached the hold: %q", got)
	}
	// a log the public-text guard withholds names no test in the hold either
	p := newLocalCIFake(t, "none", "gate")
	terms := filepath.Join(t.TempDir(), "terms.txt")
	if err := os.WriteFile(terms, []byte("zz-example-term\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p.factoryCfg(t, "scrub_terms_file", terms)
	if err := p.s.PutRun(p.run); err != nil {
		t.Fatal(err)
	}
	p.gateRC = 76
	p.gateOut = "--- FAIL: TestDial/zz-example-term (0.01s)\n" + baselineMark + " 0123456789ab\n--- FAIL: TestDial/zz-example-term (0.01s)\n"
	p.r.gated(p.run)
	if !p.run.LocalCI.Private || p.run.State != Held || strings.Contains(p.run.MergeHold, "TestDial") || !strings.Contains(p.run.MergeHold, way) {
		t.Errorf("private log: private %v, hold %q", p.run.LocalCI.Private, p.run.MergeHold)
	}
}

// TestBaselineHoldGateRetryAllowed: gate retry accepts a held baseline failure; an ordinary gate failure stays refused.
func TestBaselineHoldGateRetryAllowed(t *testing.T) {
	f, _ := jobFake(t)
	f.r.Env.Actor = ""
	f.run.State, f.run.LocalCI = Held, &LocalCI{Head: headA, RC: 1}
	if err := f.s.PutRun(f.run); err != nil {
		t.Fatal(err)
	}
	if err := f.r.RetryGate(f.run.Task); !errors.Is(err, ErrRefused) {
		t.Fatalf("ordinary gate failure retried: %v", err)
	}
	f.run.LocalCI = &LocalCI{Head: headA, RC: 76, Blocked: baselineBlocked("--- FAIL: TestMainBroken (0.01s)\n")}
	if err := f.s.PutRun(f.run); err != nil {
		t.Fatal(err)
	}
	if err := f.r.RetryGate(f.run.Task); err != nil {
		t.Fatalf("baseline hold refused: %v", err)
	}
	run, err := f.s.Run(f.run.Task)
	if err != nil || run.State != Gated || run.LocalCI != nil {
		t.Fatalf("retry: %+v %v", run, err)
	}
}

func TestLocalCIUsesUpdatedGate(t *testing.T) {
	f := newLocalCIFake(t, "none", "make test")
	var ran []string // "<head> <command>" of each gate run
	sh := f.r.Tools.Sh
	f.r.Tools.Sh = func(dir string, limit time.Duration, env []string, a ...string) (int, string) {
		if len(a) == 3 && a[0] == "bash" && dir == f.gateDir {
			ran = append(ran, f.gateHead+" "+a[2])
		}
		return sh(dir, limit, env, a...)
	}
	f.r.Env.Actor, f.r.Env.AgentSession = "", false
	// a result of the old gate on this head
	f.run.LocalCI = &LocalCI{Head: headA, Cmd: "make test", LimitS: 3600}
	if err := f.r.localCI(f.run, headA); err != nil || len(ran) != 0 {
		t.Fatalf("%v %v", ran, err)
	}
	if _, err := f.r.SetProjectGate("www", "make test && make build"); err != nil {
		t.Fatal(err)
	}
	if err := f.r.localCI(f.run, headA); err != nil {
		t.Fatal(err)
	}
	if want := headA + " make test && make build"; len(ran) != 1 || ran[0] != want || f.run.LocalCI.Cmd != "make test && make build" {
		t.Fatalf("gate runs %q, want %q; result %+v", ran, want, f.run.LocalCI)
	}
}

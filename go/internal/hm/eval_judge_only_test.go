package hm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// judgeOnlyFake is a cigate fixture whose run has a live task session that records what is typed into it, and a PR
// whose mergeable state the test sets.
type judgeOnlyFake struct {
	*localCIFake
	sent      []string // prompts typed into a session
	mergeable string
}

func newJudgeOnlyFake(t *testing.T, ciGate string, eval bool) *judgeOnlyFake {
	t.Helper()
	f := &judgeOnlyFake{localCIFake: newLocalCIFake(t, ciGate, "make test"), mergeable: "MERGEABLE"}
	trustFixtureHome(t, f.r.Env) // the judge session launches for real (into the fake terminal tool)
	if eval {
		f.run.Eval, f.run.EvalMode = true, EvalJudgeOnly
	}
	gh := f.r.Tools.GH
	f.r.Tools.GH = func(stdin string, args ...string) (int, string, string) {
		rc, out, errs := gh(stdin, args...)
		return rc, strings.Replace(out, `"mergeable":"MERGEABLE"`, `"mergeable":"`+f.mergeable+`"`, 1), errs
	}
	hc := &fakeHC{terms: []Terminal{{Name: f.run.Agent, State: "live", Agent: "claude-code", Status: "idle"}}}
	f.r.Tools.HC = func(args ...string) (int, string, string) {
		switch args[0] {
		case "run": // a judge session starts and is ready
			hc.terms = append(hc.terms, Terminal{Name: flagValues(args, "--name")[0], State: "live", Agent: "claude-code", Status: "idle"})
		case "send":
			if len(args) > 2 && args[1] == f.run.Agent {
				f.sent = append(f.sent, args[2])
			}
		}
		return hc.hc(args...)
	}
	dir := filepath.Join(f.r.Env.Home, "roles", "hivemill")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(dir, "task-judge.json.in"), filepath.Join(dir, "task-judge.md")} {
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// judged checks that the judge started on the head with want in its packet's CI line, and that no session resumed.
func (f *judgeOnlyFake) judged(t *testing.T, want string) {
	t.Helper()
	if f.run.State != Judging || len(f.run.Judges) != 1 || f.run.JudgeHead != f.run.Head {
		t.Fatalf("state %s (%s; hold %q), judges %v, judge head %q", f.run.State, f.run.FailReason, f.run.MergeHold, f.run.Judges, f.run.JudgeHead)
	}
	if len(f.sent) != 0 || f.run.Round != 1 {
		t.Fatalf("a session was resumed: round %d, prompts %q", f.run.Round, f.sent)
	}
	b, err := os.ReadFile(filepath.Join(f.run.Worktree, ".hivemill", "judge-packet-r1.md"))
	if err != nil {
		t.Fatal(err)
	}
	var ci string
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "CI: ") {
			ci = line
		}
	}
	if !strings.Contains(ci, want) {
		t.Fatalf("want %q in the packet's CI line %q", want, ci)
	}
}

func TestEvalJudgeOnlyRedCI(t *testing.T) {
	// ci_gate none: the project gate_cmd failed
	f := newJudgeOnlyFake(t, "none", true)
	f.gateRC = 2
	f.r.gated(f.run)
	f.judged(t, "RED")
	f.judged(t, "gate_cmd exited 2")
	if f.run.CIRounds != 1 {
		t.Errorf("ci rounds %d", f.run.CIRounds)
	}
	// PR checks: a failed check is named in the packet
	g := newJudgeOnlyFake(t, "pr", true)
	g.checks = `[{"__typename":"CheckRun","name":"unit","status":"COMPLETED","conclusion":"FAILURE"}]`
	g.r.gated(g.run)
	g.judged(t, "RED")
	g.judged(t, "failed checks: unit")
	// a red note left by a held judge start is dropped once CI turns green
	k := newJudgeOnlyFake(t, "none", true)
	k.run.CINote = "RED on head stale"
	k.r.gated(k.run)
	k.judged(t, "gate_cmd exited 0")
	// pending CI still waits: no judge, no session
	h := newJudgeOnlyFake(t, "pr", true)
	h.checks = `[{"__typename":"CheckRun","name":"unit","status":"IN_PROGRESS","conclusion":""}]`
	h.r.gated(h.run)
	if h.run.State != Gated || len(h.run.Judges) != 0 || len(h.sent) != 0 {
		t.Fatalf("pending CI: state %s, judges %v, prompts %q", h.run.State, h.run.Judges, h.sent)
	}
}

func TestEvalJudgeOnlyConflict(t *testing.T) {
	f := newJudgeOnlyFake(t, "pr", true)
	f.mergeable = "CONFLICTING"
	f.checks = `[{"__typename":"CheckRun","name":"unit","status":"COMPLETED","conclusion":"FAILURE"}]`
	f.r.gated(f.run)
	f.judged(t, "CONFLICTING with main")
	f.judged(t, "failed checks: unit")
	if len(f.run.History) == 0 || !strings.Contains(f.run.History[len(f.run.History)-1], "conflicts with main") {
		t.Errorf("history %q", f.run.History)
	}
	// ci_gate none: gate_cmd still runs on a conflicting head and its green result reaches the packet
	c := newJudgeOnlyFake(t, "none", true)
	c.mergeable = "CONFLICTING"
	c.r.gated(c.run)
	c.judged(t, "CONFLICTING with main")
	c.judged(t, "CI: green")
	// a full eval run with a conflict still goes back to its session
	g := newJudgeOnlyFake(t, "pr", true)
	g.run.EvalMode, g.mergeable = EvalFull, "CONFLICTING"
	g.r.gated(g.run)
	if g.run.State != Working || len(g.run.Judges) != 0 || len(g.sent) != 1 {
		t.Fatalf("full eval: state %s, judges %v, prompts %q", g.run.State, g.run.Judges, g.sent)
	}
	// a head pushed after the eval gate is never judged, conflicting or green
	for _, mergeable := range []string{"CONFLICTING", "MERGEABLE"} {
		h := newJudgeOnlyFake(t, "none", true)
		h.mergeable, h.prHead = mergeable, headC
		h.r.gated(h.run)
		if len(h.run.Judges) != 0 || len(h.sent) != 0 || !strings.Contains(h.run.FailReason, "head moved") {
			t.Fatalf("moved head, %s: state %s (%s), judges %v, prompts %q", mergeable, h.run.State, h.run.FailReason, h.run.Judges, h.sent)
		}
	}
	// checks still running on a conflicting head: the judge waits for their result
	w := newJudgeOnlyFake(t, "pr", true)
	w.mergeable = "CONFLICTING"
	w.checks = `[{"__typename":"CheckRun","name":"unit","status":"IN_PROGRESS","conclusion":""}]`
	w.r.gated(w.run)
	if w.run.State != Gated || len(w.run.Judges) != 0 || len(w.sent) != 0 {
		t.Fatalf("running checks: state %s, hold %q, judges %v, prompts %q", w.run.State, w.run.MergeHold, w.run.Judges, w.sent)
	}
	// past ci_timeout_s the judge reads the conflict with CI as it stands
	if w.run.CI.Conflict == 0 {
		t.Fatal("the conflict wait has no start")
	}
	// an UNKNOWN read while GitHub recomputes mergeability keeps the conflict and its wait
	w.mergeable, w.run.CI.Polled = "UNKNOWN", 0
	w.r.gated(w.run)
	if w.run.State != Gated || w.run.CI.Conflict == 0 {
		t.Fatalf("unknown mergeable: state %s, conflict since %d", w.run.State, w.run.CI.Conflict)
	}
	w.mergeable, w.run.CI.Conflict, w.run.CI.Polled = "CONFLICTING", 1, 0
	w.r.gated(w.run)
	w.judged(t, "CI: pending after")
	w.judged(t, "CONFLICTING with main")
}

func TestNormalRunRedCIStillResumes(t *testing.T) {
	for _, ciGate := range []string{"none", "pr"} {
		t.Run(ciGate, func(t *testing.T) {
			f := newJudgeOnlyFake(t, ciGate, false)
			f.gateRC = 2
			f.checks = `[{"__typename":"CheckRun","name":"unit","status":"COMPLETED","conclusion":"FAILURE"}]`
			f.r.gated(f.run)
			if f.run.State != Working || f.run.Round != 2 || len(f.run.Judges) != 0 || f.run.JudgeHead != "" {
				t.Fatalf("state %s (%s), round %d, judges %v", f.run.State, f.run.FailReason, f.run.Round, f.run.Judges)
			}
			if len(f.sent) != 1 || !strings.Contains(f.sent[0], "unit") && !strings.Contains(f.sent[0], "gate command") {
				t.Fatalf("prompts %q", f.sent)
			}
			if f.run.CINote != "" {
				t.Errorf("ci note %q", f.run.CINote)
			}
		})
	}
}

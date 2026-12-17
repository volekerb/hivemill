package hm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// invalidJudgedFake is a judged run whose judge gave no valid verdict at its head.
func invalidJudgedFake(t *testing.T) (*t3Fixture, *int) {
	t.Helper()
	f := gatedOn(t, Judging)
	judges := 0
	trustFixtureHome(t, f.r.Env)
	hc := &fakeHC{}
	f.r.Tools.HC = func(args ...string) (int, string, string) {
		if args[0] == "run" {
			judges++
			hc.terms = []Terminal{{Name: flagValues(args, "--name")[0], State: "live", Agent: "claude-code", Status: "idle"}}
		}
		return hc.hc(args...)
	}
	dir := filepath.Join(f.r.Env.Home, "roles", "hivemill")
	for _, d := range []string{dir, filepath.Join(f.run.Worktree, ".hivemill")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{filepath.Join(dir, "task-judge.json.in"), filepath.Join(dir, "task-judge.md")} {
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.run.JudgeHead, f.run.Judges = f.run.Head, []string{"claude-task-judge-t-0001-r1"}
	f.run.Verdicts = append(f.run.Verdicts, Verdict{Verdict: VerdictReject, Head: f.run.Head, Invalid: true,
		Reasons: []string{"judge gave no valid verdict (each criterion must quote the task's own words)"}})
	putRuns(t, f.s, f.run)
	return f, &judges
}

// A first invalid verdict starts a fresh judge on the same head: no REJECT round, no failure.
func TestJudgeInvalidVerdictRejudgesSameHead(t *testing.T) {
	f, judges := invalidJudgedFake(t)
	f.r.judged(f.run)
	if f.run.State == Failed || f.run.JudgeRounds != 0 || *judges != 1 {
		t.Fatalf("state %s (%s), judge rounds %d, judges started %d", f.run.State, f.run.FailReason, f.run.JudgeRounds, *judges)
	}
	if f.run.State != Judging || f.run.JudgeHead != f.run.Head {
		t.Fatalf("not judging the same head: %s %q", f.run.State, f.run.JudgeHead)
	}
	if !strings.Contains(strings.Join(f.run.History, "\n"), "a fresh judge reads the same head") {
		t.Fatalf("history %v", f.run.History)
	}
}

// A second invalid verdict at the same head fails the task as before.
func TestJudgeSecondInvalidVerdictFails(t *testing.T) {
	f, judges := invalidJudgedFake(t)
	f.r.judged(f.run)
	f.run.Verdicts = append(f.run.Verdicts, Verdict{Verdict: VerdictReject, Head: f.run.Head, Invalid: true, Reasons: []string{"again"}})
	f.r.judged(f.run)
	if f.run.State != Failed || *judges != 1 {
		t.Fatalf("state %s, judges started %d", f.run.State, *judges)
	}
}

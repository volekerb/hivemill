package hm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// saveTranscript writes the transcript Claude Code saves for a session once someone typed into it.
func saveTranscript(t *testing.T, r *Runner, sid string) {
	t.Helper()
	dir := filepath.Join(r.Env.UserHome, ".claude", "projects", "-zz-test-state-boss")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, sid+".jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func spawnScript(t *testing.T, r *Runner, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.Env.StateDir(), "spawn", name+".sh"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestBossWithoutTranscriptStartsFresh(t *testing.T) {
	r, s, f := bossRunner(t) // boss_sid sid-1 was never typed into: no transcript
	f.terms = bossReady
	r.BossKeep(time.Now())
	if got := bossRuns(f); got != 1 {
		t.Fatalf("opens: %d, want 1 (%v)", got, f.calls)
	}
	if sc := spawnScript(t, r, BossName); strings.Contains(sc, "--resume") || !strings.Contains(sc, "--session-id") {
		t.Errorf("a boss without a transcript was resumed: %s", sc)
	}
	if sid := s.Meta("boss_sid"); sid == "" || sid == "sid-1" {
		t.Errorf("boss_sid %q, want a new session id", sid)
	}
	noBossInput(t, f)
}

func TestBossWithTranscriptResumes(t *testing.T) {
	r, s, f := bossRunner(t)
	saveTranscript(t, r, "sid-1")
	f.terms = bossReady
	r.BossKeep(time.Now())
	if sc := spawnScript(t, r, BossName); !strings.Contains(sc, "--resume sid-1") || bossRuns(f) != 1 {
		t.Errorf("not resumed once: %d runs, %s", bossRuns(f), sc)
	}
	if s.Meta("boss_sid") != "sid-1" {
		t.Errorf("boss_sid %q", s.Meta("boss_sid"))
	}
	noBossInput(t, f)
}

// A resume whose terminal ends at once ("No conversation found") falls back to one fresh session; when that ends too,
// the open fails once and counts as one open, with no third launch.
func TestBossResumeThatExitsFallsBackOnce(t *testing.T) {
	for _, freshLives := range []bool{true, false} {
		r, s, f := bossRunner(t)
		saveTranscript(t, r, "sid-1")
		runs := 0
		r.Tools.HC = func(args ...string) (int, string, string) {
			if args[0] == "run" {
				runs++
				f.terms = nil // the terminal finished: hc hides it
				if runs == 2 && freshLives {
					f.terms = bossReady
				}
			}
			return f.hc(args...)
		}
		r.BossKeep(time.Now())
		if bossRuns(f) != 2 {
			t.Fatalf("fresh lives %v: %d launches, want 2 (%v)", freshLives, bossRuns(f), f.calls)
		}
		if sc := spawnScript(t, r, BossName); strings.Contains(sc, "--resume") {
			t.Errorf("fresh lives %v: the fallback resumed: %s", freshLives, sc)
		}
		if s.Meta("boss_sid") == "sid-1" {
			t.Errorf("fresh lives %v: boss_sid not replaced", freshLives)
		}
		if n := len(csv(s.Meta("boss_resumes"))); n != 1 {
			t.Errorf("fresh lives %v: %d opens counted, want 1", freshLives, n)
		}
		noBossInput(t, f)
	}
}

func TestPlannerWithoutTranscriptStartsFresh(t *testing.T) {
	r, s, f := plannerRunner(t, "")
	_ = s.SetMeta("planner", "on")
	_ = s.SetMeta("planner_sid", "11111111-2222-4333-8444-555555555555") // never saved
	f.terms = []Terminal{{Name: PlannerName, Agent: "claude-code", Status: "idle"}}
	r.PlannerPass(time.Now())
	if sc := spawnScript(t, r, PlannerName); strings.Contains(sc, "--resume") || f.count("run") != 1 {
		t.Errorf("planner without a transcript: %d runs, %s", f.count("run"), sc)
	}
	if s.Meta("planner_sid") == "11111111-2222-4333-8444-555555555555" {
		t.Error("planner_sid not replaced")
	}
}

func TestPlannerResumeThatExitsFallsBackOnce(t *testing.T) {
	r, s, f := plannerRunner(t, "")
	_ = s.SetMeta("planner", "on")
	_ = s.SetMeta("planner_sid", "11111111-2222-4333-8444-555555555555")
	saveTranscript(t, r, "11111111-2222-4333-8444-555555555555")
	runs := 0
	r.Tools.HC = func(args ...string) (int, string, string) {
		if args[0] == "run" {
			runs++
			f.terms = nil
			if runs == 2 {
				f.terms = []Terminal{{Name: PlannerName, Agent: "claude-code", Status: "idle"}}
			}
		}
		return f.hc(args...)
	}
	r.PlannerPass(time.Now())
	if f.count("run") != 2 {
		t.Fatalf("launches %d, want 2", f.count("run"))
	}
	if sc := spawnScript(t, r, PlannerName); strings.Contains(sc, "--resume") {
		t.Errorf("the fallback resumed: %s", sc)
	}
	if n := len(csv(s.Meta("planner_resumes"))); n != 1 {
		t.Errorf("restarts counted %d, want 1", n)
	}
}

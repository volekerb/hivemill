package hm

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// keyVerbs are the hc subcommands that type into or press keys in a terminal.
var keyVerbs = []string{"send", "keys", "key", "press", "type", "paste"}

// noBossInput fails when the runner typed into or pressed a key in the boss terminal.
func noBossInput(t *testing.T, f *fakeHC) {
	t.Helper()
	for _, c := range f.calls {
		if slices.Contains(keyVerbs, c[0]) {
			t.Errorf("the runner typed into a terminal: %v", c)
		}
	}
}

func bossRuns(f *fakeHC) int {
	n := 0
	for _, c := range f.calls {
		if c[0] == "run" && strings.Contains(strings.Join(c, " "), "--name "+BossName) {
			n++
		}
	}
	return n
}

// a terminal that comes up ready for the launch, but is not live in the listing (so BossKeep sees it missing)
var bossReady = []Terminal{{Name: BossName, Agent: "claude-code", Status: "idle"}}

func TestBossKeepDefaultOnOpensBoss(t *testing.T) {
	r, s, f := plannerRunner(t, "")
	if s.Meta("boss") != "" {
		t.Fatalf("a new factory has meta boss %q", s.Meta("boss"))
	}
	f.terms = bossReady
	r.BossKeep(time.Now())
	if got := bossRuns(f); got != 1 {
		t.Fatalf("boss opens: %d, want 1 (%v)", got, f.calls)
	}
	if s.Meta("boss") != "on" {
		t.Errorf("meta boss %q after the default open, want on", s.Meta("boss"))
	}
	if len(csv(s.Meta("boss_resumes"))) != 1 {
		t.Errorf("boss_resumes %q", s.Meta("boss_resumes"))
	}
	noBossInput(t, f)
}

func TestBossKeepExplicitOffNeverOpens(t *testing.T) {
	r, s, f := plannerRunner(t, "")
	_ = s.SetMeta("boss", "off")
	f.terms = bossReady
	now := time.Now()
	for i := 0; i < 5; i++ {
		r.BossKeep(now.Add(time.Duration(i) * time.Hour))
	}
	if len(f.calls) != 0 {
		t.Fatalf("an off boss touched hc: %v", f.calls)
	}
	if s.Meta("boss") != "off" {
		t.Errorf("meta boss %q, want off", s.Meta("boss"))
	}
	if r.BossHealth() != "" {
		t.Errorf("health line for an off boss: %q", r.BossHealth())
	}
}

func TestBossKeepRestartsLostTerminalWithinCap(t *testing.T) {
	r, s, f := bossRunner(t)
	saveTranscript(t, r, "sid-1")
	_ = s.SetCfg("resume_max", "2")
	now := time.Now()
	f.terms = []Terminal{{Name: BossName, State: "live", Agent: "claude-code", Status: "idle"}}
	r.BossKeep(now)
	if got := bossRuns(f); got != 0 {
		t.Fatalf("a live boss was reopened: %v", f.calls)
	}
	f.terms = bossReady // the terminal died
	r.BossKeep(now.Add(time.Minute))
	if got := bossRuns(f); got != 1 {
		t.Fatalf("lost boss opens: %d, want 1", got)
	}
	if script, err := os.ReadFile(filepath.Join(r.Env.StateDir(), "spawn", "boss.sh")); err != nil || !strings.Contains(string(script), "--resume") || !strings.Contains(string(script), "sid-1") {
		t.Errorf("the restart did not resume boss_sid: %v %s", err, script)
	}
	r.BossKeep(now.Add(2 * time.Minute)) // died again: the second open of 24h
	r.BossKeep(now.Add(3 * time.Minute)) // over the cap: left closed, owner alerted
	r.BossKeep(now.Add(4 * time.Minute))
	if got := bossRuns(f); got != 2 {
		t.Fatalf("opens past the cap: %d, want 2", got)
	}
	if s.Meta("boss_lost") == "" {
		t.Fatal("boss_lost not set at the cap")
	}
	if b, _ := os.ReadFile(r.Env.AlertLog()); strings.Count(string(b), "hivemill-boss") != 1 {
		t.Errorf("cap alerts: %q", b)
	}
	if h := r.BossHealth(); !strings.Contains(h, "hivemill boss start") {
		t.Errorf("health: %q", h)
	}
	noBossInput(t, f)
	// `boss start` clears the limit
	if err := r.BossStart(); err != nil {
		t.Fatal(err)
	}
	if s.Meta("boss_lost") != "" || s.Meta("boss_resumes") != "" {
		t.Errorf("boss start kept the limit: lost %q resumes %q", s.Meta("boss_lost"), s.Meta("boss_resumes"))
	}
	noBossInput(t, f)
}

func TestBossKeepTrustPromptAlertsOnceAndBacksOff(t *testing.T) {
	r, s, f := bossRunner(t)
	f.terms = bossReady
	r.Tools.HC = func(args ...string) (int, string, string) {
		if args[0] == "read" {
			f.calls = append(f.calls, args)
			return 0, "Do you trust the files in this folder?\n 1. Yes, I trust this folder\n 2. No, exit", ""
		}
		return f.hc(args...)
	}
	now := time.Now()
	r.BossKeep(now)
	if s.Meta("boss_trust") == "" {
		t.Fatal("boss_trust not set at the trust prompt")
	}
	if f.count("kill") == 0 {
		t.Errorf("the stuck session was not closed: %v", f.calls)
	}
	runs := bossRuns(f)
	r.BossKeep(now.Add(10 * time.Minute)) // backing off
	if bossRuns(f) != runs {
		t.Fatalf("retried inside the back-off: %v", f.calls)
	}
	r.BossKeep(now.Add(bossTrustBackoff + time.Minute)) // one retry after the back-off, still stuck
	if bossRuns(f) == runs {
		t.Fatal("no retry after the back-off")
	}
	if b, _ := os.ReadFile(r.Env.AlertLog()); strings.Count(string(b), "hivemill-boss") != 1 {
		t.Errorf("trust alerts, want exactly one: %q", b)
	}
	if s.Meta("boss_resumes") != "" {
		t.Errorf("a trust-prompt stop counted as a restart: %q", s.Meta("boss_resumes"))
	}
	if h := r.BossHealth(); !strings.Contains(h, "trust prompt") {
		t.Errorf("health: %q", h)
	}
	noBossInput(t, f)
}

func TestBossKeepWithoutHCSkips(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	var calls [][]string
	r.Tools.HC = func(args ...string) (int, string, string) {
		calls = append(calls, args)
		return 127, "", "exec: \"hc\": executable file not found in $PATH"
	}
	r.BossKeep(time.Now())
	r.BossKeep(time.Now().Add(time.Hour))
	for _, c := range calls {
		if c[0] != "ls" {
			t.Errorf("without hc the boss step ran %v", c)
		}
	}
	if s.Meta("boss_resumes") != "" {
		t.Errorf("an open was counted without hc: %q", s.Meta("boss_resumes"))
	}
	if h := r.BossHealth(); !strings.Contains(h, "boss: on, not opened") || !strings.Contains(h, "hc") {
		t.Errorf("health: %q", h)
	}
}

func TestBossInitNote(t *testing.T) {
	if !strings.Contains(BossInitNote, "Herdr tab hivemill/boss") {
		t.Fatalf("init note: %q", BossInitNote)
	}
}

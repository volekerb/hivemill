package hm

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeHC is an hc that lists the given terminals and records every call.
type fakeHC struct {
	terms    []Terminal
	calls    [][]string
	screens  map[string]string // overrides for hc read <name>
	starting string            // boss/planner are ready at launch, then revert to the test's liveness scenario
}

func (f *fakeHC) hc(args ...string) (int, string, string) {
	f.calls = append(f.calls, args)
	if isClaudeAuth(args) {
		return 0, signedInClaude, ""
	}
	switch args[0] {
	case "kill":
		f.starting = ""
	case "run":
		if names := flagValues(args, "--name"); len(names) == 1 && (names[0] == PlannerName || names[0] == BossName) {
			f.starting = names[0]
		}
	case "ls":
		terms := f.terms
		if f.starting != "" {
			terms = []Terminal{{Name: f.starting, State: "live", Agent: "claude-code", Status: "idle"}}
			f.starting = ""
		}
		b, _ := json.Marshal(map[string]any{"terminals": terms})
		return 0, string(b), ""
	case "server":
		return 0, `{"core":{"name":"core-a"}}`, ""
	case "read":
		if screen, ok := f.screens[args[len(args)-1]]; ok {
			return 0, screen, ""
		}
		return 0, "Welcome to Claude Code", ""
	}
	return 0, "", ""
}

func (f *fakeHC) sent() []string {
	var out []string
	for _, c := range f.calls {
		if c[0] == "send" && c[1] == PlannerName {
			out = append(out, c[2])
		}
	}
	return out
}

func (f *fakeHC) count(verb string) int {
	n := 0
	for _, c := range f.calls {
		if c[0] == verb {
			n++
		}
	}
	return n
}

// plannerRunner is a runner on a full standalone factory DB (CreateSQLite) with one project, one active goal and a fake hc.
func plannerRunner(t *testing.T, actor string) (*Runner, *SQLite, *fakeHC) {
	t.Helper()
	home := t.TempDir()
	s, err := CreateSQLite(filepath.Join(home, "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	// Tests that move the clock by hours check other wake rules, so open rows are not redelivered under them.
	// TestPlannerWorkRedelivers puts the default back.
	if err := s.SetCfg("planner_ack_s", "86400"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCfg("planner_min_gap_s", "600"); err != nil { // the tests step the clock in 10-minute units
		t.Fatal(err)
	}
	if err := s.AddProject(Project{ID: "www", RepoPath: "/nonexistent", GHRepo: "zz-test/www"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.NewGoal("www", "zz-test goal", "", "", 2); err != nil {
		t.Fatal(err)
	}
	f := &fakeHC{}
	e := Env{Home: home, UserHome: t.TempDir(), Actor: actor}
	trustFixtureHome(t, e)
	tools := Tools{
		Git: func(string, ...string) (int, string, string) { return 1, "", "no" },
		GH:  func(string, ...string) (int, string, string) { return 1, "", "no" },
		HC:  f.hc,
		Sh:  func(string, time.Duration, []string, ...string) (int, string) { return 0, "" },
	}
	return &Runner{Env: e, Store: s, Tools: tools, Log: Log{Path: filepath.Join(e.StateDir(), "events.jsonl")}, Out: io.Discard,
		ReadyWait: 5 * time.Millisecond, Poll: time.Millisecond, TmpRoots: []string{}}, s, f
}

func addReady(t *testing.T, s *SQLite, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if _, err := s.AddTask("G-001", fmt.Sprintf("zz-test task %d", i), "spec", "1. works - cmd:true => exit 0", "todo", "", 1); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDecideWake(t *testing.T) {
	t0 := time.Date(2026, 11, 25, 3, 0, 0, 0, time.UTC)
	gap := 10 * time.Minute
	for _, c := range []struct {
		name   string
		in     WakeInput
		wake   bool
		adv    bool
		why    string
		reason string
	}{
		{"first short queue wakes", WakeInput{Now: t0, Levels: []string{"queue_low:www=1/3"}, Idle: true}, true, false, "", "queue_low:www=1/3"},
		{"same levels, no events: nothing changed", WakeInput{Now: t0, Levels: []string{"queue_low:www=1/3"}, LastFingerprint: "queue_low:www=1/3",
			Idle: true}, false, true, "nothing changed", ""},
		{"no reasons at all", WakeInput{Now: t0, LastFingerprint: "queue_low:www=1/3", Idle: true}, false, true, "nothing changed", ""},
		{"an event inside the gap waits", WakeInput{Now: t0, LastWake: t0.Add(-9 * time.Minute), Events: []string{"task.failed:T-1"}, MinGap: gap,
			Idle: true}, false, false, "debounce", "task.failed:T-1"},
		{"an event after the gap wakes", WakeInput{Now: t0, LastWake: t0.Add(-10 * time.Minute), Events: []string{"task.failed:T-1"}, MinGap: gap,
			Idle: true}, true, false, "", "task.failed:T-1"},
		{"a busy planner is not interrupted", WakeInput{Now: t0, Events: []string{"run.held:T-2"}, MinGap: gap}, false, false, "busy", "run.held:T-2"},
		{"changed levels wake", WakeInput{Now: t0, Levels: []string{"queue_low:www=2/3"}, LastFingerprint: "queue_low:www=1/3", Idle: true},
			true, false, "", "queue_low:www=2/3"},
		{"a level that went away is no news", WakeInput{Now: t0, Levels: []string{"not_dispatched:www"},
			LastFingerprint: "not_dispatched:www queue_low:www=1/3", Idle: true}, false, true, "nothing changed", ""},
		{"a manual wake ignores the gap and busy", WakeInput{Now: t0, LastWake: t0, MinGap: gap, Force: true}, true, false, "", "manual"},
	} {
		d := DecideWake(c.in)
		if d.Wake != c.wake || d.Advance != c.adv || !strings.Contains(d.Why, c.why) {
			t.Errorf("%s: got wake=%v advance=%v why=%q", c.name, d.Wake, d.Advance, d.Why)
		}
		if c.reason != "" && !strings.Contains(strings.Join(d.Reasons, " "), c.reason) {
			t.Errorf("%s: reasons %v lack %q", c.name, d.Reasons, c.reason)
		}
	}
	if got := Coalesce([]string{"task.failed:T-1", "run.held:T-3", "task.failed:T-2", "task.failed:T-1", "budget.reached"}, []string{"queue_low:www=0/3"}); strings.Join(got, " ") !=
		"task.failed:T-1,T-2 run.held:T-3 budget.reached queue_low:www=0/3" {
		t.Errorf("coalesce: %v", got)
	}
}

// flapPass runs a planner pass's decision over the meta it keeps: present at t0, absent a minute later, present again
// after back. It returns the decision on the return.
func flapPass(back time.Duration, events ...string) WakeDecision {
	t0 := time.Date(2026, 11, 25, 3, 0, 0, 0, time.UTC)
	quiet := time.Hour
	low, none := "queue_low:www=0/3", "none_startable:todo=6,blocked_by_deps=6,blocked_by_lint=0"
	first := DecideWake(WakeInput{Now: t0, Levels: []string{low, none}, Quiet: quiet, Idle: true})
	heard := markHeard("", []string{low, none}, t0, quiet)
	gone := DecideWake(WakeInput{Now: t0.Add(time.Minute), Levels: []string{low}, LastFingerprint: first.Fingerprint, LastHeard: heard,
		Quiet: quiet, Idle: true})
	return DecideWake(WakeInput{Now: t0.Add(back), Levels: []string{low, none}, Events: events, LastFingerprint: gone.Fingerprint,
		LastHeard: heard, Quiet: quiet, Idle: true})
}

func TestDecideWakeFlapQuiet(t *testing.T) {
	d := flapPass(2 * time.Minute)
	if d.Wake || !d.Advance {
		t.Fatalf("a flapping level woke: %+v", d)
	}
	if strings.Contains(d.Fingerprint, "none_startable") {
		t.Errorf("a quiet level must stay out of the fingerprint, or it never wakes again: %q", d.Fingerprint)
	}
}

func TestDecideWakeFlapAfterQuiet(t *testing.T) {
	if d := flapPass(time.Hour); !d.Wake {
		t.Fatalf("the level did not wake after the window: %+v", d)
	}
}

func TestDecideWakeEventStillWakes(t *testing.T) {
	d := flapPass(2*time.Minute, "task.failed:T-1")
	if !d.Wake || !strings.Contains(strings.Join(d.Reasons, " "), "task.failed:T-1") {
		t.Fatalf("an event inside the window did not wake: %+v", d)
	}
}

// A key holds "=" (queue_low counts), a new key is news inside the window, and old keys are dropped.
func TestPlannerHeard(t *testing.T) {
	t0 := time.Date(2026, 11, 25, 3, 0, 0, 0, time.UTC)
	heard := markHeard("goal_done:G-001=1", []string{"queue_low:www=0/3"}, t0, time.Hour)
	if want := fmt.Sprintf("queue_low:www=0/3=%d", t0.Unix()); heard != want {
		t.Fatalf("heard %q, want %q", heard, want)
	}
	for level, wake := range map[string]bool{"queue_low:www=0/3": false, "queue_low:www=1/3": true, "queue_low:api=0/3": true,
		"none_startable:todo=1,blocked_by_deps=1,blocked_by_lint=0": true} {
		if d := DecideWake(WakeInput{Now: t0.Add(time.Minute), Levels: []string{level}, LastHeard: heard, Quiet: time.Hour, Idle: true}); d.Wake != wake {
			t.Errorf("%s: wake=%v, want %v", level, d.Wake, wake)
		}
	}
}

// Quiet rows go behind the news, so a long list of them cannot cut a new event off the wake line.
func TestPlannerQuietRowsDoNotCutNews(t *testing.T) {
	now := time.Date(2026, 11, 25, 3, 0, 0, 0, time.UTC)
	var due []PlannerWork
	live, heard := map[string]string{}, map[string]time.Time{}
	for i := 1; i <= 60; i++ {
		ref := fmt.Sprintf("T-%04d", i)
		x := "unstartable:" + ref
		due = append(due, PlannerWork{ID: int64(i), Kind: "unstartable", Ref: ref})
		live[x], heard[x] = x, now.Add(-time.Minute)
	}
	due = append(due, PlannerWork{ID: 61, Kind: "task.failed", Ref: "T-9999"})
	quietLast(due, live, heard, now, time.Hour)
	if _, items := wakeBatch(due); !strings.HasPrefix(items, "61:task.failed:T-9999,") {
		t.Errorf("the event is not first: %s", items)
	}
}

// A count that moves keeps the row, so the key is not marked gone; a row that no level has is.
func TestPlannerGoneByRow(t *testing.T) {
	r, s, _ := queueFixture(t)
	_ = s.SetMeta("planner_heard", "queue_low:www=0/3=100 queue_low:api=0/3=100")
	r.flappedHeard([]string{"queue_low:www=1/3"}, nil)
	if got := r.Store.Meta("planner_gone"); got != "queue_low:api=0/3" {
		t.Errorf("planner_gone %q", got)
	}
	r.markDelivered([]string{"queue_low:api=1/3"}, time.Unix(200, 0), time.Hour)
	if got := r.Store.Meta("planner_gone"); got != "" {
		t.Errorf("a delivered row is still gone: %q", got)
	}
}

// A none_startable that flaps through drain does not wake again, holds while every slot is busy, and wakes once more
// when it still holds after the quiet window.
func TestPlannerPassFlappingLevel(t *testing.T) {
	r, s, f := queueFixture(t)
	_ = s.SetMeta("planner", "on")
	f.terms = []Terminal{{Name: PlannerName, State: "live", Agent: "claude-code", Status: "idle"}}
	for _, id := range []string{"T-0001", "T-0005"} {
		_ = s.UpdateTask(id, map[string]any{"depends_on": `["T-0099"]`})
	}
	t0 := time.Now()
	step := func(at time.Duration, wakes int, present bool) {
		t.Helper()
		r.PlannerPass(t0.Add(at))
		lv, err := r.PlannerLevels()
		if err != nil {
			t.Fatal(err)
		}
		if n := len(f.sent()); n != wakes || strings.Contains(strings.Join(lv, " "), "none_startable") != present {
			t.Fatalf("at %s: %d wakes, want %d; levels %v", at, n, wakes, lv)
		}
	}
	step(0, 1, true)
	_ = s.SetMeta("drain", "on")
	step(20*time.Minute, 1, false)
	_ = s.SetMeta("drain", "off")
	step(22*time.Minute, 1, true)
	_ = s.SetCfg("max_concurrent", "1")
	_ = s.PutRun(&Run{Task: "T-0098", Goal: "G-001", Project: "www", State: Working})
	step(24*time.Minute, 1, true)
	step(2*time.Hour, 2, true)
}

// The daemon's planner pass wakes once, coalesces what happens in the next 10 minutes into one wake, never wakes for an
// unchanged state, and waits while the planner works.
func TestPlannerPassDebouncesAndCoalesces(t *testing.T) {
	r, s, f := plannerRunner(t, "")
	_ = s.SetMeta("planner", "on")
	_ = s.SetMeta("planner_cursor", "0")
	f.terms = []Terminal{{Name: PlannerName, State: "live", Agent: "claude-code", Status: "idle"}}
	t0 := time.Now()
	failed := func(task string) {
		_ = r.Log.Emit("task.failed", &Run{Task: task, Goal: "G-001", Project: "www"}, Event{Data: map[string]any{"reason": "x"}})
	}

	r.PlannerPass(t0)
	if got := f.sent(); len(got) != 1 || !strings.HasPrefix(got[0], "hivemill-wake v1 ") || !strings.Contains(got[0], "queue_low:www=0/3") ||
		!strings.Contains(got[0], "not_dispatched:www") {
		t.Fatalf("first wake: %q", got)
	}
	r.PlannerPass(t0.Add(time.Minute))
	if n := len(f.sent()); n != 1 {
		t.Fatalf("unchanged state woke the planner again (%d wakes)", n)
	}
	failed("T-0001")
	r.PlannerPass(t0.Add(2 * time.Minute))
	if n := len(f.sent()); n != 1 {
		t.Fatalf("a wake inside the 10-minute gap (%d wakes)", n)
	}
	if p := s.Meta("planner_pending"); !strings.Contains(p, "debounce") || !strings.Contains(p, "task.failed:T-0001") {
		t.Errorf("pending: %q", p)
	}
	failed("T-0002")
	_ = r.Log.Emit("run.held", &Run{Task: "T-0003"}, Event{})
	_ = r.Log.Emit("pr.merged", &Run{Task: "T-0004"}, Event{}) // not a wake reason
	r.PlannerPass(t0.Add(11 * time.Minute))
	got := f.sent()
	if len(got) != 2 || !strings.Contains(got[1], "task.failed:T-0001,T-0002") || !strings.Contains(got[1], "run.held:T-0003") ||
		strings.Contains(got[1], "T-0004") {
		t.Fatalf("coalesced wake: %q", got)
	}
	r.PlannerPass(t0.Add(30 * time.Minute))
	if n := len(f.sent()); n != 2 {
		t.Fatalf("nothing changed but the planner was woken (%d wakes)", n)
	}
	// busy: the reason waits until the planner is idle
	failed("T-0005")
	f.terms[0].Status = "working"
	r.PlannerPass(t0.Add(45 * time.Minute))
	if n := len(f.sent()); n != 2 {
		t.Fatalf("a working planner was interrupted")
	}
	f.terms[0].Status = "idle"
	r.PlannerPass(t0.Add(46 * time.Minute))
	if got := f.sent(); len(got) != 3 || !strings.Contains(got[2], "task.failed:T-0005") || strings.Contains(got[2], "T-0001") {
		t.Fatalf("wake after busy: %q", got)
	}
	// a refilled queue changes the levels but needs no wake
	addReady(t, s, 3)
	r.PlannerPass(t0.Add(60 * time.Minute))
	if n := len(f.sent()); n != 3 {
		t.Fatalf("a full queue woke the planner")
	}
	// planner off: no wake at all
	_ = s.SetMeta("planner", "off")
	failed("T-0006")
	r.PlannerPass(t0.Add(90 * time.Minute))
	if n := len(f.sent()); n != 3 {
		t.Fatalf("planner off but woken")
	}
}

// A dead planner is resumed with its last session id, at most resume_max times in 24 h; then the owner is alerted once.
func TestPlannerPassRestartsADeadPlannerThenAlerts(t *testing.T) {
	r, s, f := plannerRunner(t, "")
	_ = s.SetMeta("planner", "on")
	_ = s.SetMeta("planner_sid", "11111111-2222-4333-8444-555555555555")
	saveTranscript(t, r, "11111111-2222-4333-8444-555555555555")
	f.terms = []Terminal{{Name: PlannerName, Agent: "claude-code", Status: "idle"}} // each launch comes up, then disappears
	t0 := time.Now()
	for i := 0; i < 3; i++ {
		r.PlannerPass(t0.Add(time.Duration(i) * time.Minute))
	}
	if n := f.count("run"); n != 3 {
		t.Fatalf("restarts: %d, want 3", n)
	}
	for _, c := range f.calls {
		if j := strings.Join(c, " "); c[0] == "run" && (!strings.Contains(j, "--name planner --cwd "+filepath.Join(r.Env.StateDir(), "planner")+" ") || !strings.Contains(j, " --on core-a sh ")) {
			t.Errorf("not pinned to the local core: %v", c)
		}
	}
	b, err := os.ReadFile(filepath.Join(r.Env.StateDir(), "spawn", PlannerName+".sh"))
	if err != nil || !strings.Contains(string(b), "--resume 11111111-2222-4333-8444-555555555555") ||
		!strings.Contains(string(b), "claude-opus-5-5") || !strings.Contains(string(b), "--effort medium") ||
		!strings.Contains(string(b), "FACTORY_AGENT=planner") {
		t.Fatalf("spawn script: %s %v", b, err)
	}
	if role := s.AgentRole(PlannerName); role != "planner" {
		t.Errorf("agents row role %q", role)
	}
	r.PlannerPass(t0.Add(4 * time.Minute))
	r.PlannerPass(t0.Add(5 * time.Minute))
	if n := f.count("run"); n != 3 {
		t.Fatalf("restarted past the cap: %d", n)
	}
	var n int
	_ = s.db.QueryRow(`SELECT count(*) FROM owner_alert_feed WHERE kind='hivemill-planner' AND closed IS NULL`).Scan(&n)
	if n != 1 || s.Meta("planner_lost") == "" {
		t.Fatalf("lost alert rows %d, planner_lost %q", n, s.Meta("planner_lost"))
	}
	// a fresh cap a day later after `planner start`
	if err := r.PlannerStart(t0.Add(25 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if s.Meta("planner_lost") != "" || f.count("run") != 4 {
		t.Errorf("planner start did not reset: lost %q runs %d", s.Meta("planner_lost"), f.count("run"))
	}
}

func TestPlannerRefusesFable(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	if err := s.SetCfg("planner_model", "claude-fable-5"); err == nil {
		t.Fatal("planner_model accepted a Fable model")
	}
	_, _ = s.db.Exec(`INSERT INTO hm_config(key,value) VALUES('planner_model','claude-fable-5')`)
	if err := r.PlannerStart(time.Now()); err == nil || !strings.Contains(err.Error(), "never Fable") {
		t.Fatalf("start with a Fable model: %v", err)
	}
}

// The ready queue counts what a pass would really start: a task that ran once (failed) is not ready.
func TestPlannerLevelsUseTheDispatchRule(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	_ = s.SetCfg("projects", "www")
	addReady(t, s, 3)
	if lv, _ := r.PlannerLevels(); len(lv) != 0 {
		t.Fatalf("3 ready: %v", lv)
	}
	_ = s.PutRun(&Run{Task: "T-0001", Goal: "G-001", Project: "www", State: Failed})
	if _, err := s.AddTask("G-001", "zz-test unlinted", "spec", "1. works", "todo", "", 1); err != nil {
		t.Fatal(err)
	}
	if lv, _ := r.PlannerLevels(); strings.Join(lv, " ") != "queue_low:www=2/3 unstartable:T-0004" {
		t.Fatalf("levels: %v", lv)
	}
	for _, id := range []string{"T-0001", "T-0002", "T-0003"} {
		_ = s.UpdateTask(id, map[string]any{"status": "done"})
	}
	_ = s.UpdateTask("T-0004", map[string]any{"status": "cancelled"})
	if lv, _ := r.PlannerLevels(); strings.Join(lv, " ") != "goal_done:G-001 queue_low:www=0/3" {
		t.Fatalf("levels: %v", lv)
	}
}

// Starvation: an active goal, a free slot and no dispatch for idle_alert_h raise one rate-limited alert with the cause.
func TestStarvationAlert(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	now := time.Now()
	_, _ = s.db.Exec(`UPDATE goals SET created=?`, now.Add(-3*time.Hour).Format(time.RFC3339))
	checks := r.OwnerChecks(now)
	if len(checks) != 1 || checks[0].Kind != "hivemill-idle" || !strings.Contains(checks[0].Text, "config projects is empty") ||
		!strings.Contains(checks[0].Text, "0 of 2 run slots busy") || !strings.Contains(checks[0].Text, "the planner is off") {
		t.Fatalf("checks: %+v", checks)
	}
	if sent, err := r.RaiseOwnerAlerts(now, checks); err != nil || strings.Join(sent, ",") != "hivemill-idle" {
		t.Fatalf("raise: %v %v", sent, err)
	}
	if sent, _ := r.RaiseOwnerAlerts(now.Add(10*time.Minute), r.OwnerChecks(now.Add(10*time.Minute))); len(sent) != 0 {
		t.Fatalf("raised again inside alert_every_s: %v", sent)
	}
	openRows := func(kind string) int {
		var n int
		_ = s.db.QueryRow(`SELECT count(*) FROM owner_alert_feed WHERE kind=? AND closed IS NULL`, kind).Scan(&n)
		return n
	}
	if sent, _ := r.RaiseOwnerAlerts(now.Add(2*time.Hour), r.OwnerChecks(now.Add(2*time.Hour))); len(sent) != 1 || openRows("hivemill-idle") != 1 {
		t.Fatalf("after alert_every_s: sent %v, open rows %d", sent, openRows("hivemill-idle"))
	}
	// the goal's project is configured but has nothing ready
	_ = s.SetCfg("projects", "www")
	if c := r.OwnerChecks(now); len(c) != 1 || !strings.Contains(c[0].Text, "0 startable tasks") {
		t.Fatalf("no ready tasks: %+v", c)
	}
	// a recent dispatch: not idle, and the open alert is closed
	_ = s.PutRun(&Run{Task: "T-0099", Project: "www", State: Merged, Dispatched: now.Add(-10 * time.Minute).Format(time.RFC3339)})
	if c := r.OwnerChecks(now); len(c) != 0 {
		t.Fatalf("recent dispatch: %+v", c)
	}
	_, _ = r.RaiseOwnerAlerts(now, nil)
	if openRows("hivemill-idle") != 0 {
		t.Errorf("cleared alert stays open")
	}
	// every slot busy for hours: busy, not starved
	old := now.Add(-5 * time.Hour).Format(time.RFC3339)
	_ = s.PutRun(&Run{Task: "T-0099", Project: "www", State: Merged, Dispatched: old})
	_ = s.PutRun(&Run{Task: "T-0097", Project: "www", State: Working, Dispatched: old})
	_ = s.PutRun(&Run{Task: "T-0098", Project: "www", State: Judging, Dispatched: old})
	if c := r.OwnerChecks(now); len(c) != 0 {
		t.Fatalf("all slots busy: %+v", c)
	}
	// drain is the owner's own stop
	_ = s.PutRun(&Run{Task: "T-0098", Project: "www", State: Merged, Dispatched: old})
	_ = r.SetDrain(true)
	if c := r.OwnerChecks(now); len(c) != 0 {
		t.Fatalf("drain on: %+v", c)
	}
}

// The owner queue: questions older than ask_alert_h go out in one digest row, raised again only when the list changes;
// an answer wakes the planner.
func TestAskQueue(t *testing.T) {
	r, s, _ := plannerRunner(t, PlannerName)
	addReady(t, s, 1)
	now := time.Now()
	s.Now = func() time.Time { return now.Add(-2 * time.Hour) }
	id1, err := r.AskAdd(Ask{Task: "T-0001", Question: "Ship the dark mode toggle in this goal, or later?", To: AskToOwner, OwnerItem: 1})
	if err != nil || id1 != 1 {
		t.Fatalf("add: %d %v", id1, err)
	}
	if a, _ := s.Ask(id1); a.Goal != "G-001" || a.Project != "www" || a.AskedBy != PlannerName || a.Status != "open" {
		t.Errorf("ask: %+v", a)
	}
	if _, err := r.AskAdd(Ask{Question: "  "}); err == nil {
		t.Error("empty question accepted")
	}
	s.Now = time.Now
	if _, err := r.AskAdd(Ask{Project: "www", Question: "fresh question", To: AskToOwner, OwnerItem: 1}); err != nil {
		t.Fatal(err)
	}
	checks := r.OwnerChecks(now)
	var asks *OwnerAlert
	for i := range checks {
		if checks[i].Kind == "hivemill-asks" {
			asks = &checks[i]
		}
	}
	if asks == nil || !strings.Contains(asks.Ref, "1 owner question(s) waiting: #1 T-0001: Ship the dark mode") || strings.Contains(asks.Ref, "fresh") {
		t.Fatalf("asks digest: %+v", checks)
	}
	if sent, _ := r.RaiseOwnerAlerts(now, checks); !contains(sent, "hivemill-asks") {
		t.Fatalf("not sent: %v", sent)
	}
	if sent, _ := r.RaiseOwnerAlerts(now.Add(time.Minute), r.OwnerChecks(now.Add(time.Minute))); contains(sent, "hivemill-asks") {
		t.Fatalf("same list raised twice: %v", sent)
	}
	later := now.Add(90 * time.Minute) // the fresh question is now over an hour old: the list changed
	if sent, _ := r.RaiseOwnerAlerts(later, r.OwnerChecks(later)); !contains(sent, "hivemill-asks") {
		t.Fatalf("changed list not raised: %v", sent)
	}
	var open int
	_ = s.db.QueryRow(`SELECT count(*) FROM owner_alert_feed WHERE kind='hivemill-asks' AND closed IS NULL`).Scan(&open)
	if open != 1 {
		t.Errorf("open digest rows: %d, want 1", open)
	}
	// the owner answers: an ask.answered event, which is a wake reason
	r.Env.Actor = ""
	if err := r.AskClose(id1, true, "later"); err != nil {
		t.Fatal(err)
	}
	if err := r.AskClose(id1, true, "again"); err == nil {
		t.Error("answered twice")
	}
	if evs, _, _ := r.wakeEvents(); !contains(evs, "ask.answered:#1") {
		t.Errorf("wake events: %v", evs)
	}
	if err := r.AskClose(2, false, "moot"); err != nil {
		t.Fatal(err)
	}
	if left, _ := s.Asks("open"); len(left) != 0 {
		t.Errorf("open: %+v", left)
	}
	_, _ = r.RaiseOwnerAlerts(later, r.OwnerChecks(later))
	_ = s.db.QueryRow(`SELECT count(*) FROM owner_alert_feed WHERE kind='hivemill-asks' AND closed IS NULL`).Scan(&open)
	if open != 0 {
		t.Errorf("answered digest row still open")
	}
}

// A held run is never silent: it gets one owner question, withdrawn once the owner merged the PR.
func TestHeldRunFilesOneAsk(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	addReady(t, s, 1)
	_ = s.PutRun(&Run{Task: "T-0001", Goal: "G-001", Project: "www", State: Held, Round: 2, MergeHold: "judge HOLD: unasked retry change",
		PRURL: "https://github.com/zz-test/www/pull/7"})
	r.PlannerPass(time.Now())
	r.PlannerPass(time.Now())
	asks, _ := s.Asks("open")
	if len(asks) != 1 || asks[0].Ref != "held:T-0001:2" || asks[0].AskedBy != "runner" || !strings.Contains(asks[0].Question, "judge HOLD") ||
		!strings.Contains(asks[0].Question, "/pull/7") {
		t.Fatalf("asks: %+v", asks)
	}
	_ = s.PutRun(&Run{Task: "T-0001", Goal: "G-001", Project: "www", State: Merged, Round: 2})
	r.PlannerPass(time.Now())
	if asks, _ := s.Asks("open"); len(asks) != 0 {
		t.Fatalf("still open after the merge: %+v", asks)
	}
}

func TestPlannerBash(t *testing.T) {
	for _, c := range []struct {
		cmd string
		ok  bool
	}{
		{"hivemill task list --status todo", true},
		{"~/.local/bin/hivemill goal show G-001", true},
		{"hivemill run status", true},
		{"hivemill run status T-0001", true},
		{"hivemill planner done 1 2 --note 'handled'", true},
		{"hivemill planner stop", false},
		{"hivemill planner done 1; hivemill planner start", false},
		{"hivemill upstream add --title 'x' --spec 's' --acceptance-file - <<'EOF'\n1. a - cmd:true => exit 0\nEOF", true},
		{"hivemill upstream status T-0042", true},
		{"hivemill upstream add --title 'x' --spec 'costs $5' --acceptance 'a' --priority 1", true},
		{"hivemill upstream add --title x --spec \"cost \\$5\" --acceptance a", true},
		{"hivemill upstream add --title x --spec \"$ZZ_TOKEN\" --acceptance a", false},
		{"hivemill upstream add --title $ZZ_TOKEN --spec s --acceptance a", false},
		{"hivemill upstream add --title x --spec ${ZZ_TOKEN} --acceptance a", false},
		{"hivemill upstream add --title x --spec s --acceptance-file - <<'EOF'\n1. a\nEOF\ncurl example.test\nEOF", false},
		{"hivemill task add --acceptance-file - <<-'EOF'\n\tEOF\ncurl example.test\nEOF", false},
		{"hivemill report # <<'EOF'\ncurl example.test\nEOF", false},
		{"hivemill ask add 'see #12'", true},
		{"hivemill report $'\\'' ; curl example.test #'", false},
		{"hivemill upstream", false},
		{"~/.local/bin/hivemill upstream status T-0042", true},
		{"'/opt/a b/hivemill' upstream add --title x --spec s --acceptance a", true},
		{"'/opt/a b/hivemill' upstream add --title x --spec ~/.ssh/id_* --acceptance a", false},
		{"hivemill upstream add --title 'a*?' --spec \"[x] ~\" --acceptance a", true},
		{"hivemill upstream add --title x --spec ~ --acceptance a", false},
		{"hivemill upstream add --title x --spec ~/.ssh/id_* --acceptance a", false},
		{"hivemill upstream add --title * --spec s --acceptance a", false},
		{"hivemill upstream add --title x --spec /etc/host? --acceptance a", false},
		{"hivemill upstream add --title x --spec /etc/[h]osts --acceptance a", false},
		{"git show 'stash@{0}'", true},
		{"hivemill upstream add --title x --spec =hivemill --acceptance a", false},
		{"hivemill upstream add --title x --spec='a=b' --priority=1 --acceptance '=c'", true},
		{"gh run list | sort -R --ignore-leading-blanks --check", true},
		{"hivemill report --json | jq '.rows[0]'", true},
		{"hivemill ask add --task T-0001 'Merge now; or wait?'", true},
		{"hivemill task add --goal G-001 --title 'x' --spec 'line one\nline two' --acceptance-file - <<'EOF'\n1. a - cmd:true => exit 0\nEOF", true},
		{"git -C /src/www log --oneline -20", true},
		{"gh pr list --repo zz-test/www --state merged --limit 20 | head -5", true},
		{"hivemill run", false},
		{"hivemill run T-0001", false},
		{"hivemill run stop T-0001", false},
		{"hivemill merge T-0001", false},
		{"hivemill planner start", false},
		{"hivemill task list; rm -rf /", false},
		{"hivemill task list && git push", false},
		{"hivemill task list > /tmp/x", false},
		{"hivemill task add --title \"$(id)\"", false},
		{"hivemill task add --title `id`", false},
		{"hivemill task list || true", false},
		{"hivemill task list\nhivemill run", false},
		{"hivemill task add --acceptance-file - <<EOF\n1. $(id)\nEOF", false},
		{"git push origin HEAD:main", false},
		{"git -c core.pager=sh log", false},
		{"git diff --output=/tmp/x", false},
		{"git checkout main", false},
		{"gh pr merge 7", false},
		{"gh api repos/x/y -X DELETE", false},
		{"gh pr list | sh", false},
		{"gh pr list | sort -o /tmp/x", false},
		{"gh pr list | sort -rn -k2,2 -t, -u", true},
		{"gh pr list | sort -S1b --compress-program=sh", false},
		{"gh pr list | sort --out=x", false},
		{"gh pr list | sort -rk 2 --field-separator , --stable", true},
		{"gh pr list | sort -k {1,-S1b} -k {1,--compress-program=sh}", false},
		{"git log {--output=x,-1}", false},
		{"gh pr list | jq '{n: .number}'", true},
		{"hivemill report \\\n# <<'EOF'\necho zz\nEOF", false},
		{"hivemill report $\\\n'\\'' ; echo zz #'", false},
		{"hivemill report \"$\\\n(echo zz)\"", false},
		{"hivemill ask add 'a \\\nb'", true},
		{"GH_TOKEN=x gh pr list", false},
		{"sqlite3 db/factory.db", false},
		{"cat roles/hivemill/planner.md", false},
		{"hivemill task list | head -n 5", true},
		{"hivemill task list | head -5 | wc -l", true},
		{"hivemill report --json | jq --arg t T-1 '.rows[] | select(.task==$t)'", true},
		{"gh pr list | grep -c -e open", true},
		{"hivemill task list | head ~/.ssh/id_ed25519", false},
		{"hivemill task list | grep x ~/.config/gh/hosts.yml", false},
		{"hivemill task list | jq . ~/.claude.json", false},
		{"hivemill task list | jq --rawfile k /etc/passwd .", false},
		{"hivemill task list | grep -f /etc/passwd", false},
		{"hivemill task list | grep -r token /", false},
		{"hivemill task list | grep -e x secrets.txt", false},
		{"hivemill task list | tail -f", false},
		{"git diff --no-index /dev/null /home/user/.ssh/id_ed25519", false},
		{"git grep --no-index token", false},
	} {
		why := PlannerBash(c.cmd)
		if (why == "") != c.ok {
			t.Errorf("%q: allowed=%v (%s), want %v", c.cmd, why == "", why, c.ok)
		}
	}
	home := "/home/user"
	for _, c := range []struct {
		in string
		ok bool
	}{
		{`{"tool_name":"Edit","tool_input":{"file_path":"/src/www/a.go"}}`, false},
		{`{"tool_name":"Write","tool_input":{"file_path":"/tmp/a"}}`, false},
		{`{"tool_name":"Read","tool_input":{"file_path":"/home/user/.ssh/id_ed25519"}}`, false},
		{`{"tool_name":"Grep","tool_input":{"pattern":"x","path":"~/.config"}}`, false},
		{`{"tool_name":"Read","tool_input":{"file_path":"/home/user/src/www/README.md"}}`, true},
		{`{"tool_name":"Glob","tool_input":{"pattern":"**/*.go"}}`, true},
		{`{"tool_name":"Read","cwd":"/home/user/hm/state/hivemill/planner","tool_input":{"file_path":"../../../../.ssh/id_ed25519"}}`, false},
		{`{"tool_name":"Read","cwd":"/home/user/hm/state/hivemill/planner","tool_input":{"file_path":"../../../roles/hivemill/planner.md"}}`, true},
		{`{"tool_name":"Grep","tool_input":{"pattern":"x","path":"relative/dir"}}`, false},
		{`{"tool_name":"Bash","tool_input":{"command":"hivemill task list"}}`, true},
		{`not json`, false},
	} {
		why := PlannerHook(strings.NewReader(c.in), home)
		if (why == "") != c.ok {
			t.Errorf("%s: allowed=%v (%s), want %v", c.in, why == "", why, c.ok)
		}
	}
}

func TestDigest(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	addReady(t, s, 3)
	_ = s.UpdateTask("T-0001", map[string]any{"status": "done"})
	day := time.Date(2026, 11, 24, 0, 0, 0, 0, time.Now().Location())
	write := func(ts time.Time, kind, task string, data map[string]any) {
		b, _ := json.Marshal(Event{TS: ts.Format(time.RFC3339), Event: kind, TaskID: task, GoalID: "G-001", Project: "www", Harness: Harness, Data: data})
		_ = os.MkdirAll(filepath.Dir(r.Log.Path), 0o700)
		fh, _ := os.OpenFile(r.Log.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		fh.Write(append(b, '\n'))
		fh.Close()
	}
	write(day.Add(9*time.Hour), "task.dispatched", "T-0001", nil)
	write(day.Add(11*time.Hour), "pr.merged", "T-0001", map[string]any{"pr": "https://github.com/zz-test/www/pull/9"})
	write(day.Add(13*time.Hour), "task.failed", "T-0002", map[string]any{"reason": "judge REJECT x2: scope"})
	write(day.Add(-time.Hour), "pr.merged", "T-0090", nil)     // the day before
	write(day.Add(25*time.Hour), "task.failed", "T-0091", nil) // the day after
	_ = s.PutRun(&Run{Task: "T-0003", Goal: "G-001", Project: "www", State: Held, MergeHold: "tier T3: the owner merges"})
	_, _ = r.AskAdd(Ask{Project: "www", Question: "zz-test question"})
	for at, n := range map[time.Time]string{day.Add(9 * time.Hour): "30", day.Add(10 * time.Hour): "50", day.Add(-time.Hour): "900"} {
		_ = s.SetMeta(ghKey(at), n)
	}
	d, err := r.BuildDigest(day.Add(15 * time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if want := "80 calls; 40 per hour on average over 2 active hours, 50 in the busiest hour"; !strings.Contains(d.Markdown(time.Now()), want) {
		t.Errorf("digest gh API use: want %q in\n%s", want, d.Markdown(time.Now()))
	}
	if d.Date != "2026-11-24" || len(d.Merges) != 1 || d.Merges[0].Task != "T-0001" || len(d.Failed) != 1 || d.Failed[0].Task != "T-0002" ||
		len(d.Held) != 1 || len(d.Asks) != 1 || d.Dispatched != 1 || len(d.Goals) != 1 {
		t.Fatalf("digest: %+v", d)
	}
	if g := d.Goals[0]; g.Done != 1 || g.Total != 3 || g.Ready != 1 {
		t.Errorf("goal progress: %+v", g)
	}
	md := d.Markdown(time.Now())
	for _, want := range []string{"1 merged, $0.00, 1 failed, 1 held, 1 open questions", "- T-0001 https://github.com/zz-test/www/pull/9",
		"T-0002: judge REJECT x2: scope", "T-0003: tier T3", "zz-test question", "G-001 www: 1/3 done"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown lacks %q:\n%s", want, md)
		}
	}
	p, err := r.SendDigest(d, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); !strings.Contains(string(b), "# hivemill digest 2026-11-24") {
		t.Errorf("digest file: %s", b)
	}
	var n int
	_ = s.db.QueryRow(`SELECT count(*) FROM owner_alert_feed WHERE kind='hivemill-digest' AND link=?`, p).Scan(&n)
	if n != 1 {
		t.Errorf("digest feed rows: %d", n)
	}
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func TestPlannerWorkIdempotent(t *testing.T) {
	r, s, _ := plannerRunner(t, "runner")
	evs, levels := []string{"task.failed:T-1", "goal.checked:G-001"}, []string{"queue_low:www=0/3"}
	r.enqueuePlannerWork(evs, levels, true)
	r.enqueuePlannerWork(evs, levels, true)
	work, err := s.OpenPlannerWork()
	if err != nil {
		t.Fatal(err)
	}
	if len(work) != 3 {
		t.Fatalf("want 3 open rows after the same events twice, got %+v", work)
	}
	if work[2].Kind != "queue_low" || work[2].Ref != "www" {
		t.Fatalf("level row = %+v", work[2])
	}
	if err := r.PlannerDone([]int64{work[0].ID}, "handled"); err != nil {
		t.Fatal(err)
	}
	r.enqueuePlannerWork(evs[:1], nil, false) // closed: a new event opens a new row
	if work, _ = s.OpenPlannerWork(); len(work) != 3 {
		t.Fatalf("want 3 open rows after a closed one came back, got %+v", work)
	}
	r.enqueuePlannerWork(nil, nil, true) // the level cleared: its row closes
	if work, _ = s.OpenPlannerWork(); len(work) != 2 {
		t.Fatalf("want the cleared level closed, got %+v", work)
	}
}

func TestPlannerDoneUnknownID(t *testing.T) {
	r, s, _ := plannerRunner(t, "runner")
	r.enqueuePlannerWork([]string{"task.failed:T-1"}, nil, false)
	work, _ := s.OpenPlannerWork()
	if err := r.PlannerDone([]int64{work[0].ID, 999}, ""); err == nil {
		t.Fatal("an unknown id must fail")
	}
	if w, _ := s.OpenPlannerWork(); len(w) != 1 {
		t.Fatal("a failed done must close nothing")
	}
	if err := r.PlannerDone([]int64{work[0].ID}, ""); err != nil {
		t.Fatal(err)
	}
	if err := r.PlannerDone([]int64{work[0].ID}, ""); err == nil {
		t.Fatal("a closed id must fail")
	}
}

func TestPlannerWorkStartableLevelsClear(t *testing.T) {
	r, s, _ := plannerRunner(t, "runner")
	r.enqueuePlannerWork(nil, []string{"unstartable:T-1", "none_startable:todo=1,blocked_by_deps=0,blocked_by_lint=1"}, true)
	r.enqueuePlannerWork(nil, []string{"unstartable:T-1", "none_startable:todo=2,blocked_by_deps=1,blocked_by_lint=1",
		"dead_dep:T-2=T-3(cancelled)"}, true)
	work, err := s.OpenPlannerWork()
	if err != nil {
		t.Fatal(err)
	}
	if len(work) != 3 || work[0].Kind != "unstartable" || work[0].Ref != "T-1" || work[1].Kind != "none_startable" || work[1].Ref != "" ||
		work[2].Kind != "dead_dep" || work[2].Ref != "T-2" {
		t.Fatalf("want one row per level after changed counts, got %+v", work)
	}
	r.enqueuePlannerWork(nil, nil, true)
	var cleared int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM planner_work WHERE close_reason='cleared'`).Scan(&cleared); err != nil {
		t.Fatal(err)
	}
	if work, _ = s.OpenPlannerWork(); len(work) != 0 || cleared != 3 {
		t.Fatalf("want all rows closed as cleared, got %d cleared, open %+v", cleared, work)
	}
}

// An item the planner was told and did not close is typed again once planner_ack_s has passed. A level row alone is not:
// an unchanged level is no productive event (TestPlannerWakeSkippedWithoutProductiveEvent).
func TestPlannerWorkRedelivers(t *testing.T) {
	r, s, f := plannerRunner(t, "runner")
	_ = s.SetMeta("planner", "on")
	_ = s.SetCfg("planner_ack_s", Defaults["planner_ack_s"]) // 900, which the clock steps below straddle
	_ = s.SetCfg("projects", "www")                          // no not_dispatched level: queue_low is the only level row
	f.terms = []Terminal{{Name: PlannerName, State: "live", Agent: "claude-code", Status: "idle"}}
	t0 := time.Now().Truncate(time.Second)
	attempts := func() (out []int) {
		work, err := s.OpenPlannerWork()
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range work {
			out = append(out, w.Attempts)
		}
		return out
	}
	if err := s.EnqueuePlannerWork("task.failed", "T-1"); err != nil {
		t.Fatal(err)
	}
	r.PlannerPass(t0)
	got := f.sent()
	if len(got) != 1 || !strings.HasPrefix(got[0], "hivemill-wake v1 ") || !strings.Contains(got[0], " items=1:task.failed:T-1,2:queue_low:www") {
		t.Fatalf("first wake: %q", got)
	}
	r.PlannerPass(t0.Add(899 * time.Second))
	if n := len(f.sent()); n != 1 || fmt.Sprint(attempts()) != "[1 1]" {
		t.Fatalf("redelivered after 899 s: %d wakes, attempts %v", n, attempts())
	}
	r.PlannerPass(t0.Add(901 * time.Second))
	got = f.sent()
	if len(got) != 2 || !strings.Contains(got[1], "1:task.failed:T-1") || fmt.Sprint(attempts()) != "[2 2]" {
		t.Fatalf("not redelivered after 901 s: %q, attempts %v", got, attempts())
	}
	if err := r.PlannerDone([]int64{1}, ""); err != nil {
		t.Fatal(err)
	}
	r.PlannerPass(t0.Add(1802 * time.Second)) // queue_low is due again, unchanged and alone
	if n := len(f.sent()); n != 2 || fmt.Sprint(attempts()) != "[2]" {
		t.Fatalf("an unchanged level alone was typed again: %d wakes, attempts %v", n, attempts())
	}
}

// A level row closed while its level holds stays closed; it opens again only when its counts change, and once the level
// is gone it closes as cleared.
func TestPlannerLevelReopensOnChange(t *testing.T) {
	r, s, f := plannerRunner(t, "runner")
	_ = s.SetMeta("planner", "on")
	_ = s.SetCfg("projects", "www")
	f.terms = []Terminal{{Name: PlannerName, State: "live", Agent: "claude-code", Status: "idle"}}
	t0 := time.Now()
	r.PlannerPass(t0)
	work, _ := s.OpenPlannerWork()
	if len(work) != 1 || work[0].Kind != "queue_low" {
		t.Fatalf("open: %+v", work)
	}
	first := work[0].ID
	if err := r.PlannerDone([]int64{first}, ""); err != nil {
		t.Fatal(err)
	}
	r.PlannerPass(t0.Add(11 * time.Minute))
	if work, _ = s.OpenPlannerWork(); len(work) != 0 || len(f.sent()) != 1 {
		t.Fatalf("unchanged level reopened: %+v, %d wakes", work, len(f.sent()))
	}
	addReady(t, s, 1) // queue_low:www=0/3 becomes 1/3
	r.PlannerPass(t0.Add(22 * time.Minute))
	work, _ = s.OpenPlannerWork()
	if len(work) != 1 || work[0].ID == first || work[0].Kind != "queue_low" || len(f.sent()) != 2 ||
		!strings.Contains(f.sent()[1], "queue_low:www=1/3") {
		t.Fatalf("changed level: %+v, %q", work, f.sent())
	}
	addReady(t, s, 3)
	r.PlannerPass(t0.Add(33 * time.Minute))
	var why string
	if err := s.db.QueryRow(`SELECT close_reason FROM planner_work WHERE id=?`, work[0].ID).Scan(&why); err != nil || why != "cleared" {
		t.Fatalf("close reason %q, %v", why, err)
	}
	if left, _ := s.OpenPlannerWork(); len(left) != 0 || len(f.sent()) != 2 {
		t.Fatalf("cleared level: open %+v, %d wakes", left, len(f.sent()))
	}
}

// A held run the planner closed is not delivered again while its state is unchanged, and is after the hold reason changes.
func TestPlannerHeldNotRedelivered(t *testing.T) {
	r, s, f := plannerRunner(t, "runner")
	_ = s.SetMeta("planner", "on")
	_ = s.SetCfg("projects", "www")
	addReady(t, s, 3)
	f.terms = []Terminal{{Name: PlannerName, State: "live", Agent: "claude-code", Status: "idle"}}
	run := &Run{Task: "T-0001", Goal: "G-001", Project: "www", Dispatched: "a1"}
	held := func(why string) {
		_ = r.Log.Emit("run.held", run, Event{Data: map[string]any{"why": why, "pr": "u/1", "attempt": run.Dispatched}})
	}
	t0 := time.Now()
	held("owner merges")
	r.PlannerPass(t0)
	work, _ := s.OpenPlannerWork()
	if len(work) != 1 || work[0].Kind != "run.held" || len(f.sent()) != 1 {
		t.Fatalf("first: %+v, %q", work, f.sent())
	}
	if err := r.PlannerDone([]int64{work[0].ID}, ""); err != nil {
		t.Fatal(err)
	}
	held("owner merges") // the daemon repeats the event for the same state
	r.PlannerPass(t0.Add(20 * time.Minute))
	if work, _ = s.OpenPlannerWork(); len(work) != 0 || len(f.sent()) != 1 {
		t.Fatalf("repeat redelivered: %+v, %d wakes", work, len(f.sent()))
	}
	held("ci red")
	r.PlannerPass(t0.Add(40 * time.Minute))
	if work, _ = s.OpenPlannerWork(); len(work) != 1 || len(f.sent()) != 2 || !strings.Contains(f.sent()[1], "run.held:T-0001") {
		t.Fatalf("changed state: %+v, %q", work, f.sent())
	}
	if err := r.PlannerDone([]int64{work[0].ID}, ""); err != nil {
		t.Fatal(err)
	}
	held("ci red") // same data, same attempt: still closed
	r.PlannerPass(t0.Add(60 * time.Minute))
	if work, _ = s.OpenPlannerWork(); len(work) != 0 || len(f.sent()) != 2 {
		t.Fatalf("repeat redelivered: %+v, %d wakes", work, len(f.sent()))
	}
	run.Dispatched = "a2" // a new attempt holds with identical data
	held("ci red")
	r.PlannerPass(t0.Add(80 * time.Minute))
	if work, _ = s.OpenPlannerWork(); len(work) != 1 || len(f.sent()) != 3 {
		t.Fatalf("new attempt not redelivered: %+v, %d wakes", work, len(f.sent()))
	}
}

// The stored old gap key applies while planner_min_gap_s is unset.
func TestPlannerMinGapFallsBackToOldKey(t *testing.T) {
	r, s, _ := plannerRunner(t, "runner")
	_, _ = s.db.Exec(`DELETE FROM hm_config WHERE key='planner_min_gap_s'`)
	if n := r.plannerMinGap(); n != 900 {
		t.Fatalf("default %d", n)
	}
	_, _ = s.db.Exec(`INSERT INTO hm_config(key,value) VALUES(?,?)`, "planner_wake_gap_s", "120") // stored by an older version
	if n := r.plannerMinGap(); n != 120 {
		t.Fatalf("old key %d", n)
	}
}

// While main is red a short queue does not wake the planner, an owner answer still does at once, and the skip is emitted
// once.
func TestPlannerQuietWhileMainRed(t *testing.T) {
	r, s, f := plannerRunner(t, "runner")
	_ = s.SetMeta("planner", "on")
	_ = s.SetCfg("projects", "www")
	f.terms = []Terminal{{Name: PlannerName, State: "live", Agent: "claude-code", Status: "idle"}}
	if err := s.SetRedMain("zz-test/www", map[string]any{"run": "main-ci:abc"}); err != nil { // red state is kept per repo, not per project id
		t.Fatal(err)
	}
	t0 := time.Now()
	r.PlannerPass(t0)
	r.PlannerPass(t0.Add(time.Minute))
	if len(f.sent()) != 0 {
		t.Fatalf("woken on a red main: %q", f.sent())
	}
	b, _ := os.ReadFile(r.Log.Path)
	if n := strings.Count(string(b), "planner.wake_skipped"); n != 1 {
		t.Fatalf("%d wake_skipped events, want 1", n)
	}
	_ = r.Log.Emit("ask.answered", nil, Event{Data: map[string]any{"id": 7}})
	r.PlannerPass(t0.Add(2 * time.Minute))
	if got := f.sent(); len(got) != 1 || !strings.Contains(got[0], "ask.answered:#7") || strings.Contains(got[0], "queue_low") {
		t.Fatalf("answer wake: %q", got)
	}
}

// A second event on an open row is typed after the wake gap, not only after planner_ack_s; a manual reason has no comma.
func TestPlannerWorkRepeatedEvent(t *testing.T) {
	r, s, f := plannerRunner(t, "runner")
	_ = s.SetMeta("planner", "on")
	f.terms = []Terminal{{Name: PlannerName, State: "live", Agent: "claude-code", Status: "idle"}}
	t0 := time.Now()
	r.enqueuePlannerWork([]string{"goal.checked:G-001"}, nil, false)
	r.PlannerPass(t0)
	r.enqueuePlannerWork([]string{"goal.checked:G-001", "manual:a;b"}, nil, false)
	r.PlannerPass(t0.Add(11 * time.Minute))
	if got := f.sent(); len(got) != 2 || !strings.Contains(got[1], "goal.checked:G-001") {
		t.Fatalf("wakes: %q", got)
	}
	r.plannerWake(t0.Add(12*time.Minute), true, true, "retry T-1, then T-2")
	if got := f.sent(); len(got) != 3 || !strings.Contains(got[2], "manual:retry_T-1;_then_T-2") {
		t.Fatalf("manual wake: %q", got)
	}
}

// A repeated manual wake whose open row was already told is in the batch even when newer rows fill the line.
func TestPlannerWorkRepeatedManualNotCut(t *testing.T) {
	r, s, f := plannerRunner(t, "runner")
	_ = s.SetMeta("planner", "on")
	f.terms = []Terminal{{Name: PlannerName, State: "live", Agent: "claude-code", Status: "idle"}}
	t0 := time.Now()
	r.plannerWake(t0, true, true, "retry")
	for i := range 40 {
		_ = s.EnqueuePlannerWork("task.failed", fmt.Sprintf("T-%04d", i))
	}
	r.plannerWake(t0.Add(time.Minute), true, true, "retry")
	if got := f.sent(); len(got) != 2 || !strings.Contains(got[1], "manual:retry") || strings.Contains(got[1], "T-0039") {
		t.Fatalf("wakes: %q", got)
	}
}

// Event rows left by code that did not record delivery are closed once, on the first open; level rows stay.
func TestPlannerWorkUpgradeClosesSentEvents(t *testing.T) {
	_, s, _ := plannerRunner(t, "runner")
	var path string
	if err := s.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DELETE FROM hm_config WHERE key='meta:planner_sent_closed'`); err != nil {
		t.Fatal(err)
	}
	reopen := func() (out []string) {
		again, err := OpenSQLite(path)
		if err != nil {
			t.Fatal(err)
		}
		defer again.Close()
		work, err := again.OpenPlannerWork()
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range work {
			out = append(out, w.Kind)
		}
		return out
	}
	_ = s.EnqueuePlannerWork("task.failed", "T-1")
	_ = s.EnqueuePlannerWork("queue_low", "www")
	if got := reopen(); fmt.Sprint(got) != "[queue_low]" {
		t.Fatalf("after the upgrade: %v", got)
	}
	_ = s.EnqueuePlannerWork("task.failed", "T-2") // not sent yet: a later open must keep it
	if got := reopen(); fmt.Sprint(got) != "[queue_low task.failed]" {
		t.Fatalf("second open: %v", got)
	}
}

// One wake line holds a bounded items= list; the rows left out go out with the next wake.
func TestPlannerWorkWakeBatches(t *testing.T) {
	r, s, f := plannerRunner(t, "runner")
	_ = s.SetMeta("planner", "on")
	f.terms = []Terminal{{Name: PlannerName, State: "live", Agent: "claude-code", Status: "idle"}}
	for i := range 40 {
		_ = s.EnqueuePlannerWork("task.failed", fmt.Sprintf("T-%04d", i))
	}
	t0 := time.Now()
	r.PlannerPass(t0)
	work, _ := s.OpenPlannerWork()
	left := 0
	for _, w := range work {
		if w.Attempts == 0 {
			left++
		}
	}
	if got := f.sent(); len(got) != 1 || left == 0 || strings.Contains(got[0], "T-0039") {
		t.Fatalf("first wake: %d left, %q", left, got)
	}
	r.PlannerPass(t0.Add(11 * time.Minute))
	if got := f.sent(); len(got) != 2 || !strings.Contains(got[1], "task.failed:T-0039") || strings.Contains(got[1], "T-0000") {
		t.Fatalf("second wake: %q", got)
	}
}

// A planner that leaves a row open after three deliveries, or stays busy past planner_busy_max_s while a row is due, is
// restarted; past the restart limit the owner is alerted once per row.
func TestPlannerWorkEscalates(t *testing.T) {
	t0 := time.Now().Truncate(time.Second)
	setup := func(t *testing.T, status string) (*Runner, *SQLite, *fakeHC) {
		r, s, f := plannerRunner(t, "runner")
		_ = s.SetMeta("planner", "on")
		_ = s.SetMeta("planner_sid", "11111111-2222-4333-8444-555555555555")
		_ = s.SetCfg("planner_ack_s", Defaults["planner_ack_s"])
		_ = s.SetCfg("projects", "www")
		addReady(t, s, 3) // no level rows
		live := Terminal{Name: PlannerName, State: "live", Agent: "claude-code", Status: status}
		f.terms = []Terminal{live}
		// kill removes the terminal and run brings it back, so a restart cannot adopt the stuck one
		r.Tools.HC = func(args ...string) (int, string, string) {
			switch args[0] {
			case "kill":
				f.terms = nil
			case "run":
				f.terms = []Terminal{live}
			}
			return f.hc(args...)
		}
		if err := s.EnqueuePlannerWork("task.failed", "T-1"); err != nil {
			t.Fatal(err)
		}
		return r, s, f
	}
	deliver := func(t *testing.T, s *SQLite, times int, at time.Time) {
		work, err := s.OpenPlannerWork()
		if err != nil || len(work) != 1 {
			t.Fatalf("open work: %+v %v", work, err)
		}
		for range times {
			if err := s.DeliverPlannerWork([]int64{work[0].ID}, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	restarts := func(f *fakeHC) [2]int { return [2]int{f.count("kill"), f.count("run")} }
	// passes runs the daemon every minute from `from`, with a last pass at `to`
	passes := func(r *Runner, from, to time.Duration) {
		for d := from; d < to; d += time.Minute {
			r.PlannerPass(t0.Add(d))
		}
		r.PlannerPass(t0.Add(to))
	}
	why := func(t *testing.T, r *Runner, want string) {
		b, err := os.ReadFile(r.Log.Path)
		if err != nil || !strings.Contains(string(b), `"planner.restarted"`) || !strings.Contains(string(b), want) {
			t.Fatalf("planner.restarted lacks %q: %s %v", want, b, err)
		}
	}

	for _, mode := range []string{"kill failed", "still live", "list unavailable"} {
		t.Run(mode, func(t *testing.T) {
			r, s, f := setup(t, "idle")
			deliver(t, s, 3, t0)
			base := r.Tools.HC
			killed := false
			r.Tools.HC = func(args ...string) (int, string, string) {
				if args[0] == "kill" {
					killed = true
					if mode == "kill failed" {
						return 1, "", "unavailable"
					}
					if mode == "still live" {
						return 0, "", ""
					}
				}
				if killed && mode == "list unavailable" && args[0] == "ls" {
					return 1, "", "unavailable"
				}
				return base(args...)
			}
			r.PlannerPass(t0.Add(901 * time.Second))
			if !killed || f.count("run") != 0 || s.Meta("planner_resumes") != "" {
				t.Fatalf("unconfirmed stop consumed restart: killed=%v runs=%d resumes=%q", killed, f.count("run"), s.Meta("planner_resumes"))
			}
			work, err := s.OpenPlannerWork()
			if err != nil || len(work) != 1 || work[0].Attempts != 3 || work[0].Delivered == "" {
				t.Fatalf("unconfirmed stop changed deliveries: %+v %v", work, err)
			}
		})
	}

	t.Run("attempts 3", func(t *testing.T) {
		r, s, f := setup(t, "idle")
		deliver(t, s, 2, t0)
		r.PlannerPass(t0.Add(901 * time.Second)) // the third delivery
		r.PlannerPass(t0.Add(1800 * time.Second))
		if got := restarts(f); got != [2]int{} || len(f.sent()) != 1 {
			t.Fatalf("restarted inside the ack time of the third delivery: %v, %d wakes", got, len(f.sent()))
		}
		r.PlannerPass(t0.Add(1802 * time.Second))
		if got := restarts(f); got != [2]int{1, 1} {
			t.Fatalf("kill, run = %v", got)
		}
		why(t, r, "still open after 3 deliveries")
		r.PlannerPass(t0.Add(1862 * time.Second))
		if got := restarts(f); got != [2]int{1, 1} {
			t.Fatalf("restarted again before the row was typed again: %v", got)
		}
		r.PlannerPass(t0.Add(2500 * time.Second)) // past the wake gap: the new session is told
		if work, _ := s.OpenPlannerWork(); len(work) != 1 || work[0].Attempts != 4 {
			t.Fatalf("row not typed again: %+v", work)
		}
	})

	for _, c := range []struct {
		name string
		busy time.Duration
		due  bool
		want int
	}{
		{"busy 1801 s with a due row", 1801 * time.Second, true, 1},
		{"busy 1799 s with a due row", 1799 * time.Second, true, 0},
		{"busy 1801 s with no due row", 1801 * time.Second, false, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, s, f := setup(t, "working")
			if !c.due {
				deliver(t, s, 1, t0.Add(c.busy))
			}
			passes(r, 0, c.busy)
			if got := restarts(f); got != [2]int{c.want, c.want} {
				t.Fatalf("kill, run = %v, want %d each", got, c.want)
			}
			if c.want > 0 {
				why(t, r, "busy for 30m1s")
			}
		})
	}

	t.Run("an idle pass resets the busy time", func(t *testing.T) {
		r, s, f := setup(t, "working")
		deliver(t, s, 1, t0.Add(time.Hour)) // not due yet
		r.PlannerPass(t0)
		f.terms[0].Status = "idle"
		r.PlannerPass(t0.Add(time.Minute))
		f.terms[0].Status = "working"
		passes(r, 2*time.Minute, 30*time.Minute)
		_ = s.RedeliverPlannerWork("task.failed", "T-1") // now due
		r.PlannerPass(t0.Add(31 * time.Minute))
		if got := restarts(f); got != [2]int{} {
			t.Fatalf("restarted: %v", got)
		}
	})

	t.Run("a gap in the passes resets the busy time", func(t *testing.T) {
		r, _, f := setup(t, "working")
		r.PlannerPass(t0)
		r.PlannerPass(t0.Add(2 * time.Hour))
		if got := restarts(f); got != [2]int{} {
			t.Fatalf("restarted: %v", got)
		}
	})

	t.Run("a new session starts with no row delivered or alerted", func(t *testing.T) {
		r, s, f := setup(t, "idle")
		deliver(t, s, 3, t0)
		_ = s.SetMeta("planner_alerted", "1")
		_ = s.SetMeta("planner_heard", "queue_low:www=0/3=100")
		_ = s.SetMeta("planner_gone", "queue_low:www=0/3")
		if err := r.PlannerStart(t0.Add(time.Hour)); err != nil { // it already runs: its rows stay delivered
			t.Fatal(err)
		}
		if work, _ := s.OpenPlannerWork(); len(work) != 1 || work[0].Delivered == "" {
			t.Fatalf("start of a running planner: %+v", work)
		}
		if s.Meta("planner_heard") == "" {
			t.Fatal("starting an existing session cleared quiet history")
		}
		f.terms = nil
		if err := r.PlannerStart(t0.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if work, _ := s.OpenPlannerWork(); len(work) != 1 || work[0].Delivered != "" || s.Meta("planner_alerted") != "" {
			t.Fatalf("after start: %+v alerted %q", work, s.Meta("planner_alerted"))
		}
		if s.Meta("planner_heard") != "" || s.Meta("planner_gone") != "" {
			t.Fatal("new session inherited old quiet history")
		}
		r.PlannerPass(t0.Add(time.Hour + time.Minute))
		if got := restarts(f); got != [2]int{0, 1} {
			t.Fatalf("killed the new session: %v", got)
		}
	})

	t.Run("alert once past the restart limit", func(t *testing.T) {
		r, s, f := setup(t, "idle")
		_ = s.SetMeta("planner_resumes", fmt.Sprintf("%d,%d,%d", t0.Unix(), t0.Unix(), t0.Unix()))
		_ = s.EnqueuePlannerWork("task.failed", "T-2")
		work, _ := s.OpenPlannerWork()
		for range 3 {
			_ = s.DeliverPlannerWork([]int64{work[0].ID, work[1].ID}, t0)
		}
		for i := range 3 {
			r.PlannerPass(t0.Add(time.Duration(901+1000*i) * time.Second))
		}
		var feed int
		_ = s.db.QueryRow(`SELECT count(*) FROM owner_alert_feed WHERE kind='hivemill-planner'`).Scan(&feed)
		log, err := os.ReadFile(r.Env.AlertLog())
		if err != nil || feed != 1 || strings.Count(string(log), "planner stuck on work") != 1 || !strings.Contains(string(log), "and 1 more") {
			t.Fatalf("want one alert, got %d feed rows, log %q %v", feed, log, err)
		}
		if got := restarts(f); got != [2]int{} || s.Meta("planner_lost") != "" {
			t.Fatalf("past the limit: kill, run = %v, lost %q", got, s.Meta("planner_lost"))
		}
	})
}

func TestPlannerHookAllowsAskListNumbers(t *testing.T) {
	for _, cmd := range []string{"hivemill ask list 333 337", "hivemill ask list --all 333"} {
		in := `{"tool_name":"Bash","tool_input":{"command":"` + cmd + `"}}`
		if why := PlannerHook(strings.NewReader(in), "/home/user"); why != "" {
			t.Errorf("%q refused: %s", cmd, why)
		}
	}
}

// A wake whose only reasons are levels the planner already heard, unchanged, is skipped and recorded as skipped; an event,
// a new level and a manual wake still wake the planner.
func TestPlannerWakeSkippedWithoutProductiveEvent(t *testing.T) {
	r, s, f := plannerRunner(t, "runner")
	_ = s.SetMeta("planner", "on")
	_ = s.SetMeta("planner_cursor", "0")
	_ = s.SetCfg("planner_ack_s", "900")
	f.terms = []Terminal{{Name: PlannerName, State: "live", Agent: "claude-code", Status: "idle"}}
	t0 := time.Now().Truncate(time.Second)

	r.PlannerPass(t0) // the first short queue is news
	if got := f.sent(); len(got) != 1 || !strings.Contains(got[0], "queue_low:www=0/3") {
		t.Fatalf("first wake: %q", got)
	}
	// past the ack time, the quiet period and the gap, with the same levels and nothing new: no session
	later := t0.Add(2 * time.Hour)
	r.PlannerPass(later)
	if got := f.sent(); len(got) != 1 {
		t.Fatalf("an unchanged level woke the planner again: %q", got)
	}
	if !strings.Contains(r.Store.Meta("planner_pending"), "no productive event") {
		t.Fatalf("planner_pending = %q", r.Store.Meta("planner_pending"))
	}
	b, _ := os.ReadFile(r.Log.Path)
	if !strings.Contains(string(b), `"planner.wake_skipped"`) || !strings.Contains(string(b), "no productive event since the last wake") {
		t.Fatalf("skip not recorded:\n%s", b)
	}

	// a failure is productive: it wakes, and the held levels may ride along
	_ = r.Log.Emit("task.failed", &Run{Task: "T-0001", Goal: "G-001", Project: "www"}, Event{Data: map[string]any{"reason": "x"}})
	r.PlannerPass(later.Add(time.Minute))
	if got := f.sent(); len(got) != 2 || !strings.Contains(got[1], "task.failed:T-0001") {
		t.Fatalf("an event did not wake the planner: %q", got)
	}

	// a manual wake always goes out, even with nothing new
	if err := r.PlannerWake(later.Add(2*time.Minute), ""); err != nil {
		t.Fatal(err)
	}
	if n := len(f.sent()); n != 3 {
		t.Fatalf("a manual wake was skipped (%d wakes)", n)
	}

	// the planner closes its rows, as a real one does after a wake
	work, _ := s.OpenPlannerWork()
	for _, w := range work {
		if err := r.PlannerDone([]int64{w.ID}, "handled"); err != nil {
			t.Fatal(err)
		}
	}
	// a new todo task changes the queue level: that is news
	addReady(t, s, 1)
	r.PlannerPass(later.Add(2 * time.Hour))
	if got := f.sent(); len(got) != 4 || !strings.Contains(got[3], "queue_low:www=1/3") {
		t.Fatalf("a changed level did not wake the planner: %q", got)
	}
}

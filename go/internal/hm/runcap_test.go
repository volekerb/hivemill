package hm

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

func putRuns(t *testing.T, s *SQLite, runs ...*Run) {
	t.Helper()
	for _, x := range runs {
		if err := s.PutRun(x); err != nil {
			t.Fatal(err)
		}
	}
}

// one run in each waiting state
func waitingRuns() []*Run {
	var out []*Run
	for i, st := range []string{Gated, Judged, Merging, Held} {
		out = append(out, &Run{Task: fmt.Sprintf("T-010%d", i), State: st})
	}
	return out
}

func TestDispatchIgnoresWaitingRuns(t *testing.T) {
	r, s := testRunner(t, "")
	_ = s.SetCfg("max_concurrent", "2")
	putRuns(t, s, waitingRuns()...)
	putRuns(t, s, &Run{Task: "T-0001", State: Working}, &Run{Task: "T-0002", State: Merged})
	if working, waits, err := r.runCounts(); err != nil || working != 1 || waits != 4 {
		t.Fatalf("working %d waiting %d, want 1 and 4", working, waits)
	}
	if why := r.runCapBlock(); why != "" {
		t.Errorf("one working run of two, four waiting: %q", why)
	}
	putRuns(t, s, &Run{Task: "T-0003", State: Judging})
	if why := r.runCapBlock(); !strings.HasPrefix(why, "max_concurrent=2") {
		t.Errorf("two working runs: %q", why)
	}
}

func TestDispatchPausesAtMaxWaiting(t *testing.T) {
	r, s := testRunner(t, "")
	_ = s.SetCfg("max_waiting", "4")
	events := func() int {
		b, _ := os.ReadFile(r.Log.Path)
		return strings.Count(string(b), `"dispatch.paused_waiting"`)
	}
	runs := waitingRuns()
	putRuns(t, s, runs[:3]...)
	if why := r.runCapBlock(); why != "" || events() != 0 {
		t.Fatalf("below the cap: %q, %d events", why, events())
	}
	putRuns(t, s, runs[3])
	for range 2 {
		if why := r.runCapBlock(); !strings.HasPrefix(why, "max_waiting=4") {
			t.Fatalf("at the cap: %q", why)
		}
	}
	if events() != 1 {
		t.Errorf("one event per pause, got %d", events())
	}
	_, err := s.db.Exec(`INSERT INTO tasks(id,goal_id,title,spec,status,acceptance) VALUES('T-0009','G-001','x','spec','todo','1. x. cmd:true => exit 0')`)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Start("T-0009"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "max_waiting=4") {
		t.Errorf("start at the cap: %v", err)
	}
	runs[0].State = Merged
	putRuns(t, s, runs[0])
	if why := r.runCapBlock(); why != "" {
		t.Fatalf("below the cap again: %q", why)
	}
	// a pass that dispatches nothing still ends a pause that is over
	for _, x := range runs[1:] {
		x.State = Held // Pass leaves a held run with no PR alone
	}
	putRuns(t, s, runs[1:]...)
	_ = s.SetMeta("waiting_paused", "x")
	if err := r.Pass(false); err != nil || s.Meta("waiting_paused") != "" {
		t.Fatalf("pass below the cap: %v, mark %q", err, s.Meta("waiting_paused"))
	}
	runs[0].State = Held
	putRuns(t, s, runs[0])
	r.runCapBlock()
	if events() != 2 {
		t.Errorf("a new pause emits again, got %d events", events())
	}
}

func TestPickMachineCountsOpenWaitingSessions(t *testing.T) {
	r, s, _ := placementRunner(t, map[string]fakeWorker{
		"w1": {memMB: 9000, shared: true, coord: "c"},
		"w2": {memMB: 9000, shared: true, coord: "c"},
	})
	withLocalMem(t, 8000)
	_ = s.SetCfg("session_machines", "w1,w2")
	hc := r.Tools.HC
	r.Tools.HC = func(args ...string) (int, string, string) {
		if args[0] == "ls" {
			return 0, `{"terminals": [{"name": "open-a", "state": "live"}, {"name": "open-b", "state": "live"}]}`, ""
		}
		return hc(args...)
	}
	// w1 has two waiting runs with open sessions, w2 one working run
	putRuns(t, s,
		&Run{Task: "T-0001", State: Gated, Machine: "w1", Agent: "open-a"},
		&Run{Task: "T-0002", State: Held, Machine: "w1", Agent: "open-b"},
		&Run{Task: "T-0003", State: Working, Machine: "w2", Agent: "busy-c"})
	if pl := r.PickMachine(); pl.Machine != "w2" {
		t.Errorf("open waiting sessions count: %+v", pl)
	}
	// closed sessions of waiting runs do not
	putRuns(t, s,
		&Run{Task: "T-0001", State: Merging, Machine: "w1", Agent: "gone-a"},
		&Run{Task: "T-0002", State: Held, Machine: "w1", Agent: "gone-b"})
	if pl := r.PickMachine(); pl.Machine != "w1" {
		t.Errorf("closed waiting sessions do not count: %+v", pl)
	}
}

// redMainRig: max_concurrent=1 is full, and zz-test/www's main is red with T-0001 named its fix task. T-0003, a task of
// the same repo, is not the fix.
func redMainRig(t *testing.T) (*Runner, *SQLite) {
	t.Helper()
	r, s, _, _ := cloneRunner(t)
	_ = s.SetCfg("session_machines", "")
	newFakePRs(r)
	_ = s.SetCfg("max_concurrent", "1")
	if _, err := s.db.Exec(`INSERT INTO tasks(id,goal_id,title,spec,acceptance,status) VALUES('T-0003','G-001','x','spec','1. marker - cmd:test -f marker.txt => exit 0','todo')`); err != nil {
		t.Fatal(err)
	}
	putRuns(t, s, &Run{Task: "T-0009", Project: "www", Repo: "zz-test/www", State: Working})
	if err := s.SetRedMain("zz-test/www", map[string]any{"sha": "abc", "run": "1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRedMainFix("zz-test/www", "T-0001"); err != nil {
		t.Fatal(err)
	}
	return r, s
}

func bypasses(t *testing.T, r *Runner) []Event {
	t.Helper()
	if _, err := os.Stat(r.Log.Path); err != nil {
		return nil
	}
	return eventsOf(t, r, "dispatch.redmain_bypass")
}

func TestRedMainFixBypassesRunCaps(t *testing.T) {
	r, s := redMainRig(t)
	if err := r.Start("T-0003"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "max_concurrent=1") {
		t.Fatalf("other task: %v", err)
	}
	if err := r.Start("T-0001"); err != nil {
		t.Fatalf("fix task held by max_concurrent: %v", err)
	}
	ev := bypasses(t, r)
	if len(ev) != 1 || ev[0].Data["task"] != "T-0001" || !strings.HasPrefix(fmt.Sprint(ev[0].Data["cap"]), "max_concurrent=1") {
		t.Fatalf("bypass events: %+v", ev)
	}
	// one bypass run per repo: a renamed fix task waits for the first to end
	if err := s.SetRedMainFix("zz-test/www", "T-0003"); err != nil {
		t.Fatal(err)
	}
	if err := r.Start("T-0003"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "max_concurrent=1") {
		t.Fatalf("second bypass run: %v", err)
	}
	// max_waiting too, once the first bypass run is over
	x, _ := s.Run("T-0001")
	x.State = Merged
	putRuns(t, s, x, &Run{Task: "T-0008", Project: "www", State: Gated})
	_ = s.SetCfg("max_concurrent", "5")
	_ = s.SetCfg("max_waiting", "1")
	if err := r.Start("T-0003"); err != nil {
		t.Fatalf("fix task held by max_waiting: %v", err)
	}
	if ev := bypasses(t, r); len(ev) != 2 || ev[1].Data["task"] != "T-0003" || !strings.HasPrefix(fmt.Sprint(ev[1].Data["cap"]), "max_waiting=1") {
		t.Fatalf("bypass events: %+v", ev)
	}
}

func TestRedMainOtherTasksObeyCaps(t *testing.T) {
	r, s := redMainRig(t)
	if err := r.Start("T-0003"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "max_concurrent=1") {
		t.Fatalf("other task of the red repo: %v", err)
	}
	// a pass at max_waiting starts the fix task only, even when it comes after the other task
	_ = s.SetCfg("max_concurrent", "5")
	_ = s.SetCfg("max_waiting", "1")
	putRuns(t, s, &Run{Task: "T-0008", Project: "www", State: Gated})
	_, _ = s.db.Exec(`UPDATE tasks SET priority=9 WHERE id='T-0001'`)
	_, _ = s.db.Exec(`UPDATE tasks SET priority=0 WHERE id='T-0003'`)
	var out strings.Builder
	r.Out = &out
	if err := r.Pass(true); err != nil {
		t.Fatal(err)
	}
	if x, _ := s.Run("T-0001"); x == nil || x.State != Working {
		t.Fatalf("pass did not start the fix task: %+v\n%s", x, out.String())
	}
	if x, _ := s.Run("T-0003"); x != nil {
		t.Fatalf("T-0003 started past the caps: %+v", x)
	}
}

func TestGreenMainNoBypass(t *testing.T) {
	r, s := redMainRig(t)
	if err := s.SetRedMain("zz-test/www", nil); err != nil {
		t.Fatal(err)
	}
	if err := r.Start("T-0001"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "max_concurrent=1") {
		t.Fatalf("green main: %v", err)
	}
	if err := r.Pass(true); err != nil {
		t.Fatal(err)
	}
	if x, _ := s.Run("T-0001"); x != nil || len(bypasses(t, r)) != 0 {
		t.Fatalf("green main bypassed: %+v", x)
	}
}

func TestRedMainFixRespectsDrain(t *testing.T) {
	r, s := redMainRig(t)
	if err := r.SetDrain(true); err != nil {
		t.Fatal(err)
	}
	if err := r.Start("T-0001"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "drain") {
		t.Fatalf("global drain: %v", err)
	}
	if err := r.SetDrain(false); err != nil {
		t.Fatal(err)
	}
	if err := r.SetProjectDrain("www", true); err != nil {
		t.Fatal(err)
	}
	if err := r.Start("T-0001"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "drain") {
		t.Fatalf("project drain: %v", err)
	}
	if err := r.Pass(true); err != nil {
		t.Fatal(err)
	}
	if x, _ := s.Run("T-0001"); x != nil || len(bypasses(t, r)) != 0 {
		t.Fatalf("drained fix task started: %+v", x)
	}
}

package hm

import (
	"os"
	"strings"
	"testing"
	"time"
)

const longText = "You have worked 180 minutes without a passing gate. Stop any wait loop, finish or report what blocks you."

// longRun is a run in working since `ago` before now, and the number of events of one kind in the runner's log.
func longRun(t *testing.T, now time.Time, ago time.Duration) (*Runner, *SQLite, *Run, *[]string) {
	t.Helper()
	r, s := testRunner(t, "")
	var sent []string
	hc := r.Tools.HC
	r.Tools.HC = func(args ...string) (int, string, string) {
		if args[0] == "send" {
			sent = append(sent, strings.Join(args, " "))
		}
		return hc(args...)
	}
	run := &Run{Task: "T-0001", Goal: "G-001", Project: "www", Agent: "zz-test-agent", State: Working, Round: 1,
		RoundStart: now.Add(-ago).Format(time.RFC3339)}
	putRuns(t, s, run)
	if err := s.SetCfg("run_max_working_min", "180"); err != nil {
		t.Fatal(err)
	}
	return r, s, run, &sent
}

func events(t *testing.T, r *Runner, kind string) int {
	t.Helper()
	b, err := os.ReadFile(r.Log.Path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Count(string(b), `"`+kind+`"`)
}

func TestRunMaxWorkingResumes(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	r, _, run, sent := longRun(t, now, 89*time.Minute)
	for _, c := range []struct {
		after          time.Duration // since now
		events, resume int
	}{
		{0, 0, 0},                 // 89 of 180 minutes
		{time.Minute, 1, 0},       // 50%
		{2 * time.Minute, 1, 0},   // said once
		{91 * time.Minute, 2, 1},  // 100%: the resume
		{100 * time.Minute, 2, 1}, // one resume only
		{120 * time.Minute, 2, 1}, // 29 minutes after it
	} {
		r.workingLimit(run, now.Add(c.after))
		if n := events(t, r, "run.long_working"); n != c.events || len(*sent) != c.resume || run.State != Working {
			t.Fatalf("after %s: %d events, sends %v, state %s", c.after, n, *sent, run.State)
		}
	}
	if (*sent)[0] != "send zz-test-agent "+longText {
		t.Fatalf("sent: %q", (*sent)[0])
	}
	if run.Round != 1 || run.LongPct != 100 || run.LongResumed == "" {
		t.Fatalf("run: %+v", run)
	}

	for _, off := range []string{"0", "off"} {
		r, s, run, sent := longRun(t, now, 1000*time.Minute)
		_ = s.SetCfg("run_max_working_min", off)
		if r.workingLimit(run, now) || len(*sent) != 0 || events(t, r, "run.long_working") != 0 {
			t.Fatalf("%s: sends %v", off, *sent)
		}
	}
}

func TestRunMaxWorkingFails(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	r, s, run, _ := longRun(t, now, 180*time.Minute)
	if !r.workingLimit(run, now) || run.State != Working {
		t.Fatalf("at the limit: %s", run.State)
	}
	if r.workingLimit(run, now.Add(29*time.Minute)) || run.State != Working {
		t.Fatalf("inside the grace: %s", run.State)
	}
	if !r.workingLimit(run, now.Add(30*time.Minute)) || run.State != Failed {
		t.Fatalf("after the grace: %s", run.State)
	}
	if !strings.Contains(run.FailReason, "timed out: 210 minutes in working") {
		t.Fatalf("reason: %q", run.FailReason)
	}
	if st, _ := s.Task("T-0001"); st.ID != "" && st.Status != "blocked" {
		t.Fatalf("task status %s", st.Status)
	}
}

func TestDeadDependencyMakesPlannerItem(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	_ = s.SetCfg("projects", "www")
	addReady(t, s, 6) // T-0001..T-0006
	dead := func() string {
		lv, err := r.PlannerLevels()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, l := range lv {
			if strings.HasPrefix(l, "dead_dep:") {
				out = append(out, l)
			}
		}
		return strings.Join(out, " ")
	}
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.UpdateTask("T-0003", map[string]any{"depends_on": `["T-0001","T-0002"]`}))
	must(s.UpdateTask("T-0006", map[string]any{"depends_on": `["T-0004","T-0005"]`}))
	if got := dead(); got != "" {
		t.Fatalf("live dependencies: %s", got)
	}
	must(s.UpdateTask("T-0001", map[string]any{"status": "cancelled"}))
	must(s.PutRun(&Run{Task: "T-0004", Goal: "G-001", Project: "www", State: Failed}))
	must(s.UpdateTask("T-0004", map[string]any{"status": "blocked"}))
	must(s.UpdateTask("T-0005", map[string]any{"status": "done"}))
	// one item per waiting task, the same on the next pass
	want := "dead_dep:T-0003=T-0001(cancelled) dead_dep:T-0006=T-0004(failed)"
	for range 2 {
		if got := dead(); got != want {
			t.Fatalf("items: %q, want %q", got, want)
		}
	}
	// a failed task set back to todo is being retried, and a run held for the owner's merge can still merge
	must(s.UpdateTask("T-0004", map[string]any{"status": "todo"}))
	if got := dead(); got != "dead_dep:T-0003=T-0001(cancelled)" {
		t.Fatalf("retried dependency: %s", got)
	}
	must(s.UpdateTask("T-0004", map[string]any{"status": "blocked"}))
	must(s.PutRun(&Run{Task: "T-0004", Goal: "G-001", Project: "www", State: Held}))
	if got := dead(); got != "dead_dep:T-0003=T-0001(cancelled)" {
		t.Fatalf("held dependency: %s", got)
	}
	// re-pointed, or no longer waiting: no item
	must(s.UpdateTask("T-0003", map[string]any{"depends_on": `["T-0002"]`}))
	must(s.UpdateTask("T-0006", map[string]any{"status": "cancelled"}))
	if got := dead(); got != "" {
		t.Fatalf("after the fix: %s", got)
	}
}

func TestDeadDependencyListedAsBlocked(t *testing.T) {
	r, s, _ := queueFixture(t) // T-0003 waits on T-0001 and the unknown T-0099
	line := func() string {
		t.Helper()
		for _, l := range listQueue(t, r, true) {
			if strings.HasPrefix(l, "T-0003 ") {
				return l
			}
		}
		t.Fatal("T-0003 is not listed as blocked")
		return ""
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.UpdateTask("T-0001", map[string]any{"status": "cancelled"}))
	if got, want := line(), "T-0003 G-001 zz-test task: deps: T-0001 cancelled, T-0099 (missing)"; got != want {
		t.Fatalf("cancelled: %q, want %q", got, want)
	}
	// T-0004 has a failed run
	must(s.UpdateTask("T-0004", map[string]any{"status": "blocked"}))
	must(s.UpdateTask("T-0003", map[string]any{"depends_on": `["T-0004"]`}))
	if got, want := line(), "T-0003 G-001 zz-test task: deps: T-0004 failed"; got != want {
		t.Fatalf("failed: %q, want %q", got, want)
	}
}

func TestTaskPromptNoForeignWaitLoop(t *testing.T) {
	for _, p := range []string{"assets/task.md", "../../../roles/hivemill/task.md"} {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"Never wait in a loop on processes you did not start (`pgrep`, `ps`)",
			"Wait on your own background job, or run the command in the foreground with a timeout."} {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s: no %q", p, want)
			}
		}
	}
}

// The deadline is the limit plus the grace, fixed: failed sends, a relaunched session and a late first check never move it.
func TestRunMaxWorkingDeadlineIsFixed(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	r, _, run, sent := longRun(t, now, 180*time.Minute)
	up := r.Tools.HC
	down := func(...string) (int, string, string) { return 1, "", "not up" }
	r.Tools.HC = down
	if r.workingLimit(run, now) || r.workingLimit(run, now.Add(10*time.Minute)) || run.State != Working {
		t.Fatalf("failed sends inside the grace: %s", run.State)
	}
	r.Tools.HC = up
	run.IdleSince, run.IdleNudges = now.Format(time.RFC3339), 1
	if !r.workingLimit(run, now.Add(20*time.Minute)) || run.State != Working || len(*sent) != 1 || run.IdleSince != "" ||
		run.IdleNudges != 0 {
		t.Fatalf("send works again: %s %v %q %d", run.State, *sent, run.IdleSince, run.IdleNudges)
	}
	run.LongResumed = "" // as after a relaunch: the message goes again, the deadline stays
	if !r.workingLimit(run, now.Add(25*time.Minute)) || run.State != Working || len(*sent) != 2 {
		t.Fatalf("relaunched: %s %v", run.State, *sent)
	}
	if !r.workingLimit(run, now.Add(30*time.Minute)) || run.State != Failed || len(*sent) != 2 {
		t.Fatalf("at the deadline: %s %v", run.State, *sent)
	}

	// a first check long after the deadline (the runner was down) fails at once, with no resume first
	r, _, run, sent = longRun(t, now, 400*time.Minute)
	if !r.workingLimit(run, now) || run.State != Failed || len(*sent) != 0 || !strings.Contains(run.FailReason, "400 minutes") {
		t.Fatalf("late check: %s %v %q", run.State, *sent, run.FailReason)
	}
}

func TestDeadDependencyIsLastInAWake(t *testing.T) {
	d := DecideWake(WakeInput{Now: time.Now(), Idle: true, Levels: []string{"queue_low:www=0/3", "dead_dep:T-2=T-1(cancelled)",
		"goal_done:G-001"}})
	if n := len(d.Reasons); n != 3 || !strings.HasPrefix(d.Reasons[n-1], "dead_dep:") {
		t.Fatalf("reasons: %v", d.Reasons)
	}
}

func TestRunMaxWorkingShowsInFlow(t *testing.T) {
	r, _ := testRunner(t, "")
	now := time.Now().UTC()
	at := func(ago time.Duration) string { return now.Add(-ago).Format(time.RFC3339) }
	long := func(task string, pct int) Event {
		return ev(at(10*time.Minute), "run.long_working", task, "G-1", "www", "", "",
			map[string]any{"pct": pct, "minutes": 90, "limit": 180})
	}
	writeEvents(t, r.Log.Path,
		ev(at(2*time.Hour), "task.dispatched", "T-1", "G-1", "www", "", "", nil), long("T-1", 50),
		ev(at(5*time.Minute), "gate.blocked", "T-1", "G-1", "www", "", "", nil), // still working
		ev(at(2*time.Hour), "task.dispatched", "T-2", "G-1", "www", "", "", nil), long("T-2", 50),
		ev(at(5*time.Minute), "gate.passed", "T-2", "G-1", "www", "", "", nil), // left working
	)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	flow := flowBanners(t, h)
	if len(flow.Long) != 1 || flow.Long[0].Task != "T-1" || flow.Long[0].LongPct != 50 || flow.Long[0].LimitSec != 10800 ||
		flow.Long[0].WorkingSec < 6000 {
		t.Fatalf("long: %+v", flow.Long)
	}
	if _, page := obsGet(t, h, "/flow"); !strings.Contains(page, "Long in working") || !strings.Contains(page, ">50%</td>") {
		t.Fatalf("page:\n%s", page)
	}
}

// Time a worker is disconnected after the resume does not count against its grace.
func TestRunMaxWorkingOutageRestartsTheGrace(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	r, _, run, _ := longRun(t, now, 180*time.Minute)
	run.Machine = "w1"
	state := "connected"
	up := r.Tools.HC
	r.Tools.HC = func(args ...string) (int, string, string) {
		if args[0] == "ls" {
			return 0, `{"machines": [{"name": "w1", "state": "` + state + `"}], "terminals": []}`, ""
		}
		return up(args...)
	}
	r.workingLimit(run, now)
	state = "disconnected"
	r.workingLimit(run, now.Add(2*time.Hour))
	state = "connected"
	if r.workingLimit(run, now.Add(2*time.Hour+29*time.Minute)) || run.State != Working {
		t.Fatalf("just reconnected: %s", run.State)
	}
	if !r.workingLimit(run, now.Add(2*time.Hour+30*time.Minute)) || run.State != Failed {
		t.Fatalf("a full grace after the outage: %s", run.State)
	}
}

// TestWorkingTimeStopFires drives a run with an injected clock: one past its working deadline is stopped with the
// working-time reason (through workingLimit, and through workingExpired alone, as the runner's pass calls it), one
// under it is not.
func TestWorkingTimeStopFires(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	// 181 minutes in working: past the limit, inside the grace, so not failed yet
	r, _, run, sent := longRun(t, now, 181*time.Minute)
	if r.workingExpired(run, now) || run.State != Working {
		t.Fatalf("inside the grace: workingExpired must not stop it, state %s", run.State)
	}
	if !r.workingLimit(run, now) || run.State != Working || len(*sent) != 1 || run.LongResumed == "" {
		t.Fatalf("inside the grace: state %s, sends %v", run.State, *sent)
	}
	// 211 minutes: past the limit plus the grace
	r, _, run, _ = longRun(t, now, 211*time.Minute)
	if !r.workingLimit(run, now) || run.State != Failed || !strings.HasPrefix(run.FailReason, "timed out: 211 minutes in working") {
		t.Fatalf("past the limit: state %s, reason %q", run.State, run.FailReason)
	}
	// far past it, stopped by workingExpired alone, with no earlier pass having seen the limit
	r, _, run, _ = longRun(t, now, 13*time.Hour)
	if !r.workingExpired(run, now) || run.State != Failed || !strings.HasPrefix(run.FailReason, "timed out: 780 minutes in working") {
		t.Fatalf("far past the limit: state %s, reason %q", run.State, run.FailReason)
	}
	// well under the limit: neither stops nor resumes it
	r, _, run, sent = longRun(t, now, 60*time.Minute)
	if r.workingLimit(run, now) || r.workingExpired(run, now) || run.State != Working || len(*sent) != 0 {
		t.Fatalf("under the limit: state %s, sends %v", run.State, *sent)
	}
}

func TestIdleNudgeNamesGateBlock(t *testing.T) {
	nudge := func(block string) string {
		r, _, run, sent := longRun(t, time.Now(), time.Minute)
		noOpenPR(r)
		run.LastBlock = block
		run.IdleSince = time.Now().Add(-time.Hour).Format(time.RFC3339)
		r.idleWatch(run, []Terminal{{Name: run.Agent, Status: "idle"}})
		if run.IdleNudges != 1 || len(*sent) != 1 {
			t.Fatalf("nudges %d sent %q state %s (%s)", run.IdleNudges, *sent, run.State, run.FailReason)
		}
		return (*sent)[0]
	}
	if got := nudge(""); !strings.Contains(got, "Continue your role steps") || strings.Contains(got, "first missing item") {
		t.Errorf("no block: %q", got)
	}
	got := nudge("\nfindings.json is missing\nsecond problem")
	if !strings.Contains(got, "first missing item first: findings.json is missing") || strings.Contains(got, "second problem") {
		t.Errorf("block: %q", got)
	}
	long := strings.Repeat("x", 500)
	if got := nudge(long); strings.Contains(got, strings.Repeat("x", 301)) || !strings.Contains(got, strings.Repeat("x", 300)) {
		t.Errorf("cap: %q", got)
	}
}

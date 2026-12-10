package hm

import (
	"os"
	"strings"
	"testing"
	"time"
)

var bcSHA = strings.Repeat("e", 40)

func bcAll(string) bool { return true }

// bcRed makes main of www red by its main CI at bcSHA, with no job queued.
func bcRed(t *testing.T, r *Runner, s *SQLite, want bool) {
	t.Helper()
	if err := r.saveMainCI(&mainCI{Project: "www", Slug: "zz-test/www", Base: "main", Repo: "/nonexistent", Tested: bcSHA, Want: want}); err != nil {
		t.Fatal(err)
	}
	st := map[string]any{"run": "main-ci:" + bcSHA[:12], "sha": bcSHA, "since": "2026-12-10T01:00:00Z", "by": mainCIBy,
		"main_failures": map[string]any{"www": bcSHA}}
	if err := s.SetRedMain("zz-test/www", st); err != nil {
		t.Fatal(err)
	}
}

func bcTasks(t *testing.T, s *SQLite) []Task {
	t.Helper()
	ts, err := s.Tasks("", "")
	if err != nil {
		t.Fatal(err)
	}
	var out []Task
	for _, x := range ts {
		if strings.HasPrefix(x.Title, "Build cop: ") {
			out = append(out, x)
		}
	}
	return out
}

func bcInfraRun(task string) *Run {
	c := &LocalCI{Head: bcSHA, RC: 75, Tail: "ssh: connect to host: no route", Blocked: gateInfraFailure + " (exit 75 on m1, then on local)"}
	return &Run{Task: task, Goal: "G-001", Project: "www", Repo: "zz-test/www", State: Held, Head: bcSHA, LocalCI: c,
		MergeHold: c.gateHoldReason(), HeldAt: nowISO()}
}

func TestBuildCopFilesOneTaskForRedMain(t *testing.T) {
	r, s, _ := plannerRunner(t, "owner")
	bcRed(t, r, s, false)
	r.buildCop(bcAll)
	ts := bcTasks(t, s)
	if len(ts) != 1 {
		t.Fatalf("tasks %v", ts)
	}
	x := ts[0]
	if !x.Priority.Valid || x.Priority.Int64 != 0 || x.Status != "todo" || x.Role != "coder" {
		t.Fatalf("task %+v", x)
	}
	for _, want := range []string{"CI, the gate, main and the toolchain only", "Never change product code", "normal gate and", bcSHA, "main of zz-test/www is red"} {
		if !strings.Contains(x.Spec, want) {
			t.Errorf("spec lacks %q:\n%s", want, x.Spec)
		}
	}
	if p := DispatchProblems(x.Acceptance); len(p) > 0 {
		t.Fatalf("acceptance does not pass the spec gate: %v", p)
	}
	if p := LintProblems(x.Acceptance); len(p) > 0 {
		t.Fatalf("lint: %v", p)
	}
	if st, _ := s.RedMain("zz-test/www"); st["task"] != x.ID {
		t.Fatalf("the red-main fix task is %v, want %s", st["task"], x.ID)
	}
	if g, err := s.Goal(x.Goal); err != nil || g.Priority != 0 || g.Title != buildCopGoal {
		t.Fatalf("goal %+v %v", g, err)
	}
	ready, err := r.ReadyIn([]string{"www"})
	if err != nil || len(ready) == 0 || ready[0].ID != x.ID {
		t.Fatalf("the build cop task is not the first ready task: %v %v", ready, err)
	}
	r.buildCop(bcAll) // while it is open: no second task
	r.buildCop(bcAll)
	if n := len(bcTasks(t, s)); n != 1 {
		t.Fatalf("%d tasks while the first is open", n)
	}
}

func TestBuildCopFilesNothingWhenTheRetryClearedIt(t *testing.T) {
	r, s, _ := plannerRunner(t, "owner")
	r.buildCop(bcAll)    // main is green
	bcRed(t, r, s, true) // red, but the automatic retest is still wanted
	r.buildCop(bcAll)
	if n := len(bcTasks(t, s)); n != 0 {
		t.Fatalf("%d tasks while the main job is still wanted", n)
	}
	bcRed(t, r, s, false)
	if err := s.SetRedMain("zz-test/www", nil); err != nil { // the automatic recheck came back green
		t.Fatal(err)
	}
	r.buildCop(bcAll)
	// a gate whose first exit 75 was retried is not held yet
	run := bcInfraRun("T-0901")
	run.State, run.LocalCI = Gated, nil
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	r.buildCop(bcAll)
	if n := len(bcTasks(t, s)); n != 0 {
		t.Fatalf("%d tasks", n)
	}
}

func TestBuildCopGateInfrastructureIsOneIncidentAcrossRuns(t *testing.T) {
	r, s, _ := plannerRunner(t, "owner")
	for _, id := range []string{"T-0901", "T-0902", "T-0903"} {
		if err := s.PutRun(bcInfraRun(id)); err != nil {
			t.Fatal(err)
		}
	}
	r.buildCop(bcAll)
	r.buildCop(bcAll)
	ts := bcTasks(t, s)
	if len(ts) != 1 || !strings.Contains(ts[0].Spec, "exit 75") || !strings.Contains(ts[0].Spec, "no route") {
		t.Fatalf("tasks %+v", ts)
	}
}

func TestBuildCopHeldTooLongForAMechanicalReason(t *testing.T) {
	r, s, _ := plannerRunner(t, "owner")
	held := func(task string, ago time.Duration, why string) *Run {
		return &Run{Task: task, Goal: "G-001", Project: "www", Repo: "zz-test/www", State: Held, Head: bcSHA, MergeHold: why,
			HeldAt: time.Now().Add(-ago).UTC().Format(time.RFC3339)}
	}
	why := "required checks missing: build"
	if err := s.PutRun(held("T-0901", time.Hour, why)); err != nil { // not yet past the 2 h threshold
		t.Fatal(err)
	}
	r.buildCop(bcAll)
	if n := len(bcTasks(t, s)); n != 0 {
		t.Fatalf("%d tasks for a hold of 1 h", n)
	}
	if err := s.PutRun(held("T-0901", 3*time.Hour, why)); err != nil {
		t.Fatal(err)
	}
	// the hold's own notice is not a person's answer to wait for; a question of another kind is
	if _, _, err := s.AddAsk(Ask{Ref: "held:T-0901:1", Task: "T-0901", Question: "held", AskedBy: "hivemill"}); err != nil {
		t.Fatal(err)
	}
	id, _, err := s.AddAsk(Ask{Ref: "q:T-0901", Task: "T-0901", Question: "which check?", AskedBy: "boss"})
	if err != nil {
		t.Fatal(err)
	}
	r.buildCop(bcAll)
	if n := len(bcTasks(t, s)); n != 0 {
		t.Fatalf("%d tasks with a question open", n)
	}
	if err := s.CloseAsk(id, "withdrawn", "", "boss"); err != nil {
		t.Fatal(err)
	}
	if err := s.PutRun(held("T-0902", 5*time.Hour, why)); err != nil { // the same cause: one incident
		t.Fatal(err)
	}
	if err := s.PutRun(held("T-0903", 5*time.Hour, "tier T3 needs the owner")); err != nil { // not mechanical
		t.Fatal(err)
	}
	r.buildCop(bcAll)
	if n := len(bcTasks(t, s)); n != 1 {
		t.Fatalf("%d tasks", n)
	}
	if err := s.SetCfg("buildcop_held_hours", "0"); err != nil {
		t.Fatal(err)
	}
}

func TestBuildCopEscalatesOnceAfterTwoFailures(t *testing.T) {
	r, s, _ := plannerRunner(t, "owner")
	if err := s.PutRun(bcInfraRun("T-0901")); err != nil {
		t.Fatal(err)
	}
	r.buildCop(bcAll)
	ts := bcTasks(t, s)
	if len(ts) != 1 {
		t.Fatalf("tasks %v", ts)
	}
	id := ts[0].ID
	fail := func(reason string) {
		t.Helper()
		if err := s.PutRun(&Run{Task: id, Goal: ts[0].Goal, Project: "www", Repo: "zz-test/www", State: Failed, FailReason: reason, Dispatched: nowISO()}); err != nil {
			t.Fatal(err)
		}
		if err := s.TaskStatus(id, "in_progress", ""); err != nil {
			t.Fatal(err)
		}
	}
	alerts := func() int {
		b, _ := os.ReadFile(r.Env.AlertLog())
		return strings.Count(string(b), buildCopAlert+": ")
	}
	// the second failure (the task was retried once already): the owner hears, with the diagnosis
	if err := r.saveRetry(id, retryMark{N: 1}); err != nil {
		t.Fatal(err)
	}
	fail("the gate could not be repaired: ssh keys expired")
	r.buildCop(bcAll)
	r.buildCop(bcAll)
	r.buildCop(bcAll)
	if got := alerts(); got != 1 {
		t.Fatalf("%d alerts", got)
	}
	b, _ := os.ReadFile(r.Env.AlertLog())
	if !strings.Contains(string(b), "ssh keys expired") || !strings.Contains(string(b), id) {
		t.Fatalf("the alert lacks the diagnosis: %s", b)
	}
	if n := len(bcTasks(t, s)); n != 1 {
		t.Fatalf("%d tasks: a third must not be filed", n)
	}
	var open int
	if err := s.db.QueryRow(`SELECT count(*) FROM owner_alert_feed WHERE kind=? AND closed IS NULL`, buildCopAlert).Scan(&open); err != nil || open != 1 {
		t.Fatalf("feed rows %d %v", open, err)
	}
}

func TestBuildCopFirstFailureIsRetriedInPlace(t *testing.T) {
	r, s, _ := plannerRunner(t, "owner")
	if err := s.PutRun(bcInfraRun("T-0901")); err != nil {
		t.Fatal(err)
	}
	r.buildCop(bcAll)
	id := bcTasks(t, s)[0].ID
	if err := s.PutRun(&Run{Task: id, Goal: "G-001", Project: "www", Repo: "zz-test/www", State: Failed, FailReason: "judge REJECT", Dispatched: nowISO()}); err != nil {
		t.Fatal(err)
	}
	r.buildCop(bcAll)
	if n := len(bcTasks(t, s)); n != 1 {
		t.Fatalf("%d tasks: a failed attempt is retried in place, not re-filed", n)
	}
	b, _ := os.ReadFile(r.Env.AlertLog())
	if m := r.retryMark(id); m.N != 1 || !strings.Contains(m.Note, "judge REJECT") || len(b) != 0 {
		t.Fatalf("retry mark %+v, alert log %q: the first failure is retried with its diagnosis and nobody is alerted", m, b)
	}
}

func TestBuildCopOffFilesNothing(t *testing.T) {
	r, s, _ := plannerRunner(t, "owner")
	if err := s.SetCfg("buildcop", "off"); err != nil {
		t.Fatal(err)
	}
	bcRed(t, r, s, false)
	if err := s.PutRun(bcInfraRun("T-0901")); err != nil {
		t.Fatal(err)
	}
	r.buildCop(bcAll)
	r.buildCopGuard(&Run{Task: "T-0901", Project: "www", Repo: "zz-test/www", Machine: "m1"}, "worker-guard shim: the Go guard binary is missing or stale; blocking.")
	if n := len(bcTasks(t, s)); n != 0 {
		t.Fatalf("%d tasks with the feature off", n)
	}
	if st, _ := s.RedMain("zz-test/www"); st["task"] != nil {
		t.Fatalf("a fix task was named: %v", st)
	}
	if got := s.Cfg("buildcop"); got != "off" || Defaults["buildcop"] != "on" || Defaults["buildcop_held_hours"] != "2" {
		t.Fatalf("config %q, defaults %v", got, Defaults)
	}
}

func TestBuildCopStaleGuardBinaryIsOneIncidentPerMachine(t *testing.T) {
	r, s, _ := plannerRunner(t, "owner")
	shim := "PreToolUse:Bash hook error: [sh worker-guard]: worker-guard shim: the Go guard binary is missing or stale; blocking. Ask the owner to run ci/build_guard.sh"
	if !guardShimRefusal(shim) || guardShimRefusal("worker-guard: blocked: public text") || isGuardBlock(shim) {
		t.Fatal("the shim refusal is recognised by guardShimRefusal alone")
	}
	run := &Run{Task: "T-0901", Project: "www", Repo: "zz-test/www", Machine: "m1"}
	r.buildCopGuard(run, shim)
	r.buildCopGuard(run, shim)
	if ts := bcTasks(t, s); len(ts) != 1 || !strings.Contains(ts[0].Title, "m1") || !strings.Contains(ts[0].Spec, "build_guard.sh") {
		t.Fatalf("tasks %+v", ts)
	}
	run2 := *run
	run2.Machine = "m2"
	r.buildCopGuard(&run2, shim)
	if n := len(bcTasks(t, s)); n != 2 {
		t.Fatalf("%d tasks: another machine is another incident", n)
	}
}

func TestBuildCopForgetsAnIncidentThatIsOver(t *testing.T) {
	r, s, _ := plannerRunner(t, "owner")
	if err := s.PutRun(bcInfraRun("T-0901")); err != nil {
		t.Fatal(err)
	}
	r.buildCop(bcAll)
	id := bcTasks(t, s)[0].ID
	if err := s.TaskStatus(id, "done", ""); err != nil {
		t.Fatal(err)
	}
	r.buildCop(bcAll) // done, incident still reported: no new task
	if n := len(bcTasks(t, s)); n != 1 {
		t.Fatalf("%d tasks", n)
	}
	run := bcInfraRun("T-0901")
	run.State = Merged
	if err := s.PutRun(run); err != nil { // the cause is gone
		t.Fatal(err)
	}
	r.buildCop(bcAll)
	if got := r.buildCopRead(); len(got) != 0 {
		t.Fatalf("entries %v", got)
	}
}

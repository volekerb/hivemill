package hm

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// reservedFailed is a task whose run failed past the drop grace, with its PR still open.
func reservedFailed(t *testing.T) (*Runner, *SQLite, *fakePRs, *Run) {
	t.Helper()
	r, s := testRunner(t, "")
	pr := openPRof(1, "factory/t-0001")
	f := newFakePRs(r, pr)
	run := endedRun("T-0001", Failed, pr.URL, time.Hour)
	putRuns(t, s, run)
	setStatus(t, s, "T-0001", "blocked")
	return r, s, f, run
}

func TestFailedRunCleanupSkipsReservedTaskPR(t *testing.T) {
	r, s, f, run := reservedFailed(t)
	if err := r.Reserve("T-0001", "finished by hand"); err != nil {
		t.Fatal(err)
	}
	r.sweepPRs()
	if _, _, err := r.closePR(run, "superseded", ""); err != nil {
		t.Fatal(err)
	}
	setStatus(t, s, "T-0001", "cancelled")
	task, err := s.Task("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	if closed, err := r.CloseTaskPR(task); err != nil || closed != "" {
		t.Fatalf("CloseTaskPR: %q %v", closed, err)
	}
	if len(f.did("close")) != 0 {
		t.Fatalf("closed a reserved task's PR: %v", f.calls)
	}
}

func TestCleanKeepsReservedWorktree(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	f.exec(t, `UPDATE tasks SET status='blocked'`)
	putRuns(t, f.s, endedRun("T-0001", Failed, "", 30*24*time.Hour))
	if err := f.r.Reserve("T-0001", "finished by hand"); err != nil {
		t.Fatal(err)
	}
	f.wantKept(t, "reserved for an outside owner: finished by hand")
}

func TestReservedTaskNotDispatched(t *testing.T) {
	r, s, _ := queueFixture(t)
	if err := r.Reserve("T-0001", ""); !errors.Is(err, ErrRefused) {
		t.Fatalf("reserve without a reason: %v", err)
	}
	if err := r.Reserve("T-0001", "finished\nby  hand"); err != nil {
		t.Fatal(err)
	}
	if got := r.Reservation("T-0001"); got != "finished by hand" {
		t.Fatalf("reservation = %q", got)
	}
	refused := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "reserved for an outside owner") {
			t.Fatalf("%s: %v", what, err)
		}
	}
	ready, blocked, err := r.Queue([]string{"www"})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range ready {
		if x.ID == "T-0001" {
			t.Fatal("a reserved task is startable")
		}
	}
	found := false
	for _, x := range blocked {
		found = found || x.Task.ID == "T-0001" && strings.Contains(x.Reason, "reserved")
	}
	if !found {
		t.Fatalf("no reason for the reserved task: %+v", blocked)
	}
	refused("start", r.Start("T-0001"))
	putRuns(t, s, endedRun("T-0001", Failed, "", time.Hour))
	setStatus(t, s, "T-0001", "blocked")
	_, err = r.Retry("T-0001", "")
	refused("retry", err)
	_, err = r.Requeue("T-0001", "")
	refused("requeue", err)
	done, err := s.DoneTasks()
	if err != nil || done["T-0001"] {
		t.Fatalf("dependents must keep waiting: %v %v", done, err)
	}
}

func TestUnreserveRestoresCleanup(t *testing.T) {
	r, s, f, _ := reservedFailed(t)
	if err := r.Unreserve("T-0001"); !errors.Is(err, ErrRefused) {
		t.Fatalf("unreserve of a free task: %v", err)
	}
	if err := r.Reserve("T-0001", "finished by hand"); err != nil {
		t.Fatal(err)
	}
	r.sweepPRs()
	if err := r.Unreserve("T-0001"); err != nil {
		t.Fatal(err)
	}
	r.sweepPRs()
	if len(f.did("close")) != 1 {
		t.Fatalf("PR not closed after unreserve: %v", f.calls)
	}
	setStatus(t, s, "T-0001", "todo")
	if why := r.reservedWork("T-0001"); why != "" {
		t.Fatalf("still held back from dispatch: %s", why)
	}

	c := newCleanFix(t)
	c.exec(t, `UPDATE tasks SET status='blocked'`)
	putRuns(t, c.s, endedRun("T-0001", Failed, "", 30*24*time.Hour))
	if err := c.r.Reserve("T-0001", "finished by hand"); err != nil {
		t.Fatal(err)
	}
	c.clean(t, false)
	if err := c.r.Unreserve("T-0001"); err != nil {
		t.Fatal(err)
	}
	c.clean(t, false)
	if exists(c.wt) {
		t.Fatal("worktree kept after unreserve")
	}
}

// A reservation covers the origin and the re-files of the reserved task, and no run of them may be at work.
func TestReservationCoversRefiles(t *testing.T) {
	r, s, _ := queueFixture(t)
	refile, err := s.AddTask("G-001", "zz-test task again", "spec", "1. works - cmd:true => exit 0", "todo", "[]", 1, "T-0001")
	if err != nil {
		t.Fatal(err)
	}
	goal, err := r.Store.Task("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	putRuns(t, s, &Run{Task: refile, State: Working, Repo: goal.GHRepo, Branch: "factory/t-0001"})
	if err := r.Reserve("T-0001", "by hand"); err == nil || !strings.Contains(err.Error(), "active run") {
		t.Fatalf("reserve while the re-file runs: %v", err)
	}
	putRuns(t, s, &Run{Task: refile, State: Failed, Repo: goal.GHRepo, Branch: "factory/t-0001"})
	for _, reserved := range []string{"T-0001", refile} {
		if err := r.Reserve(reserved, "by hand"); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"T-0001", refile} {
			if r.reservedWork(id) == "" {
				t.Errorf("%s reserved: %s is not covered", reserved, id)
			}
		}
		if err := r.Unreserve(reserved); err != nil {
			t.Fatal(err)
		}
	}
	if why := r.reservedWork(refile); why != "" {
		t.Errorf("after unreserve: %s", why)
	}
}

func TestReservedHeldRunIgnoresAnswers(t *testing.T) {
	r, _, run, sent, list := answerFixture(t, "change the title")
	if err := r.Reserve(run.Task, "by hand"); err != nil {
		t.Fatal(err)
	}
	r.answerHeld(run, list, true)
	if run.State != Held || len(*sent) != 0 {
		t.Fatal(run.State, *sent)
	}
	if err := r.Unreserve(run.Task); err != nil {
		t.Fatal(err)
	}
	r.answerHeld(run, list, true)
	if run.State != Working || len(*sent) != 1 {
		t.Fatal(run.State, *sent)
	}
}

func TestReservedHeldRunIsNotMergedOnApproval(t *testing.T) {
	r, _, run := held(t, landHead, "Approved, ship it")
	if err := r.Reserve(run.Task, "by hand"); err != nil {
		t.Fatal(err)
	}
	r.checkHeld(run)
	if run.State != Held {
		t.Fatal(run.State)
	}
	if err := r.Unreserve(run.Task); err != nil {
		t.Fatal(err)
	}
	r.checkHeld(run)
	if run.State != Merging {
		t.Fatal(run.State)
	}
}

// A reserved task is its own bucket in the idle alert, apart from the tasks that have a run.
func TestIdleAlertCountsReservedSeparately(t *testing.T) {
	r, s, _ := queueFixture(t)
	now := time.Now()
	_ = s.PutRun(&Run{Task: "T-0004", Goal: "G-001", Project: "www", State: Failed, Dispatched: now.Add(-time.Hour).Format(time.RFC3339)})
	for _, id := range []string{"T-0001", "T-0005"} {
		_ = s.UpdateTask(id, map[string]any{"depends_on": `["T-0099"]`})
	}
	if err := r.Reserve("T-0002", "root finishes it"); err != nil {
		t.Fatal(err)
	}
	c := r.OwnerChecks(now)
	if len(c) != 1 || c[0].Kind != "hivemill-idle" {
		t.Fatalf("checks: %+v", c)
	}
	if !strings.Contains(c[0].Text, "5 todo: 3 blocked by deps, 0 by lint, 0 by preflight, 1 have a run, 1 reserved for an outside owner") {
		t.Fatalf("idle alert: %s", c[0].Text)
	}
	lv, _ := r.PlannerLevels()
	if !contains(lv, "none_startable:todo=5,blocked_by_deps=3,blocked_by_lint=0,have_a_run=1,reserved=1") {
		t.Fatalf("levels: %v", lv)
	}
}

// The hand-back alert: one per moved head, after the quiet time, and the task stays reserved.
func TestReservedHandbackAlertOncePerHead(t *testing.T) {
	r, s, _ := queueFixture(t)
	head := "aaaa1111aaaa1111"
	r.Tools.GH = func(string, ...string) (int, string, string) {
		return 0, `{"number":7,"state":"OPEN","headRefOid":"` + head + `","url":"u"}`, ""
	}
	if err := s.PutRun(&Run{Task: "T-0001", Goal: "G-001", Project: "www", State: Held, Head: head, PRURL: "https://example.test/pr/7"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Reserve("T-0001", "root finishes it"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	raise := func(at time.Time) []string {
		t.Helper()
		sent, err := r.RaiseHandbackAlerts(at)
		if err != nil {
			t.Fatal(err)
		}
		return sent
	}
	if got := raise(now); len(got) != 0 {
		t.Fatalf("head unchanged: %v", got)
	}
	head = "bbbb2222bbbb2222"
	if got := raise(now.Add(time.Hour)); len(got) != 0 {
		t.Fatalf("head just moved: %v", got)
	}
	if got := raise(now.Add(2 * time.Hour)); len(got) != 0 {
		t.Fatalf("quiet for 1h only: %v", got)
	}
	if got := raise(now.Add(3*time.Hour + time.Minute)); len(got) != 1 || got[0] != "T-0001" {
		t.Fatalf("quiet for 2h: %v", got)
	}
	if got := raise(now.Add(9 * time.Hour)); len(got) != 0 {
		t.Fatalf("same head alerted twice: %v", got)
	}
	log, _ := os.ReadFile(r.Env.AlertLog())
	if n := strings.Count(string(log), "hand it back with hivemill task update T-0001 --unreserve"); n != 1 || !strings.Contains(string(log), "bbbb2222bbbb") {
		t.Fatalf("alert log: %s", log)
	}
	if r.Reservation("T-0001") == "" {
		t.Fatal("the task was unreserved")
	}
	head = "cccc3333cccc3333"
	raise(now.Add(10 * time.Hour))
	if got := raise(now.Add(13 * time.Hour)); len(got) != 1 {
		t.Fatalf("a new head alerts again: %v", got)
	}
}

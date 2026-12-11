package hm

import (
	"os"
	"strings"
	"testing"
	"time"
)

// blockerFixture has T-0001 held in a run and two todo tasks waiting on it: nothing is startable.
func blockerFixture(t *testing.T) (*Runner, *SQLite) {
	t.Helper()
	r, s, _ := plannerRunner(t, "")
	if err := s.SetCfg("projects", "www"); err != nil {
		t.Fatal(err)
	}
	blockerAdd(t, s, "blocked", "[]")
	blockerAdd(t, s, "todo", `["T-0001"]`)
	blockerAdd(t, s, "todo", `["T-0001"]`)
	if err := s.PutRun(&Run{Task: "T-0001", Goal: "G-001", Project: "www", State: Failed, Ended: time.Now().Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	return r, s
}

func blockerAdd(t *testing.T, s *SQLite, status, deps string) {
	t.Helper()
	if _, err := s.AddTask("G-001", "zz-test task", "spec", "1. works - cmd:true => exit 0", status, deps, 1); err != nil {
		t.Fatal(err)
	}
}

func blockerCheck(t *testing.T, r *Runner, now time.Time) {
	t.Helper()
	if err := r.blockerAlert(now); err != nil {
		t.Fatal(err)
	}
}

// blockerSent counts the alerts that went out; open counts the open feed rows.
func blockerSent(t *testing.T, r *Runner) int {
	t.Helper()
	b, err := os.ReadFile(r.Env.AlertLog())
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Count(string(b), " hivemill-blocked: ")
}

func blockerOpen(t *testing.T, s *SQLite) (n int) {
	t.Helper()
	if err := s.db.QueryRow(`SELECT count(*) FROM owner_alert_feed WHERE kind='hivemill-blocked' AND closed IS NULL`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestBlockerAlertAfterDelay(t *testing.T) {
	r, s := blockerFixture(t)
	if got := cfgInt(s, "blocker_alert_s"); got != 1800 {
		t.Fatalf("blocker_alert_s defaults to %d", got)
	}
	// a pass starts the clock
	if err := r.Pass(false); err != nil {
		t.Fatal(err)
	}
	start, err := time.Parse(time.RFC3339, s.Meta("blocked_since"))
	if err != nil {
		t.Fatalf("a pass did not start the clock: %v", err)
	}
	blockerCheck(t, r, start.Add(29*time.Minute))
	if blockerSent(t, r) != 0 || blockerOpen(t, s) != 0 {
		t.Fatal("alerted before blocker_alert_s")
	}
	blockerCheck(t, r, start.Add(30*time.Minute))
	blockerCheck(t, r, start.Add(31*time.Minute))
	if n, open := blockerSent(t, r), blockerOpen(t, s); n != 1 || open != 1 {
		t.Fatalf("after the delay: %d alerts, %d open rows", n, open)
	}
	// still starved: once per alert_every_s, and one row
	blockerCheck(t, r, start.Add(91*time.Minute))
	if n, open := blockerSent(t, r), blockerOpen(t, s); n != 2 || open != 1 {
		t.Fatalf("after alert_every_s: %d alerts, %d open rows", n, open)
	}
}

func TestBlockerAlertText(t *testing.T) {
	r, s := blockerFixture(t)
	now := time.Now().Truncate(time.Second)
	ago := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	// T-0004 sits in local CI past the limit, one task waits on it; T-0006..T-0010 each block one task
	blockerAdd(t, s, "blocked", "[]")
	blockerAdd(t, s, "todo", `["T-0004","T-0004"]`)
	for range 5 {
		blockerAdd(t, s, "blocked", "[]")
	}
	blockerAdd(t, s, "todo", `["T-0006","T-0007","T-0008","T-0009","T-0010"]`)
	url := "https://github.com/o/r/pull/7"
	put := func(run *Run) {
		t.Helper()
		if err := s.PutRun(run); err != nil {
			t.Fatal(err)
		}
	}
	put(&Run{Task: "T-0001", Goal: "G-001", Project: "www", State: Judging, PRURL: url,
		Flow: &FlowState{State: FlowJudge, Since: ago(12 * time.Minute)}})
	put(&Run{Task: "T-0004", Goal: "G-001", Project: "www", State: Gated, MergeHold: "local CI running since " + ago(50*time.Minute),
		CI: &CIWait{Since: now.Add(-65 * time.Minute).Unix()}})

	_, blocked, err := r.Queue([]string{"www"})
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(r.blockerText(now, now.Add(-45*time.Minute), blocked), "\n")
	want := []string{
		"no task can start for 45m: 4 todo (4 blocked by deps, 0 by lint, 0 by preflight, 0 have a run)",
		"T-0001: 2 todo waiting; judging for 12m " + url,
		"T-0004: 1 todo waiting; local CI running for 50m",
		"hivemill run stop T-0004",
		"after resolving the cause: hivemill task retry T-0004",
		"T-0006: 1 todo waiting; blocked, no run",
		"T-0007: 1 todo waiting; blocked, no run",
		"T-0008: 1 todo waiting; blocked, no run",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("text:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	put(&Run{Task: "T-0004", Goal: "G-001", Project: "www", State: Gated,
		MergeHold: "local CI running since " + ago(50*time.Minute) + " (" + ciRequeued + ")"})
	if text := r.blockerText(now, now, blocked); !strings.Contains(text, "local CI running for 50m") {
		t.Fatalf("retry suffix hid age: %s", text)
	}
	put(&Run{Task: "T-0004", State: Cancelled, HeldStop: true, Ended: ago(time.Hour)})
	if text := r.blockerText(now, now, blocked); !strings.Contains(text, "held for the owner for 1h00m") || strings.Contains(text, "run stop") {
		t.Fatalf("stopped hold: %s", text)
	}

	// inside both limits: no stop line
	put(&Run{Task: "T-0004", Goal: "G-001", Project: "www", State: Merging, MergeHold: "local CI queued since " + ago(5*time.Minute),
		CI: &CIWait{Since: now.Add(-5 * time.Minute).Unix()}})
	if text := r.blockerText(now, now, blocked); !strings.Contains(text, "local CI queued for 5m") || strings.Contains(text, "run stop") {
		t.Fatalf("text: %s", text)
	}
	// gate_timeout_s counts the running time only, not the queue before it
	if _, err := s.db.Exec(`UPDATE projects SET gate_timeout_s=600 WHERE id='www'`); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		running time.Duration
		stop    bool
	}{{2 * time.Minute, false}, {11 * time.Minute, true}} {
		put(&Run{Task: "T-0004", Goal: "G-001", Project: "www", State: Gated, MergeHold: "local CI running since " + ago(c.running),
			CI: &CIWait{Since: now.Add(-40 * time.Minute).Unix()}})
		if text := r.blockerText(now, now, blocked); strings.Contains(text, "run stop") != c.stop {
			t.Fatalf("running %s: %s", c.running, text)
		}
	}
	// a finished job whose hold is not yet cleared is not "running"
	put(&Run{Task: "T-0004", Goal: "G-001", Project: "www", State: Gated, Head: "abc", LocalCI: &LocalCI{Head: "abc"},
		MergeHold: "local CI running since " + ago(50*time.Minute)})
	if text := r.blockerText(now, now, blocked); strings.Contains(text, "local CI") || strings.Contains(text, "run stop") {
		t.Fatalf("finished job: %s", text)
	}
	// GitHub CI and a held run name their state; neither gets the stop line
	put(&Run{Task: "T-0004", Goal: "G-001", Project: "www", State: Gated, Flow: &FlowState{State: FlowCIQueued, Since: ago(3 * time.Hour)}})
	put(&Run{Task: "T-0001", Goal: "G-001", Project: "www", State: Held, Flow: &FlowState{State: FlowHeldOwner, Since: ago(125 * time.Minute)}})
	text := r.blockerText(now, now, blocked)
	if !strings.Contains(text, "CI queued for 3h00m") || !strings.Contains(text, "held for the owner for 2h05m") || strings.Contains(text, "run stop") {
		t.Fatalf("text: %s", text)
	}
}

func TestBlockerAlertCloses(t *testing.T) {
	r, s := blockerFixture(t)
	now := time.Now().Truncate(time.Second)
	blockerCheck(t, r, now)
	blockerCheck(t, r, now.Add(31*time.Minute))
	if blockerOpen(t, s) != 1 {
		t.Fatal("no row")
	}
	// drain holds dispatch but nothing became startable: the row stays
	if err := r.SetDrain(true); err != nil {
		t.Fatal(err)
	}
	blockerCheck(t, r, now.Add(32*time.Minute))
	if blockerOpen(t, s) != 1 {
		t.Fatal("drain closed the row")
	}
	if err := r.SetDrain(false); err != nil {
		t.Fatal(err)
	}
	blockerAdd(t, s, "todo", "[]")
	blockerCheck(t, r, now.Add(33*time.Minute))
	if blockerOpen(t, s) != 0 || s.Meta("blocked_since") != "" {
		t.Fatalf("a startable task left the row open (since %q)", s.Meta("blocked_since"))
	}
	// starved again: the delay starts over
	if err := s.TaskStatus("T-0004", "done", ""); err != nil {
		t.Fatal(err)
	}
	blockerCheck(t, r, now.Add(2*time.Hour))
	blockerCheck(t, r, now.Add(2*time.Hour+29*time.Minute))
	if blockerOpen(t, s) != 0 {
		t.Fatal("alerted before the delay ran again")
	}
	blockerCheck(t, r, now.Add(2*time.Hour+30*time.Minute))
	if n, open := blockerSent(t, r), blockerOpen(t, s); n != 2 || open != 1 {
		t.Fatalf("second starvation: %d alerts, %d open rows", n, open)
	}
}

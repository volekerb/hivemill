package hm

import (
	"os"
	"strings"
	"testing"
)

func TestHeldMergePlannerApproval(t *testing.T) {
	for _, c := range []struct {
		by    string
		merge bool
	}{{"planner", true}, {"owner", true}, {"task", false}, {"judge", false}, {"claude-director", false}} {
		r, s, run := held(t, landHead, "not yet")
		if _, err := s.db.Exec(`UPDATE hm_asks SET answer='approved, reason: small and tested', answered_by=?, approved_head='aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'`, c.by); err != nil {
			t.Fatal(err)
		}
		r.checkHeld(run)
		if merged := run.State == Merging; merged != c.merge {
			t.Errorf("answered by %s: run %s, want merge=%v", c.by, run.State, c.merge)
		}
	}
}

func TestHeldMergePlannerNotForOwnerOnlyHolds(t *testing.T) {
	// a tier hold is the planner's to approve (owner 2026-12-02); only a T3 hard limit stays the owner's
	for _, hold := range []string{"T3 hard limits: guard path"} {
		r, s, run := held(t, landHead, "not yet")
		run.MergeHold = hold
		if err := s.Verdict(run.Task, landPR, landHead, "pass", "judge pass", "judge"); err != nil { // owner-only holds follow a pass
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`UPDATE hm_asks SET answer='approved', answered_by='planner', approved_head='aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'`); err != nil {
			t.Fatal(err)
		}
		r.checkHeld(run)
		if run.State == Merging {
			t.Errorf("%q: the planner approved an owner-only hold", hold)
		}
		var st string
		if err := s.db.QueryRow(`SELECT status FROM hm_asks`).Scan(&st); err != nil || st != "open" {
			t.Errorf("%q: the ask is %q (%v), want open again for the owner", hold, st, err)
		}
	}
}

func TestReleaseNeedsOwner(t *testing.T) {
	r, s := testRunner(t, PlannerName)
	r.Env.Actor = "runner" // the ask is not the planner's own
	id, err := r.AskAdd(Ask{Project: "www", Question: "release?"})
	r.Env.Actor = PlannerName
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AskClose(id, true, "release build 7"); err != nil {
		t.Fatal(err)
	}
	a, err := s.Ask(id)
	if err != nil {
		t.Fatal(err)
	}
	if a.AnsweredBy != PlannerName || ReleaseAllowed([]Ask{*a}, "7") {
		t.Fatalf("the planner's answer released: %+v", a)
	}
	a.AnsweredBy = "owner"
	if !ReleaseAllowed([]Ask{*a}, "7") {
		t.Fatal("the owner's answer did not release")
	}
}

func TestPlannerAnswerNotifiesOwner(t *testing.T) {
	r, _ := testRunner(t, PlannerName)
	r.Env.Actor = "runner" // the ask is not the planner's own
	id, err := r.AskAdd(Ask{Project: "www", Question: "ship the title change?"})
	r.Env.Actor = PlannerName
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AskClose(id, true, "yes, ship it"); err != nil {
		t.Fatal(err)
	}
	ev, err := os.ReadFile(r.Log.Path)
	if err != nil || !strings.Contains(string(ev), `"ask.answered"`) || !strings.Contains(string(ev), `"by":"planner"`) {
		t.Fatalf("ask.answered by planner event: %q, %v", ev, err)
	}
	log, err := os.ReadFile(r.Env.AlertLog())
	if err != nil || !strings.Contains(string(log), "the planner answered question #") || !strings.Contains(string(log), "yes, ship it") {
		t.Fatalf("owner notification line: %q, %v", log, err)
	}
}

func TestPlannerSettingsBossAuthority(t *testing.T) {
	b, err := os.ReadFile("../../../roles/hivemill/planner.json.in")
	if err != nil {
		t.Skip("no repo checkout around this package")
	}
	s := string(b)
	for _, want := range []string{`"Bash(hivemill ask answer:*)"`, `"Bash(hivemill config:*)"`, `"Bash(hivemill planner wake:*)"`, `"Bash(hivemill drain:*)"`,
		`"Bash(git push:*)"`, `"Bash(git merge:*)"`, `"Bash(sqlite3:*)"`, `"Bash(gh pr merge:*)"`, `"Edit"`, `"Write"`} {
		if !strings.Contains(s, want) {
			t.Errorf("planner settings miss %s", want)
		}
	}
	for _, cmd := range []string{"hivemill ask answer 3 approved", "hivemill config planner_queue_min 4", "hivemill drain", "hivemill planner wake"} {
		if why := PlannerBash(cmd); why != "" {
			t.Errorf("%s: %s", cmd, why)
		}
	}
	for _, cmd := range []string{"hivemill merge T-0001", "hivemill planner owner-prompt", "sqlite3 x.db .tables"} {
		if PlannerBash(cmd) == "" {
			t.Errorf("%s allowed", cmd)
		}
	}
}

func TestPlannerCannotAnswerItsOwnAsk(t *testing.T) {
	r, s := testRunner(t, PlannerName)
	id, err := r.AskAdd(Ask{Project: "www", Question: "may I add the vendor SDK?"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AskClose(id, true, "approved"); err == nil {
		t.Fatal("the planner answered its own question")
	}
	if a, _ := s.Ask(id); a == nil || a.Status != "open" {
		t.Fatalf("ask %+v", a)
	}
}

func TestPlannerConfigReserved(t *testing.T) {
	for _, cmd := range []string{"hivemill config alert_cmd x", "hivemill config frozen_repos ''", "hivemill config max_five_hour_pct 100", "hivemill config gate_max_blocks 99",
		"hivemill config ask_alert_h 9999", "hivemill config otel_endpoint x", "hivemill config planner_model claude-fable-5-2", "hivemill config retry_max 50", "hivemill config planner_busy_max_s 0", "hivemill config alert_cmd", "hivemill config"} {
		if PlannerBash(cmd) == "" {
			t.Errorf("%s allowed", cmd)
		}
	}
	for _, cmd := range []string{"hivemill config max_concurrent", "hivemill config planner_queue_min 5", "hivemill config projects www,api", "hivemill config max_concurrent 3"} {
		if why := PlannerBash(cmd); why != "" {
			t.Errorf("%s: %s", cmd, why)
		}
	}
}

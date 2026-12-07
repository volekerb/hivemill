package hm

import (
	"strings"
	"testing"
	"time"
)

const standingFiles = "go/internal/shlex/*.go, go/internal/guard/zz_test.go."

// newStanding is a T3 run with t3_auto_merge off, so only the owner (or their standing approval) lets it merge. Its task
// spec names files on its FILES: line.
func newStanding(t *testing.T, change map[string]string, files string) *t3Fixture {
	t.Helper()
	f := newT3(t, change)
	if err := f.s.SetCfg("t3_auto_merge", "off"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec(`UPDATE tasks SET spec=? WHERE id='T-0001'`, "Change zz.\nFILES: "+files+"\n"); err != nil {
		t.Fatal(err)
	}
	return f
}

// answer files a question for goal and records answer to it as actor (words: the owner's quote a boss passes).
func (f *t3Fixture) answer(t *testing.T, goal, actor, words, answer string) int64 {
	t.Helper()
	id, _, err := f.s.AddAsk(Ask{Project: "www", Goal: goal, Question: "Approve the " + goal + " chain once?", AskedBy: "runner"})
	if err != nil {
		t.Fatal(err)
	}
	f.r.Env.Actor, f.r.OwnerWords = actor, words
	defer func() { f.r.Env.Actor, f.r.OwnerWords = "", "" }()
	if err := f.r.AskClose(id, true, answer); err != nil {
		t.Fatal(err)
	}
	return id
}

// standingHeld: Merge holds the run for the owner and no standing approval was used.
func (f *t3Fixture) standingHeld(t *testing.T, hold string) {
	t.Helper()
	f.r.Merge(f.run)
	if f.run.State != Held || len(f.merges) != 0 || !strings.HasPrefix(f.run.MergeHold, hold) {
		t.Fatalf("state %s (%s), merges %v", f.run.State, f.run.MergeHold, f.merges)
	}
	if ev := f.events(t, "run.approved"); len(ev) != 0 {
		t.Fatalf("a standing approval was used: %+v", ev)
	}
}

const tierHold = "tier T3 is above T2; the owner merges"

func TestStandingApprovalMerges(t *testing.T) {
	t.Run("at the tier hold", func(t *testing.T) {
		f := newStanding(t, t3Clean, standingFiles)
		id := f.answer(t, "G-001", "", "", "standing approval G-001 T-0001, T-0002.")
		f.r.Merge(f.run)
		if f.run.State != Merged || len(f.merges) != 1 {
			t.Fatalf("state %s (%s), merges %v", f.run.State, f.run.MergeHold, f.merges)
		}
		ev := f.events(t, "run.approved")
		if len(ev) != 1 {
			t.Fatalf("run.approved events %+v", ev)
		}
		d := ev[0].Data
		if d["standing"] != float64(id) || d["goal"] != "G-001" || d["head"] != f.run.Head || d["by"] != "owner" ||
			d["owner_words"] != "standing approval G-001 T-0001, T-0002." {
			t.Errorf("run.approved data %v", d)
		}
		if f.alerts != 1 { // the use is posted to the owner
			t.Errorf("alert_cmd ran %d times", f.alerts)
		}
	})
	t.Run("spec changed before the approval", func(t *testing.T) {
		f := newStanding(t, t3Clean, "go/internal/guard/*.go")
		f.s.Now = func() time.Time { return time.Now().Add(-time.Hour) }
		if err := f.s.UpdateTask("T-0001", map[string]any{"spec": "Change zz.\nFILES: " + standingFiles + "\n"}); err != nil {
			t.Fatal(err)
		}
		f.s.Now = time.Now
		f.answer(t, "G-001", "", "", "standing approval G-001 T-0001")
		f.r.Merge(f.run)
		if f.run.State != Merged {
			t.Fatalf("state %s (%s)", f.run.State, f.run.MergeHold)
		}
	})
	t.Run("held before the approval", func(t *testing.T) {
		f := newStanding(t, t3Clean, standingFiles)
		f.r.Merge(f.run)
		if f.run.State != Held || f.run.MergeHold != tierHold {
			t.Fatalf("state %s (%s)", f.run.State, f.run.MergeHold)
		}
		f.run.JudgeHead = f.run.Head
		putRuns(t, f.s, f.run)
		f.answer(t, "G-001", "", "", "standing approval G-001 T-0001")
		f.r.checkHeld(f.run)
		if f.run.State != Merging || f.run.TierApproved != f.run.Head {
			t.Fatalf("state %s (%s), tier approved %q", f.run.State, f.run.MergeHold, f.run.TierApproved)
		}
		f.r.Merge(f.run)
		if f.run.State != Merged || len(f.merges) != 1 || len(f.events(t, "run.approved")) != 1 {
			t.Fatalf("state %s (%s), merges %v", f.run.State, f.run.MergeHold, f.merges)
		}
	})
	t.Run("the boss records the owner's words", func(t *testing.T) {
		f := newStanding(t, t3Clean, standingFiles)
		f.answer(t, "G-001", BossName, "approve the G-001 chain T-0001 and T-0002", "standing approval G-001 T-0001")
		f.r.Merge(f.run)
		ev := f.events(t, "run.approved")
		if f.run.State != Merged || len(ev) != 1 || ev[0].Data["owner_words"] != "approve the G-001 chain T-0001 and T-0002" || ev[0].Data["by"] != "owner (via boss)" {
			t.Fatalf("state %s (%s), events %+v", f.run.State, f.run.MergeHold, ev)
		}
	})
}

func TestStandingApprovalStillAsks(t *testing.T) {
	t.Run("task not on the list", func(t *testing.T) {
		f := newStanding(t, t3Clean, standingFiles)
		f.answer(t, "G-001", "", "", "standing approval G-001 T-0002,T-0003")
		f.standingHeld(t, tierHold)
	})
	t.Run("another goal", func(t *testing.T) {
		f := newStanding(t, t3Clean, standingFiles)
		f.answer(t, "G-002", "", "", "standing approval G-002 T-0001")
		f.standingHeld(t, tierHold)
	})
	t.Run("file outside FILES", func(t *testing.T) {
		f := newStanding(t, t3Clean, "go/internal/guard/*.go")
		f.answer(t, "G-001", "", "", "standing approval G-001 T-0001")
		f.standingHeld(t, tierHold)
	})
	t.Run("no FILES line", func(t *testing.T) {
		f := newStanding(t, t3Clean, standingFiles)
		if _, err := f.s.db.Exec(`UPDATE tasks SET spec='Change zz.' WHERE id='T-0001'`); err != nil {
			t.Fatal(err)
		}
		f.answer(t, "G-001", "", "", "standing approval G-001 T-0001")
		f.standingHeld(t, tierHold)
	})
	t.Run("spec changed after the approval", func(t *testing.T) {
		f := newStanding(t, t3Clean, "go/internal/guard/*.go")
		f.answer(t, "G-001", "", "", "standing approval G-001 T-0001")
		f.s.Now = func() time.Time { return time.Now().Add(time.Hour) }
		if err := f.s.UpdateTask("T-0001", map[string]any{"spec": "Change zz.\nFILES: " + standingFiles + "\n"}); err != nil {
			t.Fatal(err)
		}
		f.standingHeld(t, tierHold) // the planner widened FILES: after the owner approved
	})
	t.Run("judge HOLD", func(t *testing.T) {
		f := newStanding(t, t3Clean, standingFiles)
		f.answer(t, "G-001", "", "", "standing approval G-001 T-0001")
		f.run.State, f.run.JudgeHead, f.run.MergeHold = Held, f.run.Head, "judge HOLD: zz"
		f.run.Dispatched = time.Now().Add(-time.Hour).Format(time.RFC3339)
		putRuns(t, f.s, f.run)
		if err := f.s.Verdict("T-0001", f.run.PRURL, f.run.Head, "fail", "HOLD", "zz-judge"); err != nil {
			t.Fatal(err)
		}
		f.r.checkHeld(f.run)
		if f.run.State != Held || len(f.events(t, "run.approved")) != 0 {
			t.Fatalf("state %s (%s)", f.run.State, f.run.MergeHold)
		}
		f.run.State = Merging
		f.r.Merge(f.run)
		if f.run.State == Merged || len(f.merges) != 0 || len(f.events(t, "run.approved")) != 0 {
			t.Fatalf("state %s (%s), merges %v", f.run.State, f.run.MergeHold, f.merges)
		}
	})
	t.Run("T3 hard limit", func(t *testing.T) {
		f := newStanding(t, map[string]string{"go/internal/guard/zz_test.go": ""}, standingFiles)
		f.answer(t, "G-001", "", "", "standing approval G-001 T-0001")
		f.r.Merge(f.run)
		if f.run.State != Held || len(f.merges) != 0 || !strings.HasPrefix(f.run.MergeHold, "T3 hard limits") {
			t.Fatalf("state %s (%s), merges %v", f.run.State, f.run.MergeHold, f.merges)
		}
	})
	t.Run("release never covered", func(t *testing.T) {
		f := newStanding(t, t3Clean, standingFiles)
		if _, err := f.s.db.Exec(`INSERT INTO hm_release(task) VALUES('T-0001')`); err != nil {
			t.Fatal(err)
		}
		f.answer(t, "G-001", "", "", "standing approval G-001 T-0001")
		f.standingHeld(t, tierHold)
		asks, _ := f.s.Asks("answered")
		if ReleaseAllowed(asks, "1") {
			t.Error("a standing approval allowed a release")
		}
	})
}

func TestStandingApprovalOwnerOnly(t *testing.T) {
	const form = "standing approval G-001 T-0001"
	t.Run("planner", func(t *testing.T) {
		f := newStanding(t, t3Clean, standingFiles)
		f.answer(t, "G-001", PlannerName, "", form)
		f.standingHeld(t, tierHold)
	})
	t.Run("boss without the owner's words", func(t *testing.T) {
		f := newStanding(t, t3Clean, standingFiles)
		f.answer(t, "G-001", BossName, "", form)
		f.standingHeld(t, tierHold)
	})
	t.Run("planner cannot widen", func(t *testing.T) {
		f := newStanding(t, t3Clean, standingFiles)
		f.answer(t, "G-001", "", "", "standing approval G-001 T-0002")
		f.answer(t, "G-001", PlannerName, "", "standing approval G-001 T-0001,T-0002")
		f.standingHeld(t, tierHold)
	})
	for name, a := range map[string]Ask{
		"owner words that do not approve": {AnsweredBy: "owner", Answer: OwnerViaBoss("what is G-001 about?", form)},
		"owner words without the goal":    {AnsweredBy: "owner", Answer: OwnerViaBoss("approve the chain T-0001", form)},
		"boss adds a task":                {AnsweredBy: "owner", Answer: OwnerViaBoss("approve the G-001 chain T-0001", form+",T-0009")},
		"owner words without the tasks":   {AnsweredBy: "owner", Answer: OwnerViaBoss("approve the G-001 chain", form)},
		"owner words that refuse":         {AnsweredBy: "owner", Answer: OwnerViaBoss("don't approve G-001 T-0001 yet", form)},
		"owner words that defer":          {AnsweredBy: "owner", Answer: OwnerViaBoss("approve G-001 T-0001 but wait for T-0002", form)},
		"more text after the list":        {AnsweredBy: "owner", Answer: form + ",T-0002 - no wait, not T-0002"},
		"open question":                   {AnsweredBy: "owner", Answer: form, Status: "open"},
		"question of another goal":        {AnsweredBy: "owner", Answer: form, Goal: "G-002"},
		"no task list":                    {AnsweredBy: "owner", Answer: "standing approval G-001"},
	} {
		t.Run(name, func(t *testing.T) {
			a.Status = or(a.Status, "answered")
			a.Goal = or(a.Goal, "G-001")
			if sa, ok := ParseStandingApproval(a); ok {
				t.Errorf("%+v is a standing approval: %+v", a, sa)
			}
		})
	}
	sa, ok := ParseStandingApproval(Ask{ID: 7, Goal: "G-001", Status: "answered", AnsweredBy: "owner", Answer: "Standing approval g-001 t-1,T-2,t-1.", Answered: "zz"})
	if !ok || sa.Goal != "G-001" || strings.Join(sa.Tasks, ",") != "T-1,T-2" || sa.By != "owner" || sa.Ask != 7 {
		t.Errorf("owner answer: %+v %v", sa, ok)
	}
}

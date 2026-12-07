package hm

import (
	"strings"
	"testing"
)

// newStandingT3 is a T3 run held by its tier (t3_auto_merge off) whose task spec is spec, with a standing approval of
// the owner that lists tasks.
func newStandingT3(t *testing.T, change map[string]string, spec string, tasks ...string) *t3Fixture {
	t.Helper()
	f := newT3(t, change)
	if err := f.s.SetCfg("t3_auto_merge", "off"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec(`UPDATE tasks SET spec=? WHERE id='T-0001'`, spec); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec(`INSERT INTO tasks(id,goal_id,title,spec,acceptance,status) VALUES('T-0002','G-001','b','spec','1. x - cmd:true => 0','todo')`); err != nil {
		t.Fatal(err)
	}
	if len(tasks) > 0 {
		if _, err := f.r.RecordStandingApproval("G-001", tasks, "approve G-001 "+strings.Join(tasks, " ")); err != nil {
			t.Fatal(err)
		}
	}
	f.alerts = 0 // the record's own alert
	return f
}

const standingSpec = "Change the zz file.\nFILES: go/internal/shlex/*.go, go/internal/hm/assets/boss.md.\n"

func TestStandingApprovalMerges(t *testing.T) {
	f := newStandingT3(t, t3Clean, standingSpec, "T-0001", "T-0002")
	f.r.Merge(f.run)
	if f.run.State != Merged || len(f.merges) != 1 {
		t.Fatalf("state %s (%s), merges %v", f.run.State, f.run.MergeHold, f.merges)
	}
	if f.run.Unattended {
		t.Error("a merge under the owner's standing approval is not a T3 merge without the owner")
	}
	ev := f.events(t, "run.approved")
	if len(ev) != 1 {
		t.Fatalf("run.approved events %+v", ev)
	}
	if w, _ := ev[0].Data["owner_words"].(string); w != "approve G-001 T-0001 T-0002" || ev[0].Data["standing_approval"] == nil {
		t.Errorf("run.approved data %+v", ev[0].Data)
	}
	if d := f.s.LastEvent("T-0001", "run-approved"); !strings.Contains(d, "standing approval #") || !strings.Contains(d, `"approve G-001 T-0001 T-0002"`) {
		t.Errorf("task event %q", d)
	}
	if len(f.events(t, "merge.guarded")) != 1 {
		t.Error("the hard limits must still be checked")
	}
	if f.alerts != 1 {
		t.Errorf("the owner is told once: alert_cmd ran %d times", f.alerts)
	}
	if asks, _ := f.s.Asks("open"); len(asks) != 0 {
		t.Errorf("asks %+v", asks)
	}
}

func TestStandingApprovalStillAsks(t *testing.T) {
	heldForOwner := func(t *testing.T, f *t3Fixture) {
		t.Helper()
		f.r.Merge(f.run)
		if f.run.State != Held || len(f.merges) != 0 {
			t.Fatalf("state %s (%s), merges %v", f.run.State, f.run.MergeHold, f.merges)
		}
		if ev := f.events(t, "run.approved"); len(ev) != 0 {
			t.Fatalf("run.approved events %+v", ev)
		}
	}
	t.Run("unlisted task", func(t *testing.T) {
		f := newStandingT3(t, t3Clean, standingSpec, "T-0002")
		heldForOwner(t, f)
		if !OwnerMerges(f.run.MergeHold) {
			t.Errorf("hold %q", f.run.MergeHold)
		}
	})
	t.Run("no standing approval", func(t *testing.T) {
		heldForOwner(t, newStandingT3(t, t3Clean, standingSpec))
	})
	t.Run("file outside FILES", func(t *testing.T) {
		change := map[string]string{"go/internal/shlex/zz.go": "package shlex\n\n// zz\n", "go/internal/guard/zz_guard.go": "package guard\n\n// zz\n"}
		heldForOwner(t, newStandingT3(t, change, standingSpec, "T-0001"))
	})
	t.Run("no FILES line", func(t *testing.T) {
		heldForOwner(t, newStandingT3(t, t3Clean, "Change go/internal/shlex/zz.go.\n", "T-0001"))
	})
	t.Run("judge HOLD", func(t *testing.T) {
		f := newStandingT3(t, t3Clean, standingSpec, "T-0001")
		if err := f.s.Verdict("T-0001", f.run.PRURL, f.run.Head, "fail", "HOLD", "zz-judge"); err != nil {
			t.Fatal(err)
		}
		f.r.Merge(f.run)
		if f.run.State == Merged || len(f.merges) != 0 || len(f.events(t, "run.approved")) != 0 {
			t.Fatalf("state %s (%s), merges %v", f.run.State, f.run.MergeHold, f.merges)
		}
		task, _ := f.s.Task("T-0001")
		if f.r.standingCovers(task, "fail", []string{"go/internal/shlex/zz.go"}) != nil || f.r.standingCovers(task, "", []string{"go/internal/shlex/zz.go"}) != nil {
			t.Error("a standing approval needs the judge's MERGE on the head")
		}
	})
	t.Run("release never covered", func(t *testing.T) {
		f := newStandingT3(t, t3Clean, standingSpec+"Then release build 12.\n", "T-0001")
		heldForOwner(t, f)
		files := []string{"go/internal/shlex/zz.go"}
		task, _ := f.s.Task("T-0001")
		if f.r.standingCovers(task, "pass", files) != nil {
			t.Error("a release in the spec is never covered")
		}
		task.Spec, task.Acceptance = standingSpec, "1. ship - cmd: hivemill release build 12 => 0"
		if f.r.standingCovers(task, "pass", files) != nil {
			t.Error("a release in the acceptance is never covered")
		}
		task.Acceptance, task.Kind = "1. x - cmd:true => 0", KindRelease
		if f.r.standingCovers(task, "pass", files) != nil {
			t.Error("a release task is never covered")
		}
		task.Kind = ""
		if f.r.standingCovers(task, "pass", files) == nil {
			t.Error("the same task without a release is covered")
		}
		task.Spec = standingSpec + "Rules: do not loosen any hard limit; never push to main.\n"
		if f.r.standingCovers(task, "pass", files) == nil {
			t.Error("a rule that names no path does not stop the approval")
		}
	})
	t.Run("glob crosses a directory", func(t *testing.T) {
		change := map[string]string{"go/internal/shlex/sub/zz.go": "package sub\n\n// zz\n"}
		heldForOwner(t, newStandingT3(t, change, standingSpec, "T-0001"))
	})
	t.Run("manual criterion", func(t *testing.T) {
		f := newStandingT3(t, t3Clean, standingSpec, "T-0001")
		if _, err := f.s.db.Exec(`UPDATE tasks SET acceptance=? WHERE id='T-0001'`, "1. works - cmd:true => 0\n2. owner checks the page - manual: look at it"); err != nil {
			t.Fatal(err)
		}
		heldForOwner(t, f)
	})
	t.Run("file the spec forbids", func(t *testing.T) {
		heldForOwner(t, newStandingT3(t, t3Clean, standingSpec+"Do not edit go/internal/shlex/zz.go.\n", "T-0001"))
		f := newStandingT3(t, t3Clean, standingSpec, "T-0001")
		task, _ := f.s.Task("T-0001")
		files := []string{"go/internal/shlex/zz.go"}
		for _, spec := range []string{
			standingSpec + "Do not edit internal/shlex/zz.go.\n",                          // module-relative
			"FILES: go/internal/shlex/*.go (not zz.go), go/internal/hm/assets/boss.md.\n", // bare name in FILES
			"FILES: go/internal/shlex/*.go; without go/internal/shlex/zz.go\n",
			standingSpec + "Do not edit go/internal/shlex/ except its tests.\n",
			standingSpec + "Do not delete go/internal/shlex/zz.go.\n",
			standingSpec + "Leave zz.go alone.\n",
		} {
			task.Spec = spec
			if f.r.standingCovers(task, "pass", files) != nil {
				t.Errorf("a spec that forbids a file is the owner's to check: %q", spec)
			}
		}
	})
	t.Run("directory entry", func(t *testing.T) {
		heldForOwner(t, newStandingT3(t, t3Clean, "FILES: go/internal/shlex/\n", "T-0001"))
	})
	t.Run("hard limit", func(t *testing.T) {
		change := map[string]string{"roles/settings/zz.json.in": `{"permissions":{"allow":["Read","Bash(gh pr:*)"],"deny":["Bash(rm:*)"]}}`}
		f := newStandingT3(t, change, "FILES: roles/settings/zz.json.in\n", "T-0001")
		f.held(t, "a) roles/settings/zz.json.in: removes or edits deny entry")
		if ev := f.events(t, "run.approved"); len(ev) != 0 {
			t.Fatalf("run.approved events %+v", ev)
		}
	})
}

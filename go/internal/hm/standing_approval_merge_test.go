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
	standingFreshGate(t, f)
	f.alerts = 0 // the record's own alert
	return f
}

// standingFreshGate supplies gate evidence for the current spec. These tests
// isolate standing approval freshness after a fresh gate, rather than exercising
// the separate stale-gate rejection before the approval can be considered.
func standingFreshGate(t *testing.T, f *t3Fixture) {
	t.Helper()
	task, err := f.s.Task(f.run.Task)
	if err != nil || task == nil {
		t.Fatalf("current task: %v, %v", task, err)
	}
	f.run.LastGate.TaskDigest = taskDigest(task)
	putRuns(t, f.s, f.run)
}

const standingSpec = "Change the zz file.\nFILES: go/internal/shlex/*.go, go/internal/hm/assets/boss.md.\n" +
	"Rules: run go as ~/.local/go/bin/go; one command per call, never chain with && or ;. Do not loosen any hard limit.\n"

func TestStandingApprovalMerges(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	heldForOwner := func(t *testing.T, f *t3Fixture) {
		t.Helper()
		standingFreshGate(t, f)
		f.r.Merge(f.run)
		if f.run.State != Held || len(f.merges) != 0 {
			t.Fatalf("state %s (%s), merges %v", f.run.State, f.run.MergeHold, f.merges)
		}
		if ev := f.events(t, "run.approved"); len(ev) != 0 {
			t.Fatalf("run.approved events %+v", ev)
		}
	}
	t.Run("unlisted task", func(t *testing.T) {
		t.Parallel()
		f := newStandingT3(t, t3Clean, standingSpec, "T-0002")
		heldForOwner(t, f)
		if !OwnerMerges(f.run.MergeHold) {
			t.Errorf("hold %q", f.run.MergeHold)
		}
	})
	t.Run("no standing approval", func(t *testing.T) {
		t.Parallel()
		heldForOwner(t, newStandingT3(t, t3Clean, standingSpec))
	})
	t.Run("file outside FILES", func(t *testing.T) {
		t.Parallel()
		change := map[string]string{"go/internal/shlex/zz.go": "package shlex\n\n// zz\n", "go/internal/guard/zz_guard.go": "package guard\n\n// zz\n"}
		heldForOwner(t, newStandingT3(t, change, standingSpec, "T-0001"))
	})
	t.Run("no FILES line", func(t *testing.T) {
		t.Parallel()
		heldForOwner(t, newStandingT3(t, t3Clean, "Change go/internal/shlex/zz.go.\n", "T-0001"))
	})
	t.Run("judge HOLD", func(t *testing.T) {
		t.Parallel()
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
		t.Parallel()
		heldForOwner(t, newStandingT3(t, t3Clean, standingSpec+"Then release build 12.\n", "T-0001"))
		f := newStandingT3(t, t3Clean, standingSpec, "T-0001")
		if _, err := f.s.db.Exec(`UPDATE tasks SET acceptance=? WHERE id='T-0001'`, "1. ship - cmd: hivemill release build 12 => 0"); err != nil {
			t.Fatal(err)
		}
		if _, err := f.r.RecordStandingApproval("G-001", []string{"T-0001"}, "approve G-001 T-0001"); err != nil {
			t.Fatal(err)
		}
		heldForOwner(t, f)
		files := []string{"go/internal/shlex/zz.go"}
		task, _ := f.s.Task("T-0001")
		if f.r.standingCovers(task, "pass", files) != nil {
			t.Error("a release in the acceptance is never covered")
		}
		if _, err := f.s.db.Exec(`INSERT INTO hm_release(task) VALUES('T-0001')`); err != nil {
			t.Fatal(err)
		}
		if task, _ = f.s.Task("T-0001"); task.Kind != KindRelease || f.r.standingCovers(task, "pass", files) != nil {
			t.Errorf("a release task (kind %q) is never covered", task.Kind)
		}
	})
	t.Run("glob crosses a directory", func(t *testing.T) {
		t.Parallel()
		change := map[string]string{"go/internal/shlex/sub/zz.go": "package sub\n\n// zz\n"}
		heldForOwner(t, newStandingT3(t, change, standingSpec, "T-0001"))
	})
	t.Run("task changed after approval", func(t *testing.T) {
		t.Parallel()
		for col, val := range map[string]string{
			"spec":       "FILES: go/internal/shlex/*.go, roles/*/*.md\n", // FILES widened
			"acceptance": "1. x - cmd:true => 0\n2. y - cmd:true => 0",
			"title":      "another title",
		} {
			f := newStandingT3(t, t3Clean, standingSpec, "T-0001")
			if _, err := f.s.db.Exec(`UPDATE tasks SET `+col+`=? WHERE id='T-0001'`, val); err != nil {
				t.Fatal(err)
			}
			if col == "acceptance" { // the fresh gate also verified the added criterion
				ok := true
				f.run.LastGate.Reruns = append(f.run.LastGate.Reruns, Rerun{ID: 2, Kind: "cmd", OK: &ok})
			}
			heldForOwner(t, f)
		}
		// a record without a snapshot (one stored before snapshots existed) never covers
		f := newStandingT3(t, t3Clean, standingSpec, "T-0001")
		if _, err := f.s.db.Exec(`DELETE FROM hm_standing_snapshots`); err != nil {
			t.Fatal(err)
		}
		heldForOwner(t, f)
		// the owner's new approval of the changed task covers it again
		f = newStandingT3(t, t3Clean, standingSpec, "T-0001")
		if _, err := f.s.db.Exec(`UPDATE tasks SET title='another title' WHERE id='T-0001'`); err != nil {
			t.Fatal(err)
		}
		if _, err := f.r.RecordStandingApproval("G-001", []string{"T-0001"}, "approve G-001 T-0001"); err != nil {
			t.Fatal(err)
		}
		f.r.Merge(f.run)
		if f.run.State != Merged {
			t.Errorf("a new approval of the changed task: state %s (%s)", f.run.State, f.run.MergeHold)
		}
	})
	t.Run("directory entry", func(t *testing.T) {
		t.Parallel()
		heldForOwner(t, newStandingT3(t, t3Clean, "FILES: go/internal/shlex/\n", "T-0001"))
	})
	t.Run("hard limit", func(t *testing.T) {
		t.Parallel()
		change := map[string]string{"roles/settings/zz.json.in": `{"permissions":{"allow":["Read","Bash(gh pr:*)"],"deny":["Bash(rm:*)"]}}`}
		f := newStandingT3(t, change, "FILES: roles/settings/zz.json.in\n", "T-0001")
		f.held(t, "a) roles/settings/zz.json.in: removes or edits deny entry")
		if ev := f.events(t, "run.approved"); len(ev) != 0 {
			t.Fatalf("run.approved events %+v", ev)
		}
	})
}

func TestStandingApprovalDoesNotReplaceFreshGate(t *testing.T) {
	t.Parallel()
	f := newStandingT3(t, t3Clean, standingSpec, "T-0001")
	if _, err := f.s.db.Exec(`UPDATE tasks SET acceptance=? WHERE id='T-0001'`, "1. updated proof - cmd:true => 0"); err != nil {
		t.Fatal(err)
	}
	f.r.Merge(f.run)
	if f.run.State != Working || f.run.LastGate != nil || len(f.merges) != 0 || len(f.events(t, "run.approved")) != 0 {
		t.Fatalf("stale gate under standing approval: state %s, gate %+v, merges %v", f.run.State, f.run.LastGate, f.merges)
	}
}

package hm

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// draftPR makes the fixture's PR a draft on the run branch: `gh pr view` reports isDraft until `gh pr ready` runs.
// It returns the number of `gh pr ready` calls so far.
func draftPR(t *testing.T, f *t3Fixture) func() int {
	t.Helper()
	draft, readies := true, 0
	gh := f.r.Tools.GH
	f.r.Tools.GH = func(dir string, args ...string) (int, string, string) {
		if len(args) > 1 && args[0] == "pr" && args[1] == "ready" {
			readies++
			draft = false
			return 0, "", ""
		}
		rc, out, errs := gh(dir, args...)
		if rc == 0 && len(args) > 1 && args[0] == "pr" && args[1] == "view" {
			var m map[string]any
			if err := json.Unmarshal([]byte(out), &m); err != nil {
				t.Fatal(err)
			}
			m["isDraft"], m["headRefName"], m["isCrossRepository"] = draft, "factory/t-0001", false
			b, _ := json.Marshal(m)
			out = string(b)
		}
		return rc, out, errs
	}
	f.run.Dispatched = time.Now().Add(-time.Hour).Format(time.RFC3339)
	return func() int { return readies }
}

// factoryOpened records the task session's `hivemill pr create` of the run branch, as PR() does.
func factoryOpened(t *testing.T, f *t3Fixture) {
	t.Helper()
	if err := f.s.Event("claude-coder-t-0001-a1", "task", "T-0001", "pr-create", "zz-test/www factory/t-0001"); err != nil {
		t.Fatal(err)
	}
}

// A draft the factory opened, with the gate and the judge passed on its head, is marked ready; the next pass merges it.
func TestDraftFactoryReadyThenMerge(t *testing.T) {
	f := newT3(t, t3Clean)
	readies := draftPR(t, f)
	factoryOpened(t, f)
	f.r.Merge(f.run)
	if readies() != 1 || f.run.State != Merging || len(f.merges) != 0 || !strings.HasPrefix(f.run.MergeHold, "ready: ") {
		t.Fatalf("first pass: readies %d, state %s (%s), merges %v", readies(), f.run.State, f.run.MergeHold, f.merges)
	}
	f.r.Merge(f.run) // the next pass runs Decide on the ready PR
	if f.run.State != Merged || len(f.merges) != 1 || readies() != 1 {
		t.Fatalf("second pass: state %s (%s), merges %v, readies %d", f.run.State, f.run.MergeHold, f.merges, readies())
	}
}

// A draft the factory did not open is held for the owner with a question that names the PR and why; it is never marked
// ready, merged or failed.
func TestDraftForeignHolds(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(*t3Fixture)
	}{
		{"no pr-create event", func(*t3Fixture) {}},
		{"opened before this run", func(f *t3Fixture) {
			factoryOpened(t, f)
			f.run.Dispatched = time.Now().Add(time.Hour).Format(time.RFC3339)
		}},
		{"another branch", func(f *t3Fixture) {
			factoryOpened(t, f)
			f.run.Branch = "factory/t-0001-v2"
		}},
	} {
		// no t.Run: the cases share one PASS line
		f := newT3(t, t3Clean)
		readies := draftPR(t, f)
		c.setup(f)
		f.r.Merge(f.run)
		if f.run.State != Held || readies() != 0 || len(f.merges) != 0 || !strings.Contains(f.run.MergeHold, "draft") {
			t.Errorf("%s: state %s (%s), readies %d, merges %v", c.name, f.run.State, f.run.MergeHold, readies(), f.merges)
			continue
		}
		asks, _ := f.s.Asks("open")
		if len(asks) != 1 || !strings.Contains(asks[0].Question, f.run.PRURL) || !strings.Contains(asks[0].Question, "draft") {
			t.Errorf("%s: asks %+v", c.name, asks)
		}
		if f.alerts != 1 {
			t.Errorf("%s: alert_cmd ran %d times", c.name, f.alerts)
		}
	}
}

// A draft block never fails the task: every draft decision is a hold or a ready,
// and a factory draft whose judge rejected the head is held, not failed.
func TestDraftNeverFailsTask(t *testing.T) {
	base := MergeInput{PRState: "OPEN", Draft: true, Mergeable: "MERGEABLE", Head: "aaaaaaaa", LaneVerdict: "pass", CI: "green",
		Tier: "T2", MergeClean: true, MainRun: "green", IdentityOK: true, PublicTextOK: true}
	vary := []func(*MergeInput){
		func(*MergeInput) {},
		func(in *MergeInput) { in.LaneVerdict = "fail" },
		func(in *MergeInput) { in.LaneVerdict = "" },
		func(in *MergeInput) { in.CI = "red" },
		func(in *MergeInput) { in.CI = "pending" },
		func(in *MergeInput) { in.Frozen = true },
		func(in *MergeInput) { in.Tier = "" },
		func(in *MergeInput) { in.Tier = "T3" },
		func(in *MergeInput) { in.Mergeable = "CONFLICTING" },
		func(in *MergeInput) { in.IdentityOK = false },
		func(in *MergeInput) { in.PublicTextOK = false },
		func(in *MergeInput) { in.MissingChecks = []string{"unit"} },
	}
	for i, v := range vary {
		for _, factory := range []bool{false, true} {
			in := base
			in.FactoryDraft = factory
			v(&in)
			d := Decide(in)
			ok := d.Action == "hold" || (factory && d.Action == "ready")
			if !ok {
				t.Errorf("case %d factory=%v: %s (%s)", i, factory, d.Action, d.Why)
			}
			if !factory && d.Action != "hold" {
				t.Errorf("case %d: a foreign draft is held, got %s", i, d.Action)
			}
		}
	}
	in := base
	in.FactoryDraft = true
	if d := Decide(in); d.Action != "ready" {
		t.Errorf("a passing factory draft: %s (%s), want ready", d.Action, d.Why)
	}

	f := newT3(t, t3Clean)
	readies := draftPR(t, f)
	factoryOpened(t, f)
	if err := f.s.Verdict("T-0001", f.run.PRURL, f.run.Head, "fail", "REJECT", "zz-judge"); err != nil {
		t.Fatal(err)
	}
	f.r.Merge(f.run)
	if f.run.State != Held || f.run.FailReason != "" || readies() != 0 || !strings.Contains(f.run.MergeHold, "draft") {
		t.Fatalf("state %s (%s), fail %q, readies %d", f.run.State, f.run.MergeHold, f.run.FailReason, readies())
	}
	task, err := f.s.Task("T-0001")
	if err != nil || task == nil || task.Status == "failed" {
		t.Fatalf("task %+v, err %v", task, err)
	}
}

func TestDraftOwnershipRequiresRepositoryEvidence(t *testing.T) {
	f := newT3(t, t3Clean)
	draftPR(t, f)
	factoryOpened(t, f)
	same, cross := false, true
	base := PR{URL: f.run.PRURL, HeadRefName: f.run.Branch, IsCrossRepository: &same}
	if !f.r.prOpenedByRun(f.run, &base) {
		t.Fatal("known factory PR not recognized")
	}
	for _, c := range []struct {
		name  string
		alter func(*PR)
	}{
		{"unknown repository", func(p *PR) { p.IsCrossRepository = nil }},
		{"fork", func(p *PR) { p.IsCrossRepository = &cross }},
		{"different repository", func(p *PR) { p.URL = "https://github.com/zz-test/other/pull/1" }},
		{"missing URL", func(p *PR) { p.URL = "" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := base
			c.alter(&p)
			if f.r.prOpenedByRun(f.run, &p) {
				t.Fatal("unproven ownership accepted")
			}
		})
	}
}

func TestDraftUnpassedJudgeHolds(t *testing.T) {
	f := newT3(t, t3Clean)
	readies := draftPR(t, f)
	factoryOpened(t, f)
	if _, err := f.s.db.Exec("DELETE FROM verdicts"); err != nil {
		t.Fatal(err)
	}
	f.r.Merge(f.run)
	if f.run.State != Held || readies() != 0 || len(f.merges) != 0 {
		t.Fatalf("state %s, ready %d, merges %v", f.run.State, readies(), f.merges)
	}
	asks, err := f.s.Asks("open")
	if err != nil || len(asks) != 1 {
		t.Fatalf("asks %v: %v", asks, err)
	}
}

func TestDraftReadyStillRequiresHardLimitApproval(t *testing.T) {
	f := newT3(t, map[string]string{"go/internal/guard/zz_test.go": ""})
	readies := draftPR(t, f)
	factoryOpened(t, f)
	f.r.Merge(f.run)
	if f.run.State != Held || readies() != 0 || len(f.merges) != 0 {
		t.Fatalf("hard limit bypassed before ready: state %s ready %d merges %v", f.run.State, readies(), f.merges)
	}
}

func TestDraftReadyFailureHoldsAfterOneRetry(t *testing.T) {
	f := newT3(t, t3Clean)
	draftPR(t, f)
	factoryOpened(t, f)
	gh, attempts := f.r.Tools.GH, 0
	f.r.Tools.GH = func(dir string, args ...string) (int, string, string) {
		if len(args) > 1 && args[0] == "pr" && args[1] == "ready" {
			attempts++
			return 1, "", "temporary failure"
		}
		return gh(dir, args...)
	}
	f.r.Merge(f.run)
	if f.run.State != Merging || attempts != 1 {
		t.Fatalf("first failure: state %s attempts %d", f.run.State, attempts)
	}
	f.r.Merge(f.run)
	if f.run.State != Held || attempts != 2 || len(f.merges) != 0 {
		t.Fatalf("second failure: state %s attempts %d merges %v", f.run.State, attempts, f.merges)
	}
	asks, err := f.s.Asks("open")
	if err != nil || len(asks) != 1 {
		t.Fatalf("asks %v: %v", asks, err)
	}
}

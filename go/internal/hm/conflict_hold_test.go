package hm

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// conflictSession gives the fixture's run a live task session and records what is typed into it.
func conflictSession(f *t3Fixture) *[]string {
	var sent []string
	f.run.Agent = "claude-task-t-0001"
	f.r.Tools.HC = func(args ...string) (int, string, string) {
		switch args[0] {
		case "ls":
			return 0, fmt.Sprintf(`{"terminals":[{"name":%q,"state":"live"}]}`, f.run.Agent), ""
		case "send":
			sent = append(sent, args[2])
		}
		return 0, "{}", ""
	}
	return &sent
}

var kickoffWants = []string{"git fetch origin && git merge origin/main", "resolve the conflicts", "rerun every acceptance criterion", pushAndStop}

func TestConflictingPRReturnsToWorker(t *testing.T) {
	t.Parallel()
	f := newT3(t, t3Clean)
	f.mergeable = "CONFLICTING"
	sent := conflictSession(f)
	branch, round := f.run.Branch, f.run.Round
	f.r.Merge(f.run)
	if f.run.State != Working || f.run.Round != round+1 || f.run.Branch != branch || len(f.merges) != 0 {
		t.Fatalf("state %s (%s), round %d, branch %s, merges %v", f.run.State, f.run.MergeHold, f.run.Round, f.run.Branch, f.merges)
	}
	if strings.HasPrefix(f.run.MergeHold, limitHoldPrefix) {
		t.Errorf("held for the owner: %s", f.run.MergeHold)
	}
	if asks, _ := f.s.Asks("open"); len(asks) != 0 || f.alerts != 0 {
		t.Errorf("owner asks %+v, alerts %d", asks, f.alerts)
	}
	if len(*sent) != 1 {
		t.Fatalf("prompts %q", *sent)
	}
	for _, want := range kickoffWants {
		if !strings.Contains((*sent)[0], want) {
			t.Errorf("want %q in the kickoff %q", want, (*sent)[0])
		}
	}
	// past conflictRoundsMax conflict rounds the owner decides
	g := newT3(t, t3Clean)
	g.mergeable = "CONFLICTING"
	for i := 0; i < conflictRoundsMax; i++ {
		g.run.History = append(g.run.History, fmt.Sprintf("round %d: %s", i+1, conflictWhy))
	}
	g.held(t, conflictLimit.String())
	// the T3 decision is still recorded, with the conflict as its one limit
	if ev := f.events(t, "merge.guarded"); len(ev) != 1 || !strings.Contains(fmt.Sprint(ev[0].Data["limits"]), conflictLimit.String()) {
		t.Errorf("merge.guarded events %+v", ev)
	}
}

func TestOtherT3LimitsStillHoldForOwner(t *testing.T) {
	t.Parallel()
	conflict := conflictLimit.String()
	deny := map[string]string{"roles/settings/zz.json.in": `{"permissions":{"allow":["Read"],"deny":["Bash(rm:*)"]}}`}
	skip := map[string]string{".github/workflows/tests.yml": "on: push\njobs:\n  unit:\n    if: false\n    runs-on: ubuntu-latest\n    steps:\n      - run: make test\n"}
	for _, c := range []struct {
		name      string
		change    map[string]string
		mergeable string
		ci        string
		want      []string
	}{
		{"red CI and another limit", map[string]string{"go/internal/hm/merguard.go": "package hm\n"}, "", "FAILURE",
			[]string{"e) CI is not all green (red)", "f) go/internal/hm/merguard.go"}},
		{"red CI and a conflict", t3Clean, "CONFLICTING", "FAILURE", []string{"e) CI is not all green (red)", conflict}},
		{"deny removal", deny, "", "SUCCESS", []string{"a) roles/settings/zz.json.in: removes or edits deny entry"}},
		{"deny removal and a conflict", deny, "CONFLICTING", "SUCCESS", []string{"a) roles/settings/zz.json.in: removes or edits deny entry", conflict}},
		{"guard test deletion and a conflict", map[string]string{"go/internal/guard/zz_test.go": ""}, "CONFLICTING", "SUCCESS",
			[]string{"b) go/internal/guard/zz_test.go: deletes a guard test file", conflict}},
		{"workflow skip and a conflict", skip, "CONFLICTING", "SUCCESS", []string{"c) .github/workflows/tests.yml: adds if: false", conflict}},
		{"guard source and a conflict", map[string]string{"go/internal/guard/zz_guard.go": "package guard\n\n// zz\n"}, "CONFLICTING", "SUCCESS",
			[]string{"d) go/internal/guard/zz_guard.go: changes the Go guard", conflict}},
		{"merge guard and a conflict", map[string]string{"go/internal/hm/merguard.go": "package hm\n"}, "CONFLICTING", "SUCCESS",
			[]string{"f) go/internal/hm/merguard.go: changes the merge guard", conflict}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newT3(t, c.change)
			f.mergeable, f.ci = c.mergeable, c.ci
			sent := conflictSession(f)
			f.held(t, c.want...)
			if !strings.HasPrefix(f.run.MergeHold, limitHoldPrefix) || len(*sent) != 0 {
				t.Errorf("hold %q, prompts %q", f.run.MergeHold, *sent)
			}
		})
	}
}

// conflictHeld is a run held on a T3 hard limit (an older binary held one on the conflict alone), with its question
// answered by the owner, a live task session and room to dispatch.
func conflictHeld(t *testing.T, hold, answer string) (*Runner, *Run, *[]string, []Terminal) {
	t.Helper()
	r, s, run := landRunner(t, "OPEN", landHead)
	run.State, run.PRURL, run.Head, run.JudgeHead, run.MergeHold = Held, landPR, landHead, landHead, hold
	putRuns(t, s, run)
	if err := s.Verdict(run.Task, landPR, landHead, "pass", "MERGE", "judge"); err != nil {
		t.Fatal(err)
	}
	r.fileHeldAsk(s, run, hold)
	asks, err := s.Asks("open")
	if err != nil || len(asks) != 1 {
		t.Fatalf("asks %v %v", asks, err)
	}
	r.Env.Actor = "" // the owner answers
	if err := r.AskClose(asks[0].ID, true, answer); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(r.Env.UserHome, ".claude")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	usage := fmt.Sprintf(`{"five_hour_pct":1,"seven_day_pct":1,"updated_at":%d}`, time.Now().Unix())
	if err := os.WriteFile(filepath.Join(dir, "usage-limits.json"), []byte(usage), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCfg("mem_floor_mb", "0"); err != nil {
		t.Fatal(err)
	}
	var sent []string
	r.Tools.HC = func(args ...string) (int, string, string) {
		switch args[0] {
		case "ls":
			return 0, fmt.Sprintf(`{"terminals":[{"name":%q,"state":"live"}]}`, run.Agent), ""
		case "send":
			sent = append(sent, args[2])
		}
		return 0, "{}", ""
	}
	return r, run, &sent, []Terminal{{Name: run.Agent, State: "live"}}
}

func TestConflictingHoldAnswerResumesWorker(t *testing.T) {
	t.Parallel()
	hold := limitHoldPrefix + conflictLimit.String()
	t.Run("an answer", func(t *testing.T) {
		t.Parallel()
		answer := "update the PR with main and re-gate it"
		r, run, sent, list := conflictHeld(t, hold, answer)
		branch := run.Branch
		r.checkHeld(run) // the pass: approvals first, then answers
		r.answerHeld(run, list, true)
		if run.State != Working || run.Round != 2 || run.Branch != branch || run.PRURL != landPR || run.HeldApproval != nil || len(*sent) != 1 {
			t.Fatalf("state %s (%s), round %d, branch %s, prompts %q", run.State, run.MergeHold, run.Round, run.Branch, *sent)
		}
		for _, want := range append([]string{answer}, kickoffWants...) {
			if !strings.Contains((*sent)[0], want) {
				t.Errorf("want %q in the kickoff %q", want, (*sent)[0])
			}
		}
	})
	t.Run("an approval of a PR that still conflicts", func(t *testing.T) {
		// the approval moves the run to merging; the merge pass finds the conflict and holds it again on the conflict
		// alone, with a fresh question that a non-approving answer releases to the task session (above)
		t.Parallel()
		c := newCarryHold(t, "owner", "approved", hold)
		c.r.approveHeld(c.run, c.approved)
		if c.run.State != Merging {
			t.Fatalf("the approval did not release the hold: %s %q", c.run.State, c.run.MergeHold)
		}
		c.mergeable = "CONFLICTING"
		sent := conflictSession(c.t3Fixture)
		c.r.Merge(c.run)
		if c.run.State != Held || !conflictOnlyHold(c.run.MergeHold) || len(c.merges) != 0 || len(*sent) != 0 {
			t.Fatalf("state %s (%s), merges %v, prompts %q", c.run.State, c.run.MergeHold, c.merges, *sent)
		}
		if open, _ := c.s.Asks("open"); len(open) != 1 {
			t.Fatalf("open asks %+v", open)
		}
	})
	t.Run("an approval after the owner resolved the conflict", func(t *testing.T) {
		// `hivemill merge` on a PR the owner already fixed by hand merges, with no round for the task session
		t.Parallel()
		c := newCarryHold(t, "owner", "approved", hold)
		c.r.approveHeld(c.run, c.approved)
		sent := conflictSession(c.t3Fixture)
		c.r.Merge(c.run)
		if len(c.merges) != 1 || len(*sent) != 0 {
			t.Fatalf("state %s (%s), merges %v, prompts %q", c.run.State, c.run.MergeHold, c.merges, *sent)
		}
	})
	t.Run("another limit next to the conflict", func(t *testing.T) {
		t.Parallel()
		// an approval of any other T3 hard-limit hold still goes to the merge decision, not to the task session
		r, run, sent, list := conflictHeld(t, limitHoldPrefix+"e) CI is not all green (red); "+conflictLimit.String(), "approved")
		r.checkHeld(run)
		r.answerHeld(run, list, true)
		if run.State != Merging || len(*sent) != 0 {
			t.Fatalf("state %s (%s), prompts %q", run.State, run.MergeHold, *sent)
		}
	})
}

package hm

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// requiredHold is an approved T3 hold with one required check whose record the gate made on the approved head, and a
// refresh that merged main in: the run now stands on a head with no record of the check.
func requiredHold(t *testing.T, cmd string) *carryFixture {
	t.Helper()
	c := newLimitHold(t)
	if err := c.r.SetProjectChecks(c.run.Project, []string{cmd}); err != nil {
		t.Fatal(err)
	}
	useRealChecks(c)
	ok := true
	c.run.LastGate.Required = []RequiredRun{{Cmd: cmd, Head: c.approved, OK: &ok}}
	c.answer(t, "owner", "approved, merge")
	c.r.checkHeld(c.run)
	if c.run.State != Merging {
		t.Fatalf("state %s, hold %q: approval not accepted", c.run.State, c.run.MergeHold)
	}
	c.mainCommit(t, "zz-main.md", "main moved\n") // a file the PR does not touch
	c.r.Merge(c.run)                              // behind main: refresh
	if c.run.Head == c.approved || c.run.Head != c.originHead(t) || len(c.merges) != 0 {
		t.Fatalf("refresh: head %s, approved %s, merges %d, hold %q", c.run.Head, c.approved, len(c.merges), c.run.MergeHold)
	}
	return c
}

// useRealChecks lets the required checks run for real; the fixture's other shell calls stay the alert stub.
func useRealChecks(c *carryFixture) {
	stub, real := c.r.Tools.Sh, RealTools(c.r.Env).Sh
	c.r.Tools.Sh = func(dir string, d time.Duration, env []string, argv ...string) (int, string) {
		if len(argv) > 3 && argv[0] == "bash" && argv[3] == "required" {
			return real(dir, d, env, argv...)
		}
		return stub(dir, d, env, argv...)
	}
}

func TestRefreshBaseOnlyHeadRunsRequiredChecksAndMerges(t *testing.T) {
	t.Parallel()
	c := requiredHold(t, "test -f zz-main.md")
	c.r.Merge(c.run)
	if c.run.State != Merged || len(c.merges) != 1 || c.merges[0][len(c.merges[0])-1] != c.run.Head {
		t.Fatalf("state %s, hold %q, merges %v: the runner did not run the check on the refreshed head and merge", c.run.State, c.run.MergeHold, c.merges)
	}
	if rec := requiredRecord(c.run.LastGate.Required, "test -f zz-main.md", c.run.Head); rec == nil || rec.OK == nil || !*rec.OK {
		t.Fatalf("no passing record on the refreshed head: %+v", c.run.LastGate.Required)
	}
}

func TestRefreshBaseOnlyHeadFailingCheckHoldsWithCheckNamed(t *testing.T) {
	t.Parallel()
	c := requiredHold(t, "test ! -f zz-main.md")
	c.r.Merge(c.run)
	if c.run.State != Held || len(c.merges) != 0 {
		t.Fatalf("state %s, hold %q, merges %v: a failing check did not hold", c.run.State, c.run.MergeHold, c.merges)
	}
	ask := openAsk(t, c.s)
	for _, want := range []string{"test ! -f zz-main.md", "failed"} {
		if !strings.Contains(ask.Question, want) {
			t.Errorf("question lacks %q: %s", want, ask.Question)
		}
	}
	if strings.Contains(ask.Question, "the factory has no run of it there") {
		t.Errorf("held for a missing record, not the failing check: %s", ask.Question)
	}
}

func TestRefreshOwnDiffChangedNotMergedUnderOldApproval(t *testing.T) {
	t.Parallel()
	c := newLimitHold(t)
	if err := c.r.SetProjectChecks(c.run.Project, []string{"true"}); err != nil {
		t.Fatal(err)
	}
	useRealChecks(c)
	ok := true
	c.run.LastGate.Required = []RequiredRun{{Cmd: "true", Head: c.approved, OK: &ok}}
	c.answer(t, "owner", "approved, merge")
	c.r.checkHeld(c.run)
	// a head whose own diff changed: no merge of the base only
	c.write(t, "zz-own.md", "changed\n")
	sh(t, c.run.Worktree, "add", "-A")
	sh(t, c.run.Worktree, "commit", "-q", "-m", "own change")
	sh(t, c.run.Worktree, "push", "-q", "origin", "HEAD:"+c.run.Branch)
	c.r.Merge(c.run)
	if len(c.merges) != 0 || c.run.HeldApproval != nil {
		t.Fatalf("merged under the old approval: merges %v, approval %+v, hold %q", c.merges, c.run.HeldApproval, c.run.MergeHold)
	}
	if rec := requiredRecord(c.run.LastGate.Required, "true", c.originHead(t)); rec != nil {
		t.Fatalf("the runner ran the checks on a head whose own diff changed: %+v", rec)
	}
}

// refreshedJudged is a run the judge passed (no owner approval) whose gate recorded one passing required check on the
// judged head, refreshed by the runner itself onto a moved main: the PR now stands on a head with no record of it.
func refreshedJudged(t *testing.T, cmd string) *carryFixture {
	t.Helper()
	f := newT3(t, t3Clean)
	// the fake GitHub reports the branch head in the origin, so a refresh moves the PR as it would on GitHub
	bare := filepath.Join(filepath.Dir(f.run.Worktree), "origin.git")
	gh := f.r.Tools.GH
	f.r.Tools.GH = func(dir string, args ...string) (int, string, string) {
		rc, out, errs := gh(dir, args...)
		if rc != 0 || len(args) < 2 || args[0] != "pr" || args[1] != "view" {
			return rc, out, errs
		}
		var pr map[string]any
		if err := json.Unmarshal([]byte(out), &pr); err != nil {
			t.Fatal(err)
		}
		pr["headRefOid"] = sh(t, bare, "rev-parse", f.run.Branch)
		b, _ := json.Marshal(pr)
		return 0, string(b), ""
	}
	if err := f.r.SetProjectChecks(f.run.Project, []string{cmd}); err != nil {
		t.Fatal(err)
	}
	r := &carryFixture{t3Fixture: f, approved: f.run.Head}
	useRealChecks(r)
	ok := true
	f.run.JudgeHead = f.run.Head
	f.run.Dispatched = time.Now().Add(-time.Hour).Format(time.RFC3339)
	f.run.LastGate.Required = []RequiredRun{{Cmd: cmd, Head: f.run.Head, OK: &ok}}
	putRuns(t, f.s, f.run)
	r.mainCommit(t, "zz-main.md", "main moved\n") // a file the PR does not touch
	f.r.Merge(f.run)                              // behind main: the runner refreshes
	if f.run.Head == r.approved || f.run.Head != r.originHead(t) || f.run.Refreshes != 1 || len(f.merges) != 0 {
		t.Fatalf("refresh: head %s, judged %s, refreshes %d, merges %d, hold %q", f.run.Head, r.approved, f.run.Refreshes, len(f.merges), f.run.MergeHold)
	}
	if f.run.TierApproved != "" || f.run.HeldApproval != nil || f.run.OwnerMerge != "" {
		t.Fatalf("not a plain judged run: %+v", f.run)
	}
	return r
}

func TestRequiredChecksRerunAfterRunnerRefresh(t *testing.T) {
	t.Parallel()
	c := refreshedJudged(t, "test -f zz-main.md")
	c.r.Merge(c.run)
	if strings.Contains(c.run.MergeHold, "the factory has no run of it there") {
		t.Fatalf("held for the owner over a missing record on the runner's own head: state %s, hold %q", c.run.State, c.run.MergeHold)
	}
	if c.run.State != Merged || len(c.merges) != 1 || c.merges[0][len(c.merges[0])-1] != c.run.Head {
		t.Fatalf("state %s, hold %q, merges %v: the runner did not re-run the check on its refreshed head and merge", c.run.State, c.run.MergeHold, c.merges)
	}
	if rec := requiredRecord(c.run.LastGate.Required, "test -f zz-main.md", c.run.Head); rec == nil || rec.OK == nil || !*rec.OK {
		t.Fatalf("no passing record on the refreshed head: %+v", c.run.LastGate.Required)
	}
}

func TestRequiredCheckFailingAfterRefreshStillHolds(t *testing.T) {
	t.Parallel()
	c := refreshedJudged(t, "test ! -f zz-main.md")
	c.r.Merge(c.run)
	if c.run.State != Held || len(c.merges) != 0 {
		t.Fatalf("state %s, hold %q, merges %v: a failing re-run did not hold", c.run.State, c.run.MergeHold, c.merges)
	}
	for _, want := range []string{"required checks before merge", "test ! -f zz-main.md", "failed"} {
		if !strings.Contains(c.run.MergeHold, want) {
			t.Errorf("hold lacks %q: %s", want, c.run.MergeHold)
		}
	}
	if strings.Contains(c.run.MergeHold, "the factory has no run of it there") {
		t.Errorf("held for a missing record, not the failing check: %s", c.run.MergeHold)
	}
	if rec := requiredRecord(c.run.LastGate.Required, "test ! -f zz-main.md", c.originHead(t)); rec == nil || rec.OK == nil || *rec.OK {
		t.Fatalf("no failing record of the re-run on the refreshed head: %+v", c.run.LastGate.Required)
	}
}

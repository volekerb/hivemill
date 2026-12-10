package hm

import (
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

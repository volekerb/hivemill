package hm

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// bossMerge makes the runner act on the boss's `hivemill merge T --owner-words`.
func bossMerge(c *carryFixture) (*Run, error) {
	c.r.Env.Actor, c.r.OwnerWords = BossName, "approved, merge it"
	return c.r.OwnerMergeTask(c.run.Task)
}

func TestBossMerge(t *testing.T) {
	merged := func(t *testing.T, c *carryFixture, run *Run, head string) {
		t.Helper()
		if run.State != Merged || len(c.merges) != 1 || run.Unattended {
			t.Fatalf("state %s, hold %q, merges %d, unattended %v", run.State, run.MergeHold, len(c.merges), run.Unattended)
		}
		args := c.merges[0]
		line := strings.Join(args, " ")
		if args[len(args)-1] != head || !strings.Contains(line, "--match-head-commit") || strings.Contains(line, "--admin") {
			t.Fatalf("merge args %v, want pinned to %s", args, head)
		}
		ev := c.events(t, "run.merged")
		if len(ev) != 1 || ev[0].Data["by"] != "owner (via boss)" || ev[0].Data["words"] != "approved, merge it" {
			t.Fatalf("run.merged events %+v", ev)
		}
	}
	refused := func(t *testing.T, c *carryFixture, err error, why string) {
		t.Helper()
		if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), why) {
			t.Fatalf("error %v, want a refusal with %q", err, why)
		}
		stored, serr := c.s.Run(c.run.Task)
		if serr != nil || stored.State != Held || stored.OwnerMerge != "" || len(c.merges) != 0 {
			t.Fatalf("run %+v %v, merges %d", stored, serr, len(c.merges))
		}
	}

	t.Run("T3 limit hold merges", func(t *testing.T) {
		c := newLimitHold(t)
		run, err := bossMerge(c)
		if err != nil {
			t.Fatal(err)
		}
		merged(t, c, run, c.approved)
	})
	t.Run("judge HOLD merges", func(t *testing.T) {
		f := newT3(t, t3Clean)
		f.run.State, f.run.JudgeHead, f.run.MergeHold = Held, f.run.Head, "judge HOLD: check the error text"
		f.run.Dispatched = time.Now().Add(-time.Hour).Format(time.RFC3339)
		putRuns(t, f.s, f.run)
		if err := f.s.Verdict(f.run.Task, f.run.PRURL, f.run.Head, "fail", "HOLD", "judge"); err != nil {
			t.Fatal(err)
		}
		f.r.fileHeldAsk(f.s, f.run, f.run.MergeHold) // still open: the owner answers in the boss pane
		c := &carryFixture{t3Fixture: f, approved: f.run.Head}
		run, err := bossMerge(c)
		if err != nil {
			t.Fatal(err)
		}
		merged(t, c, run, c.approved)
	})
	t.Run("approved behind run is refreshed and merged without a new ask", func(t *testing.T) {
		c := newLimitHold(t)
		c.mainCommit(t, "zz-main.md", "main moved\n")
		run, err := bossMerge(c)
		if err != nil {
			t.Fatal(err)
		}
		refreshed := c.originHead(t)
		if run.State != Merging || refreshed == c.approved || run.Head != refreshed || len(c.merges) != 0 {
			t.Fatalf("refresh: state %s, hold %q, head %s, origin %s", run.State, run.MergeHold, run.Head, refreshed)
		}
		c.r.OwnerWords = "" // a later runner pass
		c.r.Merge(run)
		merged(t, c, run, refreshed)
		if open, err := c.s.Asks("open"); err != nil || len(open) != 0 {
			t.Fatalf("open asks %+v %v", open, err)
		}
	})
	t.Run("a hold the owner has not seen takes a second command", func(t *testing.T) {
		c := newLimitHold(t) // as an older runner left it: failed on the tier, the limits never asked
		c.run.State, c.run.FailReason, c.run.MergeHold = Failed, "merge blocked: tier T3 is above "+MaxMechTier+"; the owner merges", ""
		putRuns(t, c.s, c.run)
		run, err := bossMerge(c)
		if err != nil {
			t.Fatal(err)
		}
		if run.State != Held || !strings.HasPrefix(run.MergeHold, "T3 hard limits") || run.OwnerMerge != "" || len(c.merges) != 0 {
			t.Fatalf("first: state %s, hold %q, merges %d", run.State, run.MergeHold, len(c.merges))
		}
		if run, err = bossMerge(c); err != nil {
			t.Fatal(err)
		}
		merged(t, c, run, c.approved)
	})
	t.Run("DIRTY PR refused", func(t *testing.T) {
		c := newLimitHold(t)
		c.mainCommit(t, "go/internal/guard/zz_test.go", "package guard\n\n// main changed the file the PR deletes\n")
		_, err := bossMerge(c)
		refused(t, c, err, "DIRTY")
		if !strings.Contains(err.Error(), "hivemill ask answer") || c.originHead(t) != c.approved {
			t.Fatalf("error %v, origin %s", err, c.originHead(t))
		}
	})
	t.Run("head mismatch refused", func(t *testing.T) {
		c := newLimitHold(t)
		c.write(t, "zz-new.md", "pushed after the hold\n")
		sh(t, c.run.Worktree, "add", "-A")
		sh(t, c.run.Worktree, "commit", "-q", "-m", "more work")
		sh(t, c.run.Worktree, "push", "-q", "origin", "HEAD:"+c.run.Branch)
		_, err := bossMerge(c)
		refused(t, c, err, "head mismatch")
	})
	t.Run("red CI refused", func(t *testing.T) {
		c := newLimitHold(t)
		c.ci = "FAILURE"
		_, err := bossMerge(c)
		refused(t, c, err, "not merged")
	})
	t.Run("frozen repo refused", func(t *testing.T) {
		c := newLimitHold(t)
		if err := c.s.SetFactoryCfg("frozen_repos", c.run.Repo); err != nil {
			t.Fatal(err)
		}
		_, err := bossMerge(c)
		refused(t, c, err, "frozen")
	})
}

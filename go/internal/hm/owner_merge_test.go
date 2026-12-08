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
	// "run it again" is the command's own answer to a busy lock: a parallel test's fork can hold the just-closed lock
	// file until its exec, so the owner runs it again here
	for range 50 {
		run, err := c.r.OwnerMergeTask(c.run.Task)
		if err == nil || !strings.Contains(err.Error(), "another owner merge is running") {
			return run, err
		}
		time.Sleep(10 * time.Millisecond)
	}
	return c.r.OwnerMergeTask(c.run.Task)
}

func TestBossMerge(t *testing.T) {
	t.Parallel()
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
		t.Parallel()
		c := newLimitHold(t)
		run, err := bossMerge(c)
		if err != nil {
			t.Fatal(err)
		}
		merged(t, c, run, c.approved)
	})
	t.Run("judge HOLD merges", func(t *testing.T) {
		t.Parallel()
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
		t.Parallel()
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
		t.Parallel()
		c := newLimitHold(t) // as an older runner left it: failed on the tier, the limits never asked
		c.run.State, c.run.FailReason, c.run.MergeHold = Failed, "merge blocked: tier T3 is above "+MaxMechTier+"; the owner merges", ""
		putRuns(t, c.s, c.run)
		if err := c.s.SetMeta("boss_sid", "sid-1"); err != nil {
			t.Fatal(err)
		}
		asked := *c.run
		asked.State, asked.MergeHold = Held, "tier T3 is above "+MaxMechTier+"; the owner merges"
		c.r.fileHeldAsk(c.s, &asked, asked.MergeHold)
		c.r.recordOwnerSaid("sid-1", "approved, merge it", time.Now())
		run, err := bossMerge(c)
		if err != nil {
			t.Fatal(err)
		}
		if run.State != Held || !strings.HasPrefix(run.MergeHold, "T3 hard limits") || run.OwnerMerge != "" || len(c.merges) != 0 {
			t.Fatalf("first: state %s, hold %q, merges %d", run.State, run.MergeHold, len(c.merges))
		}
		if _, err := bossMerge(c); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "already used") || len(c.merges) != 0 {
			t.Fatalf("the spent message approved the new hold: %v", err)
		}
		c.r.recordOwnerSaid("sid-1", "approved, merge it", time.Now().Add(30*time.Second))
		if run, err = bossMerge(c); err != nil {
			t.Fatal(err)
		}
		merged(t, c, run, c.approved)
	})
	t.Run("refresh limit hold of a passed T3 run merges at once", func(t *testing.T) {
		t.Parallel()
		c := newLimitHold(t)
		c.run.MergeHold = "refresh limit reached (4 successful refreshes); the owner merges"
		putRuns(t, c.s, c.run)
		ref := heldRef(c.run)
		c.r.fileHeldAsk(c.s, c.run, c.run.MergeHold)
		run, err := bossMerge(c)
		if err != nil {
			t.Fatal(err)
		}
		open, err := c.s.Asks("open")
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range open {
			if a.Ref == ref && strings.Contains(a.Question, "refresh limit") {
				t.Fatalf("the approved hold's question is still open: %+v", a)
			}
		}
		if run.TierApproved != c.approved || strings.HasSuffix(run.MergeHold, "tier T3 is above "+MaxMechTier+"; the owner merges") {
			t.Fatalf("state %s, hold %q, tier approved %q", run.State, run.MergeHold, run.TierApproved)
		}
	})
	t.Run("merge confirmed by a later pass keeps the owner's words", func(t *testing.T) {
		t.Parallel()
		for name, car := range map[string]*trainCar{"runner": {}, "another hand": nil} {
			c := newLimitHold(t)
			c.run.State, c.run.OwnerMerge, c.run.Car = Merging, "approved, merge it", car
			c.r.Tools.GH("", "pr", "merge") // the fake PR now reads MERGED
			c.r.Merge(c.run)
			want := 0
			if car != nil {
				want = 1
			}
			if ev := c.events(t, "run.merged"); c.run.State != Merged || len(ev) != want {
				t.Fatalf("%s: state %s, hold %q, events %+v", name, c.run.State, c.run.MergeHold, ev)
			}
		}
	})
	t.Run("a changed task drops the owner's words", func(t *testing.T) {
		t.Parallel()
		f := gatedOn(t, Merging)
		f.run.OwnerMerge = "approved, merge it"
		if err := f.s.UpdateTask(f.run.Task, map[string]any{"acceptance": twoCriteria}); err != nil {
			t.Fatal(err)
		}
		f.r.Merge(f.run)
		if f.run.State != Working || f.run.OwnerMerge != "" || len(f.merges) != 0 {
			t.Fatalf("state %s (%s), words %q, merges %v", f.run.State, f.run.MergeHold, f.run.OwnerMerge, f.merges)
		}
	})
	t.Run("a message older than the hold refused", func(t *testing.T) {
		t.Parallel()
		c := newLimitHold(t)
		if err := c.s.SetMeta("boss_sid", "sid-1"); err != nil {
			t.Fatal(err)
		}
		c.r.recordOwnerSaid("sid-1", "approved, merge it", time.Now().Add(-time.Hour))
		c.r.fileHeldAsk(c.s, c.run, c.run.MergeHold)
		_, err := bossMerge(c)
		refused(t, c, err, "newer than the owner's message")
	})
	t.Run("an earlier question does not date a later hold", func(t *testing.T) {
		t.Parallel()
		c := newLimitHold(t)
		if err := c.s.SetMeta("boss_sid", "sid-1"); err != nil {
			t.Fatal(err)
		}
		c.r.recordOwnerSaid("sid-1", "approved, merge it", time.Now().Add(time.Minute))
		c.run.HeldAt = time.Now().Add(time.Hour).UTC().Format(time.RFC3339) // held again; the round's question is old
		if err := c.s.PutRun(c.run); err != nil {
			t.Fatal(err)
		}
		_, err := bossMerge(c)
		refused(t, c, err, "newer than the owner's message")
	})
	t.Run("a hold not asked about yet takes a new message", func(t *testing.T) {
		t.Parallel()
		c := newLimitHold(t)
		if err := c.s.SetMeta("boss_sid", "sid-1"); err != nil {
			t.Fatal(err)
		}
		if _, err := c.s.db.Exec("DELETE FROM hm_asks"); err != nil { // the fixture's question
			t.Fatal(err)
		}
		c.r.recordOwnerSaid("sid-1", "approved, merge it", time.Now())
		_, err := bossMerge(c)
		refused(t, c, err, "has not been asked")
	})
	t.Run("a spent message answers no other question", func(t *testing.T) {
		t.Parallel()
		c := newLimitHold(t)
		if err := c.s.SetMeta("boss_sid", "sid-1"); err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		c.r.recordOwnerSaid("sid-1", "approved, merge it", now)
		if err := c.r.useOwnerMessage(c.r.ownerSaidID("")); err != nil {
			t.Fatal(err)
		}
		c.r.recordOwnerSaid("sid-1", "thanks", now) // a spent message stays spent after the owner types again
		id, _, err := c.s.AddAsk(Ask{Ref: "held:T-9:1", Task: "T-9", Question: "T-9 is held for you"})
		if err != nil {
			t.Fatal(err)
		}
		c.r.Env.Actor = BossName
		if err := c.r.AcceptOwnerWords("approved, merge it", now); err != nil {
			t.Fatal(err)
		}
		if err := c.r.AskClose(id, true, "approved"); !errors.Is(err, ErrRefused) {
			t.Fatalf("a spent message approved again: %v", err)
		}
	})
	t.Run("a message naming two questions answers each", func(t *testing.T) {
		t.Parallel()
		now := time.Now()
		q := Ask{ID: 13, Task: "T-9", Asked: now.Add(-time.Minute).Format(time.RFC3339)}
		for text, want := range map[string]bool{
			"approve 12 and 13": true, "approve 13": false, "merge T-9 13": false,
			"approve T-8 and T-9": false, "approve 11 and 12": false, "merge it": false,
		} {
			if got := namesSeveral(text, q, now); got != want {
				t.Errorf("namesSeveral(%q) = %v", text, got)
			}
		}
		if namesSeveral("approve 12 and 13", q, now.Add(-time.Hour)) {
			t.Error("a message older than the question answered it")
		}
	})
	t.Run("approved for another question merges nothing", func(t *testing.T) {
		t.Parallel()
		c := newLimitHold(t)
		if err := c.s.SetMeta("boss_sid", "sid-1"); err != nil {
			t.Fatal(err)
		}
		now := time.Now().Add(time.Second)
		c.r.recordOwnerSaid("sid-1", "approved, merge it", now)
		id, err := c.r.AskAdd(Ask{Question: "release now?"})
		if err != nil {
			t.Fatal(err)
		}
		c.r.Env.Actor = BossName
		if err := c.r.AcceptOwnerWords("approved, merge it", now); err != nil {
			t.Fatal(err)
		}
		if err := c.r.AskClose(id, true, "approved"); err != nil {
			t.Fatal(err)
		}
		_, err = bossMerge(c)
		refused(t, c, err, "already used")
	})
	t.Run("an old failed tier hold keeps its question", func(t *testing.T) {
		t.Parallel()
		c := newLimitHold(t)
		if err := c.s.SetMeta("boss_sid", "sid-1"); err != nil {
			t.Fatal(err)
		}
		c.run.State, c.run.MergeHold, c.run.HeldAt = Failed, "", ""
		c.run.FailReason = "merge blocked: tier T3 is above " + MaxMechTier + "; the owner merges"
		if err := c.s.PutRun(c.run); err != nil {
			t.Fatal(err)
		}
		c.r.recordOwnerSaid("sid-1", "approved, merge it", time.Now().Add(time.Second))
		if _, err := bossMerge(c); err != nil && strings.Contains(err.Error(), "has not been asked") {
			t.Fatal(err)
		}
	})
	t.Run("a message typed after the words were checked refused", func(t *testing.T) {
		t.Parallel()
		c := newLimitHold(t)
		if err := c.s.SetMeta("boss_sid", "sid-1"); err != nil {
			t.Fatal(err)
		}
		now := time.Now().Add(time.Second)
		c.r.recordOwnerSaid("sid-1", "approved, merge it", now)
		if err := c.r.AcceptOwnerWords("approved, merge it", now); err != nil {
			t.Fatal(err)
		}
		c.r.recordOwnerSaid("sid-1", "wait", now)
		_, err := bossMerge(c)
		refused(t, c, err, "typed again")
	})
	t.Run("DIRTY PR refused", func(t *testing.T) {
		t.Parallel()
		c := newLimitHold(t)
		c.mainCommit(t, "go/internal/guard/zz_test.go", "package guard\n\n// main changed the file the PR deletes\n")
		_, err := bossMerge(c)
		refused(t, c, err, "DIRTY")
		if !strings.Contains(err.Error(), "hivemill ask answer") || c.originHead(t) != c.approved {
			t.Fatalf("error %v, origin %s", err, c.originHead(t))
		}
	})
	t.Run("head mismatch refused", func(t *testing.T) {
		t.Parallel()
		c := newLimitHold(t)
		c.write(t, "zz-new.md", "pushed after the hold\n")
		sh(t, c.run.Worktree, "add", "-A")
		sh(t, c.run.Worktree, "commit", "-q", "-m", "more work")
		sh(t, c.run.Worktree, "push", "-q", "origin", "HEAD:"+c.run.Branch)
		_, err := bossMerge(c)
		refused(t, c, err, "head mismatch")
	})
	t.Run("red CI refused", func(t *testing.T) {
		t.Parallel()
		c := newLimitHold(t)
		c.ci = "FAILURE"
		_, err := bossMerge(c)
		refused(t, c, err, "not merged")
	})
	t.Run("frozen repo refused", func(t *testing.T) {
		t.Parallel()
		c := newLimitHold(t)
		if err := c.s.SetFactoryCfg("frozen_repos", c.run.Repo); err != nil {
			t.Fatal(err)
		}
		_, err := bossMerge(c)
		refused(t, c, err, "frozen")
	})
}

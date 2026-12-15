package hm

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// stamp moves a question's times: asked, and answered mins minutes ago.
func (c *carryFixture) stamp(t *testing.T, id int64, mins int) {
	t.Helper()
	ago := func(m int) string { return time.Now().UTC().Add(-time.Duration(m) * time.Minute).Format(time.RFC3339) }
	if _, err := c.s.db.Exec(`UPDATE hm_asks SET asked=?, answered=? WHERE id=?`, ago(mins+5), ago(mins), id); err != nil {
		t.Fatal(err)
	}
}

// other files a question of task that is not the held one and answers it as by, mins minutes ago.
func (c *carryFixture) other(t *testing.T, task, by, text string, mins int) int64 {
	t.Helper()
	id, _, err := c.s.AddAsk(Ask{Task: task, Project: "www", Goal: "G-001", Question: "Is the plan for " + task + " still right?", AskedBy: "zz"})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.s.CloseAsk(id, "answered", text, by); err != nil {
		t.Fatal(err)
	}
	c.stamp(t, id, mins)
	return id
}

// restart replaces the run with the stored record, as a new runner process reads it.
func (c *carryFixture) restart(t *testing.T) {
	t.Helper()
	putRuns(t, c.s, c.run)
	run, err := c.s.Run(c.run.Task)
	if err != nil || run == nil {
		t.Fatalf("run %v %v", run, err)
	}
	c.run = run
}

// pass is one look of the runner at the run, from its stored record.
func (c *carryFixture) pass(t *testing.T) {
	t.Helper()
	c.restart(t)
	if c.run.State == Held {
		c.r.checkHeld(c.run)
	} else {
		c.r.Merge(c.run)
	}
	putRuns(t, c.s, c.run)
}

// overruled wants the run held by question id, now and on later passes, with one new question and no merge.
func (c *carryFixture) overruled(t *testing.T, id int64) {
	t.Helper()
	for i := range 3 {
		if c.run.State != Held || !strings.Contains(c.run.MergeHold, fmt.Sprintf("question #%d ", id)) || len(c.merges) != 0 {
			t.Fatalf("pass %d: state %s, hold %q, merges %d, want held by question #%d", i, c.run.State, c.run.MergeHold, len(c.merges), id)
		}
		openAsk(t, c.s) // exactly one
		c.pass(t)
	}
	if n := len(c.events(t, "ask.superseded")); n != 1 {
		t.Fatalf("%d ask.superseded events, want 1", n)
	}
	// a record that went back to merging (an older write, a lost update) does not merge on the old pass verdict
	lost := *c.run
	lost.State, lost.MergeHold, lost.HeldApproval, lost.TierApproval, lost.JudgeApproval, lost.TierApproved = Merging, "", nil, nil, nil, ""
	c.r.Merge(&lost)
	if lost.State == Merged || len(c.merges) != 0 {
		t.Fatalf("the withdrawn approval merged the head: %s %q", lost.State, lost.MergeHold)
	}
	openAsk(t, c.s)
}

// approveAgain answers the open question and wants the merge.
func (c *carryFixture) approveAgain(t *testing.T, by string) {
	t.Helper()
	a := openAsk(t, c.s)
	if err := c.s.CloseAsk(a.ID, "answered", "approved", by); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if c.run.State != Merged {
			c.pass(t)
		}
	}
	if c.run.State != Merged || len(c.merges) != 1 {
		t.Fatalf("a newer approval did not merge: state %s, hold %q, merges %d", c.run.State, c.run.MergeHold, len(c.merges))
	}
}

// judgeHold is a run on a judge HOLD that by approved 20 minutes ago.
func judgeHold(t *testing.T, by string) *carryFixture {
	t.Helper()
	c := newCarryHold(t, by, "approved", "judge HOLD: missing test for x")
	c.stamp(t, c.ask, 20)
	return c
}

// limitHold is a run on hard limit b, which the owner approved 20 minutes ago.
func limitHold(t *testing.T) *carryFixture {
	t.Helper()
	c := newLimitHold(t)
	c.answer(t, "owner", "approved")
	c.stamp(t, c.ask, 20)
	return c
}

// tierHold is a run the judge passed, held for its tier, that the owner approved 20 minutes ago.
func tierHold(t *testing.T) *carryFixture {
	t.Helper()
	f := newT3(t, t3Clean)
	if err := f.s.SetCfg("t3_auto_merge", "off"); err != nil {
		t.Fatal(err)
	}
	f.run.JudgeHead = f.run.Head
	f.run.Dispatched = time.Now().Add(-time.Hour).Format(time.RFC3339)
	f.r.Merge(f.run)
	if f.run.State != Held || !tierHoldReason(f.run.MergeHold) {
		t.Fatalf("state %s, hold %q, want a tier hold", f.run.State, f.run.MergeHold)
	}
	f.r.fileHeldAsk(f.s, f.run, f.run.MergeHold)
	putRuns(t, f.s, f.run)
	c := &carryFixture{t3Fixture: f, approved: f.run.Head, ask: openAsk(t, f.s).ID}
	c.answer(t, "owner", "approved")
	c.stamp(t, c.ask, 20)
	return c
}

// merging takes the approval and wants the run in the merging state.
func (c *carryFixture) merging(t *testing.T) {
	t.Helper()
	c.pass(t)
	if c.run.State != Merging || len(c.merges) != 0 {
		t.Fatalf("state %s, hold %q, merges %d, want merging", c.run.State, c.run.MergeHold, len(c.merges))
	}
}

func TestLaterAnswerOverrulesApproval(t *testing.T) {
	t.Parallel()
	const no = "No, wait: the approval is withdrawn."
	holds := map[string]func(*testing.T) *carryFixture{
		"judge hold": func(t *testing.T) *carryFixture { return judgeHold(t, "owner") },
		"hard limit": limitHold,
		"tier hold":  tierHold,
	}
	for name, newHold := range holds {
		t.Run("held, "+name, func(t *testing.T) {
			t.Parallel()
			c := newHold(t)
			id := c.other(t, c.run.Task, "owner", no, 10)
			c.pass(t)
			if len(c.events(t, "run.approved")) != 0 {
				t.Fatal("the overruled approval was accepted")
			}
			c.overruled(t, id)
			c.approveAgain(t, "owner")
		})
		t.Run("merging, "+name, func(t *testing.T) {
			t.Parallel()
			c := newHold(t)
			c.merging(t)
			id := c.other(t, c.run.Task, "owner", no, 10)
			c.pass(t) // reads the stored record, as after a restart
			c.overruled(t, id)
			c.approveAgain(t, "owner")
		})
		t.Run("right before the merge, "+name, func(t *testing.T) {
			t.Parallel()
			c := newHold(t)
			c.merging(t)
			id := c.other(t, c.run.Task, "owner", no, 10)
			c.r.mergeNow(c.run, c.run.Head, true)
			putRuns(t, c.s, c.run)
			c.overruled(t, id)
		})
	}

	t.Run("the boss takes its own approval back", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, BossName)
		c.merging(t)
		c.wantVerdict(t, "pass")
		id := c.other(t, c.run.Task, BossName, no, 10)
		c.pass(t)
		c.wantVerdict(t, "fail") // the pass came from the withdrawn approval alone
		c.overruled(t, id)
		c.approveAgain(t, BossName)
	})

	t.Run("the run record lost the approval", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		c.merging(t)
		c.run.HeldApproval, c.run.TierApproval, c.run.JudgeApproval, c.run.TierApproved = nil, nil, nil, ""
		id := c.other(t, c.run.Task, "owner", no, 10)
		c.pass(t)
		c.overruled(t, id)
	})

	t.Run("equal times", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		id := c.other(t, c.run.Task, "owner", no, 20)
		if _, err := c.s.db.Exec(`UPDATE hm_asks SET answered=(SELECT answered FROM hm_asks WHERE id=?) WHERE id=?`, c.ask, id); err != nil {
			t.Fatal(err)
		}
		c.pass(t)
		c.overruled(t, id)
	})

	t.Run("a lower question number answered later", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		id := c.other(t, c.run.Task, "owner", no, 10)
		// swap the numbers: the overruling question was filed first
		for _, q := range [][2]int64{{c.ask, 1000}, {id, c.ask}, {1000, id}} {
			if _, err := c.s.db.Exec(`UPDATE hm_asks SET id=? WHERE id=?`, q[1], q[0]); err != nil {
				t.Fatal(err)
			}
		}
		c.ask, id = id, c.ask
		if id >= c.ask {
			t.Fatalf("question #%d is not below #%d", id, c.ask)
		}
		c.pass(t)
		c.overruled(t, id)
	})

	t.Run("an approval carried to a newer head", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		head := c.mainMerged(t)
		c.r.approveHeld(c.run, head)
		if c.run.State != Merging {
			t.Fatalf("not carried over: %s %q", c.run.State, c.run.MergeHold)
		}
		id := c.other(t, c.run.Task, "owner", no, 10)
		c.r.mergeNow(c.run, head, true)
		putRuns(t, c.s, c.run)
		if v, _, _ := c.s.LaneVerdict(c.run.Task, head); v != "fail" {
			t.Fatalf("verdict at the carried head %q", v)
		}
		if c.run.State != Held || !strings.Contains(c.run.MergeHold, fmt.Sprintf("question #%d ", id)) || len(c.merges) != 0 {
			t.Fatalf("state %s, hold %q, merges %d", c.run.State, c.run.MergeHold, len(c.merges))
		}
		openAsk(t, c.s)
	})

	for name, newHold := range map[string]func(*testing.T) *carryFixture{"hard limit": limitHold,
		"judge hold": func(t *testing.T) *carryFixture {
			c := newLimitHold(t) // its GitHub follows the branch; the judge holds the head
			if err := c.s.Verdict(c.run.Task, c.run.PRURL, c.run.Head, "fail", "HOLD", "judge"); err != nil {
				t.Fatal(err)
			}
			c.answer(t, "owner", "approved")
			c.stamp(t, c.ask, 20)
			return c
		}} {
		t.Run("an approval refreshed to a newer head, "+name, func(t *testing.T) {
			t.Parallel()
			c := newHold(t)
			c.mainCommit(t, "zz-main.md", "main moved\n")
			c.merging(t)
			c.pass(t) // behind main: the refresh makes a new head
			if c.run.State != Merging || c.run.Head == c.approved || c.run.Head != c.originHead(t) {
				t.Fatalf("not refreshed: %s %q at %.12s", c.run.State, c.run.MergeHold, c.run.Head)
			}
			id := c.other(t, c.run.Task, "owner", no, 10)
			if _, d, err := c.r.MergeDecision(c.run); err != nil || d.Action != "hold" || !strings.Contains(d.Why, fmt.Sprintf("question #%d ", id)) {
				t.Fatalf("the dry run says %+v %v", d, err)
			}
			c.pass(t)
			c.overruled(t, id)
			if name == "judge hold" { // its answer covered the judge HOLD and the hard limit: each is asked again
				if err := c.s.CloseAsk(openAsk(t, c.s).ID, "answered", "approved", "owner"); err != nil {
					t.Fatal(err)
				}
				for range 4 {
					if open, _ := c.s.Asks("open"); len(open) == 0 {
						c.pass(t)
					}
				}
				if c.run.State != Held || !limitHeld(c.run) || len(c.merges) != 0 {
					t.Fatalf("state %s, hold %q, merges %d, want the hard limit asked again", c.run.State, c.run.MergeHold, len(c.merges))
				}
			}
			c.approveAgain(t, "owner")
		})
	}

	// the same head is approved for a judge HOLD and then for its hard limit: each withdrawn approval is needed again
	for name, mins := range map[string]int{"after both approvals": 5, "between the approvals": 15} {
		t.Run("a judge hold and a hard limit, "+name, func(t *testing.T) {
			t.Parallel()
			c := limitHold(t)
			const judge = "judge HOLD: missing test for x"
			if err := c.s.Verdict(c.run.Task, c.run.PRURL, c.run.Head, "fail", "HOLD", "judge"); err != nil {
				t.Fatal(err)
			}
			id, _, err := c.s.AddAsk(Ask{Task: c.run.Task, Project: "www", Ref: "zz-judge-hold", Question: c.run.Task + " is held for you: " + judge + ". PR " + c.run.PRURL + ". Merge it by hand", AskedBy: "zz"})
			if err != nil {
				t.Fatal(err)
			}
			if err := c.s.CloseAsk(id, "answered", "approved", "owner"); err != nil {
				t.Fatal(err)
			}
			c.stamp(t, id, 20)
			c.stamp(t, c.ask, 10)
			if err := c.s.Verdict(c.run.Task, c.run.PRURL, c.run.Head, "pass", fmt.Sprintf("the hold was approved (question #%d, by owner)", id), "owner"); err != nil {
				t.Fatal(err)
			}
			c.merging(t)
			no := c.other(t, c.run.Task, "owner", no, mins)
			c.pass(t)
			c.wantVerdict(t, "fail")
			if c.run.State != Held || baseHold(c.run.MergeHold) != judge || !strings.Contains(c.run.MergeHold, fmt.Sprintf("question #%d ", no)) {
				t.Fatalf("state %s, hold %q, want the judge hold", c.run.State, c.run.MergeHold)
			}
			answers := 0
			for range 8 {
				if c.run.State == Merged {
					break
				}
				if open, _ := c.s.Asks("open"); len(open) > 0 {
					answers++
					if err := c.s.CloseAsk(openAsk(t, c.s).ID, "answered", "approved", "owner"); err != nil {
						t.Fatal(err)
					}
				}
				c.pass(t)
			}
			if c.run.State != Merged || len(c.merges) != 1 || answers < 1 || (mins == 5 && answers != 2) {
				t.Fatalf("state %s, hold %q, merges %d after %d new approvals", c.run.State, c.run.MergeHold, len(c.merges), answers)
			}
		})
	}

	t.Run("a new head that passes the judge merges", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		id := c.other(t, c.run.Task, "owner", no, 10)
		c.pass(t)
		c.overruled(t, id)
		const head = "00000000000000000000000000000000000000aa"
		if err := c.s.Verdict(c.run.Task, c.run.PRURL, head, "pass", "MERGE", "judge"); err != nil {
			t.Fatal(err)
		}
		c.run.State, c.run.MergeHold = Merging, ""
		if c.r.stopOverruled(c.run, head, []Limit{{Rule: "b"}}) {
			t.Fatalf("the old overrule stops a head the judge passed: %q", c.run.MergeHold)
		}
	})

	t.Run("a merge command without a question", func(t *testing.T) {
		t.Parallel()
		c := tierHold(t)
		c.run.State, c.run.TierApproved = Merging, c.run.Head
		c.run.TierApproval = &HeldApproval{Head: c.run.Head, Hold: "something passing", At: time.Now().UTC().Add(-20 * time.Minute).Format(time.RFC3339), By: "owner"}
		id := c.other(t, c.run.Task, "owner", no, 10)
		if !c.r.stopOverruled(c.run, c.run.Head, nil) || c.run.State != Held || !strings.Contains(c.run.MergeHold, fmt.Sprintf("question #%d ", id)) {
			t.Fatalf("state %s, hold %q", c.run.State, c.run.MergeHold)
		}
	})
}

// TestOverruledHoldText checks the hold an overruled approval leaves, and what happens when the check cannot run.
func TestOverruledHoldText(t *testing.T) {
	t.Parallel()
	const no = "No, wait: the approval is withdrawn."
	t.Run("a long judge hold is kept whole", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		c.run.MergeHold = "judge HOLD: " + strings.Repeat("reason ", 100) + "end"
		hold := c.run.MergeHold
		c.merging(t)
		c.other(t, c.run.Task, "owner", no, 10)
		c.pass(t)
		if c.run.State != Held || baseHold(c.run.MergeHold) != hold {
			t.Fatalf("state %s, hold %q", c.run.State, c.run.MergeHold)
		}
	})
	t.Run("the limits of the head now", func(t *testing.T) {
		t.Parallel()
		c := limitHold(t)
		c.merging(t)
		c.other(t, c.run.Task, "owner", no, 10)
		now := []Limit{{Rule: "a", Why: "zz one"}, {Rule: "c", Why: "zz two"}}
		if !c.r.stopOverruled(c.run, c.run.Head, now) || baseHold(c.run.MergeHold) != limitHoldPrefix+strings.Join(limitList(now), "; ") {
			t.Fatalf("hold %q", c.run.MergeHold)
		}
	})
	for name, newHold := range map[string]func(*testing.T) *carryFixture{"hard limit": limitHold, "tier hold": tierHold,
		"judge hold": func(t *testing.T) *carryFixture { return judgeHold(t, "owner") }} {
		t.Run("the approving question is gone, "+name, func(t *testing.T) {
			t.Parallel()
			c := newHold(t)
			c.merging(t)
			if _, err := c.s.db.Exec(`DELETE FROM hm_asks WHERE id=?`, c.ask); err != nil {
				t.Fatal(err)
			}
			c.pass(t)
			if c.run.State != Held || !strings.Contains(c.run.MergeHold, fmt.Sprintf("question #%d approved the hold but no longer exists", c.ask)) || len(c.merges) != 0 {
				t.Fatalf("state %s, hold %q, merges %d", c.run.State, c.run.MergeHold, len(c.merges))
			}
			// a deleted newest row would give its number out again
			if a := openAsk(t, c.s); a.ID == c.ask {
				t.Skipf("question number %d was reused", a.ID)
			}
			c.approveAgain(t, "owner")
		})
	}
	t.Run("a store error keeps the hold of a held run", func(t *testing.T) {
		t.Parallel()
		c := limitHold(t)
		c.other(t, c.run.Task, "owner", no, 10)
		hold := c.run.MergeHold
		o := &overrule{approval: givenApproval{Ask: c.ask, Hold: hold}, by: Ask{ID: 99, AnsweredBy: "owner"}}
		if _, err := c.s.db.Exec(`ALTER TABLE verdicts RENAME TO zz_verdicts`); err != nil {
			t.Fatal(err)
		}
		c.r.holdOverruled(c.run, c.run.Head, o)
		if c.run.State != Held || c.run.MergeHold != hold {
			t.Fatalf("state %s, hold %q, want %q", c.run.State, c.run.MergeHold, hold)
		}
	})
	if got := holdReason("tier T3 is above T2; the owner merges" + (&overrule{by: Ask{ID: 7, AnsweredBy: "owner"}}).note()); got != "tier T3 is above T2; the owner merges" {
		t.Errorf("flow report reason %q", got)
	}
}

// wantVerdict wants the newest verdict at the head.
func (c *carryFixture) wantVerdict(t *testing.T, want string) {
	t.Helper()
	if v, _, err := c.s.LaneVerdict(c.run.Task, c.run.Head); err != nil || v != want {
		t.Fatalf("verdict %q %v, want %q", v, err, want)
	}
}

func TestApprovalStaysInForce(t *testing.T) {
	t.Parallel()
	const no = "No, do not do that."
	bossLimit := func(t *testing.T) *carryFixture { // rule f: the boss may settle it, the planner may not
		c := newLimitHoldOf(t, gateChange, "T3 hard limits: f)")
		c.answer(t, "owner", "approved")
		c.stamp(t, c.ask, 20)
		return c
	}
	judge := func(t *testing.T) *carryFixture { return judgeHold(t, "owner") }
	cases := []struct {
		name  string
		hold  func(*testing.T) *carryFixture
		other func(*testing.T, *carryFixture)
	}{
		{"an earlier answer", judge, func(t *testing.T, c *carryFixture) { c.other(t, c.run.Task, "owner", no, 22) }},
		{"an earlier answer, hard limit", limitHold, func(t *testing.T, c *carryFixture) { c.other(t, c.run.Task, "owner", no, 22) }},
		{"an answer on another task", judge, func(t *testing.T, c *carryFixture) { c.other(t, "T-0002", "owner", no, 10) }},
		{"an answer on another task, hard limit", limitHold, func(t *testing.T, c *carryFixture) { c.other(t, "T-0002", "owner", no, 10) }},
		{"a session without authority", judge, func(t *testing.T, c *carryFixture) { c.other(t, c.run.Task, "claude-coder-t-0001", no, 10) }},
		{"the planner on a hard limit", bossLimit, func(t *testing.T, c *carryFixture) { c.other(t, c.run.Task, PlannerName, no, 10) }},
		{"the boss on an owner-only limit", limitHold, func(t *testing.T, c *carryFixture) { c.other(t, c.run.Task, BossName, no, 10) }},
		{"a later answer that approves", judge, func(t *testing.T, c *carryFixture) { c.other(t, c.run.Task, "owner", "approved", 10) }},
		{"an approval newer than the answer", judge, func(t *testing.T, c *carryFixture) {
			c.other(t, c.run.Task, "owner", no, 10)
			c.stamp(t, c.ask, 3) // approved after it
		}},
	}
	for _, k := range cases {
		t.Run("held, "+k.name, func(t *testing.T) {
			t.Parallel()
			c := k.hold(t)
			k.other(t, c)
			c.stays(t)
		})
		t.Run("merging, "+k.name, func(t *testing.T) {
			t.Parallel()
			c := k.hold(t)
			c.merging(t)
			k.other(t, c)
			c.stays(t)
		})
	}
	// the boss proposes a merge command, the owner says yes, the command approves the hold and its answer is stored last
	t.Run("the owner's yes to the merge command that ran", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		c.merging(t)
		args := []string{"merge", c.run.Task}
		id := c.other(t, c.run.Task, "owner", OwnerViaBoss("yes", "yes"+ranAction(args)), 10)
		if _, err := c.s.db.Exec(`UPDATE hm_asks SET action=?, action_ran=answer WHERE id=?`, EncodeAction(args), id); err != nil {
			t.Fatal(err)
		}
		c.stays(t)
	})
	t.Run("the command names the task in lower case", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		c.merging(t)
		args := []string{"merge", strings.ToLower(c.run.Task)}
		id := c.other(t, c.run.Task, "owner", OwnerViaBoss("yes", "yes"+ranAction(args)), 10)
		if _, err := c.s.db.Exec(`UPDATE hm_asks SET action=?, action_ran=answer WHERE id=?`, EncodeAction(args), id); err != nil {
			t.Fatal(err)
		}
		c.stays(t)
	})
	t.Run("an answer that only says the command ran does overrule", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		c.merging(t)
		args := []string{"merge", c.run.Task}
		id := c.other(t, c.run.Task, "owner", "no"+ranAction(args), 10)
		if _, err := c.s.db.Exec(`UPDATE hm_asks SET action=? WHERE id=?`, EncodeAction(args), id); err != nil {
			t.Fatal(err)
		}
		c.pass(t)
		c.overruled(t, id)
	})
	t.Run("a no to a proposed merge command does overrule", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		c.merging(t)
		id := c.other(t, c.run.Task, "owner", OwnerViaBoss("no", "not yet"), 10)
		if _, err := c.s.db.Exec(`UPDATE hm_asks SET action=? WHERE id=?`, EncodeAction([]string{"merge", c.run.Task}), id); err != nil {
			t.Fatal(err)
		}
		c.pass(t)
		c.overruled(t, id)
	})
	t.Run("a boss answer does overrule a limit the boss may settle", func(t *testing.T) {
		t.Parallel()
		c := bossLimit(t)
		id := c.other(t, c.run.Task, BossName, no, 10)
		c.pass(t)
		c.overruled(t, id)
	})
}

// stays wants the merge on the approval as given, with no new question.
func (c *carryFixture) stays(t *testing.T) {
	t.Helper()
	for range 2 {
		if c.run.State != Merged {
			c.pass(t)
		}
	}
	if c.run.State != Merged || len(c.merges) != 1 {
		t.Fatalf("state %s, hold %q, merges %d, want merged", c.run.State, c.run.MergeHold, len(c.merges))
	}
	if open, _ := c.s.Asks("open"); len(open) != 0 || len(c.events(t, "ask.superseded")) != 0 {
		t.Fatalf("asked again: %+v", open)
	}
}

// prHead makes the PR of the fake GitHub stand at head.
func (c *carryFixture) prHead(t *testing.T, head string) {
	t.Helper()
	gh := c.r.Tools.GH
	c.r.Tools.GH = func(dir string, args ...string) (int, string, string) {
		rc, out, errs := gh(dir, args...)
		return rc, strings.ReplaceAll(out, c.approved, head), errs
	}
}

// heldAgain wants the run held with why in its hold text, one open question and no merge.
func (c *carryFixture) heldAgain(t *testing.T, why string) {
	t.Helper()
	for i := range 3 {
		if c.run.State != Held || !strings.Contains(c.run.MergeHold, why) || len(c.merges) != 0 {
			t.Fatalf("pass %d: state %s, hold %q, merges %d, want held: %s", i, c.run.State, c.run.MergeHold, len(c.merges), why)
		}
		openAsk(t, c.s)
		c.pass(t)
	}
}

// TestApprovalRecords checks approvals by what their question and their record say now.
func TestApprovalRecords(t *testing.T) {
	t.Parallel()
	const no = "No, wait: the approval is withdrawn."
	ago := func(mins int) string {
		return time.Now().UTC().Add(-time.Duration(mins) * time.Minute).Format(time.RFC3339)
	}
	for name, newHold := range map[string]func(*testing.T) *carryFixture{"hard limit": limitHold, "tier hold": tierHold,
		"judge hold": func(t *testing.T) *carryFixture { return judgeHold(t, "owner") }} {
		for state, set := range map[string]string{
			"open again":         `UPDATE hm_asks SET status='open', answer='', answered_by='', answered='' WHERE id=?`,
			"answered no":        `UPDATE hm_asks SET answer='No, fix the test first.' WHERE id=?`,
			"answered by nobody": `UPDATE hm_asks SET answered_by='claude-coder-t-0001' WHERE id=?`,
		} {
			t.Run("the approving question is "+state+", "+name, func(t *testing.T) {
				t.Parallel()
				c := newHold(t)
				c.merging(t)
				if _, err := c.s.db.Exec(set, c.ask); err != nil {
					t.Fatal(err)
				}
				c.pass(t)
				c.heldAgain(t, fmt.Sprintf("question #%d no longer approves the hold", c.ask))
				if name == "judge hold" {
					c.wantVerdict(t, "fail") // the pass rested on the withdrawn approval
				}
				c.approveAgain(t, "owner")
			})
		}
	}

	t.Run("a refusal between the tier and the judge approval", func(t *testing.T) {
		t.Parallel()
		c := tierHold(t)
		c.merging(t)
		id, _, err := c.s.AddAsk(Ask{Task: c.run.Task, Project: "www", Ref: "zz-judge", Question: "judge", AskedBy: "zz"})
		if err != nil {
			t.Fatal(err)
		}
		if err := c.s.CloseAsk(id, "answered", "approved", "owner"); err != nil {
			t.Fatal(err)
		}
		c.stamp(t, id, 5)
		c.run.JudgeApproval = &HeldApproval{Head: c.run.Head, Hold: "judge HOLD: x", Ask: id, Ref: "zz-judge"}
		refusal := c.other(t, c.run.Task, "owner", no, 10)
		c.pass(t)
		c.overruled(t, refusal)
		if !tierHoldReason(c.run.MergeHold) {
			t.Fatalf("hold %q, want the tier hold", c.run.MergeHold)
		}
	})

	t.Run("each kind keeps its own record", func(t *testing.T) {
		t.Parallel()
		j, tier := judgeHold(t, "owner"), tierHold(t)
		tier.run.JudgeApproval = &HeldApproval{Ask: 77}
		j.run.TierApproval = &HeldApproval{Ask: 78}
		j.merging(t)
		tier.merging(t)
		if a, b := j.run.JudgeApproval, j.run.TierApproval; a == nil || a.Ask != j.ask || b == nil || b.Ask != 78 {
			t.Errorf("after a judge approval: judge %+v, tier %+v", a, b)
		}
		if a, b := tier.run.JudgeApproval, tier.run.TierApproval; a == nil || a.Ask != 77 || b == nil || b.Ask != tier.ask {
			t.Errorf("after a tier approval: judge %+v, tier %+v", a, b)
		}
	})

	t.Run("a tier approval without a record", func(t *testing.T) {
		t.Parallel()
		f := newT3(t, t3Clean)
		if err := f.s.SetCfg("t3_auto_merge", "off"); err != nil {
			t.Fatal(err)
		}
		f.run.Dispatched = ago(60)
		f.run.JudgeHead, f.run.TierApproved = f.run.Head, f.run.Head // as an older binary stored it
		c := &carryFixture{t3Fixture: f, approved: f.run.Head}
		c.pass(t)
		c.heldAgain(t, noRecord)
		c.approveAgain(t, "owner")
	})

	for by, stays := range map[string]bool{BossName: false, "owner": true} {
		t.Run("a later merge command by "+by+" and a judge approval", func(t *testing.T) {
			t.Parallel()
			c := judgeHold(t, "owner")
			c.merging(t)
			c.run.TierApproved = c.run.Head
			c.run.TierApproval = &HeldApproval{Head: c.run.Head, Hold: "something passing", At: ago(5), By: by}
			id := c.other(t, c.run.Task, "owner", no, 10)
			if stays {
				c.stays(t)
				return
			}
			c.pass(t)
			c.wantVerdict(t, "fail")
			c.overruled(t, id)
		})
	}

	t.Run("a tier approval carried to a head without a verdict", func(t *testing.T) {
		t.Parallel()
		c := tierHold(t)
		c.merging(t)
		c.other(t, c.run.Task, "owner", no, 10)
		head := c.mainMerged(t)
		c.prHead(t, head)
		if _, err := c.s.db.Exec(`DELETE FROM verdicts WHERE head_sha=?`, head); err != nil {
			t.Fatal(err)
		}
		c.run.Head, c.run.TierApproved = head, head // as an older binary carried it
		c.r.stopOverruled(c.run, head, nil)
		if c.run.State != Merging || c.run.TierApproved != "" || c.run.TierApproval != nil || !strings.HasPrefix(c.run.MergeHold, "rejudge: ") {
			t.Fatalf("state %s, hold %q, tier approved at %q: want the head judged again", c.run.State, c.run.MergeHold, c.run.TierApproved)
		}
		if open, _ := c.s.Asks("open"); len(open) != 0 || len(c.merges) != 0 {
			t.Fatalf("asks %+v, merges %d before the head is judged", open, len(c.merges))
		}
		if _, d, err := c.r.MergeDecision(c.run); err != nil || d.Action != "rejudge" {
			t.Fatalf("decision %+v %v, want rejudge", d, err)
		}
	})

	t.Run("a tier approval and a newer head without a verdict", func(t *testing.T) {
		t.Parallel()
		c := tierHold(t)
		c.merging(t)
		id := c.other(t, c.run.Task, "owner", no, 10)
		head := c.mainMerged(t)
		c.prHead(t, head)
		if _, err := c.s.db.Exec(`DELETE FROM verdicts WHERE head_sha=?`, head); err != nil {
			t.Fatal(err)
		}
		c.run.Head = head
		c.r.Merge(c.run)
		if c.run.State == Held || c.run.State == Merged || len(c.merges) != 0 || c.run.TierApproved == head {
			t.Fatalf("state %s, hold %q, merges %d, tier approved at %q: want the head judged first", c.run.State, c.run.MergeHold, len(c.merges), c.run.TierApproved)
		}
		if err := c.s.Verdict(c.run.Task, c.run.PRURL, head, "pass", "MERGE", "judge"); err != nil {
			t.Fatal(err)
		}
		c.run.State, c.run.JudgeHead = Merging, head
		c.pass(t)
		c.overruled(t, id)
		c.approveAgain(t, "owner")
	})

	t.Run("a tier approval and a newer head the judge rejected", func(t *testing.T) {
		t.Parallel()
		c := tierHold(t)
		c.merging(t)
		c.other(t, c.run.Task, "owner", no, 10)
		head := c.mainMerged(t)
		c.prHead(t, head)
		if err := c.s.Verdict(c.run.Task, c.run.PRURL, head, "fail", "HOLD", "judge"); err != nil {
			t.Fatal(err)
		}
		c.run.Head = head
		c.r.Merge(c.run)
		if len(c.merges) != 0 || c.run.TierApproved == head || tierHoldReason(baseHold(c.run.MergeHold)) {
			t.Fatalf("state %s, hold %q, merges %d, tier approved at %q: want the head rejected", c.run.State, c.run.MergeHold, len(c.merges), c.run.TierApproved)
		}
		c.wantVerdict(t, "fail")
	})

	t.Run("a withdrawn merge command keeps the judge's pass", func(t *testing.T) {
		t.Parallel()
		c := tierHold(t)
		c.run.State, c.run.TierApproved = Merging, c.run.Head
		c.run.TierApproval = &HeldApproval{Head: c.run.Head, Hold: refreshLimitHold + ": 3", At: ago(20), By: "owner"}
		c.other(t, c.run.Task, "owner", no, 10)
		c.pass(t)
		if c.run.State != Held || len(c.merges) != 0 {
			t.Fatalf("state %s, hold %q, merges %d", c.run.State, c.run.MergeHold, len(c.merges))
		}
		c.wantVerdict(t, "pass")
	})

	// each withdrawn approval is asked for once, not limits, tier and limits again
	t.Run("a tier hold and a hard limit, both withdrawn", func(t *testing.T) {
		t.Parallel()
		c := limitHold(t)
		if err := c.s.SetCfg("t3_auto_merge", "off"); err != nil {
			t.Fatal(err)
		}
		settle := func(done func() bool) (answers int) {
			for range 12 {
				if done() {
					return answers
				}
				if open, _ := c.s.Asks("open"); len(open) > 0 {
					answers++
					if err := c.s.CloseAsk(openAsk(t, c.s).ID, "answered", "approved", "owner"); err != nil {
						t.Fatal(err)
					}
				}
				c.pass(t)
			}
			t.Fatalf("not settled after %d answers: state %s, hold %q", answers, c.run.State, c.run.MergeHold)
			return
		}
		settle(func() bool {
			return c.run.State == Merging && c.run.TierApproved == c.run.Head && c.run.HeldApproval != nil
		})
		given, err := c.s.AnsweredAsks(c.run.Task)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range given {
			c.stamp(t, a.ID, 20)
		}
		c.other(t, c.run.Task, "owner", no, 10)
		c.pass(t)
		if c.run.State != Held || len(c.merges) != 0 || !tierHoldReason(baseHold(c.run.MergeHold)) {
			t.Fatalf("state %s, hold %q, merges %d, want the tier hold first", c.run.State, c.run.MergeHold, len(c.merges))
		}
		if n := settle(func() bool { return c.run.State == Merged }); n != 2 || len(c.merges) != 1 {
			t.Fatalf("%d new approvals and %d merges, want 2 and 1", n, len(c.merges))
		}
	})

	t.Run("no merge when the check cannot run", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		c.merging(t)
		if _, err := c.s.db.Exec(`ALTER TABLE verdicts RENAME TO zz_verdicts`); err != nil {
			t.Fatal(err)
		}
		c.r.mergeNow(c.run, c.run.Head, true)
		if c.run.State != Merging || len(c.merges) != 0 || !strings.HasPrefix(c.run.MergeHold, overruleWait) {
			t.Fatalf("state %s, hold %q, merges %d, want a wait", c.run.State, c.run.MergeHold, len(c.merges))
		}
		if _, err := c.s.db.Exec(`ALTER TABLE zz_verdicts RENAME TO verdicts`); err != nil {
			t.Fatal(err)
		}
		c.stays(t)
	})

	t.Run("only the answered questions of the task are read", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		c.other(t, "T-0002", "owner", no, 10)
		if _, _, err := c.s.AddAsk(Ask{Task: c.run.Task, Project: "www", Question: "still open", AskedBy: "zz"}); err != nil {
			t.Fatal(err)
		}
		if got, err := c.s.AnsweredAsks(c.run.Task); err != nil || len(got) != 1 || got[0].ID != c.ask {
			t.Fatalf("got %+v %v, want question #%d alone", got, err, c.ask)
		}
	})

	t.Run("the marker of a command that ran", func(t *testing.T) {
		t.Parallel()
		c := judgeHold(t, "owner")
		args := []string{"merge", strings.ToLower(c.run.Task)}
		id, _, err := c.s.AddAsk(Ask{Task: c.run.Task, Project: "www", Question: "merge?", AskedBy: "zz", Action: EncodeAction(args)})
		if err != nil {
			t.Fatal(err)
		}
		answer := "yes" + ranAction(args)
		if err := c.s.MarkActionRan(id, answer); err != nil {
			t.Fatal(err)
		}
		if err := c.s.CloseAsk(id, "answered", answer, "owner"); err != nil {
			t.Fatal(err)
		}
		if a, err := c.s.Ask(id); err != nil || !ranMerge(*a) {
			t.Fatalf("%+v %v is not taken as a command that ran", a, err)
		}
		if err := c.s.MarkActionRan(c.ask, "approved"); err != nil {
			t.Fatal(err)
		}
		if a, _ := c.s.Ask(c.ask); a.ActionRan != "" {
			t.Fatal("an answered question got the marker")
		}
	})
}

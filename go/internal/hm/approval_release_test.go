package hm

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// tierHeldAsk is a run the judge passed, held for its tier, with its held question open.
func tierHeldAsk(t *testing.T) *carryFixture {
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
	return &carryFixture{t3Fixture: f, approved: f.run.Head, ask: openAsk(t, f.s).ID}
}

// withdrawnCommand is a passing run whose merge command approval of a refresh-limit hold a later owner answer took back.
func withdrawnCommand(t *testing.T) *carryFixture {
	t.Helper()
	c := tierHold(t)
	c.run.State, c.run.TierApproved = Merging, c.run.Head
	at := time.Now().UTC().Add(-20 * time.Minute).Format(time.RFC3339)
	c.run.TierApproval = &HeldApproval{Head: c.run.Head, Hold: refreshLimitHold + ": 3", At: at, By: "owner"}
	c.other(t, c.run.Task, "owner", "No, wait: the approval is withdrawn.", 10)
	c.pass(t)
	if c.run.State != Held || len(c.merges) != 0 || !strings.HasPrefix(c.run.MergeHold, commandHoldPrefix) {
		t.Fatalf("state %s, hold %q, merges %d, want held again for the command", c.run.State, c.run.MergeHold, len(c.merges))
	}
	c.wantVerdict(t, "pass")
	return c
}

func TestWithdrawnCommandApprovalReleasedByAnswer(t *testing.T) {
	t.Parallel()
	t.Run("an approved answer releases the run and keeps the judge pass", func(t *testing.T) {
		t.Parallel()
		c := withdrawnCommand(t)
		c.approveAgain(t, "owner")
		c.wantVerdict(t, "pass")
		if v, _, err := c.s.LaneVerdict(c.run.Task, c.run.Head); err != nil || v != "pass" {
			t.Fatalf("verdict %q %v", v, err)
		}
	})
	t.Run("an approval by someone who may not approve does not release it", func(t *testing.T) {
		t.Parallel()
		c := withdrawnCommand(t)
		if err := c.s.CloseAsk(openAsk(t, c.s).ID, "answered", "approved", "claude-coder-t-0001"); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			c.pass(t)
		}
		if c.run.State != Held || len(c.merges) != 0 {
			t.Fatalf("state %s, hold %q, merges %d, want held", c.run.State, c.run.MergeHold, len(c.merges))
		}
	})
	t.Run("a withdrawn answer to it is asked again", func(t *testing.T) {
		t.Parallel()
		c := withdrawnCommand(t)
		a := openAsk(t, c.s)
		if err := c.s.CloseAsk(a.ID, "answered", "approved", "owner"); err != nil {
			t.Fatal(err)
		}
		c.stamp(t, a.ID, 8)
		c.pass(t)
		if c.run.State != Merging || c.run.TierApproval == nil || c.run.TierApproval.Ask != a.ID {
			t.Fatalf("state %s, hold %q, tier approval %+v, want merging on question #%d", c.run.State, c.run.MergeHold, c.run.TierApproval, a.ID)
		}
		id := c.other(t, c.run.Task, "owner", "No, not yet.", 2)
		for range 3 {
			c.pass(t)
			if c.run.State != Held || !strings.Contains(c.run.MergeHold, fmt.Sprintf("question #%d ", id)) ||
				!strings.HasPrefix(c.run.MergeHold, commandHoldPrefix) || len(c.merges) != 0 {
				t.Fatalf("state %s, hold %q, merges %d, want held again by question #%d", c.run.State, c.run.MergeHold, len(c.merges), id)
			}
			openAsk(t, c.s) // exactly one
		}
		c.wantVerdict(t, "pass") // a command hold is no judge HOLD: its pass stays
		c.approveAgain(t, "owner")
	})
	// a passing run held for another reason, with no merge command before it, still waits for a merge command
	for _, hold := range []string{"held for another reason: zz", "the merge was approved by command, " + refreshLimitHold + ": 3"} {
		t.Run("no command before: "+hold, func(t *testing.T) {
			t.Parallel()
			f := newT3(t, t3Clean)
			f.run.State, f.run.JudgeHead, f.run.MergeHold = Held, f.run.Head, hold
			f.run.Dispatched = time.Now().Add(-time.Hour).Format(time.RFC3339)
			putRuns(t, f.s, f.run)
			if v, _, _ := f.s.LaneVerdict(f.run.Task, f.run.Head); v != "pass" {
				t.Fatalf("verdict %q, want the judge's pass", v)
			}
			f.r.fileHeldAsk(f.s, f.run, f.run.MergeHold)
			if err := f.s.CloseAsk(openAsk(t, f.s).ID, "answered", "approved", "owner"); err != nil {
				t.Fatal(err)
			}
			c := &carryFixture{t3Fixture: f, approved: f.run.Head}
			for range 3 {
				c.pass(t)
			}
			if c.run.State != Held || c.run.MergeHold != hold || len(c.merges) != 0 {
				t.Fatalf("state %s, hold %q, merges %d, want still held", c.run.State, c.run.MergeHold, len(c.merges))
			}
		})
	}
}

// olderJudgeApproval records an owner's approval of a judge HOLD at the head 20 minutes ago, and a refusal of the owner
// 10 minutes ago that takes it back unless a newer approval renews it.
func (c *carryFixture) olderJudgeApproval(t *testing.T) (refusal int64) {
	t.Helper()
	id := c.other(t, c.run.Task, "owner", "approved", 20)
	if err := c.s.Verdict(c.run.Task, c.run.PRURL, c.run.Head, "fail", "HOLD", "judge"); err != nil {
		t.Fatal(err)
	}
	if err := c.s.Verdict(c.run.Task, c.run.PRURL, c.run.Head, "pass", fmt.Sprintf("the hold was approved (question #%d, by owner)", id), "owner"); err != nil {
		t.Fatal(err)
	}
	return c.other(t, c.run.Task, "owner", "No, wait: the approval is withdrawn.", 10)
}

// command releases the held run as a merge command of by does.
func (c *carryFixture) command(t *testing.T, by, who string) {
	t.Helper()
	if err := c.r.approveByCommand(c.run, c.run.Head, "pass", heldRef(c.run), "approved", by, BossName, who); err != nil {
		t.Fatal(err)
	}
	if c.run.State != Merging {
		t.Fatalf("state %s, hold %q, want merging", c.run.State, c.run.MergeHold)
	}
}

func TestMergeCommandRecordsApprover(t *testing.T) {
	t.Parallel()
	t.Run("a tier hold", func(t *testing.T) {
		t.Parallel()
		c := tierHeldAsk(t)
		c.olderJudgeApproval(t)
		c.command(t, "owner", ownerViaBoss)
		if ta := c.run.TierApproval; ta == nil || ta.Ask == 0 || ta.By != "owner" || c.run.TierApproved != c.run.Head {
			t.Fatalf("tier approval %+v at %q, want the owner's command recorded", ta, c.run.TierApproved)
		}
		c.restart(t)
		if ta := c.run.TierApproval; ta == nil || ta.By != "owner" {
			t.Fatalf("stored tier approval %+v", ta)
		}
		c.stays(t) // the owner's command renews the older judge approval
	})
	t.Run("a hard limit", func(t *testing.T) {
		t.Parallel()
		c := newLimitHold(t)
		c.olderJudgeApproval(t)
		c.command(t, "owner", ownerViaBoss)
		if ha := c.run.HeldApproval; ha == nil || ha.Ask == 0 || ha.By != "owner" {
			t.Fatalf("hard-limit approval %+v, want the owner's command recorded", ha)
		}
		c.restart(t)
		if ha := c.run.HeldApproval; ha == nil || ha.By != "owner" {
			t.Fatalf("stored hard-limit approval %+v", ha)
		}
		c.stays(t)
	})
	t.Run("the owner's command renews every kind", func(t *testing.T) {
		t.Parallel()
		q := givenApproval{Ask: 9, Hold: limitHoldPrefix + "e) zz", At: time.Now(), By: "owner"}
		for _, hold := range []string{"judge HOLD: zz", "tier T3 is above T2; the owner merges", limitHoldPrefix + "b) zz", commandHoldPrefix + "zz"} {
			if !q.renews(givenApproval{Ask: 3, Hold: hold}) {
				t.Errorf("an owner command does not renew %q", hold)
			}
		}
	})
}

func TestOnlyOwnerCommandRenewsJudgeHold(t *testing.T) {
	t.Parallel()
	t.Run("an ordinary owner answer", func(t *testing.T) {
		t.Parallel()
		c := tierHeldAsk(t)
		refusal := c.olderJudgeApproval(t)
		c.answer(t, "owner", "approved")
		c.pass(t)
		if c.run.State != Merging || c.run.TierApproval == nil || c.run.TierApproval.By != "" {
			t.Fatalf("state %s, hold %q, tier approval %+v, want an approval without a command", c.run.State, c.run.MergeHold, c.run.TierApproval)
		}
		c.pass(t)
		c.wantVerdict(t, "fail")
		c.overruled(t, refusal)
	})
	t.Run("a boss command on a tier hold", func(t *testing.T) {
		t.Parallel()
		c := tierHeldAsk(t)
		refusal := c.olderJudgeApproval(t)
		c.command(t, BossName, BossName)
		if ta := c.run.TierApproval; ta == nil || ta.By != BossName {
			t.Fatalf("tier approval %+v, want the boss's command recorded", ta)
		}
		c.pass(t)
		c.wantVerdict(t, "fail")
		c.overruled(t, refusal)
	})
	t.Run("a boss command on a hard limit", func(t *testing.T) {
		t.Parallel()
		c := newLimitHoldOf(t, gateChange, "T3 hard limits: f)")
		refusal := c.olderJudgeApproval(t)
		c.command(t, BossName, BossName)
		if ha := c.run.HeldApproval; ha == nil || ha.By != BossName {
			t.Fatalf("hard-limit approval %+v, want the boss's command recorded", ha)
		}
		c.pass(t)
		c.wantVerdict(t, "fail")
		c.overruled(t, refusal)
	})
	t.Run("an owner command does not lend its name to an earlier answer", func(t *testing.T) {
		t.Parallel()
		c := tierHeldAsk(t)
		c.answer(t, BossName, "approved") // an earlier approving answer of the same ref, not yet taken
		c.command(t, "owner", ownerViaBoss)
		ta := c.run.TierApproval
		if ta == nil {
			t.Fatal("no tier approval")
		}
		if want := ""; ta.Ask == c.ask && ta.By != want {
			t.Fatalf("the boss's answer #%d is recorded by %q, want %q", c.ask, ta.By, want)
		}
		if ta.Ask != c.ask && ta.By != "owner" {
			t.Fatalf("the owner's question #%d is recorded by %q, want owner", ta.Ask, ta.By)
		}
	})
	t.Run("renews", func(t *testing.T) {
		t.Parallel()
		judge := givenApproval{Ask: 3, Hold: "judge HOLD: zz"}
		for by, want := range map[string]bool{"": false, BossName: false, "owner": true} {
			q := givenApproval{Ask: 9, Hold: "tier T3 is above T2; the owner merges", At: time.Now(), By: by}
			if q.renews(judge) != want {
				t.Errorf("a tier approval by %q renews a judge HOLD approval: %v, want %v", by, !want, want)
			}
		}
	})
}

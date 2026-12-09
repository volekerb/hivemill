package hm

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// gateChange is a T3 change that hits only limit f (it changes the merge step): a hold the boss may settle.
var gateChange = map[string]string{"go/internal/hm/merge.go": "package hm\n"}

// newLimitHoldOf is newLimitHold for any change: a judged T3 run held for the limits the change hits, whose hold starts
// with prefix, and its open held question. The boss and the planner are agents.
func newLimitHoldOf(t *testing.T, change map[string]string, prefix string) *carryFixture {
	t.Helper()
	f := newT3(t, change)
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
	f.run.JudgeHead = f.run.Head
	f.run.Dispatched = time.Now().Add(-time.Hour).Format(time.RFC3339)
	f.r.Merge(f.run)
	if f.run.State != Held || !strings.HasPrefix(f.run.MergeHold, prefix) || len(f.merges) != 0 {
		t.Fatalf("state %s, hold %q, merges %d", f.run.State, f.run.MergeHold, len(f.merges))
	}
	putRuns(t, f.s, f.run)
	for _, name := range []string{BossName, PlannerName} {
		if err := f.s.AgentLive(name, name, name, "", "", "claude-opus-5-5", "sid-1", "/tmp", "{}"); err != nil {
			t.Fatal(err)
		}
	}
	a := openAsk(t, f.s)
	return &carryFixture{t3Fixture: f, approved: f.run.Head, ask: a.ID}
}

func (c *carryFixture) alertLog(t *testing.T) string {
	t.Helper()
	b, _ := os.ReadFile(c.r.Env.AlertLog())
	return string(b)
}

func TestT3LimitRules(t *testing.T) {
	for hold, want := range map[string]bool{ // owner-only
		"T3 hard limits: f) go/internal/hm/merge.go: changes the merge step":                             false,
		"T3 hard limits: e) CI is not all green (red)":                                                   false,
		"T3 hard limits: e) CI is not all green (red); f) go/internal/hm/merguard.go: changes the guard": false,
		"T3 hard limits: a) roles/settings/zz.json.in: removes a deny rule":                              true,
		"T3 hard limits: f) x: y; b) go/internal/guard/zz_test.go: removes a test":                       true,
		"T3 hard limits: c) .github/workflows: removes the required check name X":                        true,
		"T3 hard limits: d) go/internal/guard/zz.go: changes the Go guard":                               true,
		// a "; e) " inside a why never hides the real rule
		"T3 hard limits: a) roles/zz.json: why; e) forged": true,
		// a "; " inside a why adds a piece with no rule: skipped
		"T3 hard limits: f) go/internal/hm/merge.go: one; two": false,
		"T3 hard limits: g) a rule this binary does not know":  true,
		"T3 hard limits: guard path":                           true, // no rule letter: fail closed
		"T3 hard limits: ":                                     true,
		"tier T3 is above T2; the owner merges":                true,
	} {
		if got := t3OwnerOnly(hold); got != want {
			t.Errorf("%q: owner-only %v, want %v", hold, got, want)
		}
	}
	if rules, ok := t3LimitRules("T3 hard limits: e) x; f) y: z"); !ok || strings.Join(rules, "") != "ef" {
		t.Fatalf("rules %v %v", rules, ok)
	}
}

func TestBossAnswerSettlesT3LimitOfRuleF(t *testing.T) {
	t.Parallel()
	c := newLimitHoldOf(t, gateChange, "T3 hard limits: f)")
	c.answer(t, BossName, "approved, the merge step change is the task itself")
	c.r.checkHeld(c.run)
	if c.run.State != Merging || c.run.HeldApproval == nil || c.run.HeldApproval.Head != c.approved {
		t.Fatalf("state %s, approval %+v: the boss's approval of a rule f hold was not read", c.run.State, c.run.HeldApproval)
	}
	c.r.Merge(c.run)
	if c.run.State != Merged || len(c.merges) != 1 || c.run.Unattended {
		t.Fatalf("state %s, hold %q, merges %d, unattended %v", c.run.State, c.run.MergeHold, len(c.merges), c.run.Unattended)
	}

	// the planner still cannot settle a T3 hard limit, also of rule f: its answer opens the question again
	p := newLimitHoldOf(t, gateChange, "T3 hard limits: f)")
	p.answer(t, PlannerName, "approved")
	p.r.checkHeld(p.run)
	if p.run.State != Held || p.run.HeldApproval != nil {
		t.Fatalf("state %s: the planner settled a T3 hard-limit hold", p.run.State)
	}
	if a, err := p.s.Ask(p.ask); err != nil || a.Status != "open" {
		t.Fatalf("question %+v %v, want open again for the owner", a, err)
	}

	// a boss answer on a rule b hold (guard tests) stays the owner's
	b := newLimitHold(t)
	b.answer(t, BossName, "approved")
	b.r.checkHeld(b.run)
	if b.run.State != Held || b.run.HeldApproval != nil {
		t.Fatalf("state %s: the boss settled a rule b hold", b.run.State)
	}
	if a, err := b.s.Ask(b.ask); err != nil || a.Status != "open" {
		t.Fatalf("question %+v %v, want open again for the owner", a, err)
	}
}

func TestBossMergeTaskOwnDecision(t *testing.T) {
	t.Parallel()
	merged := func(t *testing.T, c *carryFixture, run *Run) {
		t.Helper()
		if run.State != Merged || len(c.merges) != 1 || run.Unattended {
			t.Fatalf("state %s, hold %q, merges %d, unattended %v", run.State, run.MergeHold, len(c.merges), run.Unattended)
		}
		ev := c.events(t, "run.merged")
		if len(ev) != 1 || ev[0].Data["by"] != BossName || ev[0].Data["reason"] != "evidence checked" {
			t.Fatalf("run.merged events %+v", ev)
		}
		dec := c.events(t, "boss.decision")
		if len(dec) != 1 || dec[0].Data["command"] != "merge" || dec[0].Data["reason"] != "evidence checked" || dec[0].Role != BossName || dec[0].TaskID != run.Task {
			t.Fatalf("boss.decision events %+v", dec)
		}
		if log := c.alertLog(t); !strings.Contains(log, "hivemill-boss-decision: boss merged "+run.Task+" (#1 at ") || strings.Contains(log, "hivemill-boss-answer") {
			t.Fatalf("alerts %q", log)
		}
		answered, _ := c.s.Asks("answered")
		ok := false
		for _, a := range answered {
			ok = ok || (a.AnsweredBy == BossName && strings.HasPrefix(a.Answer, "approved (boss decision): evidence checked"))
		}
		if !ok {
			t.Fatalf("no held question answered by the boss: %+v", answered)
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
		if len(c.events(t, "boss.decision")) != 0 {
			t.Fatal("a refused boss merge was recorded as a decision")
		}
	}
	boss := func(c *carryFixture, reason string) (*Run, error) {
		c.r.Env.Actor, c.r.OwnerWords = BossName, ""
		return c.r.BossMergeTask(c.run.Task, reason)
	}

	t.Run("T3 hard limit of rule f merges", func(t *testing.T) {
		c := newLimitHoldOf(t, gateChange, "T3 hard limits: f)")
		run, err := boss(c, "evidence checked")
		if err != nil {
			t.Fatal(err)
		}
		merged(t, c, run)
	})
	t.Run("tier hold merges", func(t *testing.T) {
		f := newT3(t, t3Clean)
		f.run.State, f.run.JudgeHead, f.run.MergeHold = Held, f.run.Head, "tier T3 is above "+MaxMechTier+"; the owner merges"
		f.run.Dispatched = time.Now().Add(-time.Hour).Format(time.RFC3339)
		putRuns(t, f.s, f.run)
		f.r.fileHeldAsk(f.s, f.run, f.run.MergeHold)
		if err := f.s.AgentLive(BossName, BossName, BossName, "", "", "claude-opus-5-5", "sid-1", "/tmp", "{}"); err != nil {
			t.Fatal(err)
		}
		c := &carryFixture{t3Fixture: f, approved: f.run.Head}
		run, err := boss(c, "evidence checked")
		if err != nil {
			t.Fatal(err)
		}
		merged(t, c, run)
		if run.TierApproved != c.approved {
			t.Fatalf("tier approved %q", run.TierApproved)
		}
	})
	t.Run("rules a-d are the owner's", func(t *testing.T) {
		c := newLimitHold(t) // rule b: a guard test
		if err := c.s.AgentLive(BossName, BossName, BossName, "", "", "claude-opus-5-5", "sid-1", "/tmp", "{}"); err != nil {
			t.Fatal(err)
		}
		_, err := boss(c, "evidence checked")
		refused(t, c, err, "rules a-d")
		// an unreadable hold fails closed
		c.run.MergeHold = "T3 hard limits: guard path"
		putRuns(t, c.s, c.run)
		_, err = boss(c, "evidence checked")
		refused(t, c, err, "rules a-d")
	})
	t.Run("judge HOLD is the owner's", func(t *testing.T) {
		f := newT3(t, t3Clean)
		f.run.State, f.run.JudgeHead, f.run.MergeHold = Held, f.run.Head, "judge HOLD: check the error text"
		f.run.Dispatched = time.Now().Add(-time.Hour).Format(time.RFC3339)
		putRuns(t, f.s, f.run)
		if err := f.s.Verdict(f.run.Task, f.run.PRURL, f.run.Head, "fail", "HOLD", "judge"); err != nil {
			t.Fatal(err)
		}
		f.r.fileHeldAsk(f.s, f.run, f.run.MergeHold)
		if err := f.s.AgentLive(BossName, BossName, BossName, "", "", "claude-opus-5-5", "sid-1", "/tmp", "{}"); err != nil {
			t.Fatal(err)
		}
		c := &carryFixture{t3Fixture: f, approved: f.run.Head}
		_, err := boss(c, "evidence checked")
		refused(t, c, err, "judge HOLD")
	})
	t.Run("a reason is required", func(t *testing.T) {
		c := newLimitHoldOf(t, gateChange, "T3 hard limits: f)")
		_, err := boss(c, "  ")
		refused(t, c, err, "--reason")
	})
	t.Run("the planner and other agents are refused", func(t *testing.T) {
		c := newLimitHoldOf(t, gateChange, "T3 hard limits: f)")
		for _, actor := range []string{PlannerName, "director", "", "owner"} {
			c.r.Env.Actor = actor
			_, err := c.r.BossMergeTask(c.run.Task, "evidence checked")
			refused(t, c, err, "boss's own decision")
		}
	})
}

func TestStoppedOwnerHoldRetryRestoresHold(t *testing.T) {
	t.Parallel()
	for _, who := range []string{BossName, PlannerName, ""} {
		t.Run("by "+or(who, "owner"), func(t *testing.T) {
			c := newLimitHoldOf(t, gateChange, "T3 hard limits: f)")
			c.answer(t, BossName, "approved, checked the evidence") // the boss approved it, then stopped it
			c.r.Env.Actor = BossName
			if err := c.r.Stop(c.run.Task); err != nil {
				t.Fatal(err)
			}
			stopped, _ := c.s.Run(c.run.Task)
			if stopped.State != Cancelled || !stoppedOwnerHold(stopped) {
				t.Fatalf("stopped run %+v", stopped)
			}
			c.r.Env.Actor = who
			out, err := c.r.Retry(c.run.Task, "bring it back")
			if err != nil || !strings.Contains(out, "held again") {
				t.Fatalf("retry: %q %v", out, err)
			}
			run, _ := c.s.Run(c.run.Task)
			if run.State != Held || run.HeldStop || run.MergeHold != stopped.MergeHold || run.JudgeHead != c.approved || run.PRURL != stopped.PRURL ||
				run.Round != stopped.Round || run.Ended != "" {
				t.Fatalf("restored run %+v", run)
			}
			if task, _ := c.s.Task(run.Task); task.Status != "blocked" {
				t.Fatalf("task status %q, want blocked (no new session)", task.Status)
			}
			if n := len(c.events(t, "boss.decision")); (n == 1) != (who == BossName) {
				t.Fatalf("%d boss.decision events for %q", n, who)
			}
			// the approval given before the stop merges it on the next pass
			c.r.Env.Actor = ""
			c.r.checkHeld(run)
			if run.State != Merging {
				t.Fatalf("state %s, hold %q: the approval was not applied", run.State, run.MergeHold)
			}
			c.r.Merge(run)
			if run.State != Merged || len(c.merges) != 1 {
				t.Fatalf("state %s, hold %q, merges %d", run.State, run.MergeHold, len(c.merges))
			}
		})
	}
	t.Run("a question the stop withdrew is asked again", func(t *testing.T) {
		c := newLimitHoldOf(t, gateChange, "T3 hard limits: f)")
		if err := c.r.Stop(c.run.Task); err != nil {
			t.Fatal(err)
		}
		c.r.syncHeldAsks()
		if a, _ := c.s.Ask(c.ask); a.Status != "withdrawn" {
			t.Fatalf("question %+v, want withdrawn by the sync", a)
		}
		if _, err := c.r.Retry(c.run.Task, ""); err != nil {
			t.Fatal(err)
		}
		run, _ := c.s.Run(c.run.Task)
		open, _ := c.s.Asks("open")
		if run.State != Held || len(open) != 1 || open[0].Ref != heldRef(run) {
			t.Fatalf("state %s, open questions %+v", run.State, open)
		}
		// and the boss merges it on its own
		c.r.Env.Actor = BossName
		merged, err := c.r.BossMergeTask(run.Task, "evidence checked")
		if err != nil || merged.State != Merged || len(c.merges) != 1 {
			t.Fatalf("boss merge after restore: %+v %v", merged, err)
		}
	})
	t.Run("a boss merge restores a stopped hold first", func(t *testing.T) {
		c := newLimitHoldOf(t, gateChange, "T3 hard limits: f)")
		if err := c.r.Stop(c.run.Task); err != nil {
			t.Fatal(err)
		}
		c.r.Env.Actor = BossName
		run, err := c.r.BossMergeTask(c.run.Task, "evidence checked")
		if err != nil || run.State != Merged || len(c.merges) != 1 {
			t.Fatalf("boss merge of a stopped hold: %+v %v", run, err)
		}
	})
	t.Run("other agents still ask the owner", func(t *testing.T) {
		c := newLimitHoldOf(t, gateChange, "T3 hard limits: f)")
		if err := c.r.Stop(c.run.Task); err != nil {
			t.Fatal(err)
		}
		if err := c.s.AgentLive("director", "director", "", "", "", "claude-opus-5-5", "sid-2", "/tmp", "{}"); err != nil {
			t.Fatal(err)
		}
		c.r.Env.Actor = "director"
		if _, err := c.r.Retry(c.run.Task, ""); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "ask the owner") {
			t.Fatalf("director retry: %v", err)
		}
		if run, _ := c.s.Run(c.run.Task); run.State != Cancelled {
			t.Fatalf("state %s", run.State)
		}
	})
	t.Run("a closed PR is not restored", func(t *testing.T) {
		c := newLimitHoldOf(t, gateChange, "T3 hard limits: f)")
		if err := c.r.Stop(c.run.Task); err != nil {
			t.Fatal(err)
		}
		gh := c.r.Tools.GH
		c.r.Tools.GH = func(dir string, args ...string) (int, string, string) {
			rc, out, errs := gh(dir, args...)
			if rc == 0 && len(args) > 1 && args[0] == "pr" && args[1] == "view" {
				out = strings.Replace(out, `"state":"OPEN"`, `"state":"CLOSED"`, 1)
			}
			return rc, out, errs
		}
		if _, err := c.r.Retry(c.run.Task, ""); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "closed") {
			t.Fatalf("retry of a closed PR: %v", err)
		}
		if run, _ := c.s.Run(c.run.Task); run.State != Cancelled {
			t.Fatalf("state %s", run.State)
		}
	})
}

func TestBossTaskBudgetUpToCeiling(t *testing.T) {
	r, s := testRunner(t, BossName)
	if err := s.AgentLive(BossName, BossName, BossName, "", "", "claude-opus-5-5", "sid-1", "/tmp", "{}"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCfg("boss_budget_max_usd", "30"); err != nil { // the owner's ceiling (the default is 40)
		t.Fatal(err)
	}
	r.BossReason = "the task needs a bigger session"
	if err := r.SetTaskBudget("T-0001", 31); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "boss_budget_max_usd") {
		t.Fatalf("above the ceiling: %v", err)
	}
	if err := r.SetTaskBudget("T-0001", 30); err != nil {
		t.Fatal(err)
	}
	if line := r.TaskBudgetLine("T-0001"); !strings.Contains(line, "$30.00 per-task, set by boss, reason: \"the task needs a bigger session\"") {
		t.Fatal(line)
	}
	r.BossReason = ""
	if err := r.SetTaskBudget("T-0001", 31); !errors.Is(err, ErrRefused) {
		t.Fatalf("no reason: %v", err)
	}
	if err := s.SetCfg("boss_budget_max_usd", "off"); err != nil {
		t.Fatal(err)
	}
	r.BossReason = "x"
	if err := r.SetTaskBudget("T-0001", 29); !errors.Is(err, ErrRefused) {
		t.Fatalf("ceiling off: %v", err)
	}
	for v, ok := range map[string]bool{"18": true, "30": true, "30.01": false, "off": false, "0": false, "-1": false, "NaN": false, "Inf": false} {
		_ = s.SetCfg("boss_budget_max_usd", "30")
		_ = s.SetCfg("task_budget_usd", "5")
		if got := r.BossBudgetWhy("task_budget_usd", v) == ""; got != ok {
			t.Errorf("task_budget_usd %s: allowed %v, want %v", v, got, ok)
		}
	}
	_ = s.SetCfg("task_budget_usd", "50") // the owner set it high: lowering is always allowed
	if why := r.BossBudgetWhy("task_budget_usd", "40"); why != "" {
		t.Fatalf("lowering refused: %s", why)
	}
}

package hm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// limitChange deletes a guard test file: a T3 change with hard limit b, which t3_auto_merge holds for the owner after a
// judge pass.
var limitChange = map[string]string{"go/internal/guard/zz_test.go": ""}

// newLimitHold is a T3 run that the merge held for its hard limits after a pass verdict, with the owner's held question
// open. Each fixture owns its database, worktree, remote and tool closures; the tests can run in parallel.
// Its fake GitHub reports the branch head in the origin, so a refresh moves the PR as it would on GitHub.
func newLimitHold(t *testing.T) *carryFixture {
	t.Helper()
	f := newT3(t, limitChange)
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
		if f.ci == "PENDING" { // the gate is running on the head
			pr["statusCheckRollup"] = []map[string]any{{"__typename": "CheckRun", "name": f.check, "status": "IN_PROGRESS", "conclusion": ""}}
		}
		b, _ := json.Marshal(pr)
		return 0, string(b), ""
	}
	f.run.JudgeHead = f.run.Head
	f.run.Dispatched = time.Now().Add(-time.Hour).Format(time.RFC3339)
	f.r.Merge(f.run)
	if f.run.State != Held || !strings.HasPrefix(f.run.MergeHold, "T3 hard limits: b)") || len(f.merges) != 0 {
		t.Fatalf("state %s, hold %q, merges %d", f.run.State, f.run.MergeHold, len(f.merges))
	}
	if v, _, _ := f.s.LaneVerdict(f.run.Task, f.run.Head); v != "pass" {
		t.Fatalf("verdict %q, want the judge's pass", v)
	}
	putRuns(t, f.s, f.run) // the runner's record: an approval is recorded at the judged head it holds
	a := openAsk(t, f.s)
	return &carryFixture{t3Fixture: f, approved: f.run.Head, ask: a.ID}
}

// answer closes the held question as by.
func (c *carryFixture) answer(t *testing.T, by, text string) {
	t.Helper()
	c.r.Env.Actor = "" // the owner answers
	if err := c.r.AskClose(c.ask, true, text); err != nil {
		t.Fatal(err)
	}
	if by != "owner" {
		if _, err := c.s.db.Exec(`UPDATE hm_asks SET answered_by=? WHERE id=?`, by, c.ask); err != nil {
			t.Fatal(err)
		}
	}
}

func (c *carryFixture) originHead(t *testing.T) string {
	t.Helper()
	return sh(t, filepath.Join(filepath.Dir(c.run.Worktree), "origin.git"), "rev-parse", c.run.Branch)
}

func TestT3HoldAfterPassReadsApproval(t *testing.T) {
	t.Parallel()
	c := newLimitHold(t)
	c.answer(t, "owner", "approved, merge")
	c.r.checkHeld(c.run)
	if c.run.State != Merging || c.run.HeldApproval == nil || c.run.HeldApproval.Head != c.approved {
		t.Fatalf("state %s, approval %+v: the owner's approval of a hold after a pass was not read", c.run.State, c.run.HeldApproval)
	}
	c.r.Merge(c.run)
	if c.run.State != Merged || len(c.merges) != 1 || c.run.Unattended {
		t.Fatalf("state %s, hold %q, merges %d, unattended %v", c.run.State, c.run.MergeHold, len(c.merges), c.run.Unattended)
	}

	// the planner still cannot settle it: its answer opens the question again for the owner
	p := newLimitHold(t)
	p.answer(t, PlannerName, "approved")
	p.r.checkHeld(p.run)
	if p.run.State != Held || p.run.HeldApproval != nil {
		t.Fatalf("state %s: the planner settled a T3 hard-limit hold", p.run.State)
	}
	if a, err := p.s.Ask(p.ask); err != nil || a.Status != "open" {
		t.Fatalf("question %+v %v, want open again for the owner", a, err)
	}
}

func TestApprovedHeldRunRefreshesAndMerges(t *testing.T) {
	t.Parallel()
	c := newLimitHold(t)
	c.answer(t, "owner", "approved, merge")
	c.mainCommit(t, "zz-main.md", "main moved\n") // a file the PR does not touch
	c.r.checkHeld(c.run)
	if c.run.State != Merging {
		t.Fatalf("state %s, hold %q: approval not accepted", c.run.State, c.run.MergeHold)
	}
	c.r.Merge(c.run) // behind main: refresh
	refreshed := c.originHead(t)
	if refreshed == c.approved || c.run.Head != refreshed || c.run.Refreshes != 1 || c.run.State != Merging || len(c.merges) != 0 {
		t.Fatalf("refresh: head %s, origin %s, refreshes %d, state %s, merges %d", c.run.Head, refreshed, c.run.Refreshes, c.run.State, len(c.merges))
	}
	ev := c.events(t, "run.refreshed")
	if len(ev) != 1 || ev[0].Data["from"] != c.approved || ev[0].Data["head"] != refreshed || ev[0].Data["why"] != "approved held run" {
		t.Fatalf("run.refreshed events %+v", ev)
	}
	// the gate runs again on the new head: no merge while it is pending
	c.ci = "PENDING"
	c.r.Merge(c.run)
	if c.run.State != Merging || len(c.merges) != 0 {
		t.Fatalf("merged before the gate passed on the refreshed head: state %s, hold %q, merges %d", c.run.State, c.run.MergeHold, len(c.merges))
	}
	c.ci = "SUCCESS"
	c.r.Merge(c.run)
	if c.run.State != Merged || len(c.merges) != 1 || c.run.Unattended {
		t.Fatalf("state %s, hold %q, merges %d", c.run.State, c.run.MergeHold, len(c.merges))
	}
	if got := c.merges[0][len(c.merges[0])-1]; got != refreshed {
		t.Fatalf("merged head %s, want the refreshed %s", got, refreshed)
	}
	ap := c.events(t, "run.approved")
	last := ap[len(ap)-1]
	if last.Data["approved_head"] != c.approved || last.Data["head"] != refreshed || last.Data["why"] != "carried over: main merge only" {
		t.Fatalf("run.approved events %+v", ap)
	}
	if a, _ := c.s.Ask(c.ask); a.ApprovedHead != refreshed {
		t.Fatalf("the approval stays at %s, want carried to %s", a.ApprovedHead, refreshed)
	}
}

func TestApprovedHeldRunRefreshConflictAsksAgain(t *testing.T) {
	t.Parallel()
	c := newLimitHold(t)
	c.answer(t, "owner", "approved, merge")
	c.mainCommit(t, "go/internal/guard/zz_test.go", "package guard\n\n// main changed the file the PR deletes\n")
	c.r.checkHeld(c.run)
	if c.run.State != Merging {
		t.Fatalf("state %s: approval not accepted", c.run.State)
	}
	c.r.Merge(c.run)
	if c.run.State != Held || c.run.HeldApproval != nil || len(c.merges) != 0 || c.originHead(t) != c.approved {
		t.Fatalf("state %s, hold %q, approval %+v, merges %d", c.run.State, c.run.MergeHold, c.run.HeldApproval, len(c.merges))
	}
	if c.run.Agent != "" || len(c.events(t, "run.refreshed")) != 0 {
		t.Fatalf("a conflicting approved run got a session %q or a refresh", c.run.Agent)
	}
	if a, _ := c.s.Ask(c.ask); !strings.HasPrefix(a.Ref, "superseded:") {
		t.Fatalf("old approval still stands: %+v", a)
	}
	fresh := openAsk(t, c.s)
	if fresh.Ref != heldRef(c.run) || !strings.Contains(fresh.Question, c.run.MergeHold) || !strings.Contains(fresh.Question, "Held again after your approval: ") {
		t.Fatalf("fresh question %+v for hold %q", fresh, c.run.MergeHold)
	}
	// the old answer does not approve the run again
	c.r.checkHeld(c.run)
	if c.run.State != Held {
		t.Fatalf("state %s: the superseded approval was used", c.run.State)
	}
}

func TestUnapprovedHeldRunNotRefreshed(t *testing.T) {
	t.Parallel()
	for _, by := range []string{"", PlannerName, BossName} {
		c := newLimitHold(t)
		if by != "" {
			c.answer(t, by, "approved")
		}
		c.mainCommit(t, "zz-main.md", "main moved\n")
		for range 2 {
			c.r.checkHeld(c.run)
		}
		if c.run.State != Held || c.run.HeldApproval != nil || c.originHead(t) != c.approved || c.run.Refreshes != 0 || c.run.Agent != "" {
			t.Fatalf("answered by %q: state %s, origin %s, refreshes %d, agent %q", by, c.run.State, c.originHead(t), c.run.Refreshes, c.run.Agent)
		}
		if len(c.events(t, "run.refreshed")) != 0 || len(c.events(t, "pr.refreshed")) != 0 {
			t.Fatalf("answered by %q: an unapproved held run was refreshed", by)
		}
	}
}

func TestApprovedHeldRunRefreshLimitAsksAgain(t *testing.T) {
	t.Parallel()
	c := newLimitHold(t)
	c.answer(t, "owner", "approved, merge")
	c.mainCommit(t, "zz-main.md", "main moved\n")
	c.r.checkHeld(c.run)
	c.run.Refreshes = 4 // merge_refresh_max
	c.r.Merge(c.run)
	if c.run.State != Held || !strings.HasPrefix(c.run.MergeHold, "refresh limit reached") || c.run.HeldApproval != nil || c.originHead(t) != c.approved {
		t.Fatalf("state %s, hold %q, origin %s", c.run.State, c.run.MergeHold, c.originHead(t))
	}
	if a, _ := c.s.Ask(c.ask); !strings.HasPrefix(a.Ref, "superseded:") {
		t.Fatalf("old approval still stands: %+v", a)
	}
	if fresh := openAsk(t, c.s); !strings.Contains(fresh.Question, c.run.MergeHold) {
		t.Fatalf("fresh question %+v for hold %q", fresh, c.run.MergeHold)
	}
}

func TestApprovedHeldRunHeadMovedIsJudgedAgain(t *testing.T) {
	t.Parallel()
	c := newLimitHold(t)
	c.answer(t, "owner", "approved, merge")
	c.r.checkHeld(c.run)
	if c.run.State != Merging {
		t.Fatalf("state %s: approval not accepted", c.run.State)
	}
	sh(t, c.run.Worktree, "commit", "-q", "--allow-empty", "-m", "a push by another hand")
	sh(t, c.run.Worktree, "push", "-q", "origin", "HEAD:"+c.run.Branch)
	c.r.Merge(c.run)
	if c.run.State != Gated || c.run.HeldApproval != nil || c.run.Head != c.originHead(t) || len(c.merges) != 0 || c.run.Agent != "" {
		t.Fatalf("state %s, approval %+v, head %s, merges %d, agent %q", c.run.State, c.run.HeldApproval, c.run.Head, len(c.merges), c.run.Agent)
	}
	if a, _ := c.s.Ask(c.ask); !strings.HasPrefix(a.Ref, "superseded:") {
		t.Fatalf("the approval of the old head still stands: %+v", a)
	}
}

func TestApprovedHeldRunRefreshFailureRetriesOnce(t *testing.T) {
	t.Parallel()
	c := newLimitHold(t)
	c.answer(t, "owner", "approved, merge")
	c.mainCommit(t, "zz-main.md", "main moved\n")
	c.r.checkHeld(c.run)
	lock := sh(t, c.run.coordWT(), "rev-parse", "--git-path", "index.lock") // a lock left by a dead git
	if !filepath.IsAbs(lock) {
		lock = filepath.Join(c.run.coordWT(), lock)
	}
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c.r.Merge(c.run) // a failed merge that is no conflict: the approval stays for one more try
	if c.run.State != Merging || c.run.HeldApproval == nil || !strings.HasPrefix(c.run.MergeHold, "refresh failed") {
		t.Fatalf("state %s, hold %q, approval %+v", c.run.State, c.run.MergeHold, c.run.HeldApproval)
	}
	c.r.Merge(c.run) // the same failure again: the owner decides
	if c.run.State != Held || c.run.HeldApproval != nil || c.originHead(t) != c.approved {
		t.Fatalf("state %s, hold %q, approval %+v", c.run.State, c.run.MergeHold, c.run.HeldApproval)
	}
	if fresh := openAsk(t, c.s); !strings.Contains(fresh.Question, "Approving again does not merge it") {
		t.Fatalf("fresh question %+v", fresh)
	}
}

func TestApprovedRunNewHoldRetiresPriorQuestion(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"judge", "gate"} {
		t.Run(kind, func(t *testing.T) {
			c := newLimitHold(t)
			c.answer(t, "owner", "approved, merge")
			c.r.checkHeld(c.run)
			if c.run.HeldApproval == nil {
				t.Fatal("approval not accepted")
			}
			if kind == "judge" {
				c.run.Verdicts = []Verdict{{Verdict: VerdictHold, Reasons: []string{"missing regression proof"}}}
				c.r.judged(c.run)
			} else {
				c.run.LocalCI = &LocalCI{Head: c.run.Head, TimedOut: true}
				c.r.holdGateTimeout(c.run)
			}
			if c.run.State != Held || c.run.HeldApproval != nil || len(c.merges) != 0 {
				t.Fatalf("new hold retained approval or merged: %+v", c.run)
			}
			old, err := c.s.Ask(c.ask)
			if err != nil || !strings.HasPrefix(old.Ref, "superseded:") {
				t.Fatalf("prior approval still stands: %+v %v", old, err)
			}
			fresh := openAsk(t, c.s)
			if fresh.Ref != heldRef(c.run) || !strings.Contains(fresh.Question, c.run.MergeHold) {
				t.Fatalf("new hold missing from inbox: %+v", fresh)
			}
		})
	}
}

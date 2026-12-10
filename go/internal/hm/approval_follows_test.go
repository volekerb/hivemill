package hm

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// guardChange edits an existing guard test case: limit b of the T3 hard limits, which only the owner settles (a change
// to Go guard source alone is rule g, which the boss settles too).
var guardChange = map[string]string{"go/internal/guard/zz_test.go": "package guard\n\nfunc TestZZ(t *testing.T) {\n\tcheck(\"zz edited\")\n}\n"}

// newTierLimitHold is a T3 run with t3_auto_merge off, so that the tier holds it first and, once the owner approved
// the tier, the hard limit holds it. The fake GitHub reports the branch head of the origin, as a refresh moves it.
func newTierLimitHold(t *testing.T) *carryFixture {
	t.Helper()
	f := newT3(t, guardChange)
	if err := f.s.SetCfg("t3_auto_merge", "off"); err != nil {
		t.Fatal(err)
	}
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
	if f.run.State != Held || !tierHoldReason(f.run.MergeHold) || len(f.merges) != 0 {
		t.Fatalf("state %s, hold %q, merges %d: want the tier hold", f.run.State, f.run.MergeHold, len(f.merges))
	}
	putRuns(t, f.s, f.run)
	f.r.syncHeldAsks()
	return &carryFixture{t3Fixture: f, approved: f.run.Head, ask: openAsk(t, f.s).ID}
}

// nonStrictBase makes the fake GitHub report a base whose protection does not require an up-to-date branch.
func nonStrictBase(f *t3Fixture, strict bool) {
	gh := f.r.Tools.GH
	f.r.Tools.GH = func(dir string, args ...string) (int, string, string) {
		if len(args) > 1 && args[0] == "api" {
			switch {
			case strings.HasSuffix(args[1], "/protection"):
				return 0, strconvBool(strict), ""
			case slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "/rules/branches/") }):
				return 0, "[[]]", ""
			}
		}
		return gh(dir, args...)
	}
}

func strconvBool(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// The T-2406 sequence: a T3 run held for its tier, approved; held again for the hard limit d, approved; main moves
// and the runner refreshes the PR, more than once. The owner is asked twice in all, never again for the refreshed heads.
func TestApprovalFollowsRefreshedHeads(t *testing.T) {
	t.Parallel()
	c := newTierLimitHold(t)
	c.answer(t, "owner", "approved")
	c.r.checkHeld(c.run)
	if c.run.State != Merging || c.run.TierApproved != c.approved {
		t.Fatalf("state %s, tier approval %q: the tier approval was not read", c.run.State, c.run.TierApproved)
	}
	c.r.Merge(c.run) // the hard limit holds it, as T-2406's guard hold, now rule b
	if c.run.State != Held || !strings.HasPrefix(c.run.MergeHold, "T3 hard limits: b) go/internal/guard/zz_test.go: removes or edits 1 test case line(s)") {
		t.Fatalf("state %s, hold %q: want the limit hold", c.run.State, c.run.MergeHold)
	}
	putRuns(t, c.s, c.run)
	c.r.syncHeldAsks()
	c.ask = openAsk(t, c.s).ID
	c.answer(t, "owner", "approved")
	c.r.checkHeld(c.run)
	if c.run.State != Merging || c.run.HeldApproval == nil {
		t.Fatalf("state %s, approval %+v: the limit approval was not read", c.run.State, c.run.HeldApproval)
	}
	asked := len(c.asks(t))
	for i := 1; i <= 3; i++ { // each refresh makes a new head
		c.mainCommit(t, "zz-main"+strings.Repeat("x", i)+".md", "main moved\n")
		c.r.Merge(c.run)
		if c.run.State != Merging || c.run.Refreshes != i || c.run.Head != c.originHead(t) || len(c.merges) != 0 {
			t.Fatalf("refresh %d: state %s (%s), refreshes %d, merges %d", i, c.run.State, c.run.MergeHold, c.run.Refreshes, len(c.merges))
		}
	}
	c.r.Merge(c.run) // the checks are green on the refreshed head
	if c.run.State != Merged || len(c.merges) != 1 || c.merges[0][len(c.merges[0])-1] != c.originHead(t) {
		t.Fatalf("state %s, hold %q, merges %v: the approvals did not follow the refreshed head", c.run.State, c.run.MergeHold, c.merges)
	}
	if n := len(c.asks(t)); n != asked {
		t.Fatalf("%d questions after the approvals, want no new one", n-asked)
	}
}

// A refreshed head with another own diff is a different change: the tier approval does not follow it.
func TestTierApprovalDoesNotFollowOwnChange(t *testing.T) {
	t.Parallel()
	c := newTierLimitHold(t)
	c.answer(t, "owner", "approved")
	c.r.checkHeld(c.run)
	if c.run.State != Merging {
		t.Fatalf("state %s", c.run.State)
	}
	c.write(t, "go/internal/guard/zz_guard.go", "package guard\n\n// changed again\n")
	sh(t, c.run.Worktree, "commit", "-q", "-am", "another hand")
	sh(t, c.run.Worktree, "push", "-q", "origin", "HEAD:"+c.run.Branch)
	if err := c.s.Verdict(c.run.Task, c.run.PRURL, c.originHead(t), "pass", "MERGE", "judge"); err != nil {
		t.Fatal(err)
	}
	c.run.Head, c.run.JudgeHead = c.originHead(t), c.originHead(t)
	c.r.Merge(c.run)
	if c.run.State == Merged || c.run.TierApproved != c.approved || len(c.merges) != 0 {
		t.Fatalf("state %s (%s), approval %q, merges %d: a changed diff was carried under the old tier approval", c.run.State, c.run.MergeHold, c.run.TierApproved, len(c.merges))
	}
}

func (c *carryFixture) asks(t *testing.T) []Ask {
	t.Helper()
	var out []Ask
	for _, st := range []string{"open", "answered"} {
		a, err := c.s.Asks(st)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, a...)
	}
	return out
}

// At merge_refresh_max a head that merges cleanly into a moved main, though main changed a file the PR also changes
// (so stale_policy behind_ok does not apply), merges behind main: no owner hold, no further refresh.
func TestRefreshLimitMergesCleanHead(t *testing.T) {
	t.Parallel()
	lines := func(first, last string) string {
		return first + strings.Repeat("// pad\n", 20) + last
	}
	base := maps.Clone(t3Base)
	base["go/internal/shlex/zz.go"] = lines("package shlex\n", "// end\n")
	f := newT3On(t, base, map[string]string{"go/internal/shlex/zz.go": lines("package shlex // pr\n", "// end\n")})
	nonStrictBase(f, false)
	f.run.JudgeHead, f.run.Refreshes = f.run.Head, 4 // merge_refresh_max
	wt := f.run.Worktree
	sh(t, wt, "checkout", "-q", "main")
	if err := os.WriteFile(filepath.Join(wt, "go/internal/shlex/zz.go"), []byte(lines("package shlex\n", "// end of main\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	sh(t, wt, "commit", "-q", "-am", "main edits the same file")
	sh(t, wt, "push", "-q", "origin", "main")
	sh(t, wt, "checkout", "-q", f.run.Branch)
	head := f.run.Head
	f.r.Merge(f.run)
	if f.run.State != Merged || len(f.merges) != 1 || f.run.Refreshes != 4 || f.merges[0][len(f.merges[0])-1] != head {
		t.Fatalf("state %s, hold %q, merges %v, refreshes %d", f.run.State, f.run.MergeHold, f.merges, f.run.Refreshes)
	}
	if len(f.events(t, "run.refresh_limit_merge")) != 1 {
		t.Fatalf("no run.refresh_limit_merge event")
	}
}

// Where a merge behind main is impossible (strict protection) the run refreshes on: never an owner hold.
func TestRefreshLimitNeverHoldsForOwner(t *testing.T) {
	t.Parallel()
	c := newLimitHold(t)
	nonStrictBase(c.t3Fixture, true)
	c.answer(t, "owner", "approved, merge")
	c.mainCommit(t, "zz-main.md", "main moved\n")
	c.r.checkHeld(c.run)
	c.run.Refreshes = 4
	c.r.Merge(c.run)
	if c.run.State != Merging || strings.Contains(c.run.MergeHold, "owner merges") || c.run.Refreshes != 5 || c.originHead(t) == c.approved {
		t.Fatalf("state %s, hold %q, refreshes %d", c.run.State, c.run.MergeHold, c.run.Refreshes)
	}
}

// A conflict at the limit goes to the coder, not the owner.
func TestRefreshLimitConflictGoesToCoder(t *testing.T) {
	t.Parallel()
	f := newT3(t, t3Clean)
	f.run.JudgeHead, f.run.Refreshes = f.run.Head, 4
	wt := f.run.Worktree
	sh(t, wt, "checkout", "-q", "main")
	if err := os.WriteFile(filepath.Join(wt, "go/internal/shlex/zz.go"), []byte("package shlex\n\n// main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sh(t, wt, "commit", "-q", "-am", "main conflicts")
	sh(t, wt, "push", "-q", "origin", "main")
	sh(t, wt, "checkout", "-q", f.run.Branch)
	f.r.Merge(f.run)
	if f.run.State == Held || strings.Contains(f.run.MergeHold, "owner merges") || len(f.merges) != 0 {
		t.Fatalf("state %s, hold %q, merges %d", f.run.State, f.run.MergeHold, len(f.merges))
	}
}

// A run an older build held at the refresh limit goes back to merging by itself.
func TestOldRefreshLimitHoldIsReleased(t *testing.T) {
	t.Parallel()
	c := newLimitHold(t)
	c.run.MergeHold = "refresh limit reached (4 successful refreshes); the owner merges"
	c.r.checkHeld(c.run)
	if c.run.State != Merging || c.run.MergeHold != "" {
		t.Fatalf("state %s, hold %q", c.run.State, c.run.MergeHold)
	}
}

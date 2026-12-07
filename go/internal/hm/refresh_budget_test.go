package hm

import (
	"strings"
	"testing"
)

func TestRefreshBudgetHoldsBeforeAnotherPush(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"", "1", "0", "-1", "invalid"} {
		t.Run("limit="+value, func(t *testing.T) {
			f := newT3(t, t3Clean)
			if value != "" {
				if err := f.s.SetCfg("merge_refresh_max", value); err != nil {
					t.Fatal(err)
				}
			}
			limit := 4
			if value == "1" {
				limit = 1
			}
			f.run.Refreshes = limit
			old := f.run.Head
			sh(t, f.run.Worktree, "checkout", "-q", "main")
			sh(t, f.run.Worktree, "commit", "-q", "--allow-empty", "-m", "new base")
			sh(t, f.run.Worktree, "push", "-q", "origin", "main")
			sh(t, f.run.Worktree, "checkout", "-q", f.run.Branch)
			f.r.Merge(f.run)
			if f.run.State != Held || !strings.Contains(f.run.MergeHold, "refresh limit") || !OwnerMerges(f.run.MergeHold) {
				t.Fatalf("state %s hold %q", f.run.State, f.run.MergeHold)
			}
			if f.run.Refreshes != limit || f.run.Head != old || sh(t, f.run.Worktree, "rev-parse", "origin/"+f.run.Branch) != old || len(f.merges) != 0 {
				t.Fatal("exhausted run refreshed or merged")
			}
		})
	}
}

func TestRefreshBudgetDoesNotBlockReadyMerge(t *testing.T) {
	t.Parallel()
	f := newT3(t, t3Clean)
	f.run.Refreshes = 4
	f.r.Merge(f.run)
	if f.run.State != Merged || len(f.merges) != 1 {
		t.Fatalf("state %s hold %q", f.run.State, f.run.MergeHold)
	}
}

package hm

import (
	"strings"
	"testing"
)

// Where a merge behind main is impossible (the fixture's protection is not known to be lax), an exhausted run is never
// held for the owner: it keeps refreshing, whatever merge_refresh_max reads (approval_follows_test.go covers the merge).
func TestRefreshBudgetNeverHoldsForOwner(t *testing.T) {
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
			sh(t, f.run.Worktree, "checkout", "-q", "main")
			sh(t, f.run.Worktree, "commit", "-q", "--allow-empty", "-m", "new base")
			sh(t, f.run.Worktree, "push", "-q", "origin", "main")
			sh(t, f.run.Worktree, "checkout", "-q", f.run.Branch)
			f.r.Merge(f.run)
			if f.run.State == Held || strings.Contains(f.run.MergeHold, "owner merges") || f.run.Refreshes != limit+1 || len(f.merges) != 0 {
				t.Fatalf("state %s hold %q refreshes %d", f.run.State, f.run.MergeHold, f.run.Refreshes)
			}
		})
	}
}

func TestRefreshBudgetDoesNotBlockReadyMerge(t *testing.T) {
	f := newT3(t, t3Clean)
	f.run.Refreshes = 4
	f.r.Merge(f.run)
	if f.run.State != Merged || len(f.merges) != 1 {
		t.Fatalf("state %s hold %q", f.run.State, f.run.MergeHold)
	}
}

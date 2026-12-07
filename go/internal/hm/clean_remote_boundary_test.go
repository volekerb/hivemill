package hm

import (
	"testing"
)

// Native clean owns local worktrees; it must not inherit the retired Python
// clean --remote-branch behavior. All Git operations use a temporary bare origin.
func TestCleanPreservesRemoteRefs(t *testing.T) {
	t.Parallel()
	for _, merged := range []bool{false, true} {
		name := "saved-on-origin"
		if merged {
			name = "merged-run"
		}
		t.Run(name, func(t *testing.T) {
			f := newCleanFix(t)
			if merged {
				if err := f.s.PutRun(&Run{Task: "T-0001", Goal: "G-001", State: Merged, Head: f.head, Worktree: f.wt}); err != nil {
					t.Fatal(err)
				}
			}
			// Include a PR head and a newer remote branch tip: cleanup may not discard either.
			zzGit(t, f.origin, "update-ref", "refs/pull/1/head", f.head)
			zzGit(t, f.repo, "fetch", "-q", "origin", "factory/t-0001")
			zzGit(t, f.repo, "checkout", "-q", "-b", "remote-newer", "FETCH_HEAD")
			zzGit(t, f.repo, "commit", "-q", "--allow-empty", "-m", "newer")
			zzGit(t, f.repo, "push", "-q", "origin", "HEAD:refs/heads/factory/t-0001")
			zzGit(t, f.repo, "checkout", "-q", "main")
			before := zzGit(t, f.origin, "for-each-ref", "--format=%(refname) %(objectname)")
			for _, dry := range []bool{true, false} {
				report := f.clean(t, dry)
				if exists(f.wt) != dry {
					t.Fatalf("dry=%t: wrong worktree state: %+v", dry, report)
				}
				if len(removedPaths(report, cleanWorktrees)) != 1 {
					t.Fatalf("cleanup did not exercise worktree removal: %+v", report)
				}
				if after := zzGit(t, f.origin, "for-each-ref", "--format=%(refname) %(objectname)"); after != before {
					t.Fatalf("dry=%t changed remote refs\nbefore:%s\nafter:%s", dry, before, after)
				}
			}
		})
	}
}

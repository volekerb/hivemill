package hm

import (
	"path/filepath"
	"testing"
)

func TestCleanRejectsForgedBaseRef(t *testing.T) {
	t.Parallel()
	for _, side := range []bool{false, true} {
		name := "head"
		if side {
			name = "side-branch"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCleanFix(t)
			if side {
				zzGit(t, f.wt, "checkout", "-q", "-b", "local-only")
			}
			zzWrite(t, filepath.Join(f.wt, "unpushed.txt"), "only here\n")
			zzGit(t, f.wt, "add", "unpushed.txt")
			zzGit(t, f.wt, "commit", "-q", "-m", "local work")
			zzGit(t, f.wt, "update-ref", "refs/remotes/origin/main", "HEAD")
			if side {
				zzGit(t, f.wt, "checkout", "-q", "factory/t-0001")
			}
			task, err := f.s.Task("T-0001")
			if err != nil {
				t.Fatal(err)
			}
			if _, why := f.r.worktreeSaved(f.wt, task, nil, false); why == "" {
				t.Fatal("forged tracking ref accepted as proof of saved work")
			}
		})
	}
}

func TestCleanBaseProofRequiresExactRemoteAnswer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, ref string
		rc        int
		saved     bool
	}{
		{"saved-on-base", "refs/heads/main", 0, true},
		{"different-ref", "refs/heads/main-other", 0, false},
		{"remote-failure", "refs/heads/main", 1, false},
		{"missing-base", "", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newCleanFix(t)
			task, err := f.s.Task("T-0001")
			if err != nil {
				t.Fatal(err)
			}
			git := f.r.Tools.Git
			calls := 0
			f.r.Tools.Git = func(dir string, args ...string) (int, string, string) {
				if len(args) > 0 && args[0] == "ls-remote" {
					if len(args) == 3 && args[2] == "refs/heads/main" {
						calls++
						if tc.ref == "" {
							return tc.rc, "", ""
						}
						return tc.rc, f.head + "\t" + tc.ref + "\n", ""
					}
					return 0, "", ""
				}
				return git(dir, args...)
			}
			_, why := f.r.worktreeSaved(f.wt, task, nil, false)
			if (why == "") != tc.saved {
				t.Fatalf("saved=%v, reason=%q", tc.saved, why)
			}
			if calls != 1 {
				t.Fatalf("base queries=%d, want 1", calls)
			}
		})
	}
}

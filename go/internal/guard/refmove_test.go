package guard

import "testing"

func TestNonCoderRefMoves(t *testing.T) {
	f := newGitFix(t)
	for _, role := range []string{"qa", "reviewer", "judge", "cleaner", "pm", "scout", "evaluator", "staff-engineer", "researcher", "retro"} {
		for _, cmd := range []string{"git merge origin/main", "git stash", "git reset --hard HEAD", "git cherry-pick abc", "git revert abc", "git am x.patch", "git update-ref refs/heads/x HEAD", "git symbolic-ref HEAD refs/heads/x", "git pull", "S=merge; git $S x"} {
			f.blocked(t, cmd, f.wt, role)
		}
		if role != "judge" {
			f.blocked(t, "git commit -m x", f.wt, role)
		}
	}
}

func TestNonCoderRefMoveWrappers(t *testing.T) {
	f := newGitFix(t)
	for _, cmd := range []string{"cd . && git merge origin/main", "bash -c 'git merge origin/main'", "timeout 5 git merge origin/main", "env git merge origin/main", "git -C . merge origin/main", "git --git-dir=.git merge origin/main"} {
		f.blocked(t, cmd, f.wt, "judge")
	}
}

func TestNonCoderRefMoveControls(t *testing.T) {
	f := newGitFix(t)
	for _, role := range []string{"qa", "reviewer", "judge", "cleaner"} {
		for _, cmd := range []string{"git merge-tree --write-tree origin/main HEAD", "git merge-base HEAD origin/main", "git fetch origin", "git log -1"} {
			if err := f.check(cmd, f.wt, role); err != nil {
				t.Errorf("%s %q: %v", role, cmd, err)
			}
		}
	}
	for _, cmd := range []string{"git commit -m x", "git merge origin/main", "git rebase origin/main", "git reset --hard HEAD"} {
		if err := f.check(cmd, f.wt, "coder"); err != nil {
			t.Errorf("coder %q: %v", cmd, err)
		}
		if err := Check(cmd, f.wt, "", true); err != nil {
			t.Errorf("HQ %q: %v", cmd, err)
		}
	}
	for _, role := range []string{"judge", "cleaner"} {
		if err := f.check("git rebase origin/main", f.wt, role); err != nil {
			t.Errorf("%s rebase: %v", role, err)
		}
	}
	if err := f.check("git commit -m x", f.wt, "judge"); err != nil {
		t.Fatal(err)
	}
}

func TestNonCoderRefMoveKeepsReadOnlyBoundary(t *testing.T) {
	f := newGitFix(t)
	for _, role := range []string{"qa", "reviewer"} {
		for _, cmd := range []string{"git commit-tree abc -p HEAD -m x", "git worktree add --detach /tmp/review-tree HEAD", "git worktree add -b review /tmp/review-tree HEAD"} {
			f.blocked(t, cmd, f.wt, role)
		}
	}
}

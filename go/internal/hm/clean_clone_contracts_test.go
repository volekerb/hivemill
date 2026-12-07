package hm

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanMergedCloneWithoutMainObjects(t *testing.T) {
	t.Parallel()
	for _, extra := range []string{"none", "head", "side", "stash"} {
		t.Run(extra, func(t *testing.T) {
			f := newCleanFix(t)
			if err := exec.Command("git", "-C", f.repo, "cat-file", "-e", f.head).Run(); err == nil {
				t.Fatal("main unexpectedly has clone commit")
			}
			zzGit(t, f.wt, "push", "-q", "origin", "--delete", "factory/t-0001")
			if err := f.s.PutRun(&Run{Task: "T-0001", Goal: "G-001", State: Merged, Head: f.head, Worktree: f.wt}); err != nil {
				t.Fatal(err)
			}
			switch extra {
			case "head":
				zzGit(t, f.wt, "commit", "-q", "--allow-empty", "-m", "unsaved")
			case "side":
				zzGit(t, f.wt, "checkout", "-q", "-b", "unsaved")
				zzGit(t, f.wt, "commit", "-q", "--allow-empty", "-m", "unsaved")
				zzGit(t, f.wt, "checkout", "-q", "factory/t-0001")
			case "stash":
				zzWrite(t, filepath.Join(f.wt, "a.txt"), "unsaved")
				zzGit(t, f.wt, "stash", "-q")
			}
			report := f.clean(t, false)
			if extra == "none" {
				if exists(f.wt) || len(report.Removed) != 1 {
					t.Fatalf("merged clone retained: %+v", report)
				}
			} else if !exists(f.wt) || len(report.Kept) != 1 {
				t.Fatalf("unsaved clone not retained: %+v", report)
			}
		})
	}
}

func TestCleanCancelledCloneWithoutPR(t *testing.T) {
	t.Parallel()
	for _, local := range []bool{false, true} {
		t.Run(map[bool]string{false: "saved", true: "unsaved"}[local], func(t *testing.T) {
			f := newCleanFix(t)
			f.exec(t, `UPDATE tasks SET status='cancelled', pr_url=NULL`)
			zzGit(t, f.wt, "reset", "-q", "--hard", "origin/main")
			zzGit(t, f.wt, "push", "-q", "origin", "--delete", "factory/t-0001")
			if local {
				zzGit(t, f.wt, "commit", "-q", "--allow-empty", "-m", "unsaved")
			}
			report := f.clean(t, false)
			if exists(f.wt) != local {
				t.Fatalf("unexpected cancelled clone state: %+v", report)
			}
		})
	}
}

func TestCleanIgnoresSymlinkedClone(t *testing.T) {
	t.Parallel()
	f := newCleanFix(t)
	outside := filepath.Join(t.TempDir(), "saved-clone")
	if err := os.Rename(f.wt, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, f.wt); err != nil {
		t.Fatal(err)
	}
	report := f.clean(t, false)
	if !exists(filepath.Join(outside, "a.txt")) || !exists(f.wt) || len(report.Removed) != 0 {
		t.Fatalf("followed symlink: %+v", report)
	}
}

func TestCleanGitStatusDisablesCloneFsmonitor(t *testing.T) {
	f := newCleanFix(t)
	marker := filepath.Join(t.TempDir(), "ran")
	hook := filepath.Join(t.TempDir(), "fsmonitor")
	zzWrite(t, hook, "#!/bin/sh\nprintf ran > \"$HM_TEST_MARKER\"\n")
	if err := os.Chmod(hook, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HM_TEST_MARKER", marker)
	zzGit(t, f.wt, "config", "core.fsmonitor", hook)
	zzWrite(t, filepath.Join(f.wt, "a.txt"), "dirty\n")
	rc, out, errs := RealTools(f.r.Env).Git(f.wt, "--no-optional-locks", "status", "--porcelain", "--untracked-files=normal")
	if rc != 0 || !strings.Contains(out, "a.txt") {
		t.Fatalf("status: %d %q %q", rc, out, errs)
	}
	if exists(marker) {
		t.Fatal("clone fsmonitor executed")
	}
}

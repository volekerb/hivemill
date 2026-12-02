package hm

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestCleanAncestryIgnoresLocalHistoryRewrites(t *testing.T) {
	for _, mode := range []string{"replace", "graft", "inherited-graft"} {
		t.Run(mode, func(t *testing.T) {
			f := newCleanFix(t)
			parent := zzGit(t, f.wt, "rev-parse", f.head+"^")
			zzGit(t, f.wt, "checkout", "-q", "-b", "unpushed", parent)
			zzWrite(t, filepath.Join(f.wt, "local.txt"), "unsaved\n")
			zzGit(t, f.wt, "add", "local.txt")
			zzGit(t, f.wt, "commit", "-q", "-m", "local work")
			tip := zzGit(t, f.wt, "rev-parse", "HEAD")
			switch mode {
			case "replace":
				replacement := zzGit(t, f.wt, "commit-tree", f.head+"^{tree}", "-p", tip, "-m", "rewritten ancestry")
				zzGit(t, f.wt, "replace", f.head, replacement)
			case "graft":
				zzWrite(t, filepath.Join(f.wt, ".git", "info", "grafts"), f.head+" "+tip+"\n")
			case "inherited-graft":
				graft := filepath.Join(t.TempDir(), "grafts")
				zzWrite(t, graft, f.head+" "+tip+"\n")
				t.Setenv("GIT_GRAFT_FILE", graft)
			}
			// Prove the fixture fools ordinary Git before exercising the production wrapper.
			if out, err := exec.Command("git", "-C", f.wt, "merge-base", "--is-ancestor", tip, f.head).CombinedOutput(); err != nil {
				t.Fatalf("rewrite did not alter ancestry: %v %s", err, out)
			}
			f.r.Tools.Git = RealTools(f.r.Env).Git
			if f.r.contains(f.wt, f.head, tip) {
				t.Fatal("cleanup trusted rewritten ancestry")
			}
			if !f.r.contains(f.wt, f.head, parent) {
				t.Fatal("canonical ancestor not recognized")
			}
		})
	}
}

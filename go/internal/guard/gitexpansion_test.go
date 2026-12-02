package guard

import (
	"strings"
	"testing"
)

func TestGitExpansionTransportAndDiff(t *testing.T) {
	f := newGitFix(t)
	forms := []string{"$(echo --upload-pack=x)", "`echo --upload-pack=x`", "${X}", "$'--output=x'", "{--output=x,y}", "--exec$(echo)", "\"$(echo --output=x)\""}
	for _, sub := range []string{"fetch", "show", "log", "diff", "pull", "ls-remote"} {
		for _, form := range forms {
			cmd := "git " + sub + " " + form + " origin"
			for _, wrapped := range []string{cmd, "cd . && " + cmd, "bash -c '" + strings.ReplaceAll(cmd, "'", "'\"'\"'") + "'"} {
				f.blocked(t, wrapped, f.wt, "coder")
			}
		}
	}
}

func TestGitExpansionSubcommand(t *testing.T) {
	f := newGitFix(t)
	for _, cmd := range []string{"git $(echo log)", "git `echo log`", "git \"$(echo log)\"", "git ${S} origin", "git {log,diff}"} {
		f.blocked(t, cmd, f.wt, "coder")
	}
}

func TestGitExpansionLiteralAndCommitControls(t *testing.T) {
	f := newGitFix(t)
	for _, cmd := range []string{"git commit -m \"$(cat <<'EOF'\nT-1: subject\n\nbody\nEOF\n)\"", "git log --format='%h %s'", "git log --format='%h %s' -3 HEAD@{1}", "git diff origin/main...HEAD", "git fetch origin", "git show HEAD~1 --stat", "git status"} {
		if err := f.check(cmd, f.wt, "coder"); err != nil {
			t.Errorf("%q: %v", cmd, err)
		}
	}
}

func TestGitExpansionHQUnchanged(t *testing.T) {
	f := newGitFix(t)
	if err := Check("git fetch $(echo origin)", f.wt, "", true); err != nil {
		t.Fatal(err)
	}
}

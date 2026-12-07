package guard

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestNativeCountGuidance(t *testing.T) {
	for _, rel := range []string{"lead.md", "qa.md", "reviewer.md", "plugins/lead/factory-lead/skills/worker-brief/SKILL.md", "plugins/coder/coder-skills/skills/pre-pr-check/SKILL.md"} {
		text := roleAsset(t, "roles/"+rel)
		requirePluginText(t, text, "ci-test-count-gate count", "replacement coverage")
		absentPluginText(t, text, "$(git merge-base", "$(git merge-tree")
	}
	for _, rel := range []string{"coder.md", "cursor/coder.md"} {
		text := roleAsset(t, "roles/"+rel)
		requirePluginText(t, text, "native Go test counts", "merged/base", "replacement coverage", "Unknown is not zero")
		absentPluginText(t, text, "for your branch")
	}
	err := filepath.WalkDir(filepath.Join(g2RepoRoot(t), "roles"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(path, ".md") {
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, bad := range []string{"count `def test_`", "git grep -h 'def test_'", "test count >= main"} {
				if strings.Contains(string(b), bad) {
					t.Errorf("%s contains retired count rule %q", path, bad)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMergedEvidenceRecipe(t *testing.T) {
	for _, role := range []string{"qa", "judge"} {
		text := roleAsset(t, "roles/"+role+".md")
		command := "git merge-tree --write-tree origin/main <pr-head>"
		export, cleanup := "factory src <tree-id> <scratchpad>/merged", "rm -rf <scratchpad>/merged"
		if role == "judge" {
			command = "git -C <task-worktree> merge-tree --write-tree origin/main <pr-head>"
			export, cleanup = "Exporting the tree to `<scratchpad>/merged`", "(src: no tree export)"
		}
		requirePluginText(t, text, "do not run git merge", command, export, cleanup)
		absentPluginText(t, text, "git worktree add")
		withoutWarning := strings.ReplaceAll(strings.ToLower(text), "do not run git merge", "")
		if regexp.MustCompile(`\bgit merge(?:[^-\w]|$)`).MatchString(withoutWarning) {
			t.Errorf("%s directs git merge rather than inspecting a merged tree", role)
		}
	}
}

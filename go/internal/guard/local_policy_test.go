package guard

import (
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Keep the useful local-fast safeguards without requiring the retired Python
// selector. Native tasks supply focused evidence; the runner owns the full gate.
func TestNativeLocalValidationPolicy(t *testing.T) {
	root := g2RepoRoot(t)
	paths := []string{"roles/coder.md", "roles/reviewer.md", "roles/qa.md"}
	for _, role := range []string{"coder", "reviewer"} {
		err := filepath.WalkDir(filepath.Join(root, "roles/plugins", role), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && strings.HasSuffix(path, ".md") {
				rel, err := filepath.Rel(root, path)
				if err != nil {
					return err
				}
				paths = append(paths, rel)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	bare := regexp.MustCompile("-m unittest(?: -v)?(?:`|\\s*$)")
	scoped := regexp.MustCompile(`-p test_[\w<>]+\.py`)
	for _, path := range paths {
		text := roleAsset(t, path)
		absentPluginText(t, text, "judge's local gate")
		for _, line := range strings.Split(text, "\n") {
			if bare.MatchString(line) || (strings.Contains(line, "-m unittest discover") && strings.Contains(line, "`") && !scoped.MatchString(line)) {
				t.Errorf("%s directs an unscoped Python suite", path)
			}
		}
	}
	for _, role := range []string{"coder", "reviewer", "qa"} {
		text := roleAsset(t, "roles/"+role+".md")
		requirePluginText(t, text, "roles/hivemill/task.md", "GIT_*", "L-050", "docs/testing.md", "runner owns", "incomplete evidence")
		absentPluginText(t, text, "ci/affected.py --base origin/main --quick --run")
	}
	task := roleAsset(t, "roles/hivemill/task.md")
	requirePluginText(t, task, "package-scoped Go tests", "The runner owns the full project gate", "Do not run `gh pr checks`", "Never poll `gh`")
	doc := roleAsset(t, "docs/testing.md")
	requirePluginText(t, doc, "hivemill affected --base origin/main --run", "--quick` limits time, not package selection", "Missing or", "pending checks are not green results", "ci/local_go_gate.sh", "Non-Go projects must configure `gate_cmd`", "GIT_DIR", "GIT_WORK_TREE")
}

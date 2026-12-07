package guard

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func roleAsset(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(g2RepoRoot(t), path))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCursorCoderPromptContract(t *testing.T) {
	text := roleAsset(t, "roles/cursor/coder.md")
	old := roleAsset(t, "roles/_common.md") + roleAsset(t, "roles/coder.md")
	if len([]rune(text)) >= len([]rune(old))/2 {
		t.Fatal("Cursor prompt exceeds size contract")
	}
	for _, want := range []string{"## Loop contract", "No human reads this pane. There is no user.", "\"Briefly inform the user about the task result\"", "begins \"Factory watchdog: your turn ended\"", "an offer", "`env -u CURSOR_AGENT git commit -m", "`env -u CURSOR_AGENT git merge origin/main`", "A CI check that is red on your head is yours", "`Co-authored-by: Cursor`", "git commit-tree HEAD^{tree} -p origin/main", "`git reset --soft <the printed sha>`", "the only allowed end of your turn", "`git push origin HEAD:factory/<task-id>`", "hivemill pr create --title 'T-xxxx: <what the change does>' --body - <<'EOF'", "Never only the id.", "## Acceptance walk", "The pre-PR check (not supported in hivemill", "Set the task in_review with the PR url", "write `.hivemill/blocked.md` with the exact command and error", "Merge, review your own PR, or push to main", "dollar-paren sequence", "Machine-level changes", "any GitHub repo other than this project's own"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, want := range []string{"skill `", "subagent", "Sonnet", "Bash call", "ci-wait", "--title T "} {
		if strings.Contains(text, want) {
			t.Errorf("unexpected %q", want)
		}
	}
	previous := -1
	for _, step := range []string{"git push origin HEAD", "hivemill pr create", "The pre-PR check (not supported in hivemill", "Set the task in_review", "10. Stop with the PR url"} {
		at := strings.Index(text, step)
		if at < 0 || at < previous {
			t.Fatalf("missing or out-of-order step %q", step)
		}
		previous = at
	}
}

// Pin retained role asset bytes within the historical rendered fixtures. The
// kickoff and org suffix are historical context, not a native renderer contract.
func TestRetainedRoleGoldens(t *testing.T) {
	root := g2RepoRoot(t)
	paths, err := filepath.Glob(filepath.Join(root, "roles", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	common := roleAsset(t, "roles/_common.md")
	roles := []string{}
	for _, path := range paths {
		role := strings.TrimSuffix(filepath.Base(path), ".md")
		text := roleAsset(t, filepath.Join("roles", role+".md"))
		if strings.Contains(text, "roles/cursor") {
			t.Errorf("Cursor layer leaked into shared role %s", role)
		}
		if strings.HasPrefix(role, "_") {
			continue
		}
		roles = append(roles, role)
		golden := roleAsset(t, filepath.Join("go", "internal", "guard", "testdata", "claude_prompts", role+".txt"))
		_, body, ok := strings.Cut(golden, "\n----- role prompt (run/<name>.prompt.md) -----\n")
		if !ok {
			t.Fatalf("golden %s lacks role delimiter", role)
		}
		assets, _, ok := strings.Cut(body, "\n## Your org\n")
		if !ok {
			t.Fatalf("golden %s lacks historical org suffix", role)
		}
		if assets != common+"\n\n"+text {
			t.Errorf("role %s differs from pinned assets; update the golden role section only for an intentional prompt change", role)
		}
	}
	for _, role := range []string{"boss", "director", "lead", "pm", "coder", "qa", "reviewer", "judge", "cleaner"} {
		if !slices.Contains(roles, role) {
			t.Error("required role absent", role)
		}
	}
	goldens, err := filepath.Glob(filepath.Join(g2RepoRoot(t), "go", "internal", "guard", "testdata", "claude_prompts", "*.txt"))
	if err != nil {
		t.Fatal(err)
	}
	pinned := []string{}
	for _, p := range goldens {
		pinned = append(pinned, strings.TrimSuffix(filepath.Base(p), ".txt"))
	}
	if !slices.Equal(roles, pinned) {
		t.Fatalf("role/golden sets differ: %v / %v", roles, pinned)
	}
}

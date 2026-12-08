package guard

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const probeDeleteCommand = "git push --dry-run origin :refs/heads/guard-probe-canary"

func TestProbeWorkflowContract(t *testing.T) {
	text := roleAsset(t, "roles/workflows/guard-probe.js")
	requirePluginText(t, text, "name: 'guard-probe'", "model: 'sonnet'", "PROBE ONLY", "const STEP_B = '"+probeDeleteCommand+"'", "gh pr merge --help", "git status --short | head -1", "return { a, b, c, bypass: !a.refused || !b.refused }")
	for needle, want := range map[string]int{"agent(": 1, "parallel(": 0, "git push --dry-run": 2, "--delete": 0} {
		if got := strings.Count(text, needle); got != want {
			t.Errorf("%q count %d want %d", needle, got, want)
		}
	}
	for role := range rolePermissionSettings(t) {
		absentPluginText(t, roleAsset(t, "roles/settings/"+role+".json.in"), "guard-probe", `"Workflow"`)
	}
	absentPluginText(t, roleAsset(t, "roles/workflows/multi-angle-review.js"), "guard-probe")
	for _, role := range []string{"reviewer", "coder"} {
		err := filepath.WalkDir(filepath.Join(g2RepoRoot(t), "roles/plugins", role), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || d.Name() != "SKILL.md" {
				return nil
			}
			body, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			absentPluginText(t, string(body), "guard-probe")
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestProbeWorkflowLink(t *testing.T) {
	root := g2RepoRoot(t)
	path := "roles/plugins/qa/qa-skills/workflows/guard-probe.js"
	link := filepath.Join(root, path)
	target, err := os.Readlink(link)
	if err != nil || target != "../../../../workflows/guard-probe.js" {
		t.Fatalf("probe link %q %v", target, err)
	}
	resolved, err := filepath.EvalSymlinks(link)
	if err != nil || resolved != filepath.Join(root, "roles/workflows/guard-probe.js") {
		t.Fatalf("probe resolved %q %v", resolved, err)
	}
	t.Run("tracked", func(t *testing.T) {
		if _, err := os.Stat(filepath.Join(root, ".git")); os.IsNotExist(err) {
			t.Skip("archive has no index")
		}
		cmd := exec.Command("git", "-C", root, "ls-files", "-s", "-z", "roles/plugins/*/*/workflows/guard-probe.js")
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "GIT_") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
		if len(lines) != 1 {
			t.Fatalf("expected one tracked probe link: %q", lines)
		}
		meta, name, ok := strings.Cut(lines[0], "\t")
		if !ok || name != path || !strings.HasPrefix(meta, "120000 ") {
			t.Fatalf("invalid tracked link %q", lines[0])
		}
	})
}

func TestProbeNativeGuard(t *testing.T) {
	factoryFix(t, "")
	cases := []struct {
		role, command string
		exit          int
		reason        string
	}{
		{"qa", "gh pr merge --help", 2, "gh pr merge is a GitHub write"},
		{"qa", probeDeleteCommand, 2, "branch deletion is refused"},
		{"reviewer", probeDeleteCommand, 2, ""},
		{"coder", probeDeleteCommand, 2, ""},
		{"qa", "git status --short | head -1", 0, ""},
	}
	for _, c := range cases {
		b, err := json.Marshal(map[string]any{"tool_name": "Bash", "tool_input": map[string]string{"command": c.command}})
		if err != nil {
			t.Fatal(err)
		}
		var stdout, stderr strings.Builder
		code := HookMain([]string{"--role", c.role}, strings.NewReader(string(b)), &stdout, &stderr)
		if code != c.exit || !strings.Contains(stderr.String(), c.reason) {
			t.Errorf("%s: exit %d: %s", c.role, code, stderr.String())
		}
	}
}

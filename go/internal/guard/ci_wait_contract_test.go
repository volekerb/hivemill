package guard

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// Retain the CI-wait contracts without starting watchers or using the legacy harness.
func TestCIWaitBackgroundGuard(t *testing.T) {
	factoryFix(t, "")
	for _, c := range []struct {
		command string
		exit    int
	}{
		{"gh pr checks 1 --watch --interval 60 --fail-fast", 0},
		{"pkill claude", 2},
	} {
		payload, err := json.Marshal(map[string]any{"tool_name": "Bash", "tool_input": map[string]any{
			"command": c.command, "run_in_background": true,
		}})
		if err != nil {
			t.Fatal(err)
		}
		var stdout, stderr strings.Builder
		code := HookMain([]string{"--role", "coder"}, strings.NewReader(string(payload)), &stdout, &stderr)
		if code != c.exit {
			t.Errorf("%q: exit %d, want %d: %s", c.command, code, c.exit, stderr.String())
		}
	}
}

func TestCIWaitCoderPermissions(t *testing.T) {
	coder, ok := rolePermissionSettings(t)["coder"]
	if !ok {
		t.Fatal("missing coder settings")
	}
	p := coder.Permissions
	if !slices.Contains(p.Deny, "Bash(gh pr merge:*)") || slices.Contains(p.Allow, "Bash(gh pr merge:*)") {
		t.Fatal("coder settings must deny merging")
	}
	if slices.Contains(p.Deny, "Bash(gh pr checks:*)") {
		t.Fatal("coder settings must permit reading checks")
	}
}

func TestCIWaitSkillContract(t *testing.T) {
	text := roleAsset(t, "roles/plugins/coder/coder-skills/skills/ci-wait/SKILL.md")
	requirePluginText(t, text, "run_in_background: true", "gh pr checks <url> --watch --interval 60 --fail-fast",
		"Do not poll", "sleep", "Never more than one watch per PR", "Kill only your own",
		"gh run view <run-id> --log-failed", "GIT_*", "must not watch or poll CI", "absence is not success")
}

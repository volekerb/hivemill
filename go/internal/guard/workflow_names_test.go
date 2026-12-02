package guard

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var namedWorkflowRoles = []string{"reviewer", "qa", "coder"}

func TestNamedWorkflowPermissions(t *testing.T) {
	all := rolePermissionSettings(t)
	for _, role := range namedWorkflowRoles {
		rule := "Workflow(" + role + "-skills:multi-angle-review)"
		count := 0
		for _, r := range all[role].Permissions.Allow {
			if r == rule {
				count++
			}
		}
		if count != 1 {
			t.Errorf("%s: expected one namespaced rule, got %d", role, count)
		}
		if got := pluginJSON(t, "roles/plugins/"+role+"/"+role+"-skills/.claude-plugin/plugin.json")["name"]; got != role+"-skills" {
			t.Errorf("%s: plugin name %v", role, got)
		}
	}
	for role, d := range all {
		text := roleAsset(t, "roles/settings/"+role+".json.in")
		for _, owner := range namedWorkflowRoles {
			if role != owner && strings.Contains(text, "Workflow("+owner+"-skills:multi-angle-review)") {
				t.Errorf("%s: another role's workflow permission", role)
			}
		}
		for _, rule := range d.Permissions.Allow {
			if strings.HasPrefix(rule, "Workflow") && (!slices.Contains(namedWorkflowRoles, role) || rule != "Workflow("+role+"-skills:multi-angle-review)") {
				t.Errorf("%s: broad workflow allow %s", role, rule)
			}
		}
		absentPluginText(t, text, `"Workflow"`, "Workflow(multi-angle-review)", "Workflow(qa-skills:guard-probe)")
	}
}

func TestNamedWorkflowLinks(t *testing.T) {
	root := g2RepoRoot(t)
	for _, role := range namedWorkflowRoles {
		link := filepath.Join(root, "roles/plugins", role, role+"-skills/workflows/multi-angle-review.js")
		st, err := os.Lstat(link)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%s: expected symlink", role)
		}
		resolved, err := filepath.EvalSymlinks(link)
		if err != nil || resolved != filepath.Join(root, "roles/workflows/multi-angle-review.js") {
			t.Errorf("%s: wrong target %s: %v", role, resolved, err)
		}
	}
}

func TestNamedWorkflowTrackedInventory(t *testing.T) {
	root := g2RepoRoot(t)
	if _, err := os.Stat(filepath.Join(root, ".git")); os.IsNotExist(err) {
		t.Skip("extracted tree has no git index; filesystem link checks run separately")
	} else if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "-C", root, "ls-files", "-z")
	// The inventory must be this checkout's, even under a git hook's environment.
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, path := range strings.Split(string(out), "\x00") {
		if strings.HasPrefix(path, ".claude/workflows/") {
			t.Errorf("tracked project workflow: %s", path)
		}
		if strings.HasSuffix(path, "multi-angle-review.js") {
			count++
		}
	}
	if count != 4 {
		t.Errorf("expected one script and three plugin links, got %d", count)
	}
}

func TestNamedWorkflowCallers(t *testing.T) {
	paths := []string{
		"roles/plugins/reviewer/reviewer-skills/skills/multi-angle-review/SKILL.md",
		"roles/plugins/coder/coder-skills/skills/self-review/SKILL.md",
		"docs/review-workflow.md", "docs/self-review.md",
	}
	hostPath := regexp.MustCompile(`/ho` + `me/\w+`)
	for i, path := range paths {
		text := roleAsset(t, path)
		absentPluginText(t, text, "scriptPath")
		if hostPath.MatchString(text) {
			t.Errorf("%s: host-specific workflow path", path)
		}
		if i < 2 {
			plugin := []string{"reviewer-skills", "coder-skills"}[i]
			requirePluginText(t, text, `Workflow(name="`+plugin+`:multi-angle-review"`)
			absentPluginText(t, text, `name="multi-angle-review"`)
		}
	}
}

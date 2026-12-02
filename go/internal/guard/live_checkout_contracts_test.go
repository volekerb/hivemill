package guard

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var livePlannedEntries = []string{"LICENSE", "THIRD_PARTY.md", "CONTRIBUTING.md", "SECURITY.md", "CODE_OF_CONDUCT.md", "CHANGELOG.md", ".editorconfig", "plugins", ".claude-plugin", "kit"}
var liveEditingTools = []string{"Edit", "Write", "NotebookEdit"}

const contractLiveHome = "/example/live"

// Model the retained test's editing permission syntax, not the Bash guard.
func livePathDenied(deny []string, tool, path string) bool {
	for _, rule := range deny {
		if rule == tool {
			return true
		}
		if !strings.HasPrefix(rule, "Edit(") || !strings.HasSuffix(rule, ")") {
			continue
		}
		pat := strings.TrimSuffix(strings.TrimPrefix(rule, "Edit("), ")")
		if strings.HasPrefix(pat, "//") {
			pat = pat[1:]
		}
		if strings.HasSuffix(pat, "/**") {
			base := strings.TrimSuffix(pat, "/**")
			if path == base || strings.HasPrefix(path, base+"/") {
				return true
			}
		} else if strings.HasSuffix(pat, "*") {
			if strings.HasPrefix(path, strings.TrimSuffix(pat, "*")) {
				return true
			}
		} else if path == pat {
			return true
		}
	}
	return false
}

func checkLiveDenied(t *testing.T, paths []string) {
	t.Helper()
	settings := rolePermissionSettings(t)
	for _, role := range []string{"coder", "qa"} {
		for _, tool := range liveEditingTools {
			for _, path := range paths {
				if !livePathDenied(settings[role].Permissions.Deny, tool, contractLiveHome+"/"+path) {
					t.Errorf("%s: %s not denied for %s", role, tool, path)
				}
			}
		}
	}
}

func TestLiveCheckoutTrackedEntries(t *testing.T) {
	root := g2RepoRoot(t)
	if _, err := os.Stat(filepath.Join(root, ".git")); os.IsNotExist(err) {
		t.Skip("archive tree has no git history")
	} else if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) ([]byte, error) {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "GIT_") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		return cmd.Output()
	}
	refs := []string{"HEAD"}
	if _, err := git("rev-parse", "--verify", "-q", "origin/main"); err == nil {
		refs = append(refs, "origin/main")
	}
	paths := []string{".git", ".git/x/y"}
	for _, ref := range refs {
		out, err := git("ls-tree", "--name-only", "-z", ref)
		if err != nil {
			t.Fatal(err)
		}
		names := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
		if len(names) == 0 || names[0] == "" {
			t.Fatalf("%s has no tree entries", ref)
		}
		for _, name := range names {
			paths = append(paths, name, name+"/x/y")
		}
	}
	checkLiveDenied(t, paths)
}

func TestLiveCheckoutPlannedEntries(t *testing.T) {
	settings := rolePermissionSettings(t)
	task := pluginJSON(t, "roles/hivemill/task.json.in")
	permissions, ok := task["permissions"].(map[string]any)
	if !ok {
		t.Fatal("task permissions missing")
	}
	raw, ok := permissions["deny"].([]any)
	if !ok {
		t.Fatal("task deny rules missing")
	}
	taskDeny := []string{}
	for _, rule := range raw {
		s, ok := rule.(string)
		if !ok {
			t.Fatal("non-string deny rule")
		}
		taskDeny = append(taskDeny, s)
	}
	paths := []string{}
	for _, entry := range livePlannedEntries {
		paths = append(paths, entry, entry+"/x/y")
		for _, suffix := range []string{"", "/**"} {
			for _, role := range []string{"coder", "qa"} {
				rule := "Edit(/" + contractLiveHome + "/" + entry + suffix + ")"
				if !slices.Contains(settings[role].Permissions.Deny, rule) {
					t.Errorf("%s missing literal %s", role, rule)
				}
			}
			rule := "Edit(/@FACTORY_LIVE_HOME@/" + entry + suffix + ")"
			if !slices.Contains(taskDeny, rule) {
				t.Errorf("task missing literal %s", rule)
			}
		}
	}
	checkLiveDenied(t, paths)
}

func TestLiveCheckoutRuntimeEntries(t *testing.T) {
	paths := []string{"audit.log", "audit.log.1", "run", "run/x.sock", "db", "db/factory.db", "exports", "exports/a.json", "state", "state/s.json", "factory.db", "factory.db-wal", "factory.db.migrated-x", "factory.db.migrated-x/y"}
	checkLiveDenied(t, paths)
	settings := rolePermissionSettings(t)
	for _, role := range []string{"coder", "qa"} {
		for _, path := range []string{"factory.db*", "db/**", "exports/**", "state/**", "run/settings/**", "run", "run/**", "audit.log", "audit.log*"} {
			rule := "Edit(/" + contractLiveHome + "/" + path + ")"
			if !slices.Contains(settings[role].Permissions.Deny, rule) {
				t.Errorf("%s missing literal %s", role, rule)
			}
		}
	}
}

func TestLiveCheckoutWritableWorktrees(t *testing.T) {
	deny := rolePermissionSettings(t)["coder"].Permissions.Deny
	if livePathDenied(deny, "Write", contractLiveHome+"/brand-new-dir/f.py") {
		t.Fatal("unknown top-level entry must expose missing protection")
	}
	for _, tool := range liveEditingTools {
		for _, path := range []string{"worktrees/G-005-T-0175/bin/factory", "worktrees/G-005-T-0175/tests/t.py", "worktrees/G-1-T-1/bin/factory"} {
			if livePathDenied(deny, tool, contractLiveHome+"/"+path) {
				t.Errorf("coder: %s wrongly denied for %s", tool, path)
			}
		}
	}
}

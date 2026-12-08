package guard

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var retainedPluginRoles = []string{"boss", "director", "lead", "pm", "coder", "qa", "reviewer", "judge", "cleaner", "staff-engineer", "researcher", "scout", "retro", "evaluator"}

func rolePluginTrees(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(g2RepoRoot(t), "roles/plugins"))
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range entries {
		if e.IsDir() && slices.Contains(retainedPluginRoles, e.Name()) {
			out = append(out, "roles/plugins/"+e.Name())
		}
	}
	return out
}
func TestRolePluginTreeContracts(t *testing.T) {
	want := map[string][]string{"coder": {"coder-skills"}, "director": {"factory-director"}, "lead": {"factory-lead"}, "pm": {"pm-skills"}, "qa": {"qa-skills"}, "researcher": {"research-skills"}, "reviewer": {"reviewer-skills"}, "staff-engineer": {"feature-dev", "pr-review-toolkit", "staff-engineer-skills"}}
	got := map[string][]string{}
	for _, tree := range rolePluginTrees(t) {
		entries, err := os.ReadDir(filepath.Join(g2RepoRoot(t), tree))
		if err != nil {
			t.Fatal(err)
		}
		kids := []string{}
		for _, e := range entries {
			if e.IsDir() {
				kids = append(kids, e.Name())
				m := pluginJSON(t, tree+"/"+e.Name()+"/.claude-plugin/plugin.json")
				if name, ok := m["name"].(string); !ok || name == "" {
					t.Errorf("%s: missing manifest name", e.Name())
				}
			}
		}
		got[filepath.Base(tree)] = kids
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("plugin inventory %v", got)
	}
}
func TestRolePluginLeadContracts(t *testing.T) {
	dir := "roles/plugins/lead/factory-lead/skills"
	entries, err := os.ReadDir(filepath.Join(g2RepoRoot(t), dir))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	texts := map[string]string{}
	fmRE := regexp.MustCompile(`(?s)^---\n(.*?)\n---\n`)
	nameRE := regexp.MustCompile(`(?m)^name:\s*(\S+)\s*$`)
	descRE := regexp.MustCompile(`(?m)^description:\s*(.+)$`)
	for _, e := range entries {
		name := e.Name()
		names = append(names, name)
		text := roleAsset(t, dir+"/"+name+"/SKILL.md")
		texts[name] = text
		fm := fmRE.FindStringSubmatch(text)
		if len(fm) != 2 {
			t.Fatalf("%s: front matter missing", name)
		}
		n, d := nameRE.FindStringSubmatch(fm[1]), descRE.FindStringSubmatch(fm[1])
		if len(n) != 2 || n[1] != name || len(d) != 2 || !strings.Contains(d[1], "Use when") {
			t.Errorf("%s: invalid front matter", name)
		}
		if len(strings.Split(strings.TrimSuffix(text, "\n"), "\n")) >= 70 {
			t.Errorf("%s: exceeds line budget", name)
		}
	}
	if !slices.Equal(names, []string{"audit-round", "blocked-worker", "fix-loop", "park", "pr-triage", "research-flow", "spec-change", "worker-brief"}) {
		t.Fatal("lead inventory", names)
	}
	requirePluginText(t, texts["spec-change"], "factory stop", "--acceptance", "factory spawn")
	requirePluginText(t, texts["worker-brief"], "factory inbox", "factory verdict", "goal show", "merge origin/main", "Test count:", "pilot-test-first", "docs/test-first-pilot.md")
	text := texts["pr-triage"]
	requirePluginText(t, text, "gh pr view", "mergeable", "gh pr checks")
	if strings.Index(text, "gh pr view") >= strings.Index(text, "gh pr checks") {
		t.Error("PR view must precede checks")
	}
	requirePluginText(t, roleAsset(t, "docs/test-first-pilot.md"), "pilot-test-first", "byte-identical", "factory src origin/main", "grep '^-' | grep -v '^--- a/'", "5")
}
func TestRolePluginNoCodeContracts(t *testing.T) {
	root := g2RepoRoot(t)
	for _, tree := range rolePluginTrees(t) {
		err := filepath.WalkDir(filepath.Join(root, tree), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			n := d.Name()
			bad := slices.Contains([]string{"hooks", "hooks.json", ".mcp.json"}, n) || slices.Contains([]string{".sh", ".py", ".js", ".ts", ".cmd", ".ps1", ".html"}, strings.ToLower(filepath.Ext(n)))
			if bad {
				allowed := false
				for suffix, target := range map[string]string{"/workflows/multi-angle-review.js": "roles/workflows/multi-angle-review.js", "/qa/qa-skills/workflows/guard-probe.js": "roles/workflows/guard-probe.js"} {
					if strings.HasSuffix(filepath.ToSlash(path), suffix) {
						resolved, e := filepath.EvalSymlinks(path)
						if e == nil && resolved == filepath.Join(root, target) {
							allowed = true
						}
					}
				}
				if !allowed {
					t.Errorf("forbidden plugin entry %s", path)
				}
			}
			if d.IsDir() {
				return nil
			}
			st, err := os.Stat(path)
			if err != nil {
				return err
			}
			if st.Mode().Perm()&0111 != 0 {
				t.Errorf("executable plugin file %s", path)
			}
			if n == "plugin.json" {
				rel, err := filepath.Rel(root, path)
				if err != nil {
					return err
				}
				m := pluginJSON(t, rel)
				for _, key := range []string{"hooks", "mcpServers"} {
					if _, ok := m[key]; ok {
						t.Errorf("%s has %s", rel, key)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
func TestRolePluginStaffContracts(t *testing.T) {
	base := "roles/plugins/staff-engineer"
	skills := base + "/staff-engineer-skills/skills"
	badMarkup := regexp.MustCompile(`(?i)tailwind|cdn\.|mermaid|HTML-REPORT|<html`)
	badOutput := regexp.MustCompile(`(?i)output file|create[^.\n]{0,30}lazily|(add|update|write)[^.\n]{0,30}GLOSSARY\.md|grilling`)
	for _, name := range []string{"improve-codebase-architecture", "differential-review"} {
		texts := []string{}
		err := filepath.WalkDir(filepath.Join(g2RepoRoot(t), skills, name), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || filepath.Ext(path) != ".md" {
				return nil
			}
			rel, err := filepath.Rel(g2RepoRoot(t), path)
			if err != nil {
				return err
			}
			text := roleAsset(t, rel)
			texts = append(texts, text)
			for _, line := range strings.Split(text, "\n") {
				if !strings.Contains(line, "Modified:") && badOutput.MatchString(line) {
					t.Errorf("%s: forbidden file-output instruction", rel)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Join(texts, "\n")
		requirePluginText(t, text, "report in the reply")
		if badMarkup.MatchString(text) {
			t.Errorf("%s: forbidden output format", name)
		}
	}
	da := roleAsset(t, skills+"/differential-review/SKILL.md")
	m := regexp.MustCompile(`(?m)^allowed-tools:(.*)$`).FindStringSubmatch(da)
	if len(m) != 2 {
		t.Fatal("allowed tools missing")
	}
	tools := strings.Fields(m[1])
	if slices.Contains(tools, "Write") {
		t.Error("Write must remain removed")
	}
	for _, tool := range []string{"Read", "Grep", "Glob", "Bash"} {
		if !slices.Contains(tools, tool) {
			t.Errorf("missing tool %s", tool)
		}
	}
	requirePluginText(t, roleAsset(t, base+"/staff-engineer-skills/LICENSE-trailofbits")+da, "github.com/trailofbits/skills", "196a9073ab10d35bacf111f945e02c00b2c6883a", "CC-BY-SA-4.0", "output rewired to the reply; Write removed")
	entries, err := os.ReadDir(filepath.Join(g2RepoRoot(t), skills, "systematic-debugging"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if regexp.MustCompile(`^(CREATION-LOG|test-)`).MatchString(e.Name()) {
			t.Errorf("unexpected debugging file %s", e.Name())
		}
	}
	for _, name := range []string{"LICENSE-mattpocock", "LICENSE-trailofbits", "LICENSE-superpowers"} {
		st, err := os.Stat(filepath.Join(g2RepoRoot(t), base, "staff-engineer-skills", name))
		if err != nil || st.Size() <= 500 {
			t.Error("missing/short license", name, err)
		}
	}
	for _, name := range []string{"feature-dev", "pr-review-toolkit"} {
		st, err := os.Stat(filepath.Join(g2RepoRoot(t), base, name, "LICENSE"))
		if err != nil || !st.Mode().IsRegular() {
			t.Error("missing license", name, err)
		}
	}
}

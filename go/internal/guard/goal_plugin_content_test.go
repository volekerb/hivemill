package guard

import (
	"encoding/csv"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

var goalCDN = regexp.MustCompile(`fonts\.googleapis|cdn\.|unpkg|jsdelivr|tailwindcss\.com`)
var goalRun = regexp.MustCompile(`python3? .*\.py|bash .*\.sh`)

const goalPlugins = "roles/plugins/goals"

func TestGoalPluginContentTree(t *testing.T) {
	root := g2RepoRoot(t)
	base := filepath.Join(root, goalPlugins)
	if st, err := os.Stat(filepath.Join(base, "G-008/ui-ux-pro-max")); err != nil || !st.IsDir() {
		t.Fatal("required goal plugin missing", err)
	}
	goals, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	allowed := []string{".md", ".json", ".csv", ".txt"}
	for _, g := range goals {
		if !g.IsDir() {
			continue
		}
		dir := filepath.Join(base, g.Name())
		children, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range children {
			if !p.IsDir() {
				continue
			}
			rel := filepath.ToSlash(filepath.Join(goalPlugins, g.Name(), p.Name()))
			manifest := pluginJSON(t, rel+"/.claude-plugin/plugin.json")
			if manifest["name"] != p.Name() {
				t.Errorf("%s: wrong plugin name", rel)
			}
			entries, err := os.ReadDir(filepath.Join(root, rel))
			if err != nil {
				t.Fatal(err)
			}
			licenses := 0
			for _, e := range entries {
				if !e.IsDir() && strings.HasPrefix(e.Name(), "LICENSE") {
					licenses++
					if utf8.RuneCountInString(strings.TrimSpace(roleAsset(t, rel+"/"+e.Name()))) <= 100 {
						t.Errorf("%s: short license", rel)
					}
				}
			}
			if licenses == 0 {
				t.Errorf("%s: missing license", rel)
			}
		}
		err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			name := d.Name()
			if slices.Contains([]string{"hooks", "hooks.json", ".mcp.json"}, name) {
				t.Errorf("forbidden plugin entry %s", path)
			}
			if d.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			ext := filepath.Ext(name)
			if slices.Contains([]string{".sh", ".py", ".js", ".ts", ".cmd", ".ps1", ".html", ".mjs", ".cjs", ".exe"}, strings.ToLower(ext)) || (!slices.Contains(allowed, strings.ToLower(ext)) && !strings.HasPrefix(name, "LICENSE")) {
				t.Errorf("unexpected file type %s", rel)
			}
			info, err := os.Stat(path)
			if err != nil {
				return err
			}
			if info.Mode().Perm()&0111 != 0 {
				t.Errorf("executable asset %s", rel)
			}
			if slices.Contains(strings.Split(rel, "/"), ".claude-plugin") && name != "plugin.json" {
				t.Errorf("extra manifest file %s", rel)
			}
			if name == "plugin.json" {
				m := pluginJSON(t, rel)
				for _, k := range []string{"hooks", "mcpServers"} {
					if _, ok := m[k]; ok {
						t.Errorf("%s has %s", rel, k)
					}
				}
			}
			if slices.Contains(allowed, ext) || strings.HasPrefix(name, "LICENSE") {
				text := roleAsset(t, rel)
				for i, line := range strings.Split(text, "\n") {
					if goalCDN.MatchString(line) || goalRun.MatchString(line) {
						t.Errorf("remote asset or script instruction %s:%d", rel, i+1)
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

func TestGoalPluginContentProvenance(t *testing.T) {
	readme := roleAsset(t, goalPlugins+"/README.md")
	requirePluginText(t, readme, "MIT", "Modifications", "NOT copied", "Updating")
	files, err := filepath.Glob(filepath.Join(g2RepoRoot(t), goalPlugins, "*/*/skills/*/SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	source := regexp.MustCompile(`(?s)<!--\s*Source:.*?-->`)
	sha := regexp.MustCompile(`\b[0-9a-f]{40}\b`)
	for _, path := range files {
		rel, err := filepath.Rel(g2RepoRoot(t), path)
		if err != nil {
			t.Fatal(err)
		}
		comment := source.FindString(roleAsset(t, rel))
		ids := sha.FindAllString(comment, -1)
		if comment == "" || len(ids) != 1 {
			t.Errorf("%s: expected one source commit", rel)
			continue
		}
		requirePluginText(t, readme, ids[0])
	}
}

func TestGoalPluginContentData(t *testing.T) {
	data := goalPlugins + "/G-008/ui-ux-pro-max/skills/ui-ux-pro-max/data"
	entries, err := os.ReadDir(filepath.Join(g2RepoRoot(t), data, "stacks"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "html-tailwind.csv" {
		t.Fatal("unexpected stacks")
	}
	for _, c := range []struct {
		path  string
		empty []string
	}{
		{data + "/typography.csv", []string{"Google Fonts URL", "CSS Import"}},
		{data + "/stacks/html-tailwind.csv", []string{"Docs URL"}},
	} {
		rows, err := csv.NewReader(strings.NewReader(roleAsset(t, c.path))).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) <= 51 {
			t.Fatalf("%s: expected over 50 data rows", c.path)
		}
		for _, key := range c.empty {
			col := slices.Index(rows[0], key)
			if col < 0 {
				t.Fatalf("%s: missing column %s", c.path, key)
			}
			for i, row := range rows[1:] {
				if row[col] != "" {
					t.Errorf("%s row %d: %s must be empty", c.path, i+2, key)
				}
			}
		}
	}
}

func TestGoalPluginContentScanners(t *testing.T) {
	for _, line := range []string{`<link href="https://fonts.googleapis.com/css2">`, `https://cdn.jsdelivr.net/npm/x`} {
		if !goalCDN.MatchString(line) {
			t.Error("missed CDN", line)
		}
	}
	for _, line := range []string{"python3 scripts/search.py query", "bash tools/run.sh"} {
		if !goalRun.MatchString(line) {
			t.Error("missed script instruction", line)
		}
	}
	if goalRun.MatchString("read the CSV files directly") {
		t.Error("false script instruction")
	}
}

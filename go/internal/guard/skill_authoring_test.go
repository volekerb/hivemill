package guard

import (
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

func skillFrontMatter(text string) map[string]string {
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimRight(lines[0], " \t\r") != "---" {
		return nil
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " \t\r") == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		return nil
	}
	out := map[string]string{}
	re := regexp.MustCompile(`^([A-Za-z0-9_-]+):\s*(.*)$`)
	for i := 1; i < end; {
		m := re.FindStringSubmatch(lines[i])
		i++
		if len(m) == 0 {
			continue
		}
		v := strings.TrimSpace(m[2])
		if strings.HasPrefix(v, ">") || strings.HasPrefix(v, "|") {
			parts := []string{}
			for i < end && (strings.TrimSpace(lines[i]) == "" || strings.HasPrefix(lines[i], " ") || strings.HasPrefix(lines[i], "\t")) {
				if part := strings.TrimSpace(lines[i]); part != "" {
					parts = append(parts, part)
				}
				i++
			}
			v = strings.Join(parts, " ")
		} else if len(v) >= 2 && v[0] == v[len(v)-1] && (v[0] == '\'' || v[0] == '"') {
			v = v[1 : len(v)-1]
		}
		out[m[1]] = v
	}
	return out
}

func lintSkillAsset(path, text string) []string {
	fm := skillFrontMatter(text)
	if fm == nil {
		return []string{"no front matter"}
	}
	problems := []string{}
	name, desc := fm["name"], fm["description"]
	if name == "" {
		problems = append(problems, "missing name")
	} else {
		if !regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`).MatchString(name) {
			problems = append(problems, "lowercase letters, digits and single hyphens")
		}
		if utf8.RuneCountInString(name) > 64 {
			problems = append(problems, "max 64")
		}
		if name != filepath.Base(filepath.Dir(path)) {
			problems = append(problems, "!= directory")
		}
	}
	if desc == "" {
		problems = append(problems, "missing description")
	} else {
		if utf8.RuneCountInString(desc) > 1024 {
			problems = append(problems, "max 1024")
		}
		if !strings.HasPrefix(path, "roles/plugins/staff-engineer/") && !regexp.MustCompile(`(?i)\buse (when|whenever)\b`).MatchString(desc) {
			problems = append(problems, "Use when trigger")
		}
	}
	return problems
}

func TestSkillAuthoringFixtures(t *testing.T) {
	p := "roles/plugins/lead/factory-lead/skills/my-skill/SKILL.md"
	v := "roles/plugins/staff-engineer/staff-engineer-skills/skills/my-skill/SKILL.md"
	skill := func(name, desc string) string {
		return "---\nname: " + name + "\ndescription: " + desc + "\n---\n\n# body\n"
	}
	check := func(path, text, want string) {
		t.Helper()
		got := lintSkillAsset(path, text)
		if want == "" && len(got) != 0 || want != "" && !strings.Contains(strings.Join(got, ";"), want) {
			t.Errorf("%q: findings %v, want %q", text, got, want)
		}
	}
	check(p, skill("my-skill", "Does a thing. Use when asked."), "")
	check(p, skill("my-skill", "Does a thing. Use whenever X."), "")
	check(p, "# just a body\n", "no front matter")
	check(p, "---\nname: my-skill\n", "no front matter")
	check(p, "---\ndescription: X. Use when y.\n---\n", "missing name")
	check(p, skill("my-skill", ""), "missing description")
	check(p, skill("other", "Use when asked."), "!= directory")
	for _, bad := range []string{"My-Skill", "my_skill", "my--skill", "-my", "my-"} {
		check("roles/plugins/lead/p/skills/"+bad+"/SKILL.md", skill(bad, "Use when asked."), "lowercase")
	}
	for _, n := range []int{64, 65} {
		name := strings.Repeat("a", n)
		want := ""
		if n == 65 {
			want = "max 64"
		}
		check("roles/plugins/lead/p/skills/"+name+"/SKILL.md", skill(name, "Use when asked."), want)
	}
	check(p, skill("my-skill", "Use when "+strings.Repeat("x", 1020)), "max 1024")
	check(p, skill("my-skill", "Use when "+strings.Repeat("x", 1015)), "")
	check(p, skill("my-skill", "Does a thing."), "Use when")
	check(v, skill("my-skill", "Does a thing."), "")
	check(v, skill("other", "Does a thing."), "!= directory")
	for _, q := range []string{"'", "\""} {
		check(p, skill("my-skill", q+"Does: a thing. Use when x."+q), "")
	}
	check(p, skill("my-skill", "'Does: a thing.'"), "Use when")
	for _, ind := range []string{">", "|"} {
		check(p, "---\nname: my-skill\ndescription: "+ind+"\n  Does a thing.\n  Use when asked.\n---\n", "")
	}
	check(p, "---\nname: my-skill\ndescription: >\n  Does a thing.\n---\n", "Use when")
	// The limits count characters, not UTF-8 bytes.
	check(p, skill("my-skill", "Use when "+strings.Repeat("é", 1015)), "")
}

func TestSkillAuthoringRepository(t *testing.T) {
	root := g2RepoRoot(t)
	count, own := 0, 0
	err := filepath.WalkDir(filepath.Join(root, "roles/plugins"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || d.Name() != "SKILL.md" {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		count++
		if !strings.HasPrefix(rel, "roles/plugins/staff-engineer/") {
			own++
		}
		if findings := lintSkillAsset(rel, roleAsset(t, rel)); len(findings) != 0 {
			t.Errorf("%s: %v", rel, findings)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if count == 0 || own == 0 {
		t.Fatal("no authored skills checked")
	}
}

func TestSkillAuthoringGuide(t *testing.T) {
	text := roleAsset(t, "roles/plugins/AUTHORING.md")
	for _, phrase := range []string{"Use when", "go/cmd/hivemill", "12000", "TestSkillAuthoring", "steps in order"} {
		if !strings.Contains(text, phrase) {
			t.Errorf("guide missing %q", phrase)
		}
	}
}

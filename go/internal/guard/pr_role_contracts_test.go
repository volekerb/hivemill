package guard

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func prTemplateHeadings(text string) []string {
	return regexp.MustCompile(`(?m)^#{1,6} .*$`).FindAllString(text, -1)
}

func TestPRTemplateContract(t *testing.T) {
	text := roleAsset(t, ".github/pull_request_template.md")
	want := []string{"## Summary", "## Why", "## Changes", "## Test evidence", "## Risk / rollback", "## Acceptance walk"}
	if !slices.Equal(prTemplateHeadings(text), want) {
		t.Fatal("PR template sections changed")
	}
	start, walk, end := strings.Index(text, "<details>"), strings.Index(text, "\n## Acceptance walk\n"), strings.Index(text, "</details>")
	if start < 0 || walk <= start || end <= walk {
		t.Fatal("acceptance walk must be inside details")
	}
	if !regexp.MustCompile(`<!--[^>]*150-250 words`).MatchString(text[:start]) {
		t.Fatal("word target missing outside details")
	}
	requirePluginText(t, text, "never a placeholder like <tz> or <module>", "guard-diff strict line")
	absentPluginText(t, text, "Generated with")
	if !strings.HasSuffix(strings.TrimSpace(text), "</details>") {
		t.Fatal("acceptance walk is not last")
	}
	for _, part := range []string{"## Changes", "## Acceptance walk"} {
		if slices.Equal(prTemplateHeadings(strings.ReplaceAll(text, part, "")), want) {
			t.Fatalf("missing %s accepted", part)
		}
	}
	if slices.Equal(prTemplateHeadings(text+"\n## Gates\n"), want) {
		t.Fatal("extra section accepted")
	}
}

func TestPRDescriptionSkillContract(t *testing.T) {
	text := roleAsset(t, "roles/plugins/coder/coder-skills/skills/pr-description/SKILL.md")
	front := regexp.MustCompile(`(?s)^---\n(.*?)\n---\n`).FindStringSubmatch(text)
	if len(front) != 2 || !regexp.MustCompile(`(?m)^name:\s*pr-description\s*$`).MatchString(front[1]) || !regexp.MustCompile(`(?m)^description:.*Use when`).MatchString(front[1]) {
		t.Fatal("skill metadata missing")
	}
	if len(strings.Split(strings.TrimSuffix(text, "\n"), "\n")) > 60 {
		t.Fatal("PR skill exceeds line budget")
	}
	requirePluginText(t, text, "## Summary", "## Why", "## Changes", "## Test evidence", "## Risk / rollback", "150-250 words", "## Gates", "verdicts are not supported in hivemill", "Co-Authored-By", "marketing tone", "last section of the body", "list only commands actually run, their exact arguments, and key output")
	absentPluginText(t, text, "🤖 Generated with [Claude Code](https://claude.com/claude-code)")
}

func TestPRRoleEvidenceContract(t *testing.T) {
	requirePluginText(t, roleAsset(t, "roles/coder.md"), "pr-description skill")
	requirePluginText(t, roleAsset(t, "roles/reviewer.md"), "is a blocking finding", ".github/pull_request_template.md")
	requirePluginText(t, roleAsset(t, "roles/judge.md"), "No merge without a template-conformant PR body.")
	// Same 12,000-byte role-pair budget as the retained repository hygiene rule.
	common := roleAsset(t, "roles/_common.md")
	for _, role := range []string{"coder", "reviewer", "judge"} {
		if len(common)+len(roleAsset(t, "roles/"+role+".md")) > 12000 {
			t.Errorf("%s role pair exceeds byte budget", role)
		}
	}
	doc := roleAsset(t, "docs/pr-descriptions.md")
	requirePluginText(t, doc, "Source: owner request M2502; G-007, our own wording.")
	if len(regexp.MustCompile(`(?m)^## Example \d`).FindAllString(doc, -1)) != 2 {
		t.Fatal("expected two PR examples")
	}
}

func TestRoleSkillPointers(t *testing.T) {
	for _, c := range []struct{ role, name, pointer, moved string }{
		{"pm", "audit-checklist", "Follow the audit-checklist skill.", "Check that the acceptance lists together cover the task specs"},
		{"pm", "audit-scope", "follow the audit-scope skill.", ""},
		{"lead", "audit-round", "use the audit-round skill.", "At most 2 audit rounds."},
		{"lead", "fix-loop", "follow the fix-loop skill.", ""},
		{"lead", "park", "follow the park skill.", ""},
		{"director", "close-goal", "use the close-goal skill.", "Only the director (or the owner) signs off, and only the latest audit."},
	} {
		t.Run(c.name, func(t *testing.T) {
			role := roleAsset(t, "roles/"+c.role+".md")
			requirePluginText(t, role, c.pointer)
			paths, err := filepath.Glob(filepath.Join(g2RepoRoot(t), "roles/plugins", c.role, "*/skills", c.name, "SKILL.md"))
			if err != nil || len(paths) != 1 {
				t.Fatalf("expected one skill %s: %v %v", c.name, paths, err)
			}
			b, err := os.ReadFile(paths[0])
			if err != nil {
				t.Fatal(err)
			}
			skill := string(b)
			front := regexp.MustCompile(`(?s)^---\n(.*?)\n---\n`).FindStringSubmatch(skill)
			if len(front) != 2 || !strings.Contains(front[1], "Use when") {
				t.Fatal("skill activation guidance missing")
			}
			if c.moved != "" {
				requirePluginText(t, skill, c.moved)
				absentPluginText(t, role, c.moved)
			}
		})
	}
}

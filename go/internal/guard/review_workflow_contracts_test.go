package guard

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestReviewWorkflowSourceContracts(t *testing.T) {
	src := roleAsset(t, "roles/workflows/multi-angle-review.js")
	end := strings.Index(src, "\n}\n")
	if !strings.HasPrefix(src, "export const meta = {") || end < 0 {
		t.Fatal("first literal metadata missing")
	}
	requirePluginText(t, src[:end], "name: 'multi-angle-review'", "{ title: 'Review' }", "{ title: 'Verify' }")
	absentPluginText(t, src[:end], "${")
	for pat, want := range map[string]int{`\bagent\(`: 2, `key: '`: 3, `\bparallel\(`: 2} {
		if got := len(regexp.MustCompile(pat).FindAllString(src, -1)); got != want {
			t.Errorf("%s: %d want %d", pat, got, want)
		}
	}
	models := []string{}
	for _, m := range regexp.MustCompile(`model: '(\w+)'`).FindAllStringSubmatch(src, -1) {
		models = append(models, m[1])
	}
	if !slices.Equal(models, []string{"sonnet", "opus"}) {
		t.Errorf("models: %v", models)
	}
	requirePluginText(t, src, "phase: 'Review'", "phase: 'Verify'")
	rules := regexp.MustCompile("(?s)const RULES = `(.*?)`\\n").FindStringSubmatch(src)
	if len(rules) != 2 {
		t.Fatal("read-only rules missing")
	}
	requirePluginText(t, rules[1], "must not edit or write any file", "git write commands", "gh pr merge", "gh pr review", "gh pr comment", "must not run any factory command")
	if n := len(regexp.MustCompile("(?m)^\\s+`\\$\\{RULES\\}").FindAllString(src, -1)); n != 2 {
		t.Errorf("rule-prefixed prompts: %d", n)
	}
	if !regexp.MustCompile(`(?s)return \{\s*confirmed,\s*unverified,\s*dropped:.*angles:`).MatchString(src) {
		t.Error("return contract missing")
	}
}

func TestReviewWorkflowGuidanceContracts(t *testing.T) {
	skill := roleAsset(t, "roles/plugins/reviewer/reviewer-skills/skills/multi-angle-review/SKILL.md")
	requirePluginText(t, skill, "roles/hooks/", "roles/settings/", "ci/", ".github/", "> 500", `Workflow(name="reviewer-skills:multi-angle-review"`, "write your own verdict (not supported in hivemill", "do not run the workflow", "never a bare string")
	for _, m := range regexp.MustCompile(`args\s*=\s*(\S)`).FindAllStringSubmatch(skill, -1) {
		if m[1] != "{" {
			t.Error("workflow arguments must be objects")
		}
	}
	requirePluginText(t, roleAsset(t, "roles/plugins/lead/factory-lead/skills/worker-brief/SKILL.md"), "Gated PR: run the multi-angle-review workflow (reviewer skill multi-angle-review) before your verdict.", "1-agent guard-probe workflow")
	pointer := " Gated PR (brief says so): skill `multi-angle-review`."
	requirePluginText(t, roleAsset(t, "roles/reviewer.md"), pointer)
	if len(pointer) > 120 {
		t.Fatal("review pointer exceeds byte budget")
	}
	requirePluginText(t, roleAsset(t, "docs/review-workflow.md"), "500 changed lines", "at most 6 agents", "at most 3 in parallel", "+250-400k tokens", "Off switch")
	requirePluginText(t, roleAsset(t, "docs/per-role-plugins.md"), "`reviewer`")
}

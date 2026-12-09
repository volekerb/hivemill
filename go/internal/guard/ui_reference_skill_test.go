package guard

import "testing"

func TestUIReferenceSkill(t *testing.T) {
	const base = "plugins/hivemill/skills/ui-reference/"
	if findings := lintSkillAsset(base+"SKILL.md", roleAsset(t, base+"SKILL.md")); len(findings) != 0 {
		t.Fatal(findings)
	}
	for _, path := range []string{"README.md", "analysis-template.md", "evals.md", "scripts/capture.go", "scripts/capture_test.go"} {
		if roleAsset(t, base+path) == "" {
			t.Errorf("missing skill dependency: %s", path)
		}
	}
}

package guard

import (
	"strings"
	"testing"
)

// Retain the five policy-asset contracts from test_unblock.py independently of
// the retired Python boss/director/lead routing and permission-dialog command.
func TestBlockedPolicyStandingRules(t *testing.T) {
	text := roleAsset(t, "roles/_common.md")
	head, rules, ok := strings.Cut(text, "## Standing rules (lessons)")
	const rule = "pick No. (L-021, M1767)"
	if !ok || !strings.Contains(rules, rule) || strings.Contains(head, rule) {
		t.Fatal("permission-dialog policy must be in standing rules")
	}
}
func TestBlockedPolicyDeniedStaysDenied(t *testing.T) {
	text := roleAsset(t, "roles/_common.md")
	if !strings.Contains(text, "systemd-run") || strings.Count(text, "L-023") != 1 {
		t.Fatal("denied-command rule missing or duplicated")
	}
}
func TestBlockedPolicyPMAuditScope(t *testing.T) {
	text := roleAsset(t, "roles/pm.md")
	if !strings.Contains(text, "### The audit does NOT redo\nPaper check of records only: follow the audit-scope skill.") || strings.Contains(text, "re-run QA's commands") {
		t.Fatal("PM audit scope changed")
	}
}
func TestBlockedPolicyWorkerSkill(t *testing.T) {
	text := roleAsset(t, "roles/plugins/lead/factory-lead/skills/blocked-worker/SKILL.md")
	for _, word := range []string{"there is no command to answer a session's permission dialog", "hivemill run stop T", "L-021", "M1767", "Use when"} {
		if !strings.Contains(text, word) {
			t.Errorf("blocked-worker skill lacks %q", word)
		}
	}
}
func TestBlockedPolicyWorkerBrief(t *testing.T) {
	text := roleAsset(t, "roles/plugins/lead/factory-lead/skills/worker-brief/SKILL.md")
	if !strings.Contains(text, "a denied command stays denied in every form; stop and report (L-023)") {
		t.Fatal("worker brief lost denied-command policy")
	}
}

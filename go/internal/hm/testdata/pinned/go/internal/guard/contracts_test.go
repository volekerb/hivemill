package guard

import "testing"

// Fixture for the spec lint: a test that pins role prompt text. It is never built.
func TestFixtureGuidance(t *testing.T) {
	requirePluginText(t, roleAsset(t, "roles/pm.md"), "pm-skills:acceptance-template")
	requirePluginText(t, roleAsset(t, "roles/lead.md"), "factory spawn coder --task T")
}

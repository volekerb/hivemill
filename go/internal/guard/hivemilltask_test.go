package guard

import (
	"strings"
	"testing"
)

// T-2436: the one way a task session replaces the body of its own PR is `hivemill pr body` (own-PR-only scope: hm
// TestPRCreateEditsOnlyOwnPR). Every form that names a PR
// number or another PR field stays refused, and no settings allow rule admits a raw edit.
func TestTaskSessionMayRewriteOnlyItsOwnPRBody(t *testing.T) {
	// the allowed form: the body on stdin and nothing else, so no PR number and no other field can be named
	for _, c := range []string{"hivemill pr body --body -", "hivemill pr create --title 'T-1: x' --body -"} {
		if err := Check(c, "/", "coder", false); err != nil {
			t.Errorf("%q refused: %v", c, err)
		}
	}
	for _, c := range []string{
		"hivemill pr edit 12 --body -", "hivemill pr edit --body -", "hivemill pr close 12", "hivemill pr merge 12",
		"hivemill pr comment 12", "hivemill pr edit 12 --base main", "hivemill pr edit 12 --add-label x",
		"hivemill pr body 12 --body -", "hivemill pr body --title x --body -", "hivemill pr body --base main --body -",
		"hivemill pr body --number 12 --body -", "hivemill pr edit 12 --title x",
	} {
		if err := Check(c, "/", "coder", false); err == nil {
			t.Errorf("%q allowed", c)
		}
	}
	coder, ok := rolePermissionSettings(t)["coder"]
	if !ok {
		t.Fatal("no coder settings")
	}
	for _, rule := range coder.Permissions.Allow {
		for _, bad := range []string{"gh pr edit", "gh pr close", "gh pr reopen", "gh api", "gh:*", "gh pr:*", "hivemill pr edit", "hivemill pr *", "hivemill *"} {
			if strings.Contains(rule, bad) {
				t.Errorf("coder allows %q via %q", bad, rule)
			}
		}
	}
}

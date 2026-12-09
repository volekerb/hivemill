package guard

import (
	"strings"
	"testing"
)

// T-2436: the one way a task session replaces the body of its own PR is `hivemill pr create` (the binary edits only
// the open PR of the session's own branch, title and body: hm TestPRCreateEditsOnlyOwnPR). Every form that names a PR
// number or another PR field stays refused, and no settings allow rule admits a raw edit.
func TestTaskSessionMayRewriteOnlyItsOwnPRBody(t *testing.T) {
	if err := Check("hivemill pr create --title 'T-1: x' --body -", "/", "coder", false); err != nil {
		t.Errorf("the own-PR body route is refused: %v", err)
	}
	for _, c := range []string{
		"hivemill pr edit 12 --body -", "hivemill pr edit --body -", "hivemill pr close 12", "hivemill pr merge 12",
		"hivemill pr comment 12", "hivemill pr edit 12 --base main", "hivemill pr edit 12 --add-label x",
	} {
		if err := Check(c, "/", "coder", false); err == nil {
			t.Errorf("%q allowed", c)
		}
	}
	all := rolePermissionSettings(t)
	if _, ok := all["coder"]; !ok {
		t.Fatal("no coder settings")
	}
	for role, p := range all {
		if role != "coder" {
			continue
		}
		for _, rule := range p.Permissions.Allow {
			for _, bad := range []string{"gh pr edit", "gh pr close", "gh pr reopen", "gh api", "hivemill pr edit", "hivemill pr *", "hivemill *"} {
				if strings.Contains(rule, bad) {
					t.Errorf("%s allows %q via %q", role, bad, rule)
				}
			}
		}
	}
}

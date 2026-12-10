package hm

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// T-2307: the task role may run only `hivemill pr create|ready` and the read-only report forms. The guard
// (go/internal/guard/hivemilltask.go) admits the same forms; ci/guard_corpus.json holds the refused ones.
func TestTaskSettingsHivemillAllowsOnlyReadOnlyForms(t *testing.T) {
	raw, err := Asset("task.json.in")
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Permissions struct{ Allow, Deny, Ask []string }
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range d.Permissions.Allow {
		if strings.Contains(r, "hivemill") {
			got = append(got, r)
		}
	}
	want := []string{
		"Bash(hivemill pr create *)", "Bash(hivemill pr body *)", "Bash(hivemill pr ready)",
		"Bash(hivemill report)", "Bash(hivemill report *)",
		"Bash(hivemill waste)", "Bash(hivemill waste *)",
		"Bash(hivemill digest)", "Bash(hivemill digest *)",
		"Bash(hivemill spend)", "Bash(hivemill spend *)",
		"Bash(hivemill run status)", "Bash(hivemill run status *)",
		"Bash(hivemill task show *)", "Bash(hivemill goal show *)", "Bash(hivemill goal tokens *)",
		"Bash(hivemill branches audit)", "Bash(hivemill branches audit *)",
	}
	if !slices.Equal(got, want) {
		t.Errorf("task hivemill allows\n got %q\nwant %q", got, want)
	}
	for _, deny := range []string{"Bash(gh pr merge:*)", "Bash(gh pr create*)", "Bash(sqlite3:*)", "Bash(hivemill digest *-send*)", "Bash(hivemill waste *-alert*)"} {
		if !slices.Contains(d.Permissions.Deny, deny) {
			t.Errorf("deny %s lost", deny)
		}
	}
}

// T-2406: the planner may run the read-only `hivemill branches audit`; every other branches form stays refused.
func TestPlannerMayRunBranchesAudit(t *testing.T) {
	for _, argv := range [][]string{{"hivemill", "branches", "audit"}, {"hivemill", "branches", "audit", "--json"}} {
		if why := plannerCommand(argv); why != "" {
			t.Errorf("%v refused: %s", argv, why)
		}
	}
	for _, argv := range [][]string{{"hivemill", "branches"}, {"hivemill", "branches", "delete", "x"}, {"hivemill", "branches", "prune"}, {"hivemill", "branches", "--audit"}} {
		if why := plannerCommand(argv); why == "" {
			t.Errorf("%v allowed, want refused", argv)
		}
	}
	if why := PlannerBash("hivemill branches audit"); why != "" {
		t.Errorf("PlannerBash refused branches audit: %s", why)
	}
}

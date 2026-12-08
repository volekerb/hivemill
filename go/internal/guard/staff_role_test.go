package guard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestStaffRoleSettingsIsolation(t *testing.T) {
	type settings struct {
		Permissions struct{ Deny []string }
		Env         map[string]string
		Hooks       any
	}
	read := func(role string) settings {
		t.Helper()
		text, err := gtSettingsFromDir(filepath.Join(g2RepoRoot(t), "roles"), role, gtLiveHome, "/zz", "/zz/.config")
		if err != nil {
			t.Fatal(err)
		}
		text = strings.ReplaceAll(text, "--role staff-engineer", "--role reviewer")
		var s settings
		if err := json.Unmarshal([]byte(text), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	staff, reviewer := read("staff-engineer"), read("reviewer")
	for _, deny := range []string{"Bash(gh pr merge:*)", "Bash(git push origin main:*)", "Bash(git push origin HEAD:main:*)", "Bash(git push --force:*)", "Bash(git push -f:*)", "Bash(git push:*)", "Edit", "Write", "NotebookEdit", "Bash(gh pr comment:*)", "Bash(gh pr create:*)", "Bash(gh pr edit:*)", "Bash(gh pr ready:*)", "Bash(gh pr review:*)"} {
		if !slices.Contains(staff.Permissions.Deny, deny) {
			t.Errorf("missing deny: %s", deny)
		}
	}
	if staff.Env["FACTORY_ROLE"] != "staff-engineer" {
		t.Fatal("wrong role", staff.Env)
	}
	socket, ok := staff.Env["HERDR_SOCKET_PATH"]
	if !ok || socket == "" || socket != reviewer.Env["HERDR_SOCKET_PATH"] {
		t.Fatal("socket isolation differs")
	}
	if staff.Hooks == nil || !reflect.DeepEqual(staff.Hooks, reviewer.Hooks) {
		t.Fatal("hooks differ beyond role argument")
	}
}

func TestStaffRolePromptContract(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(g2RepoRoot(t), "roles", "staff-engineer.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if strings.Contains(text, "gh pr comment") {
		t.Fatal("PR comment instruction")
	}
	for _, need := range []string{"request message", "ADR-style report", "Respect the requested length/format; put extra findings in a separate report, not the reply"} {
		if !strings.Contains(text, need) {
			t.Errorf("missing %s", need)
		}
	}
	if n := len(strings.Split(strings.TrimSuffix(text, "\n"), "\n")); n > 35 {
		t.Fatalf("prompt has %d lines", n)
	}
}

func TestStaffRoleCommonEscalationRule(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(g2RepoRoot(t), "roles", "_common.md"))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, line := range strings.Split(string(b), "\n") {
		if strings.Contains(line, "message the staff-engineer") {
			found = true
			if !strings.Contains(line, "Only lead, director and boss") || !strings.Contains(line, "Workers ask their lead") {
				t.Errorf("missing escalation restriction: %s", line)
			}
		}
	}
	if !found {
		t.Fatal("missing staff-engineer escalation rule")
	}
}

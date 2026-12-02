package guard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func leadExport(t *testing.T, home string, membership any) {
	t.Helper()
	doc := map[string]any{"version": 1, "generated_at": time.Now().UTC().Format(time.RFC3339), "config": map[string]string{}, "agent_goals": map[string]string{"lead-a": "G-027", "coder-a": "G-027"}, "task_worktrees": map[string]string{}}
	if membership != nil {
		doc["lead_goals"] = membership
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeExportRaw(t, home, b)
}

func TestLeadGoalScopeThroughShellPayloads(t *testing.T) {
	factoryFix(t, "lead-a")
	home := dbHome(t)
	t.Setenv("FACTORY_HOME", home)
	leadExport(t, home, map[string][]string{"lead-a": {"G-027", "G-028"}, "other-lead": {"G-001"}})
	wrappers := []string{
		"%s", "A=1 %s", "command %s", "env %s", "nice %s", "time %s", "noglob %s",
		"bash -c '%s'", "zsh -c 'noglob %s'", "eval '%s'", "find . -exec %s \\;",
		"trap '%s' EXIT", "bash -c \"trap '%s' EXIT\"", "git -c alias.x='!%s' x",
		"git -c core.pager='%s' status", "git config alias.x '!%s'",
	}
	for _, wrap := range wrappers {
		for _, goal := range []string{"G-027", "G-028", "G-001"} {
			cmd := strings.Replace(wrap, "%s", "factory goal show "+goal, 1)
			t.Run(cmd, func(t *testing.T) {
				err := Check(cmd, "", "lead", true)
				if goal == "G-001" {
					if err == nil || !strings.Contains(err.Error(), "broad factory reads") {
						t.Fatalf("want scope denial, got %v", err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
			})
		}
	}
	for _, flag := range []string{"--org cursor", "--note x", "--title t", "--priority 1", "--project p", "--reason because", "--org=cursor"} {
		for _, goal := range []string{"G-028", "G-001"} {
			err := Check("factory goal "+flag+" show "+goal, "", "lead", true)
			if (err == nil) != (goal == "G-028") {
				t.Errorf("%s %s: %v", flag, goal, err)
			}
		}
	}
	for _, cmd := range []string{"factory goal list", "factory task list", "factory spawn coder"} {
		if err := Check(cmd, "", "lead", true); err != nil {
			t.Errorf("unrelated operation %q: %v", cmd, err)
		}
	}
	for _, role := range []string{"boss", "director"} {
		if err := Check("factory goal show G-001", "", role, true); err != nil {
			t.Errorf("%s: %v", role, err)
		}
	}
	t.Setenv("FACTORY_AGENT", "coder-a")
	if err := Check("factory goal show G-028", "", "coder", false); err == nil {
		t.Fatal("coder gained sibling goal access")
	}
	if err := Check("factory goal show G-027", "", "coder", false); err != nil {
		t.Fatal(err)
	}
}

func TestLeadGoalScopeInspectsLocalScripts(t *testing.T) {
	factoryFix(t, "lead-a")
	home := dbHome(t)
	t.Setenv("FACTORY_HOME", home)
	leadExport(t, home, map[string][]string{"lead-a": {"G-028"}})
	wd := t.TempDir()
	for _, name := range []string{"show.sh", "factory"} {
		for _, body := range []string{"factory goal show G-001", "trap 'factory goal show G-001' EXIT"} {
			if err := os.WriteFile(filepath.Join(wd, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			for _, suffix := range []string{"", " goal show G-028"} {
				if err := Check("./"+name+suffix, wd, "lead", true); err == nil || !strings.Contains(err.Error(), "broad factory reads") {
					t.Fatalf("%s %s: %v", name, body, err)
				}
			}
		}
	}
}

func TestLeadGoalScopeFailsClosedWithoutMembership(t *testing.T) {
	factoryFix(t, "lead-a")
	home := dbHome(t)
	t.Setenv("FACTORY_HOME", home)
	for _, membership := range []any{nil, map[string][]string{}, map[string][]string{"other-lead": {"G-028"}}} {
		leadExport(t, home, membership)
		if err := Check("factory goal show G-028", "", "lead", true); err == nil {
			t.Fatal("missing ownership allowed")
		}
	}
	leadExport(t, home, map[string][]string{"lead-a": {"G-028"}})
	b, err := os.ReadFile(guardExportPath())
	if err != nil {
		t.Fatal(err)
	}
	writeExportRaw(t, home, []byte(setStamp(string(b), "2001-01-01T00:00:00Z")))
	if err := Check("factory goal show G-028", "", "lead", true); !IsClosed(err) {
		t.Fatalf("stale export: %v", err)
	}
	t.Setenv("FACTORY_HOME", t.TempDir())
	if err := Check("factory goal show G-028", "", "lead", true); err == nil {
		t.Fatal("no DB allowed")
	}
}

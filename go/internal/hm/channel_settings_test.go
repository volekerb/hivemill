package hm

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestStableSettingsExecuteStableGuardAndStop(t *testing.T) {
	r, _ := testRunner(t, "")
	stable := filepath.Join(t.TempDir(), "with space", "hivemill")
	edge := filepath.Join(t.TempDir(), "edge")
	for p, body := range map[string]string{stable: "#!/bin/sh\necho stable\n", edge: "#!/bin/sh\necho edge\n"} {
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}
	old := SelfBinary
	SelfBinary = func() (string, error) { return edge, nil }
	t.Cleanup(func() { SelfBinary = old })
	commands := []map[string]string{{"command": "sh " + GuardShim(r.Env.Home) + " --role coder"}, {"command": filepath.Join(r.Env.UserHome, ".local", "bin", "hivemill") + " gate hook"}, {"command": edge + " run hook-session"}}
	data, _ := json.Marshal(map[string]any{"hooks": commands, "description": edge + " should remain documentation"})
	path := filepath.Join(r.Env.Home, "roles", "hivemill", "task.json.in")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	rendered, err := renderSettings(r.Env, "task", stable)
	if err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(rendered)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Hooks       []struct{ Command string }
		Description string
	}
	if err = json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Description != edge+" should remain documentation" {
		t.Fatal("rewrote unrelated settings text")
	}
	for _, hook := range doc.Hooks {
		out, err := exec.Command("sh", "-c", hook.Command).CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != "stable" {
			t.Errorf("command %q: %q %v", hook.Command, out, err)
		}
	}
}

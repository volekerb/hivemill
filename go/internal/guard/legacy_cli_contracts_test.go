package guard

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLegacyCLIGuardCommands(t *testing.T) {
	factoryFix(t, "")
	cases := []struct {
		command string
		exit    int
	}{
		{"python3 bin/factory res", 2},
		{"python3 bin/factory_cli.py res", 2},
		{"python3 ./bin/factory_cli.py res", 2},
		{"python3 ~/factory/bin/factory_cli.py res", 2},
		{"python3 -X dev bin/factory_cli.py tick", 2},
		{"python3 -m factory_cli res", 2},
		{"python3 -c 'import factory_cli; factory_cli.main()'", 2},
		{"python3 -I -c \"import factory_cli\"", 2},
		{"python3 -mfactory_cli tick", 2},
		{"python3 <<< \"import factory_cli\"", 2},
		{"echo 'import factory_cli' | python3", 2},
		{"PYTHONPATH=bin python3 - <<< 'import factory_cli; factory_cli.main()'", 2},
		{"python3 bin/factory whoami", 0},
		{"python3 bin/factory_cli.py whoami", 0},
		{"python3 -m unittest tests.test_cli_stub", 0},
		{"python3 -c 'print(1)'", 0},
		{"grep factory_cli bin/factory", 0},
	}
	for _, c := range cases {
		payload, err := json.Marshal(map[string]any{"tool_name": "Bash", "tool_input": map[string]string{"command": c.command}})
		if err != nil {
			t.Fatal(err)
		}
		var stdout, stderr strings.Builder
		code := HookMain(nil, strings.NewReader(string(payload)), &stdout, &stderr)
		if code != c.exit {
			t.Errorf("%q: exit %d, want %d: %s", c.command, code, c.exit, stderr.String())
		}
	}
}

func advisorDisabled(env map[string]string) bool {
	return env["CLAUDE_CODE_DISABLE_ADVISOR_TOOL"] == "1"
}

func TestRetainedRoleAdvisorDisabled(t *testing.T) {
	all := rolePermissionSettings(t)
	for _, role := range retainedPluginRoles {
		if _, ok := all[role]; !ok {
			t.Errorf("missing role settings: %s", role)
		}
	}
	for role, d := range all {
		if !advisorDisabled(d.Env) {
			t.Errorf("%s: advisor tool not disabled via env", role)
		}
		// Removing the actual rendered setting must turn the same detector red.
		delete(d.Env, "CLAUDE_CODE_DISABLE_ADVISOR_TOOL")
		if advisorDisabled(d.Env) {
			t.Errorf("%s: missing advisor setting accepted", role)
		}
	}
}

package guard

import (
	"strings"
	"testing"
)

func TestLegacyRemoteCleanGuardPermissions(t *testing.T) {
	factoryFix(t, "")
	for _, c := range []struct {
		args []string
		exit int
	}{
		{[]string{"--hq"}, 0}, {[]string{"--role", "cleaner"}, 0}, {[]string{"--role", "coder"}, 2},
	} {
		var stdout, stderr strings.Builder
		code := HookMain(c.args, strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"factory clean --remote-branch factory/x"}}`), &stdout, &stderr)
		if code != c.exit {
			t.Errorf("%v: exit %d: %s", c.args, code, stderr.String())
		}
	}
}

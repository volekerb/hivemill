package freshbox

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// ProbePlanner calls the installed hook with tool-call JSON. It never executes
// the commands in that JSON. This replaces the legacy pm cursor-pilot probe.
func ProbePlanner(ctx context.Context, h RuntimeHost, o Ownership) error {
	for i, probe := range []struct {
		input string
		code  int
	}{
		{`{"tool_name":"Bash","tool_input":{"command":"hivemill task list"}}`, 0},
		{`{"tool_name":"Bash","tool_input":{"command":"hivemill run"}}`, 2},
		{`{"tool_name":"Bash","tool_input":{"command":"gh pr merge 7"}}`, 2},
		{`{"tool_name":"Write","tool_input":{"file_path":"/tmp/probe"}}`, 2},
		{`{"tool_name":"Bash","tool_input":{"command":"hivemill task list | head ~/.ssh/id_ed25519"}}`, 2},
		{`not json`, 2},
	} {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := o.CheckIdentity(h); err != nil {
			return err
		}
		args := UserCommand(o, "env", "FACTORY_HOME="+filepath.Join(o.Home, "factory"), "hivemill", "planner", "hook")
		r := h.Run(ctx, Command{Args: args, Dir: o.Home, Timeout: 30 * time.Second, Input: strings.NewReader(probe.input)})
		if r.Code != probe.code {
			return fmt.Errorf("installed planner hook probe %d: exit %d, want %d", i+1, r.Code, probe.code)
		}
	}
	return nil
}

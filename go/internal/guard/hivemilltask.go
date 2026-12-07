package guard

import "strings"

// T-2307: a task session (worker role coder) may run only these hivemill forms; every other subcommand is refused.
// The settings template go/internal/hm/assets/task.json.in allows the same forms. The read-only reports take any
// flags or arguments; `pr ready` takes none. A leading global flag (`hivemill --x report`) is refused: fail closed.
var taskHivemillForms = []struct {
	sub    []string
	noArgs bool
}{
	{sub: []string{"pr", "create"}},
	{sub: []string{"pr", "ready"}, noArgs: true},
	{sub: []string{"report"}},
	{sub: []string{"waste"}},
	{sub: []string{"digest"}},
	{sub: []string{"spend"}},
	{sub: []string{"run", "status"}},
	{sub: []string{"task", "show"}},
	{sub: []string{"goal", "show"}},
	{sub: []string{"goal", "tokens"}},
}

// taskHivemillAllowed reports whether rest (the words after `hivemill`) is one of the task session's forms.
func taskHivemillAllowed(rest []string) bool {
	for _, f := range taskHivemillForms {
		if len(rest) < len(f.sub) {
			continue
		}
		match := true
		for i, w := range f.sub {
			if rest[i] != w {
				match = false
				break
			}
		}
		if match && (!f.noArgs || len(rest) == len(f.sub)) {
			return true
		}
	}
	return false
}

func (a *Analyzer) taskHivemill(name string, rest []string) error {
	if a.Role != "coder" || a.HQ || name != "hivemill" || taskHivemillAllowed(rest) {
		return nil
	}
	return blockf("hivemill " + strings.Join(rest, " ") + ": a task session may run only `hivemill pr create`, " +
		"`hivemill pr ready` and the read-only report, waste, digest, spend, run status, task show, goal show " +
		"and goal tokens; ask your lead for anything else")
}

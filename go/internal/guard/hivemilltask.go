package guard

import "strings"

// T-2307: a task session (worker role coder) may run only these hivemill forms; every other subcommand is refused.
// The settings template go/internal/hm/assets/task.json.in allows the same forms, and the hivemill binary's actor
// gate (go/cmd/hivemill) admits them for a task actor. The read-only reports take any flags except the ones with a
// side effect (offFlag); show and tokens need an id; `pr ready` takes nothing. A leading global flag
// (`hivemill --x report`) is refused: fail closed.
var taskHivemillForms = []struct {
	sub     []string
	noArgs  bool
	needArg bool
	offFlag string // a flag of this name (any dash count, with or without =value) writes or alerts: refused
}{
	{sub: []string{"pr", "create"}},
	{sub: []string{"pr", "ready"}, noArgs: true},
	{sub: []string{"report"}},
	{sub: []string{"waste"}, offFlag: "alert"},
	{sub: []string{"digest"}, offFlag: "send"},
	{sub: []string{"spend"}},
	{sub: []string{"run", "status"}},
	{sub: []string{"task", "show"}, needArg: true},
	{sub: []string{"goal", "show"}, needArg: true},
	{sub: []string{"goal", "tokens"}, needArg: true},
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
		if !match {
			continue
		}
		extra := rest[len(f.sub):]
		if (f.noArgs && len(extra) > 0) || (f.needArg && len(extra) == 0) {
			return false
		}
		for _, w := range extra {
			if f.offFlag != "" && strings.HasPrefix(w, "-") {
				if n, _, _ := strings.Cut(strings.TrimLeft(w, "-"), "="); n == f.offFlag {
					return false
				}
			}
		}
		return true
	}
	return false
}

// isHivemillName reports whether a command word's basename is hivemill, or a glob the shell may expand to it.
func isHivemillName(name string) bool {
	if name == "hivemill" {
		return true
	}
	return name != "[" && name != "[[" && strings.ContainsAny(name, "*?[") && fnmatchCase("hivemill", name)
}

func (a *Analyzer) taskHivemill(name string, rest []string) error {
	if a.Role != "coder" || a.HQ || !isHivemillName(name) || (name == "hivemill" && taskHivemillAllowed(rest)) {
		return nil
	}
	return blockf("hivemill " + strings.Join(rest, " ") + ": a task session may run only `hivemill pr create`, " +
		"`hivemill pr ready` and the read-only report, waste, digest, spend, run status, task show, goal show " +
		"and goal tokens (no digest --send, no waste --alert); ask your lead for anything else")
}

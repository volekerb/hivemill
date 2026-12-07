package guard

import (
	"regexp"
	"strings"
)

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

// reSubcommandWord is a word that may be a hivemill subcommand: lower-case letters and dashes.
var reSubcommandWord = regexp.MustCompile(`^[a-z][a-z-]*$`)

// taskHivemill refuses a hivemill form outside taskHivemillForms in a coder session. inLoose: the word was found
// while scanning a wrapper's arguments (loose), where it may be a path argument (`go test ./cmd/hivemill`,
// `cp bin/hivemill x`), not the command; there it is judged only when a subcommand word follows it. A command run
// with HOME and FACTORY_HOME in the scratchpad (scratchHomes, as for `factory init`) tests a hivemill build and
// is not refused.
func (a *Analyzer) taskHivemill(name string, rest, assigns []string, inLoose bool) error {
	if a.Role != "coder" || a.HQ || !isHivemillName(name) || (name == "hivemill" && taskHivemillAllowed(rest)) {
		return nil
	}
	if inLoose && (len(rest) == 0 || !reSubcommandWord.MatchString(rest[0])) {
		return nil
	}
	if a.scratchHomesFor(assigns, a.loneCommandOf(func(w string) bool { return pyBasename(w) == "hivemill" })) {
		return nil
	}
	return blockf(name + " " + strings.Join(rest, " ") + ": a hivemill session may run only `hivemill pr create`, " +
		"`hivemill pr ready` and the read-only report, waste, digest, spend, run status, task show, goal show " +
		"and goal tokens (no digest --send, no waste --alert); to test a hivemill build, set HOME and FACTORY_HOME " +
		"to scratchpad paths; ask your lead for anything else")
}

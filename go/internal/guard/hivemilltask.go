package guard

import (
	"os"
	"path/filepath"
	"slices"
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
	exact   []string // when set, the words after sub must be exactly these
	offFlag string   // a flag of this name (any dash count, with or without =value) writes or alerts: refused
}{
	{sub: []string{"pr", "create"}},
	{sub: []string{"pr", "body"}, exact: []string{"--body", "-"}}, // T-2436: replaces the body of the session's own open PR; names no PR and no other field
	{sub: []string{"pr", "ready"}, noArgs: true},
	{sub: []string{"report"}},
	{sub: []string{"waste"}, offFlag: "alert"},
	{sub: []string{"digest"}, offFlag: "send"},
	{sub: []string{"spend"}},
	{sub: []string{"run", "status"}},
	{sub: []string{"task", "show"}, needArg: true},
	{sub: []string{"goal", "show"}, needArg: true},
	{sub: []string{"goal", "tokens"}, needArg: true},
	{sub: []string{"branches", "audit"}},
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
		if f.exact != nil && !slices.Equal(extra, f.exact) {
			return false
		}
		if (f.noArgs && len(extra) > 0) || (f.needArg && len(extra) == 0) {
			return false
		}
		for _, w := range extra {
			if f.offFlag != "" && strings.ContainsAny(w, "*?[{~$`") { // the shell may expand it to the refused flag
				return false
			}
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

// hivemillCommands are the top-level subcommands of go/cmd/hivemill/main.go. Inside a wrapper's arguments a
// hivemill word is judged only when one of them follows it: `grep -rn hivemill docs` is a search.
var hivemillCommands = set("affected", "ask", "backup", "boss", "branches", "brief", "check", "clean", "config", "console",
	"daemon", "digest", "drain", "eval", "gate", "goal", "guard", "health", "herdr", "inbox", "init", "judge",
	"launchd", "lesson", "local", "machine", "merge", "obs", "otel", "planner", "pr", "project", "proofs",
	"redmain", "release", "release-run", "report", "restore", "resume", "run", "spend", "standby", "task",
	"upstream", "waste", "worker-credential")

// hivemillCommandIn reports whether the words after a wrapped hivemill word may name a hivemill command: the first
// word is a command, or a glob or expansion that may become one, or it is a flag and a later word is a command.
// `go test ./cmd/hivemill -count=1` and `grep hivemill -r docs` name none; `timeout 5 hivemill [d]rain` and
// `timeout 5 ./bin/hivemill --owner-words x drain` do.
func hivemillCommandIn(rest []string) bool {
	for i, w := range rest {
		if in(hivemillCommands, w) || i == 0 && w != "{}" && strings.ContainsAny(w, "*?[{$`") {
			return true
		}
		if i == 0 && !strings.HasPrefix(w, "-") {
			return false
		}
	}
	return false
}

// taskHivemill refuses a hivemill form outside taskHivemillForms in a coder session. The forms are admitted only
// for the literal command word `hivemill` (the installed binary on PATH): a path-named build (`./bin/hivemill`)
// carries its own, possibly edited, actor gate. inLoose: the word was found while scanning a wrapper's arguments
// (loose), where it may be an argument (`go test ./cmd/hivemill`, `grep -rn hivemill docs`): it is judged only
// when a hivemill command follows it (hivemillCommandIn). A subcommand the wrapper fills in (`xargs hivemill`,
// `parallel hivemill ::: drain`) is left to the binary's actor gate, the boundary for mutations, as are builds run
// under another name or by `go run`. A lone command
// run with HOME and FACTORY_HOME in the scratchpad and no coordinator configured (scratchHomes, as for
// `factory init`) tests a build and is not refused.
func (a *Analyzer) taskHivemill(word, name string, rest, assigns []string, inLoose bool) error {
	if a.Role != "coder" || a.HQ || !isHivemillName(name) || (word == "hivemill" && taskHivemillAllowed(rest)) {
		return nil
	}
	if inLoose && a.dataWrap { // `cp hivemill dist`: a file argument, never run
		return nil
	}
	if inLoose && !hivemillCommandIn(rest) {
		return nil
	}
	if a.scratchHomesFor(assigns, a.loneCommandOf(func(w string) bool { return pyBasename(w) == "hivemill" })) &&
		a.noCoordinator(assigns) {
		return nil
	}
	return blockf(strings.Join(append([]string{word}, rest...), " ") + ": a hivemill session may run only `hivemill pr create`, `hivemill pr body`, " +
		"`hivemill pr ready` and the read-only report, waste, digest, spend, run status, task show, goal show, " +
		"goal tokens and branches audit (no digest --send, no waste --alert, no glob in their flags), as the plain word hivemill; " +
		"test a hivemill change with go test; ask your lead for anything else")
}

// noCoordinator reports that hivemill would not forward the command to a coordinator (go/cmd/hivemill/forward.go):
// HIVEMILL_COORDINATOR is unset and the command's HOME holds no .config/hivemill/coordinator file.
func (a *Analyzer) noCoordinator(assigns []string) bool {
	for _, x := range assigns {
		if strings.HasPrefix(x, "HIVEMILL_COORDINATOR=") {
			return false
		}
	}
	if _, ok := a.vars["HIVEMILL_COORDINATOR"]; ok || os.Getenv("HIVEMILL_COORDINATOR") != "" {
		return false
	}
	home, set := "", false
	for _, x := range assigns {
		if v, ok := strings.CutPrefix(x, "HOME="); ok {
			home, set = v, true
		}
	}
	if pv, ok := a.vars["HOME"]; ok && !set {
		home, set = pv, true
	}
	if !set {
		home = os.Getenv("HOME")
	}
	_, err := os.Lstat(filepath.Join(home, ".config", "hivemill", "coordinator"))
	return home != "" && os.IsNotExist(err)
}

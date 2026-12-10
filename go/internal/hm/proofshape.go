package hm

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Proof-shape rules of the spec gate (L-061): a cmd: proof written so that it fails when the work is right. The gate
// runs a cmd: proof as `bash -o pipefail -c` in the task worktree root, so two shapes can never pass there. Both read
// the proof and never run it.

// shellPipelines splits a shell command into pipelines of stages of words, with quotes removed. A quoted `|`, `&&` or
// `;` is part of a word. `;`, `&&`, `||`, `&`, a newline and a parenthesis end a pipeline; a `$(` starts one of its
// own, so an inner pipeline is read as the pipeline it is.
func shellPipelines(command string) [][][]string {
	var (
		out   [][][]string
		pipe  [][]string
		stage []string
		word  strings.Builder
		have  bool
		quote rune
	)
	endWord := func() {
		if have {
			stage = append(stage, word.String())
			word.Reset()
			have = false
		}
	}
	endStage := func() {
		endWord()
		if len(stage) > 0 {
			pipe = append(pipe, stage)
		}
		stage = nil
	}
	endPipe := func() {
		endStage()
		if len(pipe) > 0 {
			out = append(out, pipe)
		}
		pipe = nil
	}
	rs := []rune(command)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case quote == '\'':
			if c == '\'' {
				quote = 0
			} else {
				word.WriteRune(c)
			}
		case quote == '"':
			switch {
			case c == '"':
				quote = 0
			case c == '\\' && i+1 < len(rs):
				i++
				word.WriteRune(rs[i])
			default:
				word.WriteRune(c)
			}
		case c == '\'' || c == '"':
			quote, have = c, true
		case c == '\\' && i+1 < len(rs):
			i++
			word.WriteRune(rs[i])
			have = true
		case c == '#' && !have:
			for i < len(rs) && rs[i] != '\n' {
				i++
			}
			endPipe()
		case c == '|' && i+1 < len(rs) && rs[i+1] == '|', c == '&', c == ';', c == '\n', c == '(', c == ')':
			if c == '|' || c == '&' && i+1 < len(rs) && rs[i+1] == '&' {
				i++
			}
			endPipe()
		case c == '|':
			if i+1 < len(rs) && rs[i+1] == '&' {
				i++
			}
			endStage()
		case c == ' ' || c == '\t' || c == '\r':
			endWord()
		default:
			word.WriteRune(c)
			have = true
		}
	}
	endPipe()
	return out
}

// stageCommand is the words of a pipeline stage past a leading `!`, `time` and NAME=value assignments.
func stageCommand(stage []string) []string {
	for len(stage) > 0 && (stage[0] == "!" || stage[0] == "time" || assignRe.MatchString(stage[0])) {
		stage = stage[1:]
	}
	return stage
}

func isGrepWord(w string) bool { return w == "grep" || w == "egrep" || w == "fgrep" }

// zeroCheckStage reports a stage that passes only on a count or text of 0: `grep -x 0`, `grep -qx '^0$'`,
// `[ ... = 0 ]`, `test ... -eq 0`.
func zeroCheckStage(cmd []string) bool {
	if len(cmd) < 2 {
		return false
	}
	switch {
	case isGrepWord(cmd[0]):
		for _, a := range cmd[1:] {
			switch a {
			case "0", "^0", "0$", "^0$", "^[[:space:]]*0$", "^ *0$", `^\s*0$`:
				return true
			}
		}
	case cmd[0] == "[" || cmd[0] == "test":
		for i, a := range cmd[1:] {
			if a == "0" && i > 0 && (cmd[i] == "=" || cmd[i] == "==" || cmd[i] == "-eq") {
				return true
			}
		}
	}
	return false
}

// pipefailGrepStage returns the non-final `grep` of a pipeline that a zero check follows ("" = none). Under pipefail the
// pipeline exits with that grep's status, 1 when it selects nothing, which is the case such a proof passes in.
func pipefailGrepStage(pipe [][]string) string {
	for j := len(pipe) - 1; j > 0; j-- {
		if !zeroCheckStage(stageCommand(pipe[j])) {
			continue
		}
		for i := 0; i < j; i++ {
			if c := stageCommand(pipe[i]); len(c) > 0 && isGrepWord(c[0]) {
				return strings.Join(c, " ")
			}
		}
	}
	return ""
}

// PipefailProblems reports each cmd: proof expecting exit 0 whose pipeline passes only when a non-final grep selects
// nothing: the gate's pipefail makes that pipeline exit 1 (the L-061 proof `... | grep -vxE ... | wc -l | grep -x 0`).
// A proof that turns pipefail off, or that handles the grep's exit status with `|| true`, is left alone. It is a filing
// rule (FilingProblems): dispatch keeps to LintProblems, so a task filed before it still runs.
func PipefailProblems(acceptance string) []string {
	var probs []string
	for _, c := range Criteria(acceptance) {
		if c.Kind != "cmd" || c.Proof == "" {
			continue
		}
		if m := exitRe.FindStringSubmatch(strings.TrimSpace(c.Expect)); m == nil || strings.TrimLeft(m[1], "0") != "" {
			continue
		}
		if strings.Contains(c.Proof, "+o pipefail") || strings.Contains(c.Proof, "|| true") || strings.Contains(c.Proof, "|| :") {
			continue
		}
		for _, pipe := range shellPipelines(c.Proof) {
			if g := pipefailGrepStage(pipe); g != "" {
				probs = append(probs, fmt.Sprintf("criterion %d: cmd: passes only when `%s` selects nothing, and the gate runs it with "+
					"pipefail, so that grep exits 1 and the proof fails when the work is right: test the exit code instead, "+
					"as `! git diff --name-only origin/main...HEAD | grep -qvxE '<allowed paths>'` for \"no other file changed\" "+
					"or `! grep -q PATTERN FILE` for \"no match\"", c.ID, truncate(g, 60)))
				break
			}
		}
	}
	return probs
}

// goBuildVerbs are the go subcommands whose package arguments are paths relative to the directory they run in.
var goBuildVerbs = map[string]bool{"test": true, "vet": true, "build": true}

// relativeGoPackage reports a package argument written relative to the working directory (./x, ./..., .).
func relativeGoPackage(a string) bool {
	return a == "." || a == "./..." || strings.HasPrefix(a, "./") || strings.HasPrefix(a, "../")
}

// goModuleDir is the directory of the repo's Go module when go.mod is not at the repo root ("" = at the root, none or
// repo unknown): a directory below the root that holds go.mod, go first.
func goModuleDir(repo string) string {
	if st, err := os.Stat(repo); repo == "" || err != nil || !st.IsDir() {
		return ""
	}
	if _, err := os.Stat(filepath.Join(repo, "go.mod")); err == nil {
		return ""
	}
	if _, err := os.Stat(filepath.Join(repo, "go", "go.mod")); err == nil {
		return "go"
	}
	subs, _ := filepath.Glob(filepath.Join(repo, "*", "go.mod"))
	if len(subs) == 1 {
		return filepath.Base(filepath.Dir(subs[0]))
	}
	return ""
}

// ModuleDirProblems reports each cmd: and shell test: proof that runs go test, vet or build on a relative package path
// where the gate does not run it inside the Go module: the repo (the project checkout, "" = unknown, so no check) has
// its go.mod below the root, and the proof has neither `go -C <dir>` nor a `cd <dir> &&` before the command, so the tool
// fails with "directory prefix . does not contain main module". A filing rule like ProofProgramProblems.
func ModuleDirProblems(acceptance, repo string) []string {
	dir := goModuleDir(repo)
	if dir == "" {
		return nil
	}
	var probs []string
	for _, c := range Criteria(acceptance) {
		shell := c.Kind == "cmd" || c.Kind == "test" && strings.ContainsAny(strings.TrimSpace(c.Proof), " \t")
		if !shell || c.Proof == "" {
			continue
		}
		if bad := outsideModuleGo(c.Proof); bad != "" {
			probs = append(probs, fmt.Sprintf("criterion %d: %s: `%s` runs in the repo root, where go.mod is not (the module is in %s/): "+
				"write `go -C %s %s ...` or `cd %s && ...`", c.ID, c.Kind, truncate(bad, 60), dir, dir,
				strings.Join(strings.Fields(bad)[1:2], ""), dir))
		}
	}
	return probs
}

// outsideModuleGo returns the first go test, vet or build command of proof that has a relative package argument and no
// -C flag, with no `cd` to another directory before it ("" = none).
func outsideModuleGo(proof string) string {
	for _, pipe := range shellPipelines(proof) {
		for _, stage := range pipe {
			cmd := stageCommand(stage)
			switch {
			case len(cmd) > 0 && (cmd[0] == "cd" || cmd[0] == "pushd"):
				return "" // the rest of the proof runs elsewhere, which only the shell can tell
			case len(cmd) < 2 || cmd[0] != "go":
				continue
			}
			if strings.HasPrefix(cmd[1], "-C") {
				continue
			}
			if !goBuildVerbs[cmd[1]] {
				continue
			}
			for _, a := range cmd[2:] {
				if relativeGoPackage(a) {
					return strings.Join(cmd, " ")
				}
			}
		}
	}
	return ""
}

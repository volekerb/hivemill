package hm

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"factory/go/internal/shlex"
)

// ProofProgramProblems reports each cmd: proof the gate could only fail (L-057): its first program does not resolve,
// as with a proof written in prose, or `=>` names no exit code. It reads the proof and never runs it. repo is the
// project checkout a relative program path is looked up in ("" or not on this host = such a path is not checked). It
// is a filing rule (task add, update and lint): dispatch keeps to LintProblems, so a task filed before it still runs.
func ProofProgramProblems(acceptance, repo string) []string {
	var probs []string
	for _, c := range Criteria(acceptance) {
		// LintProblems already refuses an empty proof, a missing `=>` and a comparison in words
		if c.Kind != "cmd" || c.Proof == "" || c.Expect == "" || proseExpectRe.MatchString(c.Expect) {
			continue
		}
		if word := unresolvedProgram(c.Proof, repo); word != "" {
			probs = append(probs, fmt.Sprintf("criterion %d: cmd: starts with %q, which is no shell builtin, program on PATH "+
				"or existing path: write the exact command, not prose", c.ID, truncate(word, 60)))
		} else if !exitRe.MatchString(c.Expect) {
			probs = append(probs, fmt.Sprintf("criterion %d: `=> %s` names no exit code: write `=> exit N` and make the "+
				"command test its output (grep ... >/dev/null)", c.ID, truncate(c.Expect, 60)))
		}
	}
	return probs
}

var assignRe = regexp.MustCompile(`^[A-Za-z_]\w*\+?=`)

// shellWords are the builtins and reserved words a bash command may start with.
var shellWords = strings.Fields(". : [ [[ alias bg bind break builtin caller case cd command compgen complete continue " +
	"coproc declare dirs disown echo enable eval exec exit export false fc fg for function getopts hash help history " +
	"if jobs kill let local logout mapfile popd printf pushd pwd read readarray readonly return select set shift shopt " +
	"source suspend test time times trap true type typeset ulimit umask unalias unset until wait while")

// unresolvedProgram returns the first program of command when it does not resolve ("" = it does, or only the shell
// can tell, as with $HOME/bin/x). Leading assignments, subshell and group openers and `!` are passed over.
func unresolvedProgram(command, repo string) string {
	words, err := shlex.Script(command)
	if err != nil { // a lone quote, as in prose with an apostrophe
		words = strings.Fields(command)
	}
	for i := 0; i < len(words); i++ {
		w, next := words[i], ""
		if i+1 < len(words) {
			next = words[i+1]
		}
		switch {
		case strings.HasPrefix(w, "((") || strings.HasPrefix(next, "()") || strings.ContainsAny(next, "<>") && numRe.MatchString(w):
			return "" // arithmetic, a function definition or a leading redirect
		case w == "!" || w == "{" || w != "" && strings.Trim(w, "();&|") == "":
		case assignRe.MatchString(w):
			if strings.ContainsAny(w, "`") || strings.Contains(w, "${") ||
				(strings.HasSuffix(w, "$") || strings.HasSuffix(w, "=")) && strings.HasPrefix(next, "(") {
				return "" // VAR=$(...), `...`, ${...} or an array: their words are not the program
			}
			if strings.HasPrefix(w, "PATH=") || strings.HasPrefix(w, "PATH+=") {
				return "" // the proof sets its own PATH, which only the shell can search
			}
		case strings.ContainsAny(w, "$`<>") || slices.Contains(shellWords, w):
			return ""
		case programResolves(w, repo):
			return ""
		default:
			return w
		}
	}
	return ""
}

func programResolves(name, repo string) bool {
	if !strings.Contains(name, "/") {
		_, err := exec.LookPath(name)
		return err == nil
	}
	if rest, ok := strings.CutPrefix(name, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return true
		}
		name = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(name) {
		if st, err := os.Stat(repo); repo == "" || err != nil || !st.IsDir() {
			return true
		}
		name = filepath.Join(repo, name)
	}
	_, err := os.Stat(name)
	return err == nil
}

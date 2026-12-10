package hm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// L-057: a cmd: proof written as prose, with a program that does not exist or with no exit code is refused at filing.
func TestLintRefusesProseProof(t *testing.T) {
	acc := "1. a - cmd:true => exit 0\n" +
		"2. b - cmd:The export page shows every order => exit 0\n" +
		"3. c - cmd:ZZ=1 zz-no-such-program --check => exit 0"
	p := ProofProgramProblems(acc, t.TempDir())
	if len(p) != 2 || !strings.HasPrefix(p[0], `criterion 2: cmd: starts with "The"`) ||
		!strings.HasPrefix(p[1], `criterion 3: cmd: starts with "zz-no-such-program"`) {
		t.Fatalf("problems: %q", p)
	}
	for proof, want := range map[string]string{
		"true => the page loads":           "names no exit code",
		"grep -c a b => 1":                 "names no exit code",
		"git diff --name-only => empty":    "names no exit code",
		"./zz-missing.sh => exit 0":        `"./zz-missing.sh"`,
		"/zz/missing/go test => exit 0":    `"/zz/missing/go"`,
		"! (zz-no-such-program) => exit 1": `"zz-no-such-program"`,
		"A=1; zz-no-such-program => rc=0":  `"zz-no-such-program"`,
		"Don't break the build => exit 0":  `"Don't"`,
	} {
		p := ProofProgramProblems("1. x - cmd:"+proof, t.TempDir())
		if len(p) != 1 || !strings.Contains(p[0], want) || strings.Contains(p[0], "\n") {
			t.Errorf("%q: %q", proof, p)
		}
	}
}

func TestLintAcceptsResolvableProof(t *testing.T) {
	repo, marker := t.TempDir(), filepath.Join(t.TempDir(), "ran")
	if err := os.WriteFile(filepath.Join(repo, "check.sh"), []byte("true\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, proof := range []string{
		"cd go && go test ./internal/hm/ => exit 0",
		"set -o pipefail; true | grep -q x => exit 1",
		"GOTOOLCHAIN=local ZZ='a b' sh -c true => exit 0",
		"/bin/sh -c true => rc=0",
		"./check.sh => exit 0",
		"(cd go && true) => exit 0",
		"! grep -q zz check.sh => exit 0",
		`[ -f check.sh ] => exit 0`,
		`"$HOME/bin/zz" => exit 0`,
		"N=$(ls | wc -l) test 1 = 1 => exit 0",
		"touch " + marker + " => exit 0",
		"2>/dev/null grep -q x check.sh => exit 0",
		"X=`git rev-parse HEAD`; test -n x => exit 0",
		"(( 1 + 1 == 2 )) => exit 0",
		"f() { true; }; f => exit 0",
		"X=${Y:-a b} true => exit 0",
		"arr=(one two); test ${#arr[@]} -eq 2 => exit 0",
		"PATH=/opt/zz/bin zz-tool => exit 0",
		"X=1 || true => exit 0",
	} {
		if p := ProofProgramProblems("1. x - cmd:"+proof, repo); len(p) != 0 {
			t.Errorf("%q: %q", proof, p)
		}
	}
	if p := ProofProgramProblems("1. x - cmd:./zz.sh => exit 0\n2. y - manual:eyes", ""); len(p) != 0 {
		t.Errorf("unknown checkout: %q", p)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the proof was run")
	}
}

// A scope criterion keeps declaring its scope in the form the spec gate accepts.
func TestScopeCriterionWithExitCode(t *testing.T) {
	for expect, want := range map[string]int{"exit 1": 1, "rc=1": 1, "empty": 1, "exit 0": 0} {
		s := DeclaredScope(&Task{Acceptance: "1. scope - cmd:git diff --name-only origin/main | grep -vE '^docs/' => " + expect})
		if len(s.Allow) != want {
			t.Errorf("%q: allow %v", expect, s.Allow)
		}
	}
	for _, guard := range []string{"", "git diff --name-only origin/main >/dev/null && "} {
		proof := "1. x - cmd:" + guard + "! git diff --name-only origin/main | grep "
		for _, expect := range []string{"exit 1", "rc=1"} {
			if s := DeclaredScope(&Task{Acceptance: proof + "-q '^go/' => " + expect}); s.Declared() {
				t.Errorf("negated %q declares %v", expect, s.Sources)
			}
		}
		// `!` changes only the status, so a proof judged by its output keeps its rule
		for _, expect := range []string{"empty", "no output", "nothing"} {
			deny := DeclaredScope(&Task{Acceptance: proof + "-E '^go/' => " + expect})
			allow := DeclaredScope(&Task{Acceptance: proof + "-vE '^docs/' => " + expect})
			if len(deny.Deny) != 1 || len(allow.Allow) != 1 {
				t.Errorf("negated %q: deny %v, allow %v", expect, deny.Deny, allow.Allow)
			}
		}
	}
}

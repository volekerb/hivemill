package guard

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Let Bash establish that these positions execute commands. Only printf runs;
// privilege-command variants are analyzed as text, never executed.
func TestCaseCommandPositionsMatchBash(t *testing.T) {
	clearTermsEnv(t)
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal("bash required for shell grammar regression test")
	}
	const probe = "printf CASE_EXECUTED"
	for _, script := range []string{
		"case x in *) @ ;; esac",
		"case x in x) case y in *) @ ;; esac ;; esac",
		"case x in *) : ;; esac; @",
		"f() { case x in *) @ ;; esac; }; f",
		"if case x in *) @ ;; esac; then :; fi",
		"for x in a; do case $x in *) @ ;; esac; done",
		"echo \"$(case x in *) @ ;; esac)\"",
		"case \"$(@)\" in *) : ;; esac",
		"case x in $(@)) : ;; esac",
		"case x in *) echo \"${missing:-$(@)}\" ;; esac",
		"case x in *) echo `@` ;; esac",
		"cat <<'EOF'\ncase x in *) ignored ;; esac\nEOF\ncase x in *) @ ;; esac",
	} {
		// Command substitutions used as case words/patterns consume stdout,
		// so send the marker to stderr as well for the execution oracle.
		body := strings.ReplaceAll(script, "@", "{ "+probe+" >&2; printf x; }")
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		cmd := exec.CommandContext(ctx, bash, "--noprofile", "--norc", "-c", body)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + t.TempDir(), "LC_ALL=C"}
		out, runErr := cmd.CombinedOutput()
		cancel()
		if runErr != nil || !strings.Contains(string(out), "CASE_EXECUTED") {
			t.Fatalf("Bash oracle %q: %v %s", script, runErr, out)
		}
		for _, word := range []string{"sudo", "doas", "pkexec", "docker", "su"} {
			candidate := strings.ReplaceAll(script, "@", word+" -c id")
			if err := checkRole(candidate, "coder"); !IsPrivBlock(err) {
				t.Errorf("Bash command position lost: %q: %v", candidate, err)
			}
		}
	}
}

// argLoop is the argument-parsing loop that opens the ios-release script (T-2223): on its own line the case
// pattern `*)` was segmented as a command word, and the worker-mode glob check matched `*` to `doas`.
const argLoop = `while [ $# -gt 0 ]; do
  case "$1" in
    --help) usage; exit 0 ;;
    --dry-run) DRY=1; shift ;;
    --allow-dirty) ALLOW_DIRTY=1; shift ;;
    --config|--profile|--signing|--resume-build)
      [ $# -ge 2 ] || usage_err "$1 needs a value"
      case "$1" in
        --config) CONFIG_ARG="$2" ;;
        --profile) PROFILE_ARG="$2" ;;
      esac
      shift 2 ;;
    *) usage_err "unknown flag: $1" ;;
  esac
done
`

func writeScript(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "release.sh")
	if err := os.WriteFile(p, []byte("#!/usr/bin/env bash\nset -eu\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPrivInCodeWhileCaseLoopAllowed(t *testing.T) {
	clearTermsEnv(t)
	p := writeScript(t, argLoop+"echo done\n")
	allowed := []string{
		argLoop,
		"echo \"$in\"\n" + argLoop,
		"bash -c '" + argLoop + "'",
		"bash " + p + " --dry-run",
		p + " --dry-run",
		"case \"$1\" in\n  *) echo x ;;\nesac",
		"case $x in\n  s*|d?as) echo glob ;;\n  (p*) echo paren ;;&\n  *) : ;&\nesac",
		"case a in *) echo x ;; esac; case b in\n *) echo y\nesac",
		"case $x in\n  *);;\n  y) echo y ;;\nesac",
		// a quoted ; elsewhere in the text, a function body, a heredoc with parens
		"HINT=\"in the team; see README\"\nfind . -exec ls {} \\;\n" + argLoop,
		"function f { case \"$1\" in\n  *) echo x ;;\nesac; }",
		"f() {\n  case \"$1\" in\n    -*) echo x ;;\n  esac\n}",
		"cat <<'EOF'\nusage: (a|b) [--x]; y\nEOF\n" + argLoop,
		"x=$(case \"$1\" in *) echo y ;; esac)",
		// a word holding "case" inside $(( )) or ${ } is no case statement
		"while [ $# -gt 0 ]; do\n  case \"$1\" in\n    *) ncases=$((ncases + 1)); echo ${lowercase}; shift ;;\n  esac\ndone",
	}
	if rel, err := filepath.Abs("../../../plugins/hivemill/scripts/ios-release/release.sh"); err == nil {
		if b, err := os.ReadFile(rel); err == nil {
			if MaskCasePatterns(string(b)) == string(b) {
				t.Errorf("the case scan does not complete on %s", rel)
			}
			// the script runs git worktree commands another rule judges; the PRIV rule must not fire
			for _, cmd := range []string{"bash " + rel + " --dry-run", "bash " + rel + " --help"} {
				if err := checkRole(cmd, "coder"); IsPrivBlock(err) {
					t.Errorf("%q blocked by the PRIV rule: %v", cmd, err)
				}
			}
		}
	}
	for _, cmd := range allowed {
		if err := checkRole(cmd, "coder"); err != nil && !IsDelegate(err) {
			t.Errorf("%q blocked: %v", cmd, err)
		}
	}
}

// TestMaskCaseScanOrder: a heredoc inside $( ) is read before the outer line's heredoc, as bash does; an array
// assignment in a pattern list (a bash syntax error) is not modelled.
func TestMaskCaseScanOrder(t *testing.T) {
	nested := "cat <<A $(cat <<B\nb\nB\n)\na\nA\ncase x in\n *) : ;;\nesac\n"
	if got := MaskCasePatterns(nested); got == nested {
		t.Errorf("nested heredocs not scanned: %q", got)
	}
	if err := checkRole(nested, "coder"); err != nil && !IsDelegate(err) {
		t.Errorf("%q blocked: %v", nested, err)
	}
	arr := "case x in a=( w1 w2 ) ) : ;; esac"
	if got := MaskCasePatterns(arr); got != arr {
		t.Errorf("array pattern masked: %q", got)
	}
}

// TestMaskCaseNestedBounded: nested cases in pattern lists scan in linear time, and nesting past caseMaxDepth
// leaves the text unmasked.
func TestMaskCaseNestedBounded(t *testing.T) {
	s := "case x in y) : ;; esac"
	for range 20 {
		s = `case x in "$(` + s + `)") : ;; esac`
	}
	start := time.Now()
	if got := MaskCasePatterns(s); got == s {
		t.Errorf("20 nested cases not masked")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("20 nested cases took %v", d)
	}
	// Subshells and quoted ${ } nest up to caseMaxDepth.
	sub := func(n int) string {
		return strings.Repeat("( ", n) + "case x in\n *) : ;;\nesac\n" + strings.Repeat(") ", n)
	}
	quo := func(n int) string {
		return `case x in y) echo "` + strings.Repeat(`${a:-"`, n) + "z" + strings.Repeat(`"}`, n) + `" ;; esac`
	}
	arr := func(n int) string {
		return "case x in y) a=" + strings.Repeat("b=( ", n) + "c" + strings.Repeat(" )", n) + " ;; esac"
	}
	for _, c := range []struct {
		text   string
		masked bool
	}{{sub(62), true}, {sub(63), false}, {sub(200), false}, {quo(30), true}, {quo(31), false},
		{arr(62), true}, {arr(63), false}, {arr(2000), false}} {
		if got := MaskCasePatterns(c.text); (got != c.text) != c.masked {
			t.Errorf("masked=%v, want %v: %.60q", got != c.text, c.masked, c.text)
		}
	}
	start = time.Now()
	if big := quo(20000); MaskCasePatterns(big) != big {
		t.Errorf("20000 nested ${ } masked")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("20000 nested ${ } took %v", d)
	}
}

func TestPrivWordsStillBlocked(t *testing.T) {
	clearTermsEnv(t)
	var blocked []string
	for _, w := range []string{"sudo", "doas", "pkexec", "docker", "su"} {
		run := w + " -c id"
		blocked = append(blocked,
			run,
			"/usr/bin/"+run,
			"echo $("+run+")",
			"x=`"+run+"`",
			"bash -c '"+run+"'",
			"sh -c \"echo; "+run+"\"",
			"bash <<'EOF'\n"+run+"\nEOF",
			"bash "+writeScript(t, run+"\n"),
			// a case arm's commands are still commands
			"case a in *) "+run+" ;; esac",
			"case \"$1\" in\n  *)\n    "+run+" ;;\nesac",
			"case a in x) : ;;\n y) "+run+" ;;\nesac",
			argLoop+run+"\n",
			"bash "+writeScript(t, argLoop+run+"\n"),
			"bash "+writeScript(t, "case \"$1\" in\n  *) "+run+" ;;\nesac\n"),
			// what is not a case pattern list keeps the old segmenting
			"case a in ; "+run+" ;; esac",
			"echo case a in; "+run,
			// a quoted case is a command to bash, not a case statement; a pattern list never closes over $( )
			"\"case\" x in; "+run,
			"c\"\"ase x in; "+run,
			"\"case\" x in; "+run+" | cat",
			"\"case\" x in\n("+run+")\n",
			"bash -c '\"case\" x in; "+run+"'",
			"echo $(\"case\" x in; "+run+")",
			"echo $(case x in; "+run+")",
			"case x in\n  y) echo $(case z in; "+run+") ;;\nesac",
			// review round 8: a masked pattern's ) never ends the $( ) around its case early
			"echo \"$(case x in (a) "+run+";; esac)\"",
			"echo \"pre $(case x in (a|b) "+run+";; esac)\"",
			"echo $(case x in a) "+run+";; esac)",
			"echo \"$(case x in a) "+run+";; esac)\"",
			// after a redirect or here-string case is a plain word: `case x in a | sudo` is a pipeline
			"( >/dev/null case x in a | "+run+" )",
			"( 2>&1 case x in a | "+run+" )",
			"( <<<x case x in a | "+run+" )",
			// a quoted or escaped `;;` inside an arm is data, not an arm end
			"case x in x) ( echo ';;' ; "+run+" ) ;; esac",
			"case x in x) ( echo \";;\" ; "+run+" | cat ) ;; esac",
			"case x in x) ( echo \\;\\& ; ( ("+run+") ) ) ;; esac",
			"find . -name x; case x in x) ( echo ';;&' ; "+run+" ) ;; esac",
			// nor is a `;;` inside ${...} or backquotes; a pattern list is `w | w )` and never names a PRIV word
			"case a in a) echo ${x//;;/} | "+run+" | cat \")\" ;; esac",
			"case a in a) echo ${x%;;}|"+w+"|cat \\) ;; esac",
			"case a in a) echo `echo ;;`|"+w+"|cat \\) ;; esac",
			// `case` inside arithmetic or as a loop variable opens no case
			"(( (case x in y) )); echo ${x//;;/} | "+run+" | cat \")\"",
			"for case in a b; do "+run+"; done",
		)
		// hq allows a substitution as the command word; it is no case start either
		if err := Check("( $(true) case x in a | "+run+" )", "", "", true); !IsPrivBlock(err) {
			t.Errorf("hq %q: %v, want the PRIV rule", w, err)
		}
	}
	blocked = append(blocked,
		// review round 5: $[ ], arithmetic and an esac after ]] never turn commands into patterns
		"case y in y) ( echo $[1;;W] | /usr/bin/s?do id ) ;; esac",
		"(( 1 + (case x in y) )); ( echo $[1;;W] | /usr/bin/pkexe? )",
		"case x in y) [[ a ]] esac\n( echo ;;\n/usr/bin/s?do )",
		// a subshell, a heredoc or a quoted case never opens a pattern list
		"( /usr/bin/s?do )",
		"( * )",
		"cat <<EOF\ncase x in\nEOF\n( /usr/bin/s?do )",
		"echo 'case x in'\n( /usr/bin/s?do )",
		"echo \"case x in\" ;; /usr/bin/s?do )",
		"case x in $(/usr/bin/s?do id)) : ;; esac",
		"case x in a) : ;; esac\n( /usr/bin/s?do )",
		"case a in *) s?do id ;; esac", "case a in\n x) : ;;\nesac\n*",
		// review round 6: a backslash line in a heredoc body and (( that bash reads as subshells end no heredoc early
		"cat <<EOF\na\\\nEOF\ncase x in '\nEOF\nsudo -c id; : ') : ;; esac #'",
		"((cat <<EOF); (true))\ncase x in '\nEOF\nsudo -c id; : ') : ;; esac #'",
		// review round 7: a heredoc delimiter is quote-removed as bash does: E"F and a\b, not EF and ab
		"cat <<\"E\\\"F\"\nE\"F\necho '\nEF\ncase x in x'|/usr/bin/s?do id;') : ;; esac #'",
		"cat <<'a\\b'\na\\b\necho '\nab\ncase x in x'|/usr/bin/s?do id;') : ;; esac #'",
		// after | bash reads time as a command, so the next line is commands, not a pattern list
		"( true | time case x in\n/usr/bin/s?do -n id|cat)\n: ;; esac )",
		// review round 9: a backslash-newline in a pattern list joins lines, so the next line is no heredoc body
		"cat <<E; case x in a |\\\n *) /usr/bin/s?do id ;; esac\nE")
	for _, cmd := range blocked {
		if err := checkRole(cmd, "coder"); err == nil {
			t.Errorf("%q allowed", cmd)
		} else if !IsPrivBlock(err) {
			t.Errorf("%q blocked by %v, want the PRIV rule", cmd, err)
		}
	}
}

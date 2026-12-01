package guard

import (
	"os"
	"path/filepath"
	"testing"
)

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
	}
	for _, cmd := range allowed {
		if err := checkRole(cmd, "coder"); err != nil && !IsDelegate(err) {
			t.Errorf("%q blocked: %v", cmd, err)
		}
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
	blocked = append(blocked, "case a in *) s?do id ;; esac", "case a in\n x) : ;;\nesac\n*")
	for _, cmd := range blocked {
		if err := checkRole(cmd, "coder"); err == nil {
			t.Errorf("%q allowed", cmd)
		} else if !IsPrivBlock(err) {
			t.Errorf("%q blocked by %v, want the PRIV rule", cmd, err)
		}
	}
}

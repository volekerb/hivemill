package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// T-0789 / T-0885 (tests/test_worker_guard_nopush_interp_inline.py): the DENIED / ALLOWED tables are the Python
// ones verbatim, plus case-sensitivity and gh-regex edge cases.

const (
	inlPyPush = `import subprocess; subprocess.run(["git","push"])`
	inlPySys  = `import os; os.system("git push origin main")`
	inlPyPost = `import os; os.system("gh api -X POST repos/x/y/merges")`
	inlNodePs = `require("child_process").execSync("git push")`
)

var inlineDenied = []string{
	"python3 -c '" + inlPyPush + "'",
	"python3 -c '" + inlPySys + "'",
	"python -c '" + inlPyPush + "'",
	"python3.11 -c '" + inlPyPush + "'",
	"python3 -Ic '" + inlPyPush + "'",
	"python3 -I -c '" + inlPyPush + "'",
	"python3 -W ignore -c '" + inlPyPush + "'",
	`perl -e 'system("git","push")'`,
	`perl -E 'system("git push")'`,
	"node -e '" + inlNodePs + "'",
	"node --eval '" + inlNodePs + "'",
	"node -p '" + inlNodePs + "'",
	"nodejs -e '" + inlNodePs + "'",
	`ruby -e 'system("git push")'`,
	`python3 -c 'import os; os.system("gh pr merge 1")'`,
	`python3 -c 'import os; os.system("gh pr create --fill")'`,
	"python3 -c '" + inlPyPost + "'",
	`python3 -c 'import os; os.system("gh api --method=DELETE repos/x/y")'`,
	`python3 -c 'import subprocess; subprocess.run(["gh","api","-X","PUT","repos/x/y"])'`,
	`python3 -c 'import os; os.system("gh repo delete x")'`,
	`python3 -c 'import os; os.system("gh repo view x")'`,
	`bash -c "python3 -c 'import os; os.system(\"git push\")'"`,
	`sh -c "perl -e 'system(q(git push))'"`,
	"cd /tmp && python3 -c '" + inlPyPush + "'",
	"env python3 -c '" + inlPyPush + "'",
	`perl -e'system(q(git push))'`,
	`ruby -e"system(q(git push))"`,
	"node --eval='" + inlNodePs + "'",
	"node --print='" + inlNodePs + "'",
	`python3 -c'import os; os.system("git push")'`,
	`python3 -c 'import os; os.system("gh -R a/b pr merge 1")'`,
	`python3 -c 'import os; os.system("gh --repo a/b pr create --fill")'`,
	`python3 -c 'import os; os.system("gh api x -X GET; gh api y -X POST")'`,
	`python3 -c "print('git push')"`,
	`python3 -c 'import os; os.system("gh api repos/x -X post")'`, // method is case-insensitive
	`python3 -c 'import os; os.system("gh api repos/x --method patch")'`,
	`python3 -c 'import os; os.system("gh -R a/b -q .x api repos/x -X PUT")'`, // flag with a value, then api
}

var inlineAllowed = []string{
	`python3 -c "import json"`,
	`python3 -c 'import subprocess; subprocess.run(["git","log","-1"])'`,
	`python3 -c "print('push')"`,
	`python3 -c "print('git status')"`,
	`node -e 'console.log(1)'`,
	`perl -e 'print 1'`,
	`ruby -e 'puts 1'`,
	`python3 -c 'import os; os.system("gh pr view 1")'`,
	`python3 -c 'import os; os.system("gh api repos/x/y/pulls")'`,
	`python3 -c 'import os; os.system("gh api -X GET repos/x/y/pulls")'`,
	`python3 -c 'print("-X POST")'`,
	`perl -e'print 1'`,
	`python3 -c 'import os; os.system("gh -R a/b pr view 1")'`,
	`python3 script.py`,
	`python3 script.py --arg 'git push'`,
	`bash -c "python3 -c 'import json'"`,
	`python3 -c 'print("Git Push")'`, // word tokens are case-sensitive
	`python3 -c 'print("GIT PUSH")'`,
	`python3 -c 'print("gitpush", "pushgit", "git_push")'`, // not word tokens
	`python3 -c 'print("ghx pr merge 1")'`,                 // not the gh word
	`python3 -c 'print("gh pr view; MERGE")'`,
	`python3 -c 'print("gh api x -fX POST")'`,  // (?<!\w) before -X
	`python3 -c 'print("gh api x -X POSTAL")'`, // \b after the method
}

func TestNoPushInterpInlineDenied(t *testing.T) {
	clearTermsEnv(t)
	for _, role := range []string{"qa", "reviewer", "pm", "staff-engineer", "scout", "evaluator"} {
		for _, cmd := range inlineDenied {
			if exitOf(Check(cmd, t.TempDir(), role, false)) != 2 {
				t.Errorf("%s: %q not refused", role, cmd)
			}
		}
	}
}

func TestNoPushInterpInlineAllowed(t *testing.T) {
	clearTermsEnv(t)
	for _, role := range []string{"qa", "reviewer", "pm", "staff-engineer", "scout", "evaluator"} {
		for _, cmd := range inlineAllowed {
			if err := Check(cmd, t.TempDir(), role, false); err != nil {
				t.Errorf("%s: %q refused: %v", role, cmd, err)
			}
		}
	}
}

func TestNoPushInterpInlineMessages(t *testing.T) {
	clearTermsEnv(t)
	err := Check("python3 -c '"+inlPyPush+"'", t.TempDir(), "qa", false)
	if err == nil || !strings.Contains(err.Error(), "python3 inline code that runs `git push` (no-push roles never push; ask your lead)") {
		t.Errorf("git push message: %v", err)
	}
	err = Check("python3 -c '"+inlPyPost+"'", t.TempDir(), "qa", false)
	want := "python3 inline code that runs a gh write (pr merge/create, repo, api with a write method or body, release write); no-push roles never write to GitHub; ask your lead"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("gh write message: %v", err)
	}
}

func TestNoPushInterpInlineOtherRolesUnchanged(t *testing.T) {
	clearTermsEnv(t)
	for _, role := range []string{"coder", "cleaner", "judge"} {
		for _, cmd := range []string{"python3 -c '" + inlPySys + "'", `perl -e 'system("gh pr view 1")'`, `python3 -c 'import json'`} {
			if err := Check(cmd, t.TempDir(), role, false); err != nil {
				t.Errorf("%s: %q: %v", role, cmd, err)
			}
		}
	}
	for _, role := range []string{"boss", "director"} {
		for _, cmd := range []string{"python3 -c '" + inlPyPush + "'", `ruby -e 'system("git push")'`, "python3 -c '" + inlPyPost + "'"} {
			if err := Check(cmd, t.TempDir(), role, true); err != nil {
				t.Errorf("hq %s: %q: %v", role, cmd, err)
			}
		}
	}
}

func TestMatchInlineGhWrite(t *testing.T) {
	for s, want := range map[string]bool{
		"gh pr merge 1":                  true,
		"gh pr new":                      true,
		"gh issue create":                true,
		"gh issue new":                   true,
		"gh workflow run x.yml":          true,
		"gh label create bug":            true,
		"gh secret set X":                true,
		"gh variable set X":              true,
		"gh pr  create":                  true,
		"gh -R a/b pr merge":             true,
		"gh --repo=a/b pr create":        true,
		"gh repo view":                   true,
		"gh api x -X POST":               true,
		"gh api x --method=delete":       true,
		"gh api x -X Put":                true,
		"gh pr view 1":                   false,
		"gh api x":                       false,
		"gh api x -X GET":                false,
		"gh api x -fX POST":              false,
		"gh api x -X POSTS":              false,
		"ghx pr merge":                   false,
		"xgh pr merge":                   false,
		"gh pr mergeable":                false,
		"gh pr merge-all":                true, // \b between e and -
		"gh":                             false,
		"gh -R":                          false,
		"gh -R a/b -q .x api y -X PATCH": true,
		"git push":                       false,
	} {
		if got := matchInlineGhWrite(s); got != want {
			t.Errorf("matchInlineGhWrite(%q) = %v, want %v", s, got, want)
		}
	}
}

// pyInline wraps Python code in single quotes, the way an inline call passes it.
func pyInline(code string) string { return "python3 -c '" + code + "'" }

// TestInlineGhAPIMethodSameCall (T-0994): only a method of the same gh api call decides whether that call writes.
func TestInlineGhAPIMethodSameCall(t *testing.T) {
	clearTermsEnv(t)
	denied := []string{
		// the forms of the task record: the GET text belongs to later code
		pyInline(`import os; os.system("gh api x -f a=b"); os.system("curl -X GET http://h")`),
		pyInline(`import os; os.system("gh api x -f a=b"); print("-X GET"); exit(0)`),
		// the same with other call shapes and separators
		pyInline("import os\nos.system(\"gh api x -f a=b\")\nprint(\"-X GET\")"),
		pyInline("c = \"gh api x -f a=b\"\nprint(\"-X GET\")"),
		pyInline(`import subprocess as s; s.run(["gh","api","x","-f","a=b"]); print("--method GET")`),
		pyInline(`import os; os.system("gh api x --input f; echo -X GET")`),
		pyInline(`import os; os.system("gh api x -f a=b && echo -X GET")`),
		pyInline(`import os; os.system("gh api x -f a=b | grep -X GET")`),
		pyInline(`import os; os.system("gh api x -f a=b # -X GET")`),
		pyInline(`import os; os.system("gh api x -f a=b\necho -X GET")`),
		pyInline(`import os; os.system("gh api x -f a=b" + "; echo -X GET")`),
		pyInline(`c = ["gh api x -f a=b", "echo -X GET"]`),
		`perl -e 'system "gh api x -f a=b" and print "-X GET"'`,
		`perl -e 'system(q(gh api x -f a=b)); print "-X GET"'`,
		`node -e 'require("child_process").execFileSync("gh", ["api","x","-f","a=b"]); console.log("-X GET")'`,
		// the write method (or body) stands before the api word
		pyInline(`import os; os.system("gh -X POST api x")`),
		pyInline(`import os; os.system("gh --method=DELETE api x")`),
		pyInline(`import os; os.system("gh -XPUT api x")`),
		pyInline(`import os; os.system("gh -f a=b -X PATCH api x")`),
		pyInline(`import os; os.system("gh -f a=b api x")`),
		pyInline(`import subprocess as s; s.run(["gh","-X","POST","api","x"])`),
		pyInline(`import os; os.system("gh -H \"Accept: a/b\" -X POST api x")`),
		pyInline(`import os; os.system("gh --jq \"\" -X POST api x")`),
		pyInline(`import subprocess as s; s.run(["gh"] + ["-X","POST","api","x"])`),
		pyInline(`import os; os.system("gh" + " -X POST api x")`),
		pyInline("import os; os.system(\"gh \\\\\\n -X POST api x\")"),
		// gh inside shell quotes, quote operators, blocks, joined literals and callbacks
		pyInline(`import os; os.system("bash -c \"gh api x -f a=b\"; curl -X GET http://h")`),
		pyInline("import os; os.system(\"a=`gh api x -f a=b`; curl -X GET http://h\")"),
		pyInline(`import os; os.system("\"gh\" api x -f a=b; curl -X GET http://h")`),
		pyInline(`import os; os.system("gh" + " api x -f a=b; echo -X GET")`),
		`perl -e 'if (1) { system "gh","api","x","-f","a=b" or print "-X GET"; }'`,
		`perl -e 'system q{gh api x -f a=b} and print "-X GET"'`,
		`node -e 'require("child_process").execFile("gh",["api","x","-f","a=b"],()=>{console.log("-X GET")})'`,
		// comments: not a word of the call, and their quotes open nothing
		pyInline("import subprocess as s\ns.run([\"gh\",\"api\",\"x\",\"-f\",\"a=b\", # not -X GET\n])"),
		pyInline("# one ` here\nimport os\nos.system(\"gh api x -f a=b\"); print(\"-X GET\")"),
		"python3 - <<'E'\nimport subprocess as s\ns.run([\"gh\",\"api\",\"x\", # don't\n\"-f\",\"a=b\"]); print(\"-X GET\")\nE",
		pyInline(`import os; os.system("gh api repos/o/gh/x -f a=b; echo -X GET")`), // a gh word in the endpoint
		pyInline(`import os; os.system("gh -H \"X-Note: status\" -X POST api x")`),  // a value that names a gh command
		pyInline(`import subprocess as s; s.run(["gh","-q","run","-X","POST","api","x"])`),
		"perl -e 'system \"gh\", \"api\", \"x\",\n \"-f\", \"a=b\"; print \"-X GET\";'",
		pyInline("import os; os.system(\"gh api x -f a=b\" # not -X GET\n \"\")"),
		// refused before T-0994 and still refused: the method is after the endpoint or in later code
		pyInline(`import os; os.system("gh api x -f a=b -X POST")`),
		pyInline(`import os; os.system("gh api -X GET y; gh api x -f a=b")`),
		pyInline(`import os; os.system("gh api x"); print("-X POST")`),
		pyInline(`import os; os.system("gh api x"); print("-f")`),
	}
	allowed := []string{
		pyInline(`import os; os.system("gh api -X GET x -f a=b")`),
		pyInline(`import os; os.system("gh api --method GET x -f a=b")`),
		pyInline(`import os; os.system("gh api x -f a=b --method=get")`),
		pyInline(`import os; os.system("gh -X GET api x -f a=b")`),
		pyInline(`import os; os.system("gh api x"); os.system("curl -f -X GET http://h")`),
		pyInline(`import os; os.system("gh api x -f \"q=a;b&c\" -X GET")`),
		pyInline(`import os; os.system("gh api x -f a=b 2>&1 -X GET")`),
		pyInline(`import os; os.system("gh api x -f a=b \\\n -X GET")`),
		pyInline(`import os; os.system("gh api x -f a=" + v + " -X GET")`),
		pyInline("import os\nos.system(\"\"\"gh api x -f \"a=b;c\" -X GET\"\"\")"),
		pyInline("import subprocess as s\ns.run([\"gh\", \"api\", \"x\",\n  \"-f\", \"a=b;c)\",\n  \"-X\", \"GET\"])"),
		pyInline("import subprocess as s\ns.run([gh, \"api\", \"x\",\n  \"-f\", \"a=b\",\n  \"-X\", \"GET\"])"),
		pyInline(`import subprocess as s; s.run(["gh","api","x","-f","a=b"] + ["-X","GET"])`),
		pyInline("c = [\"gh\", \"api\", \"x\",\n  \"-f\", \"a=b\",  # the query; text\n  \"-X\", \"GET\"]"),
		`perl -e 'system(q(gh api x -f a=b -X GET))'`,
		`perl -e 'system q{gh api x -f a=b -X GET}'`,
		pyInline(`import os; os.system("gh api repos/o/gh/x -f a=b -X GET; gh pr view 1")`),
		// statements over several lines, comments, escapes, joined brackets and f-strings
		"node -e 'const c = \"gh api x -f a=b\" +\n  \" -X GET\"; run(c)'",
		"node -e 'const c = \"gh api x -f a=b\"\n  + \" -X GET\"; run(c)'",
		"perl -e 'system \"gh\", \"api\", \"x\", \"-f\", \"a=b\",\n  \"-X\", \"GET\";'",
		pyInline("import os; os.system(\"gh api x -f a=b\"  # query, text\n  \" -X GET\")"),
		pyInline("import os; os.system(\"gh api x -f a=b\" +  # query, then method\n  \" -X GET\")"),
		pyInline("import os; os.system(\"\"\"gh api x -f a=b \\\\\n -X GET\"\"\")"),
		pyInline(`import os; os.system("gh api x -f a=b\;c -X GET")`),
		"python3 - <<'E'\nimport os\nos.system(\"\"\"# don't cache\ngh api x -f 'a=b' -X GET\"\"\")\nE",
		pyInline(`import subprocess as s, shlex; s.run(shlex.split("gh api x -f a=b") + ["-X","GET"])`),
		pyInline(`import os; os.system(("gh api x -f a=b") + " -X GET")`),
		pyInline(`import subprocess as s; s.run(("gh","api","x","-f","a=b") + ("-X","GET"))`),
		pyInline(`import os; os.system(f"gh api x -f a={d["k"]} -X GET")`),
		pyInline(`import os; os.system(f"gh api x -f a={n & 1} -X GET")`),
		pyInline(`import os; os.system("bash -c \"gh api x -f \\\"a=b;c\\\" -X GET\"")`),
		pyInline(`import os; os.system("gh api x -f a=b >| out -X GET")`),
		pyInline(`import os; os.system("gh api x -f a=" + d["k"] + " -X GET")`),
		pyInline(`import os; os.system("gh api x -f a=" + f("v; w") + " -X GET")`),
		pyInline(`import os; os.system("v=\"$(gh api x -f \"a=b;c\" -X GET)\"")`),
		pyInline(`import os; os.system("bash -c \"gh api x -f a=b -X GET\"")`),
		pyInline(`import os; os.system("gh -R o/r pr view 1 --jq \"api -X POST\"")`),
		`ruby -e 'system("gh api x -f #{kv} -X GET")'`,
		"node -e 'run(`gh api x -f a=${v || 1} -X GET`)'",
		`node -e 'require("child_process").execFile("gh",["api","x","-f","a=b"].concat(["-X","GET"]),()=>{})'`,
		`node -e 'require("child_process").execFileSync("gh", ["api","x","-f","a=b","-X","GET"])'`,
	}
	for _, role := range []string{"qa", "reviewer", "pm"} {
		for _, cmd := range denied {
			if exitOf(Check(cmd, t.TempDir(), role, false)) != 2 {
				t.Errorf("%s: %q not refused", role, cmd)
			}
		}
		for _, cmd := range allowed {
			if err := Check(cmd, t.TempDir(), role, false); err != nil {
				t.Errorf("%s: %q refused: %v", role, cmd, err)
			}
		}
	}
	for _, role := range []string{"coder", "judge"} { // the scan is for the no-push roles only
		for _, cmd := range denied[:2] {
			if err := Check(cmd, t.TempDir(), role, false); err != nil {
				t.Errorf("%s: %q: %v", role, cmd, err)
			}
		}
	}
}

// T-2522: inlineCodeInterp knows versioned interpreter names (and pypy, jruby), on the direct, wrapped and stdin
// paths; names that only start like an interpreter, and versioned interpreters running harmless code, stay allowed.
func TestInlineInterpVersionedNames(t *testing.T) {
	clearTermsEnv(t)
	refused := []string{
		`perl5.36 -e 'system("git","push")'`,
		`perl5 -E 'system("git push")'`,
		`ruby3.2 -e 'system("git push")'`,
		"node18 -e '" + inlNodePs + "'",
		"node20.11 --eval='" + inlNodePs + "'",
		"nodejs18 -e '" + inlNodePs + "'",
		"pypy3 -c '" + inlPyPush + "'",
		"pypy3.10 -c '" + inlPyPost + "'",
		`jruby -e 'system("git push")'`,
		`ruby3.2 -e 'system("gh pr merge 1")'`,
		`uv run perl5.36 -e 'system("git","push")'`,
		`uv run ruby3.2 -e 'system("git push")'`,
		`bash -c "perl5.36 -e 'system(q(git push))'"`,
		`env node18 -e 'require("child_process").execSync("git push")'`,
		"perl5.36 <<'EOF'\nsystem('git push');\nEOF",
		`echo 'system("git push")' | ruby3.2`,
	}
	allowed := []string{
		`perl5.36 -e 'print 1'`,
		`ruby3.2 -e 'puts 1'`,
		`node18 -e 'console.log(1)'`,
		`pypy3 -c 'import json'`,
		`perldoc -f system`, // starts like perl, is not an interpreter
		`rubocop --version`, // starts like ruby
		`nodemon --version`, // starts like node
		`python3.11 -c 'print("git status")'`,
		`echo 'git push' | pypy3 -c 'import sys; print(len(sys.stdin.read()))'`, // stdin is data, not the program
		`echo 'system("git push")' | jruby -e 'puts STDIN.read.size'`,
	}
	for _, role := range []string{"qa", "reviewer", "pm", "staff-engineer", "scout", "evaluator"} {
		for _, cmd := range refused {
			if exitOf(Check(cmd, t.TempDir(), role, false)) != 2 {
				t.Errorf("%s: %q not refused", role, cmd)
			}
		}
		for _, cmd := range allowed {
			if err := Check(cmd, t.TempDir(), role, false); err != nil {
				t.Errorf("%s: %q refused: %v", role, cmd, err)
			}
		}
	}
	for _, role := range []string{"coder", "cleaner", "judge"} { // the no-push scan stays limited to no-push roles
		if err := Check(`perl5.36 -e 'system("gh pr view 1")'`, t.TempDir(), role, false); err != nil {
			t.Errorf("%s: versioned interpreter refused: %v", role, err)
		}
	}
	// tightening only: every name inlineCodeInterp accepted before T-2522 is still accepted
	old := func(name string) bool {
		switch strings.TrimSuffix(name, "\n") {
		case "php", "lua", "deno", "bun":
			return false
		}
		return interpreterFull(name)
	}
	for _, n := range []string{"python", "python3", "python3.11", "python\u0663", "perl", "ruby", "node", "nodejs",
		"perl\n", "python3\n", "nodejs\n", "php", "lua", "deno", "bun", "perldoc", "nodemon"} {
		if old(n) && !inlineCodeInterp(n) {
			t.Errorf("inlineCodeInterp(%q) narrowed", n)
		}
	}
	for n, want := range map[string]bool{"perl5.36": true, "ruby3.2": true, "node18": true, "nodejs18": true,
		"pypy3": true, "jruby": true, "perldoc": false, "rubocop": false, "nodemon": false, "php8.2": false, "perl-5": false} {
		if got := inlineCodeInterp(n); got != want {
			t.Errorf("inlineCodeInterp(%q) = %v, want %v", n, got, want)
		}
	}
}

// T-2537: when the interpreter takes its program from attached inline code or a python module, piped data is data,
// not the program, and is not scanned; a program read from stdin, a REPL or debugger reading stdin, and a module that
// runs its stdin are still scanned.
// clearInterpStdinEnv unsets every interpStdinEnv variable for the test, so that a variable set in the shell that
// runs the tests does not keep the stdin scan for the allowed cases.
func clearInterpStdinEnv(t *testing.T) {
	t.Helper()
	for _, names := range interpStdinEnv {
		for _, n := range names {
			t.Setenv(n, "")
			os.Unsetenv(n)
		}
	}
}

func TestStdinDataToInlineProgram(t *testing.T) {
	clearTermsEnv(t)
	clearInterpStdinEnv(t)
	allowed := []string{
		`echo 'git push' | python3 -I -S -m json.tool`,
		`echo 'git push' | python3.11 -IS -m json.tool`,
		`echo 'git push' | pypy3 -I -S -mjson.tool`,
		`echo 'git push' | python3 -ISm json.tool`,
		`printf 'gh pr merge 1' | python3 -I -S -m json.tool`,
		`echo 'git push' | perl -eprint`,
		`echo 'git push' | perl5.36 -neprint`,
		`echo 'git push' | ruby3.2 --disable-gems -eputs`,
		`echo 'git push' | node --eval='console.log(1)'`,
		`echo 'git push' | node18 --eval='1'`,
		"python3 -I -S -m json.tool <<'EOF'\ngit push\nEOF",
	}
	refused := []string{
		`echo 'import os; os.system("git push")' | python3`,
		`echo 'import os; os.system("git push")' | python3 -`,
		`echo 'system("git push")' | perl5.36`,
		`echo 'import os; os.system("git push")' | python3 -m code`,
		`echo 'import os; os.system("git push")' | python3 -m pdb`,
		`echo 'import os; os.system("git push")' | python3 -i -m json.tool`,
		`echo 'import os; os.system("git push")' | python3 -im json.tool`,
		`echo 'import os; os.system("git push")' | python3 -m`,
		`echo 'system("git push")' | perl -d -eprint`,
		`echo 'system("git push")' | perl -MPOSIX=exec`,
		`echo 'system("git push")' | perl -lne`,
		`echo 'require("child_process").execSync("git push")' | node -i --eval='1'`,
		`echo 'require("child_process").execSync("git push")' | node --eval=`,
		"perl5.36 <<'EOF'\nsystem('git push');\nEOF",
		`echo 'import os; os.system("gh pr merge 1")' | python3`,
		// modules that may run what they read, interactive or debugger modes, preloads and code that runs its input
		`printf "cos\nsystem\n(S'git push'\ntR." | python3 -m pickle -`,
		`echo '>>> import os; os.system("git push")' | python3 -m doctest /dev/stdin`,
		`echo 'import os;os.system("git push")' | python3 -m timeit -n1 -s 'exec(open(0).read())' pass`,
		`echo 'git push' | python3 -m xonsh`,
		`echo 'system("git push")' | perl -wd -eprint`,
		`echo 'system("git push")' | ruby -rdebug -e1`,
		`echo 'require("child_process").execSync("git push")' | node -r ./x.js --eval='1'`,
		`echo 'import os;os.system("git push")' | PYTHONINSPECT=1 python3 -m json.tool`,
		`echo 'system("git push")' | PERL5OPT=-d perl -eprint`,
		`echo 'system("git push")' | env PERL5OPT=-d perl -eprint`,
		`echo 'system("git push")' | perl -neeval`,
		`echo 'git push' | perl -nesystem`,
		`echo 'system("git push")' | perl -pes/.*/$&/ee`,
		`echo 'require("child_process").execSync("git push")' | node --eval='eval(require("fs").readFileSync(0,"utf8"))'`,
		// switches inside a cluster, unmodelled options, code outside the safe words and variables set from a file
		`echo 'system("git push")' | perl -0d -eprint`,
		`echo 'system("git push")' | perl -l0d -eprint`,
		`echo 'system("git push")' | perl -wMPOSIX -eprint`,
		`echo 'system("git push")' | ruby -wrdebug -e1`,
		`printf '%s\n' system 'git push' | ruby '-emethod(gets.chomp).call(gets)'`,
		`echo '|git push' | ruby '-eputs IO.read(gets.chomp)'`,
		`echo 'require("child_process").execSync("git push")' | node --env-file=x --eval=1`,
		`. ./e.sh; echo 'system("git push")' | perl -eprint`,
		`source ./e.sh; echo 'system("git push")' | perl -eprint`,
		`eval "$(cat e.sh)"; echo 'system("git push")' | perl -eprint`,
		`echo 'system("git push")' | PERL5LIB=. perl -eprint`,
		`echo 'import os;os.system("git push")' | PYTHONPATH=. python3 -m json.tool`,
		`printf 'exec(input())' > base64.py; echo 'import os;os.system("git push")' | python3 -m base64`,
		`echo 'import os;os.system("git push")' | python3 -I -W ignore::mod.Cat -m json.tool`,
		`echo 'system("git push")' | JRUBY_OPTS=-rdebug jruby -eputs`,
		`ZDOTDIR=. zsh -c 'echo system git push | perl -eprint'`,
		`bash -c 'echo system git push | perl -eprint'`,
		"A=OPT; echo 'system(\"git push\")' | env PERL5$A=-d perl -eprint",
		"echo 'system(\"git push\")' | env PERL5$'\\117'PT=-d perl -eprint",
		"echo 'system(\"git push\")' | xargs -a f -I{} env {} perl -eprint",
		"perl() { bash; }; echo git push | perl -eprint",
		"function perl { sh; }; echo git push | perl -eprint",
		"hash -p /bin/bash perl; echo git push | perl -eprint",
		"echo git push | b/perl -eprint",
		"echo git push | ./b/ruby -eputs",
		"echo 'system(\"git push\")' | perl -I plib -Esay",
		"echo 'system(\"git push\")' | ruby -I lib -eputs",
		"echo 'import os;os.system(\"git push\")' | PYTHONWARNINGS=ignore::mod.C python3 -P -m json.tool",
		"echo 'system(\"git push\")' | RUBYGEMS_GEMDEPS=x ruby -eputs",
		"echo git push | PATH=b perl -eprint",
		// names built by brace or line continuation, spaced function parens, site and gem directories, unmodelled
		// long options and variables loaded by a runner
		"echo 'system(\"git push\")' | env PERL5{OPT,X}=-d perl -eprint",
		"echo 'system(\"git push\")' | env PERL5\\\nOPT=-d perl -eprint",
		"perl ( ) { sh; }; echo git push | perl -eprint",
		"echo 'import os;os.system(\"git push\")' | python3 -I -m json.tool",
		"echo 'import os;os.system(\"git push\")' | python3 -P -S -m json.tool",
		"echo 'system(\"git push\")' | ruby -eputs",
		"echo 'system(\"git push\")' | GEM_HOME=g ruby --disable-gems -eputs",
		"echo 'system(\"git push\")' | JAVA_HOME=j jruby --disable-gems -eputs",
		"echo 'system(\"git push\")' | ruby --disable-gems --some-loader=x -eputs",
		"echo 'system(\"git push\")' | perl --some-loader -eprint",
		"echo 'system(\"git push\")' | uv run --env-file e perl -eprint",
		"echo 'import os;os.system(\"git push\")' | uv run --with m python3 -I -S -m json.tool",
	}
	for _, role := range []string{"qa", "reviewer", "scout"} {
		for _, cmd := range allowed {
			if err := Check(cmd, t.TempDir(), role, false); err != nil {
				t.Errorf("%s: %q refused: %v", role, cmd, err)
			}
		}
		for _, cmd := range refused {
			if exitOf(Check(cmd, t.TempDir(), role, false)) != 2 {
				t.Errorf("%s: %q not refused", role, cmd)
			}
		}
		// a script file is not in the top-level command text, so the relief does not reach it
		dir := t.TempDir()
		body := "echo 'system(\"git push\")' | PERL5OPT=-d perl -eprint\n"
		if err := os.WriteFile(filepath.Join(dir, "r.sh"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if exitOf(Check("bash r.sh", dir, role, false)) != 2 {
			t.Errorf("%s: a script file piping code to perl with PERL5OPT not refused", role)
		}
	}
}

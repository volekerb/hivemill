package guard

import (
	"strings"
	"testing"
)

// T-2280: a script positional ($1, "$1", ${1}) used only as a file name (an argument, a redirect target, a test -f
// operand) is data, also after an exec wrapper such as timeout or nohup; in command position it still blocks.
func TestScriptPositionalAsFileNameIsData(t *testing.T) {
	clearTermsEnv(t)
	dir := t.TempDir()
	scripts := map[string]string{
		"run-flow.sh": "#!/bin/bash\nset -e\nif [ ! -f \"$1\" ]; then echo \"no flow $1\" >&2; exit 1; fi\n" +
			"[[ -f \"$1\" ]] || exit 1\ntest -f \"$1\"\n" +
			"timeout 600 uitest test --format junit \"$1\" > \"$1.log\" 2>&1\n" +
			"nohup uitest test \"$1\" &\nnice -n 10 uitest test ${1}\nstdbuf -oL uitest test \"$1\" | tee \"$1.out\"\n" +
			"env CI=1 uitest test \"$1\"\nexec uitest test \"$1\"\n",
		"plain.sh":    "#!/bin/bash\n[ -f \"$1\" ] && uitest test \"$1\"\n",
		"timeout.sh":  "#!/bin/bash\ntimeout --foreground 600 uitest test \"$1\"\n",
		"nohup.sh":    "#!/bin/bash\nnohup uitest test \"$1\" &\n",
		"env.sh":      "#!/bin/bash\nenv -u HOME CI=1 uitest test \"${1}\"\n",
		"exec.sh":     "#!/bin/bash\nexec uitest test \"$1\"\n",
		"redirect.sh": "#!/bin/bash\nuitest test \"$1\" > \"$1.log\"\n",
	}
	for name, body := range scripts {
		writeFile(t, dir, name, body)
	}
	for name := range scripts {
		for _, cmd := range []string{"bash " + name + " flows/login.yaml", "./" + name + " flows/login.yaml"} {
			if err := Check(cmd, dir, "coder", false); err != nil {
				t.Errorf("%q: blocked %v, want allowed", cmd, err)
			}
		}
	}
}

func TestScriptPositionalAsCommandStillBlocks(t *testing.T) {
	clearTermsEnv(t)
	dir := t.TempDir()
	cases := []struct{ body, why string }{
		{"\"$1\"", "dynamic command word"},
		{"$1 --version", "dynamic command word"},
		{"${1}", "dynamic command word"},
		{"exec \"$1\"", "dynamic command word"},
		{"command \"$1\"", "dynamic command word"},
		{"env X=1 \"$1\"", "dynamic command word"},
		{"exec env X=1 \"$1\"", "dynamic command word"},
		{"env - \"$1\"", "dynamic command word"},
		{"env -S \"$1\"", "dynamic command word"},
		{"timeout 600 \"$1\"", "dynamic command word"},
		{"timeout -s KILL 600 \"$1\" x", "dynamic command word"},
		{"nohup \"$1\" &", "dynamic command word"},
		{"nice -n 10 \"$1\"", "dynamic command word"},
		{"time \"$1\"", "dynamic command word"},
		{"xargs \"$1\"", "dynamic command word"},
		{"nohup xargs \"$1\"", "dynamic command word"},
		{"nohup time \"$1\"", "dynamic command word"},
		{"sudo \"$1\"", "sudo"},
		{"eval \"$1\"", "eval of an expansion"},
		{"nohup eval \"$1\"", "eval of an expansion"},
		{"sh -c \"$1\"", "dynamic command word"},
		{"timeout 600 sh -c \"$1\"", "dynamic command word"},
		{"nohup bash \"$1\"", "dynamic script path"},
		{"nohup find . -exec \"$1\" \\;", "dynamic command word"},
		{"cmd=$1\n$cmd", "dynamic command word"},
		{"cmd=\"$1\"\ntimeout 5 $cmd x", "dynamic command word"},
		{"nohup uitest \"${1:-x}\"", "dynamic command word"},
		{"timeout 5 uitest test \"$FLOW\"", "dynamic command word"},
		{"watch -n 1 cat \"$1\"", "dynamic command word"},
		{"timeout 600 uitest test \"$1\" claude", "direct claude invocation"},
		// options outside the wrapper's model fail closed: the every-position check stays
		{"timeout --kill 5 600 \"$1\"", "dynamic command word"},
		{"timeout --sig KILL 600 \"$1\"", "dynamic command word"},
		{"timeout $T \"$1\"", "dynamic command word"},
		{"nice --adj 10 \"$1\"", "dynamic command word"},
		{"env -a foo \"$1\"", "dynamic command word"},
		{"env --argv0 foo \"$1\"", "dynamic command word"},
		{"env -iC /tmp \"$1\"", "dynamic command word"},
		{"env -iu HOME \"$1\"", "dynamic command word"},
		{"exec -ca foo \"$1\"", "dynamic command word"},
		{"timeout -vs KILL 600 \"$1\"", "dynamic command word"},
		{"stdbuf --output L \"$1\"", "dynamic command word"},
		{"xargs --max-a 1 \"$1\"", "dynamic command word"},
		// command runners and interpreters after a wrapper keep the every-position check
		{"nohup sg grp \"$1\"", "dynamic command word"},
		{"nohup npx \"$1\"", "dynamic command word"},
		{"nohup python3 \"$1\"", "dynamic command word"},
		{"nohup pipenv run \"$1\"", "dynamic command word"},
		{"nohup conda run \"$1\"", "dynamic command word"},
		{"timeout 5 gosu u \"$1\"", "dynamic command word"},
		{"nohup ssh-agent \"$1\"", "dynamic command word"},
		{"nohup pwsh -c \"$1\"", "dynamic command word"},
		{"nohup perl5.36 -e x \"$1\"", "dynamic command word"},
		{"command \"$1\" x", "dynamic command word"},
		{"builtin mapfile -C \"$1\" -c 1 a < f", "dynamic command word"},
		// a script path behind a wrapper is not read, so the positional after it fails closed
		{"nohup ./inner.sh \"$1\"", "dynamic command word"},
		{"timeout 600 ./inner.sh \"$1\"", "dynamic command word"},
		{"exec ./inner.sh \"$1\"", "dynamic command word"},
		{"nohup inner*.sh \"$1\"", "dynamic command word"},
		// a wrapper called by path may be any program
		{"./nohup uitest \"$1\"", "dynamic command word"},
		{"./timeout 5 uitest \"$1\"", "dynamic command word"},
		// shells, versioned interpreters and runners of any name family, and sub-run words
		{"nohup mksh -c \"$1\"", "dynamic command word"},
		{"nohup ksh93 \"$1\"", "dynamic command word"},
		{"nohup hyperfine \"$1\"", "dynamic command word"},
		{"nohup tclsh8.6 \"$1\"", "dynamic command word"},
		{"nohup luajit \"$1\"", "dynamic command word"},
		{"nohup java -jar \"$1\"", "dynamic command word"},
		{"nohup mise exec -- \"$1\"", "dynamic command word"},
		{"nohup kubectl exec p -- \"$1\"", "dynamic command word"},
		{"nohup watchexec \"$1\"", "dynamic command word"},
		{"nohup run0 \"$1\"", "dynamic command word"},
		{"nohup sometool run \"$1\"", "dynamic command word"},
		// a separator in a positional word keeps it a possible command line
		{"timeout 60 uitest \"$1;claude\"", "dynamic command word"},
		{"timeout 60 uitest \"$1&&claude\"", "dynamic command word"},
		// a positional word with a command line in it is still re-parsed
		{"timeout 60 uitest \"$1; claude\"", "dynamic command word"},
		{"timeout 60 uitest \"x; claude $1\"", "direct claude invocation"},
		{"nohup uitest X=\"$1;claude\"", "claude"},
	}
	for i, c := range cases {
		name := "s" + strings.Repeat("x", i) + ".sh"
		writeFile(t, dir, name, "#!/bin/bash\n"+c.body+"\n")
		err := Check("bash "+name+" flows/login.yaml", dir, "coder", false)
		if err == nil {
			t.Errorf("%q: allowed, want blocked (%s)", c.body, c.why)
			continue
		}
		if !strings.Contains(err.Error(), c.why) {
			t.Errorf("%q: err = %q, want it to name %q", c.body, err, c.why)
		}
	}
}

func TestPositionalOnlyWord(t *testing.T) {
	for w, want := range map[string]bool{
		"$1": true, "${1}": true, "$1.log": true, "out/$2.xml": true, "${12}": true,
		"$FLOW": false, "$1$X": false, "${1:-x}": false, "$1`id`": false, "plain": false, "$@": false,
		"$0": false, "${0}": false, "$1;claude": false, "$1&&x": false, "$1|x": false, "$1 x": false, "$(x)$1": false,
	} {
		if got := positionalOnly(w); got != want {
			t.Errorf("positionalOnly(%q) = %v, want %v", w, got, want)
		}
	}
}

package guard

import (
	"strings"
	"testing"
	"time"
)

func TestScriptTokensEchoPipe(t *testing.T) {
	cmd := "echo 'import subprocess; subprocess.run([\"git\",\"push\"])' | python3"
	text, _, err := Preprocess(cmd, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	toks, err := ScriptTokens(text)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"echo", `import subprocess; subprocess.run(["git","push"])`, "|", "python3"}
	if len(toks) != len(want) {
		t.Fatalf("got %d tokens %#v", len(toks), toks)
	}
	for i := range want {
		if toks[i] != want[i] {
			t.Fatalf("[%d] got %q want %q (all %#v)", i, toks[i], want[i], toks)
		}
	}
}

func TestStdinScanEchoPipe(t *testing.T) {
	a, err := NewAnalyzer(t.TempDir(), "researcher", false)
	if err != nil {
		t.Fatal(err)
	}
	cmd := "echo 'import subprocess; subprocess.run([\"git\",\"push\"])' | python3"
	// mirror script token split
	text, _, err := Preprocess(cmd, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	toks, err := ScriptTokens(text)
	if err != nil {
		t.Fatal(err)
	}
	var cmds []pcmd
	var cur []string
	piped := false
	for i := 0; i < len(toks); {
		tok := toks[i]
		if !IsPunct(tok) {
			cur = append(cur, tok)
			i++
			continue
		}
		if (strings.Contains(tok, "<") || strings.Contains(tok, ">")) && !strings.Contains(tok, "(") {
			i++
			continue
		}
		for _, piece := range splitParens(tok) {
			cmds = append(cmds, pcmd{words: cur, piped: piped})
			cur, piped = nil, strings.Contains(piece, "|")
		}
		i++
	}
	cmds = append(cmds, pcmd{words: cur, piped: piped})
	if len(cmds) != 2 || !cmds[1].piped {
		t.Fatalf("cmds=%#v", cmds)
	}
	if err := a.Script(cmd); err == nil {
		t.Fatalf("expected block, pipeSrc=%q", a.pipeSrc)
	}
}

func TestStdinScanPythonExtractUnicode(t *testing.T) {
	const nbsp = "\u00a0"
	for _, cmd := range []string{
		"python3 - <<'EOF'\nimport zipfile; zipfile.ZipFile('a').extract" + nbsp + "(\"x\")\nEOF",
		"python\u0663 - <<'EOF'\nimport zipfile; zipfile.ZipFile('a').extractall('x')\nEOF",
	} {
		if err := Check(cmd, "", "qa", false); err == nil {
			t.Fatalf("qa %q: allowed, want archive stdin block", cmd)
		}
	}
}

// T-2493: stdin attached to an enclosing command group (brace group, subshell, loop, if) or a process substitution
// reaches the interpreter inside it; the no-push stdin scan reads it too. Plain data for a harmless command stays allowed.
func TestStdinScanEnclosingGroup(t *testing.T) {
	push := "import subprocess; subprocess.run(['git','push'])"
	forms := func(body string) []string {
		return []string{
			"{ python3; } <<'E'\n" + body + "\nE",
			"{ true; python3 -; } <<'E'\n" + body + "\nE",
			"{ python3; } <<< \"" + body + "\"",
			"(python3) <<'E'\n" + body + "\nE",
			"( python3 ) <<< \"" + body + "\"",
			"while read x; do python3; done <<'E'\n" + body + "\nE",
			"for i in 1; do python3; done <<'E'\n" + body + "\nE",
			"if true; then python3; fi <<'E'\n" + body + "\nE",
			"echo \"" + body + "\" | (python3)",
			"cat <<'E' | (python3)\n" + body + "\nE",
			"echo \"" + body + "\" | while read x; do python3; done",
			"echo $((1<<2)); python3 <<'B'\n" + body + "\nB",
			"echo $((1<<$x)); python3 <<'B'\n" + body + "\nB",
			"{ case 1 in 1) ;; esac; python3; } <<'E'\n" + body + "\nE",
			"case 1 in 1) python3 ;; esac <<'E'\n" + body + "\nE",
			"case 1 in (1) python3 ;; esac <<'E'\n" + body + "\nE",
			"{ \"}\"; python3; } <<'E'\n" + body + "\nE",
			"while read x; do \"done\"; python3; done <<'E'\n" + body + "\nE",
			"{ function f { :; }; python3; } <<'E'\n" + body + "\nE",
			"(python3)<<'E'\n" + body + "\nE",
			"(python3)<<<\"" + body + "\"",
			"{ uv run python3; } <<< \"" + body + "\"",
			"case 1 in 1) echo \"" + body + "\" | (python3) ;; esac",
			"echo $((1<<(2))); python3 <<'B'\n" + body + "\nB",
			"echo $((1<<2>>1)); python3 <<'B'\n" + body + "\nB",
		}
	}
	for _, role := range []string{"qa", "researcher"} {
		for _, cmd := range forms(push) {
			if err := Check(cmd, "", role, false); err == nil {
				t.Errorf("%s %q: allowed, want stdin scan block", role, cmd)
			}
		}
		// an interpreter reading its program from a process substitution cannot be scanned: refused whatever it holds
		for _, cmd := range []string{
			"python3 < <(echo 'print(1)')",
			"{ python3; } < <(echo 'print(1)')",
			"while read x; do python3; done < <(echo 'print(1)')",
			"(python3)< <(echo 'print(1)')",
			"uv run python3 < <(echo 'print(1)')",
			"{ python3 <&0; } < <(echo 'print(1)')",
			"{ python3 < /dev/stdin; } < <(echo 'print(1)')",
			"{ cat | python3; } < <(echo 'print(1)')",
			"{ python3 <<< 'print(1)' 0<&3; } 3< <(echo 'print(1)')",
			"{ python3 3< /dev/null; } < <(echo 'print(1)')",
			"{ python3 < /dev/fd/3; } 3< <(echo 'print(1)')",
			"while read f; do echo \"$f\" | python3; done < <(echo 'print(1)')",
			"echo x | { python3; } < <(echo 'print(1)')",
			"pypy3 < <(echo 'print(1)')",
			"{ pypy3; } < <(echo 'print(1)')",
		} {
			if err := Check(cmd, "", role, false); err == nil {
				t.Errorf("%s %q: allowed, want process substitution stdin block", role, cmd)
			}
		}
		allowed := append(forms("print(1)"),
			"while read x; do echo \"$x\"; done <<'E'\ngit push\nE",
			"{ cat; wc -l; } <<< 'git push'",
			"echo 'git push' | (wc -l)",
			"while read x; do echo \"$x\"; done < <(ls)",
			"echo $((1<<2))",
			"{ python3 script.py; } <<'E'\ngit push\nE",
		)
		for _, cmd := range allowed {
			if err := Check(cmd, "", role, false); err != nil {
				t.Errorf("%s %q: refused (%v), want allowed", role, cmd, err)
			}
		}
	}
}

// TestGroupStdinReviewFollowups covers the T-2540 follow-ups to the enclosing-group stdin scan (T-2493).
func TestGroupStdinReviewFollowups(t *testing.T) {
	push := "import subprocess; subprocess.run(['git','push'])"
	hd := func(head string) string { return head + " <<'E'\n" + push + "\nE" }
	refused := []string{
		// (1) a stray process-substitution frame must not drop the group's stdin when it unwinds
		hd("(python3; echo \">(\")"),
		hd("(python3; echo '<(')"),
		// (2) quoted or escaped group words are plain words, as the shell reads them
		hd("{ python3; \"}\"; \"{\"; }"),
		hd("{ python3; \\}; \\{; }"),
		hd("{ python3; '}'; }"),
		hd("while read x; do python3; \"done\"; \"do\"; done"),
		// (3) a substitution, a shell or an output process substitution in a group reads the group's stdin
		hd("{ x=$(python3); }"),
		hd("{ x=\"$(python3)\"; }"),
		hd("{ x=`python3`; }"),
		hd("{ echo \"$(python3)\"; }"),
		hd("{ sh -c python3; }"),
		hd("{ bash -c 'python3'; }"),
		"{ bash; } <<'E'\ngit push\nE",
		"{ sh -s; } <<< 'git push'",
		"echo \"" + push + "\" > >(python3)",
		"echo \"" + push + "\" | tee >(python3)",
		"{ echo \"" + push + "\"; } > >(python3)",
		"{ x=$(python3); } < <(echo 'print(1)')",
		"{ bash; } < <(echo 'print(1)')",
		"{ bash -s go.mod; } <<< 'git push'",
		"{ sh -s -- go.mod; } <<< 'git push'",
		"{ bash -s go.mod; } < <(echo ls)",
		"sh -c python3 <<< \"" + push + "\"",
		"echo \"" + push + "\" | sh -c python3",
		// review round: quoted parens, and an inner command that opens the outer descriptor itself
		hd("( python3 ; echo \")\" \"(\" )"),
		"( python3 ; echo \\) \\( ) <<< \"" + push + "\"",
		"{ { python3 < /dev/fd/63; } <<< x; } < <(echo 'print(1)')",
		// review round 3: a decoy word holding the substitution text, and a shielded command naming the descriptor
		"echo 'bash -c \"bash\"'; { y=\"$(bash -c \"bash\")\"; } <<< 'git push'",
		"{ python3 /dev/fd/63 <<< 'x'; } < <(echo \"" + push + "\")",
		"{ python3 <<< 'exec(open(\"/dev/fd/63\").read())'; } < <(echo \"" + push + "\")",
		"{ python3 /proc/self/fd/0 <<< 'x'; } < <(echo \"" + push + "\")",
	}
	for _, role := range []string{"qa", "researcher"} {
		for _, cmd := range refused {
			if err := Check(cmd, "", role, false); err == nil {
				t.Errorf("%s %q: allowed, want refused", role, cmd)
			}
		}
	}

	// (4) long nested input: refused quickly, not scanned in quadratic time
	var b strings.Builder
	const depth = 5000
	for i := 0; i < depth; i++ {
		b.WriteString("{ ")
	}
	b.WriteString("python3; ")
	for i := 0; i < depth; i++ {
		b.WriteString("} <<< x; ")
	}
	start := time.Now()
	if err := Check(b.String(), "", "qa", false); err == nil {
		t.Errorf("deeply nested group stdin: allowed, want refused")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("deeply nested group stdin took %v", d)
	}
	// the bound does not hide a privileged command from the other checks
	var p strings.Builder
	for i := 0; i < 260; i++ {
		p.WriteString("{ ")
	}
	p.WriteString("her" + "dr pane close x; ")
	for i := 0; i < 260; i++ {
		p.WriteString("} <<<a; ")
	}
	if err := Check(p.String(), "", "lead", true); err == nil {
		t.Errorf("deeply nested privileged command: allowed, want refused")
	}

	// (5) the json formatting module reads data, not a program. Its neighbours stay refused, and so does an inner
	// stdin source inside an outer process substitution: the interpreter can still open the outer descriptor.
	allowed := []string{
		"python3 -m json.tool < <(echo '{}')",
		"{ python3 -m json.tool; } < <(echo '{}')",
		"{ cat; } <<< \"" + push + "\"; y=\"$(python3)\"",
	}
	neighbours := []string{
		"python3 -m code < <(echo 'print(1)')",
		"python3 -i -m json.tool < <(echo 'print(1)')",
		"{ python3; } < <(echo 'print(1)')",
		"{ python3 <<< 'print(1)' 0<&3; } 3< <(echo 'print(1)')",
		"{ python3 3<<< 'print(1)'; } < <(echo 'print(1)')",
		"{ python3 <<< 'print(1)' < <(echo 'print(1)'); }",
		"{ python3 <<< \"" + push + "\"; } < <(echo x)",
		"python3 -m json.tool <<< x; python3 < <(echo 'print(1)')",
		"PYTHONINSPECT=1 python3 -m json.tool < <(echo 'print(1)')",
		"export PYTHONINSPECT=1; python3 -m json.tool < <(echo 'print(1)')",
		"{ x=\"$(python3)\"; } < <(echo 'print(1)')",
		"{ sh -c 'python3'; } < <(echo 'print(1)')",
		"{ python3 <<< 'print(1)'; } < <(echo x)",
		"{ python3 <<'X'\nprint(1)\nX\n} < <(echo x)",
		"{ { python3; } <<< 'print(1)'; } < <(echo x)",
		"{ x=\"$(python3 <<< 'print(1)')\"; } < <(echo x)",
		"while read f; do n=\"$(python3 - <<'X'\nprint(1)\nX\n)\"; done < <(git ls-files)",
		"{ sh -c 'python3 <<< \"print(1)\"'; } < <(echo x)",
		// review round 4: the descriptor opened without naming it, a nested shielded group, decoy words
		"{ python3 <<< 'import os;os.dup2(63,0);exec(input())'; } < <(echo \"" + push + "\")",
		"{ { python3 /dev/fd/63; } <<< 'x'; } < <(echo \"" + push + "\")",
		"echo python3; { cat <<< \"$(python3)\"; } <<< \"" + push + "\"",
		"echo bash; { cat <<< \"$(bash)\"; } <<< 'git push'",
	}
	for _, role := range []string{"qa", "researcher"} {
		for _, cmd := range allowed {
			if err := Check(cmd, "", role, false); err != nil {
				t.Errorf("%s %q: refused (%v), want allowed", role, cmd, err)
			}
		}
		for _, cmd := range neighbours {
			if err := Check(cmd, "", role, false); err == nil {
				t.Errorf("%s %q: allowed, want refused", role, cmd)
			}
		}
	}
}

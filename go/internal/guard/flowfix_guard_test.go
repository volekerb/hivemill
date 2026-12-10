package guard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A slot-limiter wrapper in the shape project scripts ship: it probes the owner pid of a slot with `kill -0` and runs
// its arguments. Read as a script it is refused (a pid kill, "$@" in command position).
const slotWrapperBody = "#!/bin/bash\nSLOTS=${SLOTS:-2}\nDIR=/tmp/slots\nmkdir -p \"$DIR\"\nslot=\"\"\n" +
	"while [ -z \"$slot\" ]; do\n  pid=$(cat \"$DIR/pid\" 2>/dev/null)\n" +
	"  if [ -n \"$pid\" ] && ! kill -0 \"$pid\" 2>/dev/null; then rm -rf \"$DIR\"; fi\n  slot=x\ndone\n" +
	"trap 'rm -rf \"$slot\"' EXIT INT TERM\n\"$@\"\n"

// slotWrapperHome puts a wrapper named heavy at $HOME/.local/bin/heavy and that directory on PATH.
func slotWrapperHome(t *testing.T) (home string) {
	t.Helper()
	clearTermsEnv(t)
	home = t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, bin, "heavy", slotWrapperBody)
	if err := os.Chmod(filepath.Join(bin, "heavy"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return home
}

// The wrapper called by the path of the file the bare word `heavy` resolves to is judged like the bare word: only the
// command it runs is read, not the wrapper's own script.
func TestPathSpelledSlotWrapperAllowedLikeBareName(t *testing.T) {
	home := slotWrapperHome(t)
	wt := t.TempDir()
	if err := Check("~/.local/bin/heavy node shots.cjs", wt, "coder", false); err != nil {
		t.Errorf("~/.local/bin/heavy node shots.cjs: %s", Explain(err))
	}
	if err := Check(`~/.local/bin/heavy bash -o pipefail -c "cd apps/ui && uibuild -scheme App build | uibeautify"`, wt, "coder", false); err != nil {
		t.Errorf("~/.local/bin/heavy bash -o pipefail -c ...: %s", Explain(err))
	}
	if err := Check(filepath.Join(home, ".local", "bin", "heavy")+" node shots.cjs", wt, "coder", false); err != nil {
		t.Errorf("absolute path: %s", Explain(err))
	}
}

// What stays refused: the inner command is still judged, and only the file the bare word resolves to is exempt.
func TestPathSpelledSlotWrapperStillJudged(t *testing.T) {
	home := slotWrapperHome(t)
	wt := t.TempDir()
	w := "~/.local/bin/heavy "
	for _, cmd := range []string{w + "kill 123", w + "claude -p x", w + "herdr pane list", w + "sh -c 'kill 123'",
		w + `bash -c "kill -9 1"`, w + "$CMD", w + "nohup claude -p x", "kill 123"} {
		if err := Check(cmd, wt, "coder", false); err == nil {
			t.Errorf("%q: allowed", cmd)
		}
	}
	// a copy of the wrapper at another path is an ordinary script: read, and refused for what it contains
	other := t.TempDir()
	writeFile(t, other, "heavy", slotWrapperBody)
	if err := Check(filepath.Join(other, "heavy")+" node shots.cjs", wt, "coder", false); err == nil {
		t.Error("another file named heavy: allowed")
	}
	// the same file reached through the working directory is read as well
	cwdBin := filepath.Join(wt, "bin")
	if err := os.MkdirAll(cwdBin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, cwdBin, "heavy", slotWrapperBody)
	t.Setenv("PATH", cwdBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := Check("./bin/heavy node shots.cjs", wt, "coder", false); err == nil {
		t.Error("a heavy inside the working directory: allowed")
	}
	// no heavy on PATH: a path-spelled one is just a script
	t.Setenv("PATH", "/usr/bin:/bin")
	if err := Check(filepath.Join(home, ".local", "bin", "heavy")+" node shots.cjs", wt, "coder", false); err == nil {
		t.Error("no heavy on PATH: allowed")
	}
}

// A project's own script in the working directory, run with a file argument. Its env NAME="$1" assignment before the
// command is data for that command, not a command line.
func TestScriptEnvPositionalAssignmentIsData(t *testing.T) {
	clearTermsEnv(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "scripts", "ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "scripts/ui/run-flow.sh", "#!/bin/bash\nset -e\nenv FLOW=\"$1\" uitest test fixtures/flow.yaml\n")
	if err := Check("bash scripts/ui/run-flow.sh fixtures/flow.yaml", dir, "coder", false); err != nil {
		t.Errorf("blocked: %s", Explain(err))
	}
}

func TestScriptEnvPositionalAssignmentStillJudged(t *testing.T) {
	clearTermsEnv(t)
	dir := t.TempDir()
	bodies := []struct{ body, why string }{
		{`env FLOW="$1" "$1"`, "dynamic command word"},
		{`env FLOW="$1" claude -p x`, "claude"},
		{`env FLOW="$1;claude" uitest test x`, "claude"},
		{`env FLOW="$1" eval "$1"`, "dynamic command word"},
		{`env FLOW="$1" sh -c "$1"`, "dynamic command word"},
		{`env FLOW="$FLOW" uitest test x`, "dynamic command word"},
		{`env FLOW="${1:-claude}" uitest test x`, "claude"},
		{`nohup FLOW="$1" uitest test x`, "dynamic command word"},
		{`kill 123`, "kill"},
		{`kill -9 "$1"`, "kill"},
	}
	for i, c := range bodies {
		name := "e" + strings.Repeat("x", i) + ".sh"
		writeFile(t, dir, name, "#!/bin/bash\n"+c.body+"\n")
		err := Check("bash "+name+" fixtures/flow.yaml", dir, "coder", false)
		if err == nil {
			t.Errorf("%q: allowed, want blocked", c.body)
		} else if !strings.Contains(err.Error(), c.why) {
			t.Errorf("%q: err = %q, want it to name %q", c.body, err, c.why)
		}
	}
	// a script outside the working directory is read like before
	out := t.TempDir()
	writeFile(t, out, "outside.sh", "#!/bin/bash\neval \"$1\"\n")
	if err := Check("bash "+filepath.Join(out, "outside.sh")+" fixtures/flow.yaml", dir, "coder", false); err == nil {
		t.Error("an outside script with eval \"$1\": allowed")
	}
}

// `sh -n <file>` parses the file and runs nothing: allowed for a regular file inside the working directory.
func TestShellSyntaxCheckInsideWorktree(t *testing.T) {
	clearTermsEnv(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "ci"), 0o755); err != nil {
		t.Fatal(err)
	}
	// every body here is refused when run
	writeFile(t, dir, "ci/shots.sh", "#!/bin/bash\n\"$1\" --go\n$CMD x\nclaude -p hi\nkill 123\n")
	for _, cmd := range []string{"bash -n ci/shots.sh", "bash -n ./ci/shots.sh", "sh -n ci/shots.sh", "zsh -n ci/shots.sh",
		"bash -nv ci/shots.sh", "bash -n -x ci/shots.sh", "bash -n -- ci/shots.sh", "bash -n ci/shots.sh arg",
		"bash -n " + filepath.Join(dir, "ci", "shots.sh")} {
		if err := Check(cmd, dir, "coder", false); err != nil {
			t.Errorf("%q: %s", cmd, Explain(err))
		}
	}
	// the same file is not exempt when it is run
	for _, cmd := range []string{"bash ci/shots.sh", "bash -x ci/shots.sh", "bash -e ci/shots.sh"} {
		if err := Check(cmd, dir, "coder", false); err == nil {
			t.Errorf("%q: allowed", cmd)
		}
	}
}

func TestShellSyntaxCheckStillRefusedOutsideOrUnsure(t *testing.T) {
	clearTermsEnv(t)
	dir := t.TempDir()
	out := t.TempDir()
	bad := "#!/bin/bash\n$CMD x\nclaude -p hi\n"
	writeFile(t, dir, "bad.sh", bad)
	writeFile(t, out, "bad.sh", bad)
	if err := os.Symlink(filepath.Join(out, "bad.sh"), filepath.Join(dir, "link.sh")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "+n", bad)
	for _, cmd := range []string{
		"bash -n " + filepath.Join(out, "bad.sh"), // outside the working directory
		"bash -n ../" + filepath.Base(out) + "/bad.sh",
		"bash -n link.sh",          // a link into another directory
		"bash -n missing.sh",       // not inspectable
		"bash -n d",                // not a regular file
		"bash -n $F",               // dynamic path
		"bash -n -o noexec x",      // an option that could change the mode
		"bash -n +n bad.sh",        // +n turns the syntax-only mode off again
		"bash -n -c 'claude -p x'", // a -c payload is still read
		"bash -n bad.sh; bash bad.sh",
		"bash -n bad.sh | bash",
	} {
		if err := Check(cmd, dir, "coder", false); err == nil {
			t.Errorf("%q: allowed", cmd)
		}
	}
}

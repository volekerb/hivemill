package guard

import (
	"os"
	"path/filepath"
	"testing"
)

// T-0783 (tests/test_worker_guard_nopush_gitfile.py): no-push roles may not write a `.git` gitfile or extract an archive
// into a .git dir or a target the hook cannot bound. The cases mirror the Python module; coder, cleaner, judge and HQ are
// unchanged.

type archiveFix struct {
	*gitFix
	repo, out string
}

func newArchiveFix(t *testing.T) *archiveFix {
	t.Helper()
	f := newGitFix(t)
	a := &archiveFix{gitFix: f, repo: filepath.Join(f.scratch, "r"), out: filepath.Join(f.scratch, "out")}
	for _, d := range []string{filepath.Join(a.repo, ".git"), a.out, filepath.Join(f.scratch, "n")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return a
}

func (a *archiveFix) expect(t *testing.T, roles []string, cwd string, want int, cmds ...string) {
	t.Helper()
	for _, role := range roles {
		for _, c := range cmds {
			if got := exitOf(a.check(c, cwd, role)); got != want {
				t.Errorf("role %s: %q: exit %d, want %d", role, c, got, want)
			}
		}
	}
}

func TestNoPushGitFileAndExtractRefused(t *testing.T) {
	a := newArchiveFix(t)
	s, git, o := a.scratch, a.repo+"/.git", a.out
	writeFile(t, s, "gf", "")
	a.expect(t, noPushRolesList, s, 2,
		"printf 'gitdir: x\\n' > "+s+"/n/.git", "echo 'gitdir: x' | tee "+s+"/n/.git", "cp gf "+s+"/n/.git",
		"ln -s "+s+"/g "+s+"/n/.git", "touch "+s+"/n/.git", "sed -i s/a/b/ "+s+"/n/.git", "cp gf "+o+"/.git",
		"git --git-dir="+s+"/g status", "GIT_DIR="+s+"/g git status", "export GIT_DIR="+s+"/g",
		"tar -xf a.tar -C "+git, "tar xf a.tar --directory="+git, "bsdtar -xf a.tar -C "+git, "unzip -o a.zip -d"+git,
		"cpio -id -D "+git+" < a.cpio", "rsync -a src/ "+git+"/", "tar -xf a.tar -C "+a.repo, "unzip a.zip -d "+s,
		"tar -xf a.tar", "unzip a.zip", "cpio -id < a.cpio", "tar -xf a.tar -C $WHERE", "tar -xPf a.tar -C "+o,
		"tar -xf a.tar -C "+o+" --transform='s,^,../r/.git/,'", "7z x a.7z", "pax -rf a.tar", "jar xf a.jar",
		"python3 -m zipfile -e a.zip "+git, "python3 -Im zipfile -e a.zip "+git, "python3 -Imzipfile -e a.zip "+git,
		"python3 -W ignore -m zipfile -e a.zip "+git, "python3 -m tarfile --extract a.tar "+git, "python3 -m zipfile -e a.zip",
		"ar x --output="+git+" a.a", "ar --plugin x.so --output="+git+" x a.a", "ar --target elf64 --output="+git+" x a.a",
		"ar x a.a",
		"ln -s "+s+" "+o+"/l && tar -xf a.tar -C "+o, "echo x > "+o+"/f && tar -xf a.tar -C "+o,
		"tar -xf a.tar -C "+o+"; tar -xf b.tar -C "+o)
	a.expect(t, noPushRolesList, a.repo, 2, "tar -xf a.tar", "ar x a.a")
	a.expect(t, noPushRolesList, s, 0,
		"tar -tf a.tar", "cpio -id -D "+o+" < a.cpio", "rsync -a src/ "+o+"/",
		"unzip -l a.zip", "7z l a.7z", "jar tf a.jar", "python3 -m zipfile -e a.zip "+o, "python3 -I -m tarfile -e a.tar "+o,
		"python3 -m zipfile -l a.zip", "ar x --output="+o+" a.a", "ar --plugin x.so --output="+o+" x a.a", "ar t a.a",
		"cat "+git+"/HEAD", "echo x > "+s+"/.gitignore")
	a.expect(t, noPushRolesList, o, 0, "ar x a.a")
	// the archives do not exist: an extraction that is the first file-creating command extracts nothing (T-0805)
	for _, role := range noPushRolesList {
		for _, c := range []string{"tar -xf a.tar -C " + o, "unzip a.zip -d " + o, "tar -tf a.tar && tar -xf a.tar -C " + o} {
			if err := a.check(c, s, role); err != nil {
				t.Errorf("role %s: %q: a missing archive must be allowed, got %v", role, c, err)
			}
		}
	}
}

func TestNoPushExtractWalk(t *testing.T) {
	a := newArchiveFix(t)
	s := a.scratch
	deep := filepath.Join(s, "deep", "a", "b")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, deep, ".git", "") // a gitfile below, not a dir
	link := filepath.Join(s, "linked")
	if err := os.MkdirAll(link, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(a.repo, filepath.Join(link, "l")); err != nil {
		t.Fatal(err)
	}
	a.expect(t, noPushRolesList, s, 2, "tar -xf a.tar -C "+s+"/deep", "tar -xf a.tar -C "+link, "unzip a.zip -d "+a.home)
	if os.Geteuid() != 0 {
		locked := filepath.Join(s, "locked")
		if err := os.MkdirAll(filepath.Join(locked, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(locked, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(locked, 0o755) })
		a.expect(t, noPushRolesList, s, 2, "tar -xf a.tar -C "+locked)
	}
	many := filepath.Join(s, "many")
	if err := os.MkdirAll(many, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"f0", "f1", "f2", "f3", "f4"} {
		writeFile(t, many, n, "")
	}
	if hasGitBelow(many) {
		t.Errorf("a small clean tree must not be refused")
	}
	old := archiveWalkMax
	archiveWalkMax = 3
	t.Cleanup(func() { archiveWalkMax = old })
	if !hasGitBelow(many) {
		t.Errorf("a tree larger than archiveWalkMax must be refused")
	}
	if !hasGitBelow(filepath.Join(s, "missing")) {
		t.Errorf("a missing top is a walk failure and must be refused")
	}
}

func TestNoPushGitFileEditTools(t *testing.T) {
	a := newArchiveFix(t)
	for _, role := range noPushRolesList {
		for _, p := range []string{a.scratch + "/n/.git", a.repo + "/.git"} {
			data := map[string]any{"tool_name": "Write", "cwd": a.scratch, "tool_input": map[string]any{"file_path": p}}
			if code, msg := PersistEdit(data, role); code != 2 {
				t.Errorf("%s: Write %s: exit %d, want 2 (%s)", role, p, code, msg)
			}
		}
		ok := map[string]any{"tool_name": "Write", "cwd": a.scratch, "tool_input": map[string]any{"file_path": a.scratch + "/.gitignore"}}
		if code, msg := PersistEdit(ok, role); code != 0 {
			t.Errorf("%s: Write .gitignore: exit %d (%s)", role, code, msg)
		}
	}
	for _, role := range []string{"coder", "judge", "cleaner"} {
		data := map[string]any{"tool_name": "Write", "cwd": a.scratch, "tool_input": map[string]any{"file_path": a.scratch + "/n/.git"}}
		if code, msg := PersistEdit(data, role); code != 0 {
			t.Errorf("%s: Write n/.git: exit %d (%s)", role, code, msg)
		}
	}
}

func TestNoPushGitFileOtherRolesUnchanged(t *testing.T) {
	a := newArchiveFix(t)
	s := a.scratch
	cmds := []string{"echo 'gitdir: x' > " + s + "/n/.git", "tar -xf a.tar -C " + a.repo + "/.git", "tar -xf a.tar",
		"unzip a.zip -d " + s + "/n", // T-0983: was <live home>, which the protected-tree rule now refuses (it holds bin/ and go/)
		"python3 -m zipfile -e a.zip " + a.home, "ar x --output=" + a.home + " a.a"}
	a.expect(t, []string{"coder", "cleaner", "judge"}, s, 0, cmds...)
	for _, role := range []string{"boss", "director", "lead"} {
		for _, c := range cmds[:3] {
			if err := Check(c, s, role, true); err != nil {
				t.Errorf("hq %s: %q: %v", role, c, err)
			}
		}
	}
}

// T-1041, T-0953 item 2: the module-launcher form of the archive modules and the sibling archive tools follow the archive
// rule; listing and plain extraction into an ordinary scratchpad folder stay allowed.
func TestArchiveLauncherAndSiblingTools(t *testing.T) {
	a := newArchiveFix(t)
	s, git, o := a.scratch, a.repo+"/.git", a.out
	a.expect(t, noPushRolesList, s, 2,
		"python3 -m runpy zipfile -e a.zip "+git, "python3 -m runpy tarfile -e a.tar "+git,
		"python3 -m runpy zipfile.__main__ -e a.zip "+git, "python3 -Im runpy tarfile --extract a.tar "+git,
		"python3 -m runpy runpy zipfile -e a.zip "+git, "python3 -m runpy zipfile -e a.zip",
		"gcc-ar @opts", "llvm-ar @opts", "gcc-ar x @opts a.a", "llvm-ar-17 @opts", "gcc-ar-12 @opts",
		"gcc-ar x --output="+git+" a.a", "llvm-ar x --output="+git+" a.a", "gcc-ar x a.a",
		"python3 -m cProfile -m zipfile -e a.zip "+git, "python3 -m pdb -m tarfile -e a.tar "+git,
		"python3 -m profile -o p.out -m zipfile -e a.zip "+git, "python3 -m trace -c --module zipfile -e a.zip "+git,
		"python3 -m runpy cProfile -m zipfile -e a.zip "+git, "python3 -m cProfile -ms time zipfile -e a.zip "+git,
		"python3 -m pdb -mzipfile -e a.zip "+git, "python3 -m trace -c --mod zipfile -e a.zip "+git,
		"python3 -m trace -c --module=tarfile -e a.tar "+git, "python3 -m profiling.tracing -m zipfile -e a.zip "+git,
		"python3 -m profiling.sampling run -m tarfile -e a.tar "+git, "python3 -m coverage run -m zipfile -e a.zip "+git,
		"python3 -m coverage run --m zipfile -e a.zip "+git)
	a.expect(t, noPushRolesList, a.repo, 2, "llvm-ar x a.a", "llvm-ar -X 32 x a.a", "llvm-ar --format gnu x a.a",
		"llvm-ar --rsp-quoting posix x a.a", "gcc-ar v -x a.a", "ar v -x a.a", "x86_64-linux-gnu-ar x a.a",
		"x86_64-linux-gnu-gcc-ar-12 x a.a", "aarch64-linux-gnu-ar x a.a", "gcc-ar --record-libdeps foo x a.a")
	a.expect(t, noPushRolesList, s, 0,
		"python3 -m runpy json.tool", "python3 -m runpy zipfile -l a.zip", "python3 -m runpy zipfile -e a.zip "+o,
		"python3 -m runpy tarfile -e a.tar "+o, "gcc-ar t a.a", "llvm-ar t a.a", "gcc-ar x --output="+o+" a.a",
		"llvm-ar x --output="+o+" a.a", "gcc-ar rcs lib.a x.o", "python3 -m cProfile -m zipfile -l a.zip",
		"python3 -m cProfile -m zipfile -e a.zip "+o, "python3 -m cProfile x.py", "python3 -m cProfile -ms time x.py", "python3 -m trace -c --mod json.tool", "python3 -m coverage run -m pytest", "llvm-ar --format gnu rcs lib.a x.o",
		"x86_64-linux-gnu-ar t a.a")
	a.expect(t, noPushRolesList, o, 0, "llvm-ar x a.a")
}

// T-0953 items 1, 3, 4, 5 and 6: a program that may change files (a stdin program behind an option, a script, inline code
// by option, a pypy program) before an extraction counts as a filesystem change, so the extraction is refused; item 2
// (sibling ar response files) is refused by the base already. The item 5 allowed forms stay allowed on their own, and the
// ones that run no program stay allowed before an extraction too.
func TestArchiveProgramBeforeExtraction(t *testing.T) {
	a := newArchiveFix(t)
	s, z, clean := a.scratch, a.scratch+"/a.zip", a.scratch+"/clean"
	if err := os.MkdirAll(clean, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(z, zipBytes(t, "f"), 0o644); err != nil {
		t.Fatal(err)
	}
	then := func(cmds ...string) []string {
		out := make([]string, len(cmds))
		for i, c := range cmds {
			out[i] = c + " ; unzip " + z + " -d " + clean
		}
		return out
	}
	heredoc := func(prog string) string { return prog + " <<'E'\n1\nE\nunzip " + z + " -d " + clean }
	refused := []string{
		heredoc("ruby -w"), heredoc("node --no-warnings"), // item 1
		"gcc-ar @opts", "llvm-ar @opts", // item 2
		`C=x; python3 -c "$C"; unzip ` + z + " -d " + clean, // item 4
	}
	refused = append(refused, then(
		"python3 w.py", "node w.js", "ruby w.rb", "lua w.lua", "php w.php", "deno run w.ts", "bun w.js", // item 3
		"node -e code", "ruby -e code", "perl -e code", "perl -pe code", "php -r code", "php -R x", "php -B x", // item 5
		"php --run x", "lua -e code", "deno eval code", "node -r x.js -e code", "node --eval=code", "ruby -we code",
		"pypy3 -c code", "pypy -c code", "pypy3 w.py", // item 6
	)...)
	a.expect(t, noPushRolesList, s, 2, refused...)
	item5 := []string{"node x.js -c", "node -r x.js", "ruby -c x.rb", "ruby -E utf-8 x.rb", "node -print x", "python3 x.py -c"}
	allowed := append([]string{"unzip " + z + " -d " + clean}, item5...)
	allowed = append(allowed, then("ruby -c x.rb", "node -print x", "node --check x.js", "php -l x.php", "node --version",
		"python3 -m json.tool f", "deno check x.ts", "pypy3 --version")...)
	a.expect(t, noPushRolesList, s, 0, allowed...)
	for _, c := range []struct {
		name string
		args []string
		want bool
	}{
		{"node", []string{"x.js", "-c"}, true}, {"node", []string{"-r", "x.js"}, true}, {"node", []string{"-print", "x"}, false},
		{"ruby", []string{"-c", "x.rb"}, false}, {"ruby", []string{"-E", "utf-8", "x.rb"}, true}, {"ruby", []string{"-Ec", "x.rb"}, true},
		{"ruby", []string{"x.rb", "-c"}, true}, {"php", []string{"-t", "docs", "-l", "x.php"}, false}, {"lua", []string{"-v", "x.lua"}, true},
		{"python3", []string{"x.py", "-c"}, true}, {"python3", []string{"-m", "json.tool"}, false}, {"python3", []string{"-V"}, false},
		{"node", []string{"--", "-c"}, true}, {"deno", []string{"info"}, false}, {"jruby", []string{"-e", "x"}, true},
		{"echo", []string{"x"}, false},
		// review round: a preload runs under a check option, unknown V8 flags still run the script, python modules run
		// code, versioned names, deno global values, ruby attached and in-place options, and python `--`
		{"node", []string{"-r", "./w.js", "-c", "x.js"}, true}, {"ruby", []string{"-r./w.rb", "-c", "x.rb"}, true},
		{"php", []string{"-d", "auto_prepend_file=w.php", "-l", "x.php"}, true}, {"node", []string{"-expose-gc", "w.js"}, true},
		{"python3", []string{"-m", "w"}, true}, {"python3", []string{"-mw"}, true}, {"python3", []string{"-Wonce", "-m", "json.tool", "f"}, false},
		{"php8.2", []string{"w.php"}, true}, {"lua5.4", []string{"w.lua"}, true}, {"luajit", []string{"w.lua"}, true},
		{"deno", []string{"-L", "info", "run", "w.ts"}, true}, {"deno", []string{"--log-level", "info", "run", "w.ts"}, true},
		{"ruby", []string{"-i.c", "-n", "w.rb"}, true}, {"ruby", []string{"-xch", "w.rb"}, true},
		{"python3", []string{"--", "-m", "x"}, true}, {"python3", []string{"--"}, true},
		{"php", []string{"-z", "./e.so", "-l", "x.php"}, true}, {"php", []string{"-c", "php.ini", "-l", "x.php"}, true},
		{"node", []string{"-c", "--run", "build"}, true}, {"node", []string{"--env-file=.env", "-c", "x.js"}, true},
		{"ruby", []string{"-F", "w.rb", "-c"}, true},
		{"python3", []string{"-i", "-m", "json.tool", "f"}, true}, {"nodejs-18", []string{"w.js"}, true}, {"pypy-3", []string{"w.py"}, true},
		{"node", []string{"--experimental-default-config-file", "-c", "x.js"}, true}, {"deno", []string{"doc", "--html", "x.ts"}, true},
	} {
		if got := inlineInterpreter(c.name, c.args); got != c.want {
			t.Errorf("inlineInterpreter(%q, %q) = %v, want %v", c.name, c.args, got, c.want)
		}
	}
}

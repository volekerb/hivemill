package guard

import (
	"os"
	"regexp"
	"strings"
)

// T-0783 (worker-guard.py): NO_PUSH_ROLES may not reach git config through a `.git` gitfile or through archive
// extraction into (or whose target cannot be bounded to) a .git-free scratchpad dir.

// fsMutators is worker-guard.py:FS_MUTATORS.
var fsMutators = set("ln", "mv", "cp", "install", "chmod", "chown", "rsync", "dd", "tee", "touch", "truncate", "sed", "perl", "patch")

// archiveWalkMax is ARCHIVE_WALK_MAX: entries hasGitBelow walks below an extraction dir before refusing.
var archiveWalkMax = 20000

// gitfilePath is a port of gitfile_path: p (absolute) is itself named `.git`.
func gitfilePath(p string) bool {
	for _, c := range uniq([]string{pyNormpath(p), pyRealpath(p)}) {
		if pyBasename(strings.TrimRight(c, "/")) == ".git" {
			return true
		}
	}
	return false
}

// hasGitBelow is a port of Analyzer.has_git_below: top or anything below it is named .git or is a symlink (never
// followed), the walk fails (unreadable dir, top missing or not a dir) or exceeds archiveWalkMax entries.
func hasGitBelow(top string) bool {
	seen := 0
	var walk func(dir string) bool
	walk = func(dir string) bool {
		ents, err := os.ReadDir(dir)
		if err != nil {
			return true
		}
		seen += len(ents)
		for _, e := range ents {
			if e.Name() == ".git" || e.Type()&os.ModeSymlink != 0 || seen > archiveWalkMax {
				return true
			}
		}
		for _, e := range ents {
			if e.IsDir() && walk(pyJoin(dir, e.Name())) {
				return true
			}
		}
		return false
	}
	return walk(top)
}

// alphaCluster is re.match(r"^-?[A-Za-z]+$" or r"^-[A-Za-z]+$", s): `$` also matches before one trailing newline.
func alphaCluster(s string, dashOptional bool) bool {
	s = strings.TrimSuffix(s, "\n")
	if strings.HasPrefix(s, "-") {
		s = s[1:]
	} else if !dashOptional {
		return false
	}
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') {
			return false
		}
	}
	return true
}

// archivePyModuleSuffix is worker-guard.py archive_extract unknown-option scan:
// any(a.endswith(("zipfile", "tarfile", "zipfile.__main__", "tarfile.__main__")) for a in args[k:]).
func archivePyModuleSuffix(a string) bool {
	return strings.HasSuffix(a, "zipfile") || strings.HasSuffix(a, "tarfile") ||
		strings.HasSuffix(a, "zipfile.__main__") || strings.HasSuffix(a, "tarfile.__main__")
}

// isArchivePyModule is the -m module names treated like zipfile/tarfile (T-0945).
func isArchivePyModule(mod string) bool {
	return mod == "zipfile" || mod == "tarfile" || mod == "zipfile.__main__" || mod == "tarfile.__main__"
}

// isArName is ar and its sibling front ends (T-0953 item 2): ar, gcc-ar and llvm-ar, gcc-ar and llvm-ar with an optional
// version suffix (gcc-ar-12, llvm-ar-17), each also behind a target prefix (x86_64-linux-gnu-ar, x86_64-linux-gnu-gcc-ar-12).
func isArName(s string) bool {
	s = strings.TrimSuffix(s, "\n")
	if i := strings.LastIndexByte(s, '-'); i > 0 {
		v := s[i+1:]
		allVer := v != ""
		for _, r := range v {
			if r != '.' && !isDecimal(r) {
				allVer = false
			}
		}
		if allVer && (strings.HasSuffix(s[:i], "gcc-ar") || strings.HasSuffix(s[:i], "llvm-ar")) {
			s = s[:i]
		}
	}
	return s == "ar" || strings.HasSuffix(s, "-ar")
}

// pyLauncherModules run another module given later on their command line (T-1041): `-m cProfile -m zipfile ...`,
// `-m pdb -m zipfile ...`, `-m trace --module zipfile ...`, `-m coverage run -m zipfile ...`. runpy takes the module as
// its first argument.
var pyLauncherModules = set("cProfile", "profile", "pdb", "trace", "profiling.tracing", "profiling.sampling", "coverage")

// pyLaunchTarget is a module a launcher may run that the archive rule follows: an archive module or another launcher.
func pyLaunchTarget(m string) bool {
	return isArchivePyModule(m) || m == "runpy" || in(pyLauncherModules, m)
}

// isPythonName is re.match(r"^python[\d.]*$", s).
func isPythonName(s string) bool {
	s = strings.TrimSuffix(s, "\n")
	rest, ok := strings.CutPrefix(s, "python")
	if !ok {
		return false
	}
	for _, r := range rest {
		if r != '.' && !isDecimal(r) {
			return false
		}
	}
	return true
}

func lastOf(xs []string) []string {
	if len(xs) == 0 {
		return nil
	}
	return xs[len(xs)-1:]
}

// archiveTarget is a port of Analyzer.archive_target.
func (a *Analyzer) archiveTarget(name, d string) error {
	t := a.cfgExpand(substVars(d, a.vars))
	if strings.ContainsAny(t, "$`*?[{") || (!strings.HasPrefix(t, "/") && !a.ccwdKnown) {
		return blockf("`" + name + "` into " + pyRepr(d) + ": the target cannot be resolved, so it may be a .git dir; " +
			"give a literal directory in your scratchpad")
	}
	if !strings.HasPrefix(t, "/") {
		t = pyJoin(a.ccwd, t)
	}
	t = pyRealpath(t)
	if !inScratchpad(t) {
		return blockf("`" + name + "` into " + pyRepr(d) + ": extraction may only target a directory inside your scratchpad (an archive " +
			"member .git/config or hook elsewhere runs as git): " + persistWhy)
	}
	if a.fsChanged {
		return blockf("`" + name + "` into " + pyRepr(d) + ": an earlier command on this line may have planted a symlink or .git under the " +
			"target (ln, mv, cp, install, chmod, a write or redirect); extract in its own command, first")
	}
	if containsStr(strings.Split(t, "/"), ".git") || hasGitBelow(t) {
		return blockf("`" + name + "` into " + pyRepr(d) + ": a .git dir (or a dir holding one at any depth) would receive config/hooks " +
			"that run as git: " + persistWhy)
	}
	return nil
}

// archiveExtract is a port of Analyzer.archive_extract: it reports whether the command extracts.
func (a *Analyzer) archiveExtract(name string, rest []string) (bool, error) {
	if isTarName(name) || name == "unzip" {
		return a.archiveRuleE(name, rest) // T-0805: one grammar; `--` kept, parseTar refuses it in extract mode
	}
	var args []string
	for _, x := range rest {
		if x != "--" {
			args = append(args, x)
		}
	}
	var dirs []string
	extract := false
	const why = "name the target (tar -C, unzip -d, cpio -D) as a scratchpad dir that has no .git"
	switch {
	case name == "cpio":
		var pos []string
		for _, x := range args {
			if !strings.HasPrefix(x, "-") {
				pos = append(pos, x)
			}
		}
		for j, x := range args {
			short := alphaCluster(x, false)
			if x == "--extract" || (short && strings.Contains(x, "i") && !strings.Contains(x, "t")) {
				extract = true
			}
			if x == "--pass-through" || (short && strings.Contains(x, "p")) {
				extract = true
				dirs = append(dirs, lastOf(pos)...)
			}
			if (x == "-D" || x == "--directory") && j+1 < len(args) {
				dirs = append(dirs, args[j+1])
			} else if strings.HasPrefix(x, "--directory=") {
				dirs = append(dirs, x[len("--directory="):])
			}
		}
	case name == "rsync":
		var pos []string
		for _, x := range args {
			if !strings.HasPrefix(x, "-") {
				pos = append(pos, x)
			}
		}
		if len(pos) >= 2 {
			extract, dirs = true, lastOf(pos)
		}
	case name == "7z" || name == "7za" || name == "7zr":
		extract = len(args) > 0 && (args[0] == "x" || args[0] == "e")
		for _, x := range args {
			if strings.HasPrefix(x, "-o") && len(x) > 2 {
				dirs = append(dirs, x[2:])
			}
		}
	case isPythonName(name):
		mod, modSet, code, codeSet, k := "", false, "", false, 0
	pyopts:
		for k < len(args) && strings.HasPrefix(args[k], "-") && len(args[k]) > 1 {
			cl := []rune(args[k])
			k++
			if strings.HasPrefix(args[k-1], "--") { // T-0808 F2: skip a known long option (and its value); an unknown one fails closed
				base, _, hasEq := strings.Cut(args[k-1], "=")
				switch {
				case in(pyLongValue, base):
					if !hasEq {
						k++ // `--opt value` takes the next argument; `--opt=value` carries its own
					}
				case !in(pyLongFlag, base):
					// unknown arity: block only when a later argument names an archive module (`--bogus -m pytest` stays allowed)
					if anyOf(args[min(k, len(args)):], archivePyModuleSuffix) {
						return false, blockf("`" + name + "` with the unknown option " + pyRepr(args[k-1]) + " before -m zipfile/tarfile: the target " +
							"cannot be bounded; drop the option or extract with unzip -d")
					}
					break pyopts
				}
				continue
			}
			// a short-flag cluster: -I, -Bm, -Im zipfile, -mzipfile. T-0808 F1: walk it char by char; only a bare c/m ends the
			// loop, and -W/-X/-Q (value-taking) consume the rest of the cluster or the next argument as their value
		cluster:
			for i := 1; i < len(cl); i++ {
				tail := string(cl[i+1:])
				switch cl[i] {
				case 'm':
					if tail != "" {
						mod, modSet = tail, true
					} else {
						if k < len(args) {
							mod, modSet = args[k], true
						} else {
							mod, modSet = "", false
						}
						k++
					}
					break cluster
				case 'c':
					code, codeSet = tail, true
					if tail == "" && k < len(args) {
						code = args[k]
					}
					break cluster
				case 'W', 'X', 'Q': // takes a value
					if tail == "" {
						k++
					}
					break cluster
				}
			}
			if modSet || codeSet {
				break
			}
		}
		if codeSet && pyExtractCode.MatchString(code) {
			return false, blockf("`" + name + " -c` code that extracts an archive cannot be bounded (it may write .git/config or hooks): " +
				why + "; use unzip -d or tar -C")
		}
	launcher: // T-1041: a module launcher runs the module it names as -m would
		for modSet && k < len(args) {
			switch {
			case mod == "runpy":
				mod = args[k]
				k++
				continue
			case in(pyLauncherModules, mod):
				// after a module flag (-m, a short cluster holding m such as -ms or -mzipfile, or any prefix of --module down
				// to --m, as getopt, optparse and argparse accept), the first archive or launcher module is the one run
				flagged := false
				for j := k; j < len(args); j++ {
					x := args[j]
					if flagged && pyLaunchTarget(x) {
						mod, k = x, j+1
						continue launcher
					}
					attached := ""
					if base, val, _ := strings.Cut(x, "="); strings.HasPrefix(base, "--m") && strings.HasPrefix("--module", base) {
						flagged, attached = true, val
					} else if i := strings.IndexByte(x, 'm'); i > 0 && strings.HasPrefix(x, "-") && !strings.HasPrefix(x, "--") {
						flagged, attached = true, x[i+1:]
					}
					if pyLaunchTarget(attached) {
						mod, k = attached, j+1
						continue launcher
					}
				}
			}
			break
		}
		if modSet && isArchivePyModule(mod) {
			for j := k; j < len(args); j++ {
				if args[j] == "-e" || args[j] == "--extract" {
					extract = true
					if j+2 < len(args) {
						dirs = append(dirs, args[j+2])
					}
				}
			}
		}
	case isArName(name):
		var ops, outs []string
		k, opseen := 0, false
		for _, x := range args {
			if strings.HasPrefix(x, "@") { // T-0808 F3: a response file adds options the hook cannot see, even as an option value
				return false, blockf("`" + name + " @file`: the response file's options cannot be inspected; pass the options on the command line")
			}
		}
		for k < len(args) {
			x := args[k]
			k++
			switch {
			case x == "-X" || x == "--format" || x == "--rsp-quoting" || x == "--record-libdeps": // the value is the next argument
				if k < len(args) {
					ops = append(ops, args[k]) // still scanned for x, so the value never hides an operation word
				}
				k++
			case x == "--plugin" || x == "--target" || x == "--output":
				if x == "--output" && k < len(args) {
					outs = append(outs, args[k])
				}
				k++
			case strings.HasPrefix(x, "--output="):
				outs = append(outs, x[len("--output="):])
			case x == "--extract":
				ops = append(ops, "x")
			case strings.HasPrefix(x, "--"):
			case !opseen: // -x, -xv, -X32_64: any cluster naming x counts; the first non-option argument is the operation
				ops = append(ops, x)
				opseen = !strings.HasPrefix(x, "-")
			case strings.HasPrefix(x, "-"): // a later cluster still adds to the operation (`v -x`: getopt permutes, llvm-ar appends)
				ops = append(ops, x)
			}
		}
		if anyOf(ops, func(o string) bool { return strings.Contains(o, "x") }) {
			extract = true
			dirs = append(dirs, outs...)
			if len(dirs) == 0 && a.ccwdKnown && a.ccwd != "" { // members land in the current directory
				dirs = []string{a.ccwd}
			}
		}
	case name == "pax":
		extract = anyOf(args, func(x string) bool { return x == "-r" || (alphaCluster(x, false) && strings.Contains(x, "r")) })
	case name == "jar":
		extract = len(args) > 0 && strings.Contains(args[0], "x")
		if extract {
			return false, blockf("`jar` extraction writes into the current directory under names the hook cannot see: " +
				strings.ReplaceAll(why, "(tar -C, unzip -d, cpio -D) ", "") + "; use unzip -d")
		}
	}
	if !extract {
		return false, nil
	}
	if len(dirs) == 0 {
		return false, blockf("`" + name + "` extracting without a target directory cannot be bounded (an archive may carry .git/config " +
			"or hooks): " + why)
	}
	for _, d := range dirs {
		if err := a.archiveTarget(name, d); err != nil {
			return false, err
		}
	}
	return true, nil
}

var (
	// T-0808 F2: python long options that may precede -m (value-taking ones named separately); any other fails closed
	pyLongFlag  = set("--version", "--help", "--help-env", "--help-xoptions", "--help-all")
	pyLongValue = set("--check-hash-based-pycs")
	// T-0808 F4: python -c code that extracts. \s is Python's unicode \s: ASCII whitespace plus \v, \x1c-\x1f, \x85 and Z*.
	pyExtractCode  = regexp.MustCompile(`extractall|extract[\s\x0b\p{Z}\x{1c}-\x{1f}\x{85}]*\(|unpack_archive`)
	unzipNoExtract = set("-l", "-v", "-t", "-p", "-c", "-z", "-Z")
	tarRewrite     = set("--absolute-names", "--transform", "--xform", "--to-command", "--one-top-level")
)

// pyInlineCode is py_inline_code (T-0808 F5): a python command line carries its program inline: -c (bare, in a cluster such
// as -Bc, attached code too), or `-` / no program at all (heredoc or pipe on stdin). -m module and a script file are not inline.
func pyInlineCode(args []string) bool {
	kind, _ := pyProgram(args)
	return kind == "inline"
}

// pyProgram walks python options to the program: "inline" (-c, `-` or stdin), "script" (a file, T-0953 item 3), "module"
// (-m, with its name) or "none" (-V/-h/-?/--version/--help print and exit). `--` ends the options: the next word is the
// script, as in CPython.
func pyProgram(args []string) (kind, module string) {
	k := 0
	for k < len(args) && strings.HasPrefix(args[k], "-") && len(args[k]) > 1 {
		cl := args[k]
		k++
		if cl == "--" {
			break
		}
		if strings.HasPrefix(cl, "--") {
			if in(pyLongFlag, cl) {
				return "none", "" // --version/--help print and exit: no program runs
			}
			if base, _, hasEq := strings.Cut(cl, "="); !hasEq && in(pyLongValue, base) {
				k++
			}
			continue
		}
		rs := []rune(cl)
	cluster:
		for i := 1; i < len(rs); i++ {
			switch rs[i] {
			case 'c', 'i':
				return "inline", "" // -i reads more code from stdin after the program
			case 'm':
				if i+1 < len(rs) {
					return "module", string(rs[i+1:])
				}
				if k < len(args) {
					return "module", args[k]
				}
				return "module", ""
			case 'V', 'h', '?':
				return "none", "" // -V/-h/-? print and exit
			case 'W', 'X', 'Q':
				if i+1 >= len(rs) {
					k++
				}
				break cluster
			}
		}
	}
	if k >= len(args) || args[k] == "-" {
		return "inline", ""
	}
	return "script", ""
}

// pyReadOnlyModules are python -m modules that only read and print, so they do not count as a filesystem change before an
// extraction (T-0953 item 3: any other module runs a program).
var pyReadOnlyModules = set("json.tool")

// runSpec is one interpreter's options for the archive rule's filesystem-change test (T-0953 items 1, 3, 5): code options
// carry or preload a program (or edit files in place, load an extension or ini file, or read an env file that may set a
// preload), so code runs whatever follows; value options take the next argument;
// attached options take only the rest of their cluster (ruby -x[dir]); noRun options check or print and exit before any
// named program runs, or are refused by the interpreter (node `-print`). cluster: short options combine (-we, -Ec x.rb).
// subNoRun: subcommands that run nothing.
type runSpec struct {
	code, value, attached, noRun, subNoRun map[string]struct{}
	cluster                                bool
}

var runSpecs = map[string]runSpec{
	"node": {code: set("-e", "-p", "-pe", "--eval", "--print", "-r", "--require", "--import", "--loader", "--experimental-loader",
		"--run", "--build-snapshot", "--env-file", "--env-file-if-exists", "--experimental-default-config-file",
		"--experimental-config-file", "--openssl-config", "--snapshot-blob"),
		value: set("-C", "--input-type", "--stack-size", "--conditions"),
		noRun: set("-c", "-v", "-h", "--check", "--version", "--help", "--v8-options", "-print", "-type")},
	"ruby": {code: set("e", "r", "i"), value: set("I", "C", "E", "--encoding"), attached: set("x", "F"),
		noRun: set("c", "h", "--version", "--help"), cluster: true},
	"perl": {code: set("e", "E", "M", "m", "i"), value: set("I"), attached: set("x"), cluster: true}, // perl is an fsMutator anyway
	"php": {code: set("r", "R", "B", "E", "F", "f", "S", "d", "--run", "--process-begin", "--process-code", "--process-end",
		"--process-file", "--file", "--server", "--define", "c", "z", "--php-ini", "--zend-extension"),
		value: set("t", "--docroot"),
		noRun: set("l", "v", "h", "i", "m", "--syntax-check", "--version", "--help", "--info", "--modules"), cluster: true},
	"lua":  {code: set("e", "l"), cluster: true}, // lua -v still runs a named script; -l loads a module
	"deno": {value: set("-L", "--log-level"), noRun: set("-V", "-h", "--version", "--help"), subNoRun: set("info", "check", "types", "completions", "help")},
	"bun":  {code: set("-e", "-p", "--eval", "--print", "-r", "--preload"), value: set("--cwd"), noRun: set("-v", "-h", "--version", "--help", "--revision")},
}

// runFamily is the option family of an interpreter name: python (pypy too, T-0953 item 6), node (nodejs), ruby (jruby),
// perl, php, lua (luajit), deno or bun, each with an optional version suffix (php8.2, lua5.4); "" for any other name.
func runFamily(name string) string {
	if f := inlineInterpFamily(name); f != "" {
		return f
	}
	s := strings.TrimRight(strings.TrimSuffix(name, "\n"), "0123456789.-")
	if f := inlineInterpFamily(s); f != "" {
		return f // nodejs-18, pypy-3
	}
	if s == "luajit" {
		return "lua"
	}
	if interpreterFull(s) {
		return s
	}
	return ""
}

// inlineInterpreter is inline_interpreter (T-0808 F5, T-0953 items 1, 3, 5, 6): an interpreter invocation that may run a
// program, so it may change the filesystem before a later extraction: inline code or a preload by option, a stdin heredoc or
// pipe (after any options), a script file or a python module. Options that check or print and exit before the program
// (ruby -c, node --check) run none, unless a preload or inline option also ran code.
func inlineInterpreter(name string, rest []string) bool {
	fam := runFamily(name)
	if fam == "python" {
		p, mod := pyProgram(rest)
		return p == "inline" || p == "script" || (p == "module" && !in(pyReadOnlyModules, mod))
	}
	spec, ok := runSpecs[fam]
	if !ok {
		return false
	}
	noRun := false
	for k := 0; k < len(rest); k++ {
		x := rest[k]
		if x == "--" || x == "-" || !strings.HasPrefix(x, "-") { // the program: a script, stdin or a subcommand
			if x == "--" && k+1 < len(rest) {
				x = rest[k+1]
			}
			return !noRun && !in(spec.subNoRun, x)
		}
		if base, _, hasEq := strings.Cut(x, "="); strings.HasPrefix(x, "--") || !spec.cluster {
			switch {
			case in(spec.code, base):
				return true
			case in(spec.noRun, base):
				noRun = true
			case in(spec.value, base):
				if !hasEq {
					k++
				}
			}
			continue
		}
		rs := []rune(x)
	cluster:
		for i := 1; i < len(rs); i++ {
			switch c := string(rs[i]); {
			case in(spec.code, c):
				return true
			case in(spec.attached, c):
				break cluster
			case in(spec.value, c):
				if i+1 == len(rs) {
					k++
				}
				break cluster
			case in(spec.noRun, c):
				noRun = true
			}
		}
	}
	return !noRun
}

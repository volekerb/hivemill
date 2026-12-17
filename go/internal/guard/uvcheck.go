package guard

import (
	"maps"
	"strings"
)

// uvValued is worker-guard.py:UV_VALUED: uv options that take a value.
var uvValued = set("--with", "--with-requirements", "-p", "--python", "--project", "--directory", "--env-file",
	"--extra", "--group", "--package", "--only-group", "--no-group", "--with-editable", "-w", "--index",
	"--config-file", "--from")

// uvFlags are uv options known to take no value: the word after one is never its value. An option in neither set is
// unknown, and the word after it may be its value or the command.
var uvFlags = set("-q", "--quiet", "-v", "--verbose", "-n", "--no-cache", "--no-config", "--no-progress", "--offline",
	"--isolated", "--active", "--exact", "--no-project", "--no-sync", "--locked", "--frozen", "--all-extras",
	"--all-groups", "--dev", "--no-dev", "--only-dev", "--no-env-file", "--no-index", "-U", "--upgrade", "--refresh",
	"--reinstall", "-m", "--module", "-s", "--script", "--gui-script", "--no-editable", "--no-default-groups",
	"--managed-python", "--no-managed-python", "--no-python-downloads", "--native-tls", "--no-build", "--no-binary",
	"--no-build-isolation", "--no-sources", "--no-install-project", "--no-install-workspace", "--no-install-local",
	"--compile-bytecode", "--compile", "--show-resolution", "--all-packages", "--inexact", "--preview", "--no-preview", "--system-certs",
	"--no-installer-metadata")

// uvNoValue reports whether the option x leaves the next word alone: a known flag, a cluster of the short flags
// -v, -q and -n, or an option with its value attached (--x=y, -p3.12).
func uvNoValue(x string) bool {
	if in(uvFlags, x) || strings.Contains(x, "=") {
		return true
	}
	if strings.HasPrefix(x, "--") || len(x) < 3 {
		return false
	}
	return x[1] == 'p' || x[1] == 'w' || strings.Trim(x[1:], "vqn") == ""
}

// uvInner is a port of worker-guard.py:uv_inner (T-0880): the words after `uv [opts] run` / `uv [opts] tool run`
// / `uvx`, or none when uv runs nothing.
func uvInner(name string, rest []string) []string {
	if name == "uvx" {
		return rest
	}
	for i, x := range rest {
		if x == "run" {
			return rest[i+1:]
		}
	}
	return nil
}

// uvSkipOpts returns the index of the first word from i on that is not a uv option or the value of a known one.
// unsure: that word follows an unknown option, so it may be its value and the command may come later. dash: a `-` was
// passed, which makes `uv run` read a Python program on stdin.
func uvSkipOpts(words []string, i int) (next int, unsure, dash bool) {
	for i < len(words) {
		x := words[i]
		if x == "--" {
			return i + 1, false, dash || (i+1 < len(words) && words[i+1] == "-")
		}
		if !strings.HasPrefix(x, "-") {
			break
		}
		if x == "-" { // the program comes on stdin: the options end here
			return i + 1, false, true
		}
		if in(uvValued, x) {
			i, unsure = i+2, false
			continue
		}
		unsure = !uvNoValue(x)
		i++
	}
	return i, unsure, dash
}

// shellInline returns the inline code (-c) in the arguments of a shell, if there is any: the first word after the
// options. An o or O in an option cluster takes a word of its own (-euo pipefail); with attached set, as zsh reads it,
// letters after the o are the option name instead.
func shellInline(rest []string, attached bool) (code string, ok bool) {
	i := 0
	for ; i < len(rest); i++ {
		x := rest[i]
		if x == "--" || x == "-" { // both end the options
			i++
			break
		}
		if x == "" || (x[0] != '-' && x[0] != '+') {
			break
		}
		if strings.HasPrefix(x, "--") {
			if x == "--rcfile" || x == "--init-file" {
				i++
			}
			continue
		}
		if o := strings.IndexByte(x, 'o'); attached && o >= 0 && o < len(x)-1 {
			ok = ok || (x[0] == '-' && strings.Contains(x[:o], "c"))
			continue
		}
		ok = ok || (x[0] == '-' && strings.Contains(x, "c"))
		i += strings.Count(x, "o") + strings.Count(x, "O")
	}
	if !ok || i >= len(rest) {
		return "", false
	}
	return rest[i], true
}

// fishValued are the fish options whose value is a word of its own; -c and -C are read by fishInline itself.
var fishValued = set("-d", "--debug", "-o", "--debug-output", "-f", "--features", "--profile", "--profile-startup",
	"-p", "-D", "--debug-stack-frames")

// fishLong returns the fish long option that x names in full or by a unique prefix, as fish reads it.
func fishLong(x string) string {
	found := x
	n := 0
	for _, o := range []string{"--command", "--init-command", "--debug", "--debug-output", "--features", "--profile",
		"--profile-startup", "--debug-stack-frames"} {
		if o == x {
			return o
		}
		if strings.HasPrefix(o, x) {
			found, n = o, n+1
		}
	}
	if n == 1 {
		return found
	}
	return x
}

// fishInline returns the code fish runs from its arguments: the init commands (-C, --init-command) and every main
// command (-c, --command), each given attached (--command=x, -cx) or as the next word. main is false when fish reads
// its program from a file or stdin.
func fishInline(rest []string) (init []string, cmds []string, main bool) {
	for i := 0; i < len(rest); i++ {
		x := rest[i]
		if x == "--" || x == "" || x[0] != '-' {
			break
		}
		val := func(attached string) string {
			if attached != "" {
				return attached
			}
			if i+1 < len(rest) {
				i++
				return rest[i]
			}
			return ""
		}
		if strings.HasPrefix(x, "--") {
			name, v, eq := strings.Cut(x, "=")
			name = fishLong(name)
			switch {
			case name == "--command":
				if !eq {
					v = val("")
				}
				cmds, main = append(cmds, v), true
			case name == "--init-command":
				if !eq {
					v = val("")
				}
				init = append(init, v)
			case in(fishValued, name) && !eq:
				i++
			}
			continue
		}
		if in(fishValued, x) {
			i++
			continue
		}
	cluster:
		for j := 1; j < len(x); j++ { // a short cluster: the first c, C, d, o or f takes the rest or the next word
			switch x[j] {
			case 'c':
				cmds, main = append(cmds, val(x[j+1:])), true
			case 'C':
				init = append(init, val(x[j+1:]))
			case 'd', 'o', 'f', 'p', 'D':
				if j == len(x)-1 {
					i++
				}
			default:
				continue
			}
			break cluster
		}
	}
	return init, cmds, main
}

// uvShellInline checks the inline code of a nested shell in both readings of its option clusters (for fish: its init
// and main commands, in one shared state), and reports whether the main program was among it. Variables and a cd in
// that code do not reach the caller, as for a shell in cmd.
func (a *Analyzer) uvShellInline(rest []string, fish bool, depth int) (bool, error) {
	found := false
	if fish {
		init, cmds, main := fishInline(rest)
		if main {
			init = append(init, cmds...)
		}
		if len(init) > 0 { // each is parsed on its own, in one shared state
			restore := a.saveShellState()
			defer restore()
			for _, code := range init {
				if err := a.script(code, depth); err != nil {
					return true, err
				}
			}
		}
		return main, nil
	}
	for _, attached := range []bool{false, true} {
		if code, ok := shellInline(rest, attached); ok {
			found = true
			restore := a.saveShellState()
			err := a.script(code, depth)
			restore()
			if err != nil {
				return true, err
			}
		}
	}
	return found, nil
}

// saveShellState saves the variables and directory state a nested shell may change and returns the call that puts
// them back: none of it reaches the caller.
func (a *Analyzer) saveShellState() func() {
	gcwd, gdyn, ccwd, known, unres, vars := a.gcwd, a.gdyn, a.ccwd, a.ccwdKnown, a.cwdUnres, maps.Clone(a.vars)
	return func() {
		a.gcwd, a.gdyn, a.ccwd, a.ccwdKnown, a.cwdUnres, a.vars = gcwd, gdyn, ccwd, known, unres, vars
	}
}

// uvStdinScan runs the stdin scan of the no-push roles on every text the channel carries to the interpreter name.
func (a *Analyzer) uvStdinScan(name string, ch stdinChannel) error {
	if ch.proc { // T-2493: a process substitution on stdin cannot be attached to the scan
		return blockf("`" + name + "` reading its program from a process substitution on stdin cannot be inspected; " +
			"write the code to a file and run that")
	}
	for _, h := range ch.hs {
		if err := a.stdinScan(name, h); err != nil {
			return err
		}
	}
	if ch.piped && ch.pipe != "" {
		return a.stdinScan(name, ch.pipe)
	}
	return nil
}

// uvCheck began as a port of Analyzer.uv_check (T-0880): `uv run [opts] [--] CMD...` / `uvx [opts] CMD...` is checked
// like CMD run directly, for the coder and the no-push roles only. It is stricter than that port in two ways: nested
// shells and stdin code behind an unknown option are checked (T-0997), and the command gets the whole stdin of the
// call, heredoc bodies included (T-1052).
func (a *Analyzer) uvCheck(name string, rest []string, depth int, piped, inLoose bool, hstrs, assigns []string, stdin *stdinChannel) error {
	if a.HQ || !(a.Role == "coder" || in(noPushRoles, a.Role)) {
		return nil
	}
	if depth > MaxDepth { // a chain of nested uv calls never reaches the limit in script
		return blockf("nesting too deep")
	}
	words := uvInner(name, rest)
	ch := a.activeStdin(stdin, piped, hstrs)
	i, unsure, dash := uvSkipOpts(words, 0)
	starts := map[int]bool{} // the later words that are the command if each unknown option before them took a value
	for k, more := i, unsure; more && k < len(words); {
		var d bool
		k, more, d = uvSkipOpts(words, k+1)
		starts[k] = true
		dash = dash || d
	}
	for k := i; k < len(words); k++ { // the stdin path as the script is the same program as `-`
		dash = dash || ((k == i || starts[k]) && rePTStdinPath.MatchString(ptNormpath(words[k])))
	}
	if dash && name == "uv" && in(noPushRoles, a.Role) {
		if err := a.uvStdinScan("python3", ch); err != nil {
			return err
		}
	}
	nested := map[int]bool{} // the nested uv calls already checked, by the length of what they run
	if b := ""; i < len(words) {
		if b = pyBasename(words[i]); b == "uv" || b == "uvx" { // checked by the last call below
			nested[len(uvInner(b, words[i+1:]))] = true
		}
	}
	for k := i; k < len(words); k++ { // git / inline code: later words only, so values of known options are never scanned
		cand := words[k:]
		base := pyBasename(cand[0])
		if base == "git" && k > i && in(set(cand[1:]...), "push") {
			return blockf(name + " running git push behind an unknown uv option; push only your own task branch " +
				"with a plain `git push origin HEAD:factory/<task>`")
		}
		// inline code of a shell is checked at every later word. A shell without it, a wrapper (env, timeout) and a nested
		// uv are checked at a possible command position only: further on the word may be an argument that names one.
		inline := false
		if unsure && k > i && in(Shells, base) {
			var err error
			if inline, err = a.uvShellInline(cand[1:], base == "fish", depth+1); err != nil {
				return err
			}
		}
		again := false
		if starts[k] && (base == "uv" || base == "uvx") {
			n := len(uvInner(base, cand[1:]))
			again, nested[n] = nested[n], true
		}
		if again && strings.Contains(cand[0], "/") { // a repeated chain is not walked again, but the file is still read
			if err := a.execPath(cand[0], depth+1); err != nil {
				return err
			}
		}
		if !inline && !again && starts[k] && (in(Shells, base) || in(Wrappers, base) || base == "uv" || base == "uvx" ||
			base == "eval" || strings.Contains(cand[0], "/")) || (!inline && !again && unsure && k > i && base == "eval") {
			restore := a.saveShellState()
			err := a.cmd(cand, depth+1, piped, inLoose, hstrs, assigns, &ch)
			restore()
			if err != nil {
				return err
			}
		}
		if in(noPushRoles, a.Role) {
			if base == "gh" && matchInlineGhWrite(strings.Join(cand, " ")) {
				return blockf(name + " running a gh write (pr merge/create, repo, api with a write method); " +
					"no-push roles never write to GitHub; ask your lead")
			}
			if k > i {
				if err := a.interpInlinePush(base, cand[1:]); err != nil {
					return err
				}
				if starts[k] && stdinProgram(base, cand[1:]) {
					if err := a.uvStdinScan(base, ch); err != nil {
						return err
					}
				}
			}
		}
	}
	if i < len(words) {
		return a.cmd(words[i:], depth+1, piped, inLoose, hstrs, assigns, &ch)
	}
	return nil
}

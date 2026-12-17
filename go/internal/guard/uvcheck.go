package guard

import "strings"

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
	"--compile-bytecode", "--all-packages", "--inexact", "--preview", "--no-preview", "--system-certs",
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
		if in(uvValued, x) {
			i, unsure = i+2, false
			continue
		}
		dash = dash || x == "-"
		unsure = x != "-" && !uvNoValue(x)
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

// fishInline returns the code fish runs from its arguments: the value of -c, -C, --command and --init-command, given
// attached (--command=x) or as the next word, and the word after the options for a short cluster holding c or C.
func fishInline(rest []string) []string {
	var codes []string
	for i := 0; i < len(rest); i++ {
		x := rest[i]
		if x == "--" || x == "" || x[0] != '-' {
			break
		}
		if strings.HasPrefix(x, "--") {
			for _, o := range []string{"--command", "--init-command"} {
				if x == o && i+1 < len(rest) {
					codes = append(codes, rest[i+1])
				} else if strings.HasPrefix(x, o+"=") {
					codes = append(codes, x[len(o)+1:])
				}
			}
			continue
		}
		if strings.ContainsAny(x, "cC") && i+1 < len(rest) {
			codes = append(codes, rest[i+1])
		}
	}
	return codes
}

// uvShellInline checks the inline code of a nested shell in both readings of its option clusters (and, for fish, its
// own inline options), and reports whether there was any. A cd in that code does not move the caller, as for a shell
// in cmd.
func (a *Analyzer) uvShellInline(rest []string, fish bool, depth int) (bool, error) {
	gcwd, gdyn, ccwd, known, unres := a.gcwd, a.gdyn, a.ccwd, a.ccwdKnown, a.cwdUnres
	var codes []string
	for _, attached := range []bool{false, true} {
		if code, ok := shellInline(rest, attached); ok {
			codes = append(codes, code)
		}
	}
	if fish {
		codes = append(codes, fishInline(rest)...)
	}
	found := len(codes) > 0
	for _, code := range codes {
		err := a.script(code, depth)
		a.gcwd, a.gdyn, a.ccwd, a.ccwdKnown, a.cwdUnres = gcwd, gdyn, ccwd, known, unres
		if err != nil {
			return true, err
		}
	}
	return found, nil
}

// uvStdinScan runs the stdin scan of the no-push roles on every text the channel carries to the interpreter name.
func (a *Analyzer) uvStdinScan(name string, ch stdinChannel) error {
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
	nested := map[int]bool{}                                       // the nested uv calls already checked, by the length of what they run
	if i < len(words) && (words[i] == "uv" || words[i] == "uvx") { // checked by the last call below
		nested[len(uvInner(words[i], words[i+1:]))] = true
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
		if starts[k] && (cand[0] == "uv" || cand[0] == "uvx") {
			n := len(uvInner(base, cand[1:]))
			again, nested[n] = nested[n], true
		}
		if !inline && !again && starts[k] && (in(Shells, base) || in(Wrappers, base) || base == "uv" || base == "uvx" ||
			strings.Contains(cand[0], "/")) {
			if err := a.cmd(cand, depth+1, piped, inLoose, hstrs, assigns, &ch); err != nil {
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

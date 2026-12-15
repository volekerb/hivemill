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
	"--compile-bytecode", "--all-packages", "--inexact", "--preview", "--no-preview")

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

// shellInline reports whether the arguments of a shell give it inline code (-c). An option cluster that ends in o or O
// (-euo pipefail) takes the next word.
func shellInline(rest []string) bool {
	for i := 0; i < len(rest); i++ {
		x := rest[i]
		if x == "--" || len(x) < 2 || (x[0] != '-' && x[0] != '+') {
			return false
		}
		long := strings.HasPrefix(x, "--")
		if x[0] == '-' && !long && strings.Contains(x, "c") {
			return true
		}
		if x == "--rcfile" || x == "--init-file" || (!long && strings.ContainsAny(x[len(x)-1:], "oO")) {
			i++
		}
	}
	return false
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
	if dash && name == "uv" && in(noPushRoles, a.Role) {
		if err := a.uvStdinScan("python3", ch); err != nil {
			return err
		}
	}
	for k := i; k < len(words); k++ { // git / inline code: later words only, so values of known options are never scanned
		cand := words[k:]
		base := pyBasename(cand[0])
		if base == "git" && k > i && in(set(cand[1:]...), "push") {
			return blockf(name + " running git push behind an unknown uv option; push only your own task branch " +
				"with a plain `git push origin HEAD:factory/<task>`")
		}
		// a shell or a wrapper (env, timeout) at a possible command position is checked in full; further on only a shell
		// with inline code is, since a word there may be an argument that merely names a shell
		if (starts[k] && (in(Shells, base) || in(Wrappers, base))) ||
			(unsure && k > i && in(Shells, base) && shellInline(cand[1:])) {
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

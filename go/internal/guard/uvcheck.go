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
	"--reinstall", "-m", "--module", "-s", "--script")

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
			return i + 1, false, dash
		}
		if !strings.HasPrefix(x, "-") {
			break
		}
		if in(uvValued, x) {
			i, unsure = i+2, false
			continue
		}
		dash = dash || x == "-"
		unsure = x != "-" && !in(uvFlags, x) && !strings.Contains(x, "=")
		i++
	}
	return i, unsure, dash
}

// shellInline reports whether the arguments of a shell give it inline code (-c), read as Analyzer.shell reads them.
func shellInline(rest []string) bool {
	for i := 0; i < len(rest); i++ {
		x := rest[i]
		if x == "--" || !strings.HasPrefix(x, "-") || len(x) == 1 {
			return false
		}
		if !strings.HasPrefix(x, "--") && strings.Contains(x[1:], "c") {
			return true
		}
		if x == "-o" || x == "-O" || x == "--rcfile" || x == "--init-file" {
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
		// a shell at a possible command position is checked in full; further on only its inline code is, since a word
		// there may be an argument that merely names a shell
		if unsure && k > i && in(Shells, base) && (starts[k] || shellInline(cand[1:])) {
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
				if unsure && stdinProgram(base, cand[1:]) {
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

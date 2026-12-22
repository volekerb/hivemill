package guard

import (
	"crypto/sha256"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"factory/go/internal/shlex"
)

// Section 2 of the port: the command analyser (cmd and everything it calls). The decisions that read the factory DB
// come from the guard export (guardexport.go); an unusable export is a Delegate (fail closed, exit 2), never an allow.

// py3 is the Python 3 interpreter's command name, as the hook's messages spell it. It is built from two parts so the
// name does not appear literally in the non-test guard code, which never runs it (T-2112).
const py3 = "python" + "3"

var (
	reDashCeEr   = regexp.MustCompile(`^-[A-Za-z]*[ceEr]\n?$`)
	reFactoryM   = regexp.MustCompile(`^-[A-Za-z]*m\n?$`)
	reFactoryMod = regexp.MustCompile(`^-[A-Za-z]*mfactory_cli(\.py)?\n?$`)
	reDashLettM  = regexp.MustCompile(`^-[A-Za-z]*m`)
	reLiveAbbrev = regexp.MustCompile(`^--l[a-z-]*(=|\n?$)`)
)

// claudeCLI is a port of CLAUDE_CLI.search(a): claude-code/(?:[\w.-]+/)*[\w.-]+\.(?:c|m)?js$
func claudeCLI(a string) bool {
	const lit = "claude-code/"
	for from := 0; ; {
		k := strings.Index(a[from:], lit)
		if k < 0 {
			return false
		}
		p := from + k + len(lit)
		// the rest must be (?:[\w.-]+/)*[\w.-]+\.(?:c|m)?js then end (or before a final newline)
		tail := strings.TrimSuffix(a[p:], "\n")
		if cliTail(tail) {
			return true
		}
		from += k + 1
	}
}

func cliTail(t string) bool {
	segOK := func(s string) bool {
		if s == "" {
			return false
		}
		for _, r := range s {
			if !(isWord(r) || r == '.' || r == '-') {
				return false
			}
		}
		return true
	}
	parts := strings.Split(t, "/")
	for _, p := range parts[:len(parts)-1] {
		if !segOK(p) {
			return false
		}
	}
	last := parts[len(parts)-1]
	for _, ext := range []string{".js", ".cjs", ".mjs"} {
		if strings.HasSuffix(last, ext) && segOK(strings.TrimSuffix(last, ext)) {
			return true
		}
	}
	return false
}

// pythonName is re.fullmatch(r"python[\d.]*", name).
func pythonName(name string) bool {
	rest, ok := strings.CutPrefix(name, "python")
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

// expandUser is os.path.expanduser.
func expandUser(p string) string {
	if !strings.HasPrefix(p, "~") {
		return p
	}
	i := strings.IndexByte(p, '/')
	if i < 0 {
		i = len(p)
	}
	var home string
	if i == 1 {
		home = os.Getenv("HOME")
		if home == "" {
			u, err := user.Current()
			if err != nil {
				return p
			}
			home = u.HomeDir
		}
	} else {
		u, err := user.Lookup(p[1:i])
		if err != nil {
			return p
		}
		home = u.HomeDir
	}
	home = strings.TrimRight(home, "/")
	if out := home + p[i:]; out != "" {
		return out
	}
	return "/"
}

// pyJoin is os.path.join(a, b) for two components.
func pyJoin(a, b string) string {
	switch {
	case strings.HasPrefix(b, "/"):
		return b
	case a == "" || strings.HasSuffix(a, "/"):
		return a + b
	}
	return a + "/" + b
}

// ───────────────────────────── small pure rules ─────────────────────────────

// checkScrub is a port of Analyzer.check_scrub. It returns the new scrub_with_factory value ("" = unchanged).
func checkScrub(name string, rest []string) (string, error) {
	if name == "unset" && anyOf(rest, func(x string) bool { return in(ScrubVars, x) }) {
		return "", blockf("unset of FACTORY_ROLE/HERDR_PANE_ID")
	}
	if name != "env" {
		return "", nil
	}
	scrub := ""
	for _, opt := range envOptions(rest) {
		switch opt.kind {
		case "split":
			return "", blockf(envSplitMsg)
		case "unset":
			if in(ScrubVars, opt.value) {
				return "", blockf("env -u FACTORY_ROLE/HERDR_PANE_ID")
			}
		case "clear", "clear-attached":
			scrub = "env -i"
		}
	}
	return scrub, nil
}

// factoryScript is a port of Analyzer.factory_script: the index of the `factory` script word in an
// interpreter's args, else -1.
func factoryScript(name string, rest []string) int {
	for k, x := range rest {
		if k+1 < len(rest) && reFactoryM.MatchString(x) && containsStr(FactoryNames, pyBasename(rest[k+1])) {
			return k + 1
		}
		if reFactoryMod.MatchString(x) {
			return k
		}
	}
	si, _, unknown := InterpArgs(name, rest)
	if unknown {
		for k, x := range rest {
			if containsStr(FactoryNames, pyBasename(x)) {
				return k
			}
		}
		return -1
	}
	if si < 0 || !containsStr(FactoryNames, pyBasename(rest[si])) {
		return -1
	}
	return si
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// factoryInitLiveHome is the first block of Analyzer.cfg_write: `factory init --live-home` (also through an
// interpreter running the factory script) writes ~/.config/factory.
func factoryInitLiveHome(name string, rest []string) error {
	if name != "factory" && !(interpreterFull(name) && factoryScript(name, rest) >= 0) {
		return nil
	}
	abbrev := false
	for _, x := range rest {
		if reLiveAbbrev.MatchString(x) {
			opt := x
			if k := strings.IndexByte(x, '='); k >= 0 {
				opt = x[:k]
			}
			if strings.HasPrefix("--live-home", opt) {
				abbrev = true
			}
		}
	}
	if containsStr(rest, "init") && abbrev { // argparse accepts any unambiguous prefix of the option
		return blockf("`factory init --live-home` writes ~/.config/factory: it holds live_home, which decides what counts " +
			"as the live home; only the owner changes it with `factory init --live-home`")
	}
	return nil
}

// isInPlaceFlag is re.match(r"^-[A-Za-z]*i", a) or a.startswith("--in-place") or a == "inplace".
func isInPlaceFlag(a string) bool {
	if a == "inplace" || strings.HasPrefix(a, "--in-place") {
		return true
	}
	if len(a) < 2 || a[0] != '-' {
		return false
	}
	for i := 1; i < len(a); i++ {
		c := a[i]
		if c == 'i' {
			return true
		}
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z') {
			return false
		}
	}
	return false
}

// ───────────────────────────── test runner routing (T-0675) ─────────────────────────────

// pythonMSplit is a port of Analyzer.python_m_split.
func pythonMSplit(rest []string) (mod string, args []string, has bool) {
	i := 0
	for i < len(rest) {
		tok := rest[i]
		i++
		if tok == "--" || tok == "-" || !strings.HasPrefix(tok, "-") {
			return "", nil, false
		}
		if strings.HasPrefix(tok, "--") {
			if tok == "--check-hash-based-pycs" {
				i++
			} else if !(strings.HasPrefix(tok, "--check-hash-based-pycs=") || tok == "--version" || strings.HasPrefix(tok, "--help")) {
				return "?", sliceFrom(rest, i), true
			}
			continue
		}
	flags:
		for k := 1; k < len(tok); k++ {
			ch := tok[k]
			switch {
			case strings.IndexByte("bBdEhiIOPqRsSuvVx?", ch) >= 0:
			case ch == 'W' || ch == 'X':
				if k == len(tok)-1 {
					i++ // value is the next token, even one that starts with "-"
				}
				break flags
			case ch == 'm':
				if k+1 < len(tok) {
					return tok[k+1:], sliceFrom(rest, i), true
				}
				if i < len(rest) {
					return rest[i], sliceFrom(rest, i+1), true
				}
				return "", nil, false
			case ch == 'c':
				return "", nil, false
			default:
				return "?", sliceFrom(rest, i), true
			}
		}
	}
	return "", nil, false
}

func sliceFrom(s []string, i int) []string {
	if i >= len(s) {
		return nil
	}
	return s[i:]
}

func pythonMModule(rest []string) (string, bool) {
	m, _, ok := pythonMSplit(rest)
	return m, ok
}

func firstDot(m string) string { return strings.SplitN(m, ".", 2)[0] }

func goSubcommand(rest []string) (string, bool) {
	for i := 0; i < len(rest); {
		x := rest[i]
		if x == "-C" || x == "--C" { // T-0735: `-C <dir>` / `--C <dir>` takes a value
			i += 2
		} else {
			i++
		}
		if !strings.HasPrefix(x, "-") {
			return x, true
		}
	}
	return "", false
}

func uvRunRunner(rest []string) string {
	valued := set("--with", "--with-requirements", "-p", "--python", "--project", "--directory", "--extra", "--group",
		"--env-file", "--package", "--only-group", "--no-group", "--with-editable", "-w", "--index", "--config-file")
	for i := 0; i < len(rest); {
		x := rest[i]
		i++
		if x == "-m" && i < len(rest) {
			x, rest = "python", append([]string{"-m"}, rest[i:]...)
			i = 0
		} else if in(valued, x) {
			i++
			continue
		} else if strings.HasPrefix(x, "-") {
			continue
		}
		if x == "pytest" || x == "py.test" {
			return "uv run " + x
		}
		if pythonName(x) {
			if mod, ok := pythonMModule(sliceFrom(rest, i)); ok && mod != "" && (firstDot(mod) == "unittest" || firstDot(mod) == "pytest") {
				return "uv run " + x + " -m " + mod
			}
		}
		return ""
	}
	return ""
}

// uvxScan is a port of worker-guard.py:uvx_scan (T-0748): fail closed. Any word after uvx / `uv [global opts] tool run`
// naming pytest/py.test/unittest is the runner, after stripping extras, specifiers and version suffixes.
func uvxScan(words []string, prefix string) string {
	if prefix == "uv tool run" {
		for i, w := range words {
			if w == "tool" {
				words = words[i+1:]
				break
			}
		}
	}
	for _, t := range words {
		if strings.HasPrefix(t, "-") {
			_, t, _ = strings.Cut(t, "=")
		}
		// re.split(r"[\s\[@=<>~!;(]", basename, maxsplit=1)[0]
		base := pyBasename(t)
		if i := strings.IndexFunc(base, func(r rune) bool { return pyIsSpace(r) || strings.ContainsRune("[@=<>~!;(", r) }); i >= 0 {
			base = base[:i]
		}
		base = strings.ToLower(base)
		if base == "pytest" || base == "py.test" || base == "unittest" {
			return prefix + " " + base
		}
	}
	return ""
}

// sandboxRoute is a port of Analyzer.sandbox_route; the test_sandbox config row is read from the guard export.
func (a *Analyzer) sandboxRoute(name string, rest []string) error {
	if a.Role != "coder" && a.Role != "qa" {
		return nil
	}
	isRunner := func(m string) bool { return firstDot(m) == "unittest" || firstDot(m) == "pytest" }
	runner := ""
	switch {
	case pythonName(name):
		mod, _ := pythonMModule(rest)
		if mod == "?" { // unknown interpreter option: fail closed on any later -m naming a runner
			mod = ""
			for j, t := range rest {
				m := ""
				if strings.HasPrefix(t, "-m") && len(t) > 2 {
					m = t[2:]
				} else if t == "-m" && j+1 < len(rest) {
					m = rest[j+1]
				}
				if m != "" && isRunner(m) {
					mod = m
					break
				}
			}
		}
		if mod != "" && isRunner(mod) {
			runner = py3 + " -m " + mod
		} else { // T-0745: python -m coverage run -m pytest
			cmod, cargs, _ := pythonMSplit(rest)
			for cmod == "?" {
				cmod, cargs, _ = pythonMSplit(cargs)
			}
			if cmod == "coverage" && len(cargs) > 0 && cargs[0] == "run" {
				if cov, ok := coverageRunModule(cargs[1:]); ok {
					runner = py3 + " -m coverage run -m " + cov
				}
			}
		}
	case name == "pytest" || name == "py.test":
		runner = name
	case name == "go":
		if sub, ok := goSubcommand(rest); ok && sub == "test" {
			runner = "go test"
		}
	case name == "tox":
		runner = "tox"
	case name == "coverage" && len(rest) > 0 && rest[0] == "run":
		if cov, ok := coverageRunModule(rest[1:]); ok {
			runner = "coverage run -m " + cov
		}
	case name == "uv" && len(rest) > 0 && rest[0] == "run":
		runner = uvRunRunner(rest[1:])
	case name == "uv" && in(set(rest...), "tool"): // T-0745, T-0748: global options may sit between tool and run
		runner = uvxScan(rest, "uv tool run")
	case name == "uvx": // T-0745, T-0748
		runner = uvxScan(rest, "uvx")
	}
	if runner == "" {
		return nil
	}
	on, err := testSandboxOn() // a config row of the factory DB, read from the guard export
	if err != nil {
		return err
	}
	if on {
		return blockf("bare test runner `" + runner + "` with test_sandbox=1: run it as `factory test " + name + " " +
			strings.Join(rest, " ") + "` (runs under the test sandbox, T-0675)")
	}
	return nil
}

// coverageRunModule is a port of Analyzer.coverage_run_module (T-0745): fail closed. Any word after `coverage run`
// naming pytest/py.test/unittest is the runner; no option model, so flags, valued options and clusters cannot hide it.
func coverageRunModule(args []string) (string, bool) {
	for _, t := range args {
		var cand string
		switch {
		case strings.HasPrefix(t, "--module="):
			cand = t[9:]
		case strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "--"):
			if i := strings.Index(t, "m"); i >= 0 {
				cand = t[i+1:] // -mpytest, -pmpytest
			}
		case strings.HasPrefix(t, "-"):
			_, cand, _ = strings.Cut(t, "=")
		default:
			cand = t
		}
		base := pyBasename(cand)
		if base == "py.test" || firstDot(base) == "pytest" || firstDot(base) == "unittest" {
			return cand, true
		}
	}
	return "", false
}

var reTestModule = regexp.MustCompile(`^test_(.+)\.py$`)

// unittestFull is a port of Analyzer.unittest_full (T-0642).
func (a *Analyzer) unittestFull(name string, rest []string) error {
	if a.Role != "coder" && a.Role != "qa" && a.Role != "reviewer" || !pythonName(name) {
		return nil
	}
	mod, args, _ := pythonMSplit(rest)
	for mod == "?" { // unknown interpreter option: keep looking for a later -m
		mod, args, _ = pythonMSplit(args)
	}
	if mod != "unittest" && mod != "unittest.__main__" {
		return nil
	}
	const advice = fullSuiteAdvice
	if len(args) > 0 && args[0] == "discover" {
		var pats []string
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "-p" || args[i] == "--pattern" {
				pats = append(pats, args[i+1])
			}
		}
		for _, x := range args {
			if v, ok := strings.CutPrefix(x, "--pattern="); ok {
				pats = append(pats, v)
			}
		}
		if len(pats) > 0 && allOf(pats, singleModulePattern) { // the last pattern wins, so all must be single-module
			return nil
		}
		if anyOf(args[1:], func(x string) bool { return x == "-k" }) { // T-0435: a -k name filter is targeted
			return nil
		}
		return blockf("`" + py3 + " -m unittest discover` without a single-module -p pattern runs the full suite" + advice)
	}
	skip, mods := false, 0
	for _, x := range args {
		switch {
		case skip:
			skip = false
		case x == "-k" || x == "--start-directory" || x == "-s" || x == "-t" || x == "-p":
			skip = true
			if x == "-k" { // T-0435: -k name filters the run
				mods++
			}
		case !strings.HasPrefix(x, "-"):
			mods++
		}
	}
	if mods == 0 {
		return blockf("`" + py3 + " -m unittest` with no test module runs the full suite" + advice)
	}
	return nil
}

const fullSuiteAdvice = "; use the project's gate_cmd or `hivemill affected --base origin/main --run` for native Go validation; " +
	"for a Python project, select a specific test file or module"

var pytestValued = map[string]bool{"-m": true, "-c": true, "-p": true, "-o": true, "-W": true, "-n": true, "--rootdir": true,
	"--maxfail": true, "--deselect": true, "--ignore": true, "--ignore-glob": true, "--confcutdir": true, "--basetemp": true,
	"--junitxml": true, "--durations": true, "--tb": true, "--log-level": true, "--cov": true, "--cov-report": true,
	"--import-mode": true, "--color": true, "--capture": true, "--override-ini": true, "--config-file": true,
	"--junit-xml": true, "--log-file": true}

// pytestTarget: the part before the first `::` ends in .py and has no glob char.
func pytestTarget(x string) bool {
	f, _, _ := strings.Cut(x, "::")
	return strings.HasSuffix(f, ".py") && !strings.ContainsAny(f, "*?[")
}

// pytestFull is a port of Analyzer.pytest_full (T-0435).
func (a *Analyzer) pytestFull(name string, rest []string) error {
	if a.Role != "coder" && a.Role != "qa" && a.Role != "reviewer" || a.HQ {
		return nil
	}
	var args []string
	switch {
	case name == "pytest" || name == "py.test":
		args = rest
	case pythonName(name):
		mod, as, _ := pythonMSplit(rest)
		for mod == "?" {
			mod, as, _ = pythonMSplit(as)
		}
		if mod != "pytest" && mod != "pytest.__main__" {
			return nil
		}
		args = as
	default:
		return nil
	}
	skip := false
	for _, x := range args {
		switch {
		case skip:
			skip = false
		case x == "-k" || (strings.HasPrefix(x, "-k") && !strings.HasPrefix(x, "--")):
			return nil // a -k filter is targeted
		case pytestValued[x]:
			skip = true
		case !strings.HasPrefix(x, "-") && pytestTarget(x):
			return nil // a test file or node id; a directory or an option value is never a target
		}
	}
	return blockf("pytest with no test file or -k runs the full suite" + fullSuiteAdvice)
}

// singleModulePattern is re.fullmatch(r"test_[\w]+\.py", x).
func singleModulePattern(x string) bool {
	body, ok := strings.CutPrefix(x, "test_")
	if !ok {
		return false
	}
	body, ok = strings.CutSuffix(body, ".py")
	if !ok || body == "" {
		return false
	}
	for _, r := range body {
		if !isWord(r) {
			return false
		}
	}
	return true
}

// ───────────────────────────── cmd ─────────────────────────────

// ptPeel is the wrapper peeling at the top of PublicText.command: in HQ mode the wrappers with a modelled option
// set are skipped, so the command word comes first.
func ptPeel(words []string, hq bool) []string {
	words = append([]string(nil), words...)
	for hq && len(words) > 0 && WrapValueOpts[pyBasename(words[0])] != nil {
		name := pyBasename(words[0])
		words = words[1:]
		for len(words) > 0 && (strings.HasPrefix(words[0], "-") || IsAssign(words[0]) ||
			((name == "timeout" || name == "nice") && isDurationWord(words[0]))) {
			opt := words[0]
			words = words[1:]
			if in(WrapValueOpts[name], opt) && len(words) > 0 {
				words = words[1:]
			}
		}
	}
	return words
}

// isDurationWord is re.fullmatch(r"[\d.]+[smhd]?", w).
func isDurationWord(w string) bool {
	rs := []rune(w)
	if n := len(rs); n > 0 && strings.ContainsRune("smhd", rs[n-1]) {
		rs = rs[:n-1]
	}
	if len(rs) == 0 {
		return false
	}
	for _, r := range rs {
		if r != '.' && !isDecimal(r) {
			return false
		}
	}
	return true
}

var reZshRepeatCount = regexp.MustCompile(`^[0-9]+$`)

// stripZshPrecommands removes zsh precommand modifiers (noglob, nocorrect, repeat N, -) before the command word,
// matching worker-guard.py Analyzer.cmd (T-0826).
func (a *Analyzer) stripZshPrecommands(words []string, assigns []string) ([]string, []string, error) {
	for len(words) > 0 && (words[0] == "noglob" || words[0] == "nocorrect" || words[0] == "-" ||
		(words[0] == "repeat" && len(words) > 1)) {
		if words[0] == "repeat" {
			if !reZshRepeatCount.MatchString(words[1]) && a.noPush() {
				return nil, nil, blockf(a.Role + " may not use a non-literal repeat count (" + pyRepr(words[1]) +
					": zsh evaluates it as arithmetic and can assign PATH or GIT_*); use a plain integer, or ask your lead")
			}
			words = words[2:]
		} else {
			words = words[1:]
		}
		stripped := StripPrefix(words)
		for _, x := range words[:len(words)-len(stripped)] {
			if IsAssign(x) {
				assigns = append(assigns, x)
			}
		}
		words = stripped
	}
	return words, assigns, nil
}

// cmd is a port of Analyzer.cmd. envAssigns are the FACTORY_HOME= assignments an enclosing wrapper passes down.
func (a *Analyzer) cmd(words []string, depth int, piped, inLoose bool, hstrs, envAssigns []string, stdin *stdinChannel) error {
	assigns := append([]string(nil), envAssigns...)
	stripped := StripPrefix(words)
	for _, x := range words[:len(words)-len(stripped)] {
		if IsAssign(x) {
			assigns = append(assigns, x)
		}
	}
	words = stripped
	var err error
	words, assigns, err = a.stripZshPrecommands(words, assigns)
	if err != nil {
		return err
	}
	a.mayCreateBefore = a.mayCreate
	if len(words) > 0 && !listingOnly(words) {
		a.mayCreate = true
	}
	if a.noPush() {
		// T-0331: a one-command `HOME=<scratch> FACTORY_HOME=<scratch> factory init|bash install.sh --dry-run`
		chk := assigns
		if a.scratchForm(words, assigns) {
			chk = nil
			for _, x := range assigns {
				if !strings.HasPrefix(x, "HOME=") {
					chk = append(chk, x)
				}
			}
		}
		if err := a.gitConfigEnv(chk, words); err != nil {
			return err
		}
		if err := a.builtinAssign(chk, words, hstrs); err != nil {
			return err
		}
		if err := a.gitLaunch(chk, words); err != nil {
			return err
		}
	}
	if len(words) == 0 {
		for _, x := range assigns { // NAME=value assigned earlier in the command: lets the persist detector resolve $NAME
			if IsAssign(x) {
				k := strings.IndexByte(x, '=')
				if !strings.HasSuffix(x[:k], "+") {
					a.vars[x[:k]] = x[k+1:]
				}
			}
		}
		if !a.HQ {
			return a.checkIdentity(assigns)
		}
		return nil
	}
	if pyBasename(words[0]) == "git" {
		if err := a.gitLivePushGuard(words[1:]); err != nil { // T-1200: live common push / remote overrides
			return err
		}
		if err := a.gitPushPin(words[1:]); err != nil { // before the public-text push check: names the one allowed push
			return err
		}
		if err := a.gitRunners(words[1:], depth); err != nil { // T-0908: inner commands of git runners
			return err
		}
	}
	if a.pt != nil {
		if err := a.ptCommand(words); err != nil {
			return err
		}
	}
	if !inLoose {
		if err := a.priv(words, depth, piped, hstrs); err != nil {
			return err
		}
		if a.HQ {
			return nil
		}
	}
	w, rest := words[0], words[1:]
	name := pyBasename(w)
	var extra []string
	if in(Declarers, name) {
		extra = filterStr(rest, IsAssign)
	}
	for _, x := range extra {
		k := strings.IndexByte(x, '=')
		a.vars[x[:k]] = x[k+1:]
	}
	if err := a.checkIdentity(append(append([]string(nil), assigns...), extra...)); err != nil {
		return err
	}
	if name == "setsid" {
		return blockf("setsid: re-parenting out of the agent process tree")
	}
	if name == "disown" {
		a.scrubWithFactory = "disown"
	}
	scrub, err := checkScrub(name, rest)
	if err != nil {
		return err
	}
	if scrub != "" {
		a.scrubWithFactory = scrub
	}
	si := -1
	if interpreterFull(name) {
		si = factoryScript(name, rest)
	}
	if name == "factory" || si >= 0 || (in(Shells, name) && firstNonOptBase(rest) == "factory") {
		a.ranFactory = true
	}
	tcTool, tcLook, tcOK := "", false, false
	if in(tcRoles, a.Role) && !a.HQ {
		tcTool, tcLook, tcOK = tcKind(w)
	}
	if IsDynamic(w, !inLoose) && !(tcOK && reTcHomeWord.MatchString(w)) {
		return &DynamicBlock{Msg: "dynamic command word " + pyRepr(w) + " could expand to herdr, hc or claude"}
	}
	if IsHerdr(w) {
		return blockf("direct herdr invocation")
	}
	if IsClaude(w) {
		return &ClaudeBlock{Msg: "direct claude invocation"}
	}
	if (name == "cd" || name == "pushd" || name == "popd") && !inLoose {
		a.gitCd(name, rest)
		a.cfgCd(name, rest)
	}
	if err := a.claudeLaunchers(name, rest); err != nil {
		return err
	}
	if err := a.sandboxRoute(name, rest); err != nil {
		return err
	}
	if err := factoryInitLiveHome(name, rest); err != nil {
		return err
	}
	if tcOK {
		if err := a.goToolchain(tcTool, tcLook, rest, assigns); err != nil {
			return err
		}
	}
	if err := a.cfgWrite(name, rest); err != nil {
		return err
	}
	if err := a.protWrite(name, rest, assigns); err != nil {
		return err
	}
	if err := a.persistWrite(name, rest); err != nil {
		return err
	}
	if err := a.persistDownload(name, rest, a.activeStdin(stdin, piped, hstrs)); err != nil {
		return err
	}
	if a.noPush() {
		if err := a.versionedInterpNoPush(name, rest, a.activeStdin(stdin, piped, hstrs)); err != nil {
			return err
		}
		ex, err := a.archiveExtract(name, rest)
		if err != nil {
			return err
		}
		if ex || in(fsMutators, name) || inlineInterpreter(name, rest) {
			a.fsChanged = true
		}
	}
	if err := a.factoryUnit(name, rest, assigns); err != nil {
		return err
	}
	if err := a.taskHivemill(w, name, rest, assigns, inLoose); err != nil {
		return err
	}
	if a.Role == researcherRole && !a.HQ {
		if err := a.researcherCmd(name, rest); err != nil {
			return err
		}
	}
	if a.noPush() && name == "gh" {
		if err := a.noPushGhWrite(rest); err != nil {
			return err
		}
	}
	if in(Copiers, name) { // R3: no copying/encoding/reading the real herdr binary
		for _, x := range rest {
			if strings.HasPrefix(x, "if=") || strings.HasPrefix(x, "of=") {
				x = x[3:]
			}
			if IsHerdr(x) || strings.Contains(x, "HERDR_BIN_PATH") {
				return blockf(name + " on the herdr binary")
			}
		}
	}
	switch {
	case in(Shells, name):
		savedCwd, savedDyn, savedC, savedCK, savedU := a.gcwd, a.gdyn, a.ccwd, a.ccwdKnown, a.cwdUnres // a cd inside `sh -c` does not move the caller
		a.shellAssigns = assigns
		err := a.shell(rest, depth, piped, hstrs)
		a.gcwd, a.gdyn, a.ccwd, a.ccwdKnown, a.cwdUnres = savedCwd, savedDyn, savedC, savedCK, savedU
		if err != nil {
			return err
		}
	case name == "eval":
		if strings.Contains(strings.Join(rest, " "), "$") {
			return blockf("eval of an expansion: content cannot be inspected")
		}
		if err := a.script(strings.Join(rest, " "), depth+1); err != nil {
			return err
		}
	case name == "source" || name == ".":
		if len(rest) > 0 {
			if err := a.file(rest[0], depth); err != nil {
				return err
			}
		}
	case name == "systemctl":
		if err := a.systemctl(rest); err != nil {
			return err
		}
	case interpreterFull(name):
		if err := a.interpPriv(name, rest); err != nil {
			return err
		}
		if a.noPush() {
			if err := a.interpInlinePush(name, rest); err != nil {
				return err
			}
			ch := a.activeStdin(stdin, piped, hstrs)
			if stdinProgram(name, rest) {
				if ch.proc { // T-2493: a process substitution on stdin (own or enclosing group) cannot be attached to the scan
					return blockf("`" + name + "` reading its program from a process substitution on stdin cannot be inspected; " +
						"write the code to a file and run that")
				}
				var scan []string
				scan = append(scan, ch.hs...)
				if ch.piped && ch.pipe != "" {
					scan = append(scan, ch.pipe)
				}
				for _, h := range scan {
					if err := a.stdinScan(name, h); err != nil {
						return err
					}
				}
			}
		}
		if err := a.unittestFull(name, rest); err != nil {
			return err
		}
		if err := a.pytestFull(name, rest); err != nil {
			return err
		}
		for j := 0; j+1 < len(rest); j++ {
			if (reDashCeEr.MatchString(rest[j]) || rest[j] == "--eval") && HasHerdrWord(rest[j+1]) {
				return blockf("herdr in inline interpreter code")
			}
		}
	case name == "pytest" || name == "py.test":
		if err := a.pytestFull(name, rest); err != nil {
			return err
		}
	case in(Awks, name) || in(Editors, name):
		if anyOf(rest, func(x string) bool { return HasHerdrWord(x) }) {
			return blockf("herdr in " + name + " program text (can run shell commands)")
		}
	case name == "sed":
		for _, x := range rest {
			if HasHerdrWord(x) && sedHerdr(x) {
				return blockf("herdr in a sed e command")
			}
		}
	case name == "git":
		if !a.HQ && !in(noPushRoles, a.Role) {
			if err := a.gitExpansion(rest); err != nil {
				return err
			}
		}
		if err := a.gitShared(words, assigns); err != nil { // first: its reason names the own-worktree advice
			return err
		}
		if err := a.gitDelete(rest); err != nil {
			return err
		}
		if err := a.gitRefMove(rest); err != nil {
			return err
		}
		if a.noPush() { // T-0755: after gitDelete, whose reason names the branch-deletion rule
			if err := a.gitAllow(rest); err != nil {
				return err
			}
		}
		if err := a.gitPersist(rest, depth); err != nil {
			return err
		}
		if err := gitHerdrInConfig(rest); err != nil {
			return err
		}
	case name == "pkill" || name == "killall":
		return blockf(name + ": pattern kills hit other agents' processes (G-008 M1932); kill your own job " +
			"with `kill %<job>` or `kill $!`")
	case name == "kill":
		if err := a.kill(rest); err != nil {
			return err
		}
	case strings.Contains(w, "/") && !inLoose && !a.isPathBuildWrapper(w, name):
		if err := a.execPath(w, depth); err != nil {
			return err
		}
	}
	if name == "uv" || name == "uvx" { // T-0880: `uv run CMD` / `uvx CMD` is checked like CMD run directly
		if err := a.uvCheck(name, rest, depth, piped, inLoose, hstrs, assigns, stdin); err != nil {
			return err
		}
	}
	if name == "command" && len(rest) > 0 && (rest[0] == "-v" || rest[0] == "-V" || rest[0] == "-pv") {
		return nil
	}
	if name == "find" {
		for j, x := range rest {
			if in(FindExec, x) {
				prev := a.dataWrap
				a.dataWrap = false
				err := a.loose(rest[j+1:], depth, nil, nil, -1)
				a.dataWrap = prev
				if err != nil {
					return err
				}
			}
		}
	} else if in(Wrappers, name) && !inLoose {
		if name == "xargs" {
			if err := a.xargs(rest); err != nil {
				return err
			}
		}
		argsFrom := -1
		if w == name { // a wrapper called by path (./nohup) may be any program: no option model applies
			argsFrom = wrapperArgsFrom(name, rest)
		}
		prev := a.dataWrap
		a.dataWrap = w == name && in(WrapData, name) // a path-named ./cp may be any program
		defer func() { a.dataWrap = prev }()
		return a.loose(rest, depth, assigns, stdin, argsFrom)
	}
	return nil
}

func filterStr(ws []string, f func(string) bool) []string {
	var out []string
	for _, w := range ws {
		if f(w) {
			out = append(out, w)
		}
	}
	return out
}

// firstNonOptBase is next((basename(x) for x in rest if not x.startswith("-")), None), "" for None.
func firstNonOptBase(rest []string) string {
	for _, x := range rest {
		if !strings.HasPrefix(x, "-") {
			return pyBasename(x)
		}
	}
	return ""
}

// sedHerdr is re.search(r"(?:^|[\s;{}\d$,])e\b|/[gIpmM]*e[gIpmM]*(?:\s|;|$)", a).
func sedHerdr(s string) bool {
	for i := 0; i <= len(s); i++ {
		if i < len(s) && s[i] == 'e' && boundary(s, i+1) && (i == 0) {
			return true // ^e\b
		}
		if i < len(s) {
			r := nextRune(s, i)
			if pyIsSpace(r) || strings.IndexByte(";{}$,", s[i]) >= 0 || isDecimal(r) {
				j := i + runeLen(s, i)
				if j < len(s) && s[j] == 'e' && boundary(s, j+1) {
					return true
				}
			}
		}
		if sedAlt2At(s, i) {
			return true
		}
	}
	return false
}

// ───────────────────────────── the rules cmd calls ─────────────────────────────

var (
	reSig    = regexp.MustCompile(`^-(?:[A-Za-z][A-Za-z0-9_+]*)\n?$`)
	reTarget = regexp.MustCompile(`^(?:\$!|\$\{!\})\n?$`)
)

func isSigWord(a string) bool {
	if reSig.MatchString(a) {
		return true
	}
	s := strings.TrimSuffix(a, "\n")
	if len(s) < 2 || s[0] != '-' {
		return false
	}
	for _, r := range s[1:] {
		if !isDecimal(r) {
			return false
		}
	}
	return true
}

func isAllDecimal(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !isDecimal(r) {
			return false
		}
	}
	return true
}

func isJobTarget(t string) bool {
	if reTarget.MatchString(t) {
		return true
	}
	s := strings.TrimSuffix(t, "\n")
	if !strings.HasPrefix(s, "%") {
		return false
	}
	for _, r := range s[1:] {
		if pyIsSpace(r) {
			return false
		}
	}
	return true
}

// kill is a port of Analyzer.kill (G-008 M1932).
func (a *Analyzer) kill(rest []string) error {
	var targets []string
	sigSeen := false
	for i := 0; i < len(rest); {
		x := rest[i]
		if x == "--" {
			targets = append(targets, rest[i+1:]...)
			break
		}
		if x == "-l" || x == "-L" || x == "--list" || x == "--table" {
			return nil
		}
		if x == "-s" || x == "-n" || x == "--signal" {
			sigSeen = true
			i += 2
			continue
		}
		if strings.HasPrefix(x, "--signal=") {
			sigSeen = true
		} else if isSigWord(x) && !(sigSeen && isAllDecimal(x[1:])) {
			sigSeen = true // the signal; a second -<digits> is a negative pid (a process group)
		} else {
			targets = append(targets, x)
		}
		i++
	}
	if len(targets) > 0 && allOf(targets, isJobTarget) {
		return nil
	}
	return blockf("kill: workers may only kill their own background job (`kill %<job>` or `kill $!`); a pid, 0, " +
		"-1 or a process group could hit another agent (G-008 M1932)")
}

// claudeLaunchers is a port of Analyzer.claude_launchers.
func (a *Analyzer) claudeLaunchers(name string, rest []string) error {
	if name == "npx" || name == "bunx" || name == "pnpx" ||
		((name == "pnpm" || name == "npm" || name == "yarn") && anyOf(rest, func(x string) bool { return x == "dlx" || x == "exec" })) {
		if anyOf(rest, func(x string) bool { return strings.Contains(x, ClaudePkg) }) {
			return &ClaudeBlock{Msg: name + " of " + ClaudePkg}
		}
	} else if name == "node" || name == "nodejs" || name == "bun" || name == "deno" {
		if anyOf(rest, func(x string) bool { return claudeCLI(x) || strings.Contains(x, ClaudePkg) }) {
			return &ClaudeBlock{Msg: name + " running the Claude Code cli"}
		}
	}
	return nil
}

// loose is a port of Analyzer.loose.
//
// argsFrom (T-2280) is the index of the first word that is an argument of the command the wrapper runs, -1 when that
// command is not known (wrapperArgsFrom). From there on, a word built only from script positionals ($1, "$1", ${1})
// is not checked as a possible command word, as after a command named directly; its re-parse as an assignment value
// or a whole command line still runs, and every other word is checked as before.
func (a *Analyzer) loose(rest []string, depth int, envAssigns []string, stdin *stdinChannel, argsFrom int) error {
	for k := range rest {
		whole := true
		if IsAssign(rest[k]) {
			v := strings.TrimLeft(rest[k][strings.IndexByte(rest[k], '=')+1:], "\\")
			if IsHerdr(v) {
				return blockf("herdr assigned as a command (alias/env)")
			}
			if IsClaude(v) {
				return &ClaudeBlock{Msg: "claude assigned as a command (alias/env)"}
			}
			// env NAME="$1" cmd (T-2280 reading of a file-name positional): before the command word of a wrapper whose
			// options are known, the value is data handed to the command, not a command line
			envPositional := argsFrom >= 0 && k < argsFrom && positionalOnly(v)
			if v != "" && !envPositional {
				// the value may be a whole command line (alias c="claude -p", alias c="ls;claude",
				// alias c='"claude"'): judge it like a top-level command, quotes and backslashes removed
				if err := a.script(v, depth+1); err != nil {
					return err
				}
				whole = false
			}
		}
		if whole && hasSpace(rest[k]) { // (an env positional assignment has no blank: positionalOnly)
			if err := a.script(rest[k], depth+1); err != nil {
				return err
			}
		}
		if argsFrom >= 0 && k >= argsFrom && positionalOnly(rest[k]) {
			continue
		}
		env := append([]string(nil), envAssigns...)
		for _, x := range rest[:k] {
			if strings.HasPrefix(x, "FACTORY_HOME=") {
				env = append(env, x)
			}
		}
		if err := a.cmd(rest[k:], depth, false, true, nil, env, stdin); err != nil {
			return err
		}
	}
	return nil
}

// rePositionalRef is one script positional reference: $1 or ${1}.
var rePositionalRef = regexp.MustCompile(`\$(?:[1-9]|\{[1-9][0-9]*\})`)

// positionalOnly reports whether every expansion in w is a script positional ($1, ${1}, "$1" once unquoted), as in
// a file name like "$1" or "$1.log" (T-2280). A word with any other expansion, a default (${1:-x}) or a backtick is
// not.
func positionalOnly(w string) bool {
	if !rePositionalRef.MatchString(w) {
		return false
	}
	rem := rePositionalRef.ReplaceAllString(w, "")
	// a separator, redirect or blank in the word ("$1;claude") makes it a possible command line, not a file name
	return !strings.ContainsAny(rem, "$`;&|<>(){} \t\n\\")
}

// wrapOptModel is the full option model wrapperArgsFrom reads a wrapper with (T-2280): the options that take a value
// as the next word (a short one also attached, -sKILL; a long one also as --opt=value) and the options that take
// none. Any other option, including an abbreviated long option or a cluster of short options, makes the command
// unknown, so the every-position check stays.
type wrapOptModel struct{ value, flag map[string]struct{} }

var wrapOptModels = map[string]wrapOptModel{
	"env":   {value: set("-u", "-C", "--unset", "--chdir"), flag: set("-i", "-0", "--ignore-environment", "--null")},
	"exec":  {value: set("-a"), flag: set("-c", "-l")},
	"nohup": {value: set(), flag: set()},
	"heavy": {value: set(), flag: set()},
	"timeout": {value: set("-s", "-k", "--signal", "--kill-after"),
		flag: set("-v", "--foreground", "--preserve-status", "--verbose")},
	"nice":   {value: set("-n", "--adjustment"), flag: set()},
	"stdbuf": {value: set("-i", "-o", "-e", "--input", "--output", "--error"), flag: set()},
}

// wrapCmdRunners are command words that can run a later word as a command or as code although they are not in
// Wrappers or Shells. After a wrapper, the words that follow them keep the every-position check (T-2280).
var wrapCmdRunners = set("sg", "newgrp", "chpst", "gosu", "su-exec", "npx", "bunx", "pnpx", "pnpm", "npm", "yarn",
	"uv", "uvx", "pipx", "pipenv", "poetry", "conda", "mamba", "micromamba", "pixi", "bundle", "bundler", "rake",
	"cargo", "go", "dotnet", "nix-shell", "nix", "direnv", "dotenv", "find", "make", "just", "time", "entr",
	"ssh-agent", "dbus-launch", "xterm", "pwsh", "powershell", "osascript", "tclsh", "wish", "expect", "gawk",
	"mapfile", "readarray", "let", "printf", "hash", "trap", "read", "test", "[", "[[", "hyperfine", "watchexec",
	"cross-env", "env-cmd", "mise", "asdf", "pyenv", "rbenv", "nodenv", "goenv", "jenv", "kubectl", "docker",
	"podman", "nerdctl", "flatpak", "flatpak-spawn", "run0", "prlimit", "systemd-run", "setpriv", "unshare",
	"nsenter", "chroot", "firejail", "bwrap", "taskset", "ionice", "chrt", "numactl", "script", "parallel", "watch",
	"strace", "ltrace", "gdb", "valgrind", "perf", "flock", "sem", "tmux", "screen", "su", "doas", "pkexec",
	"runuser", "setsid", "busybox", "toybox", "faketime", "proxychains", "proxychains4", "torsocks", "xvfb-run",
	"dbus-run-session", "systemd-inhibit", "ccache", "distcc", "eatmydata", "unbuffer", "rlwrap", "retry", "sed",
	"java", "javaw", "kotlin", "kotlinc", "ts-node", "tsx", "swift", "dart", "R", "Rscript", "jq", "yq", "m4")

// rePrefixRunner matches command names whose family runs code given as an argument: any name ending in sh (mksh,
// ksh93, yash, tclsh8.6) and the interpreters with any suffix (perl5.36, pypy3, luajit, ruby3.2, nodejs).
var rePrefixRunner = regexp.MustCompile(`^(?:[A-Za-z0-9_.+\-]*sh[0-9.\-]*|(?:perl|pypy|python|ruby|jruby|node|php|lua|julia|jshell|groovy|scala|guile|racket|ocaml|erl|elixir|deno|bun|wish|java|kotlin|ts-node|tsx|expect|tcl)[A-Za-z0-9.\-_]*)$`)

// subRunWords after the command word hand a later word to a nested command or code runner (mise exec --,
// kubectl exec p --, pipenv run, x -c, x -e), so the positional skip does not apply (T-2280).
var subRunWords = set("--", "exec", "run", "-c", "-e", "--exec", "-x", "--command", "--eval", "-lc", "-ic", "x",
	"shell", "do", "spawn", "start", "launch", "call", "invoke", "eval", "--run", "-exec", "-execdir", "-ok")

var reTimeoutDuration = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)?[smhd]?$`)

// wrapperArgsFrom (T-2280) is the index in rest of the first argument of the command that the wrapper name runs, or
// -1 when it is not known. Only the wrappers in wrapOptModels are read, and an option outside the model fails closed
// (-1). The command word must be a plain literal name: not dynamic, an option, an assignment, a wrapper, a shell,
// an interpreter, eval, source, a reserved word or one of wrapCmdRunners.
func wrapperArgsFrom(name string, rest []string) int {
	m, ok := wrapOptModels[name]
	if !ok {
		return -1
	}
	i := 0
opts:
	for i < len(rest) {
		x := rest[i]
		switch {
		case x == "--":
			i++
			break opts
		case name == "env" && IsAssign(x):
			i++
		case !strings.HasPrefix(x, "-") || x == "-":
			break opts
		case in(m.value, x):
			i += 2
		case in(m.flag, x):
			i++
		case strings.HasPrefix(x, "--"):
			k := strings.IndexByte(x, '=')
			if k < 0 || !in(m.value, x[:k]) {
				return -1
			}
			i++
		case len(x) > 2 && in(m.value, x[:2]): // -sKILL, -n10, -oL
			i++
		case name == "nice" && allDigits(x[1:]): // nice -10
			i++
		default:
			return -1
		}
	}
	if name == "timeout" {
		if i >= len(rest) || !reTimeoutDuration.MatchString(rest[i]) {
			return -1
		}
		i++
	}
	if i >= len(rest) {
		return -1
	}
	w := rest[i]
	base := pyBasename(w)
	// a path (./inner.sh) behind a wrapper is not read (execPath runs only outside loose), so it fails closed
	if w == "" || strings.ContainsAny(w, "/*?[") || IsDynamic(w, true) || strings.HasPrefix(w, "-") ||
		IsAssign(w) || in(Wrappers, base) || in(Launchers, base) || in(Shells, base) || in(Reserved, base) ||
		in(Declarers, base) || in(Awks, base) || in(Editors, base) || in(wrapCmdRunners, base) ||
		interpreterFull(base) || rePrefixRunner.MatchString(base) || base == "eval" || base == "source" ||
		base == "." || base == "builtin" {
		return -1
	}
	for _, x := range rest[i+1:] {
		if in(subRunWords, x) {
			return -1
		}
	}
	return i + 1
}

// xargs is a port of Analyzer.xargs.
func (a *Analyzer) xargs(rest []string) error {
	repl, replSet := "", false
	first, firstSet := "", false
	firstIdx := 0
	j := 0
	for j < len(rest) {
		x := rest[j]
		switch {
		case x == "-I" || x == "-J":
			repl, replSet = "", false
			if j+1 < len(rest) {
				repl, replSet = rest[j+1], true
			}
			j += 2
		case strings.HasPrefix(x, "-I") && len(x) > 2:
			repl, replSet = x[2:], true
			j++
		case x == "-i" || x == "--replace":
			repl, replSet = "{}", true
			j++
		case strings.HasPrefix(x, "--replace="):
			repl, replSet = strings.TrimPrefix(x, "--replace="), true
			j++
		case WrapValueOpts["xargs"] != nil && in(WrapValueOpts["xargs"], x):
			j += 2
		case !strings.HasPrefix(x, "-"):
			first, firstSet, firstIdx = x, true, j
			j = len(rest)
		default:
			j++
		}
	}
	if replSet && firstSet && first == repl {
		return blockf("xargs replacement string used as the command word")
	}
	if a.Role == "coder" && !a.HQ {
		n := 0
		for _, w := range rest {
			if reXargsGitToken.MatchString(w) {
				n++
			}
		}
		if n > 0 {
			if !(n == 1 && firstSet && pyBasename(first) == "git") {
				return blockf("xargs with git: the command or its arguments could come from stdin; run git directly, " +
					"not through xargs")
			}
			words := rest[firstIdx:]
			if replSet {
				for _, w := range words[1:] {
					if strings.Contains(w, repl) {
						return blockf("xargs git: the replacement string stands in for part of git's arguments (an alias or " +
							"subcommand could come from stdin); coders push only `git push origin HEAD:factory/<task id>`")
					}
				}
			}
			return a.xargsGit(words[1:])
		}
	}
	return nil
}

// shell is a port of Analyzer.shell.
func (a *Analyzer) shell(rest []string, depth int, piped bool, hstrs []string) error {
	i := 0
	noexec := false // -n: read the script and check its syntax, run nothing
loop:
	for i < len(rest) {
		x := rest[i]
		switch {
		case x == "--":
			i++
			break loop
		case strings.HasPrefix(x, "-") && len(x) > 1:
			if !strings.HasPrefix(x, "--") && strings.Contains(x[1:], "c") {
				if i+1 >= len(rest) {
					return blockf("shell -c without a payload: content cannot be inspected")
				}
				return a.script(rest[i+1], depth+1)
			}
			if !strings.HasPrefix(x, "--") && strings.Contains(x[1:], "n") && !strings.ContainsAny(x[1:], "oO") {
				noexec = true
			}
			if x == "-o" || x == "-O" || x == "--rcfile" || x == "--init-file" {
				i++
			}
			i++
		default:
			break loop
		}
	}
	for _, h := range hstrs {
		if err := a.script(h, depth+1); err != nil {
			return err
		}
	}
	switch {
	case i < len(rest):
		if i == 0 && a.installDryRun(rest, a.shellAssigns) { // T-0331: the one unparsed script
			return nil
		}
		if noexec && a.syntaxCheckOnly(rest[:i], rest[i]) {
			return nil
		}
		return a.file(rest[i], depth)
	case len(hstrs) > 0:
		return nil
	case piped:
		return blockf("shell reading a pipe: content cannot be inspected")
	}
	return nil
}

// syntaxCheckOnly reports whether `sh -n <file>` (flags before the file, none of them +n or an option that could
// turn noexec off again) only syntax-checks a plain regular file inside the working directory: the shell parses it
// and runs nothing, so its contents need no inspection. A dynamic path, a file outside the working directory or
// anything but a regular file is read like any script.
func (a *Analyzer) syntaxCheckOnly(flags []string, path string) bool {
	for _, f := range flags {
		if strings.HasPrefix(f, "+") || f == "-o" || f == "-O" || (strings.HasPrefix(f, "--") && f != "--") {
			return false
		}
	}
	if IsDynamic(path, true) || strings.HasPrefix(path, "+") || strings.HasPrefix(path, "-") {
		return false
	}
	p := expandUser(path)
	if !strings.HasPrefix(p, "/") {
		p = pyJoin(a.Cwd, p)
	}
	rp, err := filepath.EvalSymlinks(p)
	if err != nil {
		return false
	}
	cwd, err := filepath.EvalSymlinks(a.Cwd)
	if err != nil || !pathWithin(rp, cwd) {
		return false
	}
	st, err := os.Stat(rp)
	return err == nil && st.Mode().IsRegular()
}

// read is a port of Analyzer.read: the text of a script file (universal newlines, undecodable bytes replaced).
func (a *Analyzer) read(path string) (string, error) {
	p := expandUser(path)
	if !strings.HasPrefix(p, "/") {
		p = pyJoin(a.Cwd, p)
	}
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
		return "", blockf("cannot inspect script " + path)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", blockf("cannot inspect script " + path)
	}
	s := replaceInvalidUTF8(b)
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"), nil
}

// file is a port of Analyzer.file.
func (a *Analyzer) file(path string, depth int) error {
	if IsDynamic(path, true) {
		return blockf("dynamic script path " + pyRepr(path))
	}
	text, err := a.read(path)
	if err != nil {
		return err
	}
	return a.script(text, depth+1)
}

// isPathBuildWrapper reports whether w, a command word with a slash, names the very file the bare word `heavy`
// resolves to on the hook's PATH: the build-slot wrapper (T-2328) spelled by its path. The bare spelling is already
// trusted by name and only the command it runs is judged; the same file by path must not be read as a script, whose
// `kill -0 "$pid"` slot probe and `"$@"` would be refused. Any other file named heavy, one inside the working
// directory, or a PATH with no heavy on it, is read like any script. The command the wrapper runs stays judged by
// the wrapper handling in command().
func (a *Analyzer) isPathBuildWrapper(w, name string) bool {
	if name != "heavy" || IsDynamic(w, true) {
		return false
	}
	onPath, err := exec.LookPath("heavy")
	if err != nil {
		return false
	}
	p := expandUser(w)
	if !strings.HasPrefix(p, "/") {
		p = pyJoin(a.Cwd, p)
	}
	rp, err1 := filepath.EvalSymlinks(p)
	rw, err2 := filepath.EvalSymlinks(onPath)
	if err1 != nil || err2 != nil {
		return false
	}
	if cwd, err := filepath.EvalSymlinks(a.Cwd); err == nil && pathWithin(rp, cwd) {
		return false
	}
	return rp == rw
}

// pathWithin reports whether p is dir or below it.
func pathWithin(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

// execPath is a port of Analyzer.exec_path: a path run as a command whose first line is a sh-family shebang is read.
func (a *Analyzer) execPath(path string, depth int) error {
	p := expandUser(path)
	if !strings.HasPrefix(p, "/") {
		p = pyJoin(a.Cwd, p)
	}
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() {
		return nil
	}
	f, err := os.Open(p)
	if err != nil {
		return blockf("cannot inspect script " + path)
	}
	defer f.Close()
	head := make([]byte, 200)
	n, err := io.ReadFull(f, head)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return blockf("cannot inspect script " + path)
	}
	first := string(head[:n])
	if k := strings.IndexByte(first, '\n'); k >= 0 {
		first = first[:k]
	}
	if strings.HasPrefix(first, "#!") && shShebang(first) {
		text, err := a.read(path)
		if err != nil {
			return err
		}
		return a.script(text, depth+1)
	}
	if a.noPush() && !strings.HasPrefix(string(head[:n]), "\x7fELF") {
		if strings.HasPrefix(first, "#!") {
			return a.gitDeny(path + " is a script for another interpreter, whose body this hook does not inspect")
		}
		text, err := a.read(path) // no shebang: the kernel hands it to sh, so read it as sh
		if err != nil {
			return err
		}
		return a.script(text, depth+1)
	}
	return nil
}

// shShebang is re.search(rb"\b(ba|z|da|k|a)?sh\b", first) with the ASCII \b of a bytes pattern.
func shShebang(s string) bool {
	ab := func(i int) bool { return i >= 0 && i < len(s) && asciiWord(rune(s[i])) }
	edge := func(i int) bool { return ab(i-1) != ab(i) }
	for i := 0; i < len(s); i++ {
		if !edge(i) {
			continue
		}
		for _, pre := range []string{"ba", "z", "da", "k", "a", ""} {
			if strings.HasPrefix(s[i:], pre+"sh") && edge(i+len(pre)+2) {
				return true
			}
		}
	}
	return false
}

// systemctl is a port of Analyzer.systemctl.
func (a *Analyzer) systemctl(rest []string) error {
	args := filterStr(rest, func(x string) bool { return !strings.HasPrefix(x, "-") })
	if containsStr(args, "isolate") {
		return blockf("systemctl isolate")
	}
	var verbs, units []string
	for _, x := range args {
		if in(SystemctlVerbs, x) {
			verbs = append(verbs, x)
		} else {
			units = append(units, x)
		}
	}
	if len(verbs) == 0 {
		return nil
	}
	if in(SystemctlNoUnit, verbs[0]) {
		return blockf("systemctl " + verbs[0])
	}
	if len(units) == 0 {
		return blockf("systemctl " + verbs[0] + " without a unit")
	}
	for _, u := range units {
		if strings.HasPrefix(u, "factory") || strings.HasPrefix(u, "herdr") || strings.HasPrefix(u, "hc-") ||
			strings.ContainsAny(u, "*?[") ||
			strings.Contains(u, "$") || strings.Contains(u, "`") {
			return blockf("systemctl " + verbs[0] + " " + u)
		}
	}
	return nil
}

// ───────────────────────────── check ─────────────────────────────

var (
	r2AssignWords    = set("export", "readonly", "declare", "typeset")
	r2AssignWrappers = set("eval", "command", "builtin")
)

func r2SegmentWords(seg string) []string {
	seg = strings.TrimSpace(seg)
	if seg == "" {
		return nil
	}
	words, err := shlex.Split(seg)
	if err != nil {
		return pyFields(seg)
	}
	return words
}

// r2AssignBuiltinWords is worker-guard.py:r2_assign_builtin_words.
func r2AssignBuiltinWords(cmd string) bool {
	runes := []rune(cmd)
	for _, s := range Segments(cmd) {
		rest := r2SegmentWords(string(runes[s.Start:s.End]))
		for len(rest) > 0 && (in(Reserved, rest[0]) || IsAssign(rest[0])) {
			kw := rest[0]
			rest = rest[1:]
			if kw == "time" {
				for len(rest) > 0 && strings.HasPrefix(rest[0], "-") {
					rest = rest[1:]
				}
			}
		}
		if len(rest) == 0 {
			continue
		}
		head := rest[0]
		if in(r2AssignWords, head) {
			return true
		}
		if len(rest) > 1 && in(r2AssignWrappers, head) && in(r2AssignWords, rest[1]) {
			return true
		}
	}
	return false
}

// R2SetHit is a port of worker-guard.py:r2_set_hit.
func R2SetHit(cmd string) bool {
	runes := []rune(cmd)
	for _, s := range Segments(cmd) {
		seg := string(runes[s.Start:s.End])
		if len(s.Words) == 0 || !in(DataCmds, pyBasename(s.Words[0])) {
			if matchR2Set(seg) {
				return true
			}
		} else {
			if matchR2SetShell(seg) {
				return true
			}
			rest := append([]string(nil), s.Words...)
			for len(rest) > 0 && IsAssign(rest[0]) {
				if matchR2SetVar(rest[0]) {
					return true
				}
				rest = rest[1:]
			}
		}
	}
	return r2AssignBuiltinWords(cmd) && matchR2SetVar(cmd)
}

// R2PathHit is a port of worker-guard.py:r2_path_hit.
func R2PathHit(cmd string) bool {
	runes := []rune(cmd) // once: RuneSlice per segment would make a long command quadratic
	for _, s := range Segments(cmd) {
		if len(s.Words) == 0 || !in(DataCmds, pyBasename(s.Words[0])) {
			if hasR2Path(string(runes[s.Start:s.End])) {
				return true
			}
		} else if hasR2Path(strings.Join(s.Words, " ")) { // unquoted occurrences only
			return true
		}
	}
	return false
}

func hasR2Path(s string) bool {
	return strings.Contains(s, "herdr.sock") || strings.Contains(s, ".config/herdr")
}

// claudeOverPriv is a port of worker-guard.py:claude_over_priv: the Claude block of the worker pass with the
// PRIV rule switched off, or nil. A DynamicBlock and every other error are dropped; the caller re-raises the PrivBlock.
func claudeOverPriv(cmd, cwd, role string) error {
	an, err := NewAnalyzer(cwd, role, false)
	if err != nil {
		return err // fail closed: a block, never "no claude block found"
	}
	an.skipPriv = true
	err = an.script(cmd, 0)
	var d *DynamicBlock
	if errors.As(err, &d) {
		return nil
	}
	var c *ClaudeBlock
	if errors.As(err, &c) {
		return err
	}
	return nil
}

// evaluatorHomeText is a port of worker-guard.py:evaluator_home_text.
func evaluatorHomeText(cmd string) error {
	if !strings.Contains(cmd, "FACTORY_HOME") {
		return nil
	}
	if evalHomePrefix(cmd) && strings.Count(cmd, "FACTORY_HOME") == 1 {
		return nil
	}
	return blockf("the evaluator may not mention FACTORY_HOME except as one leading prefix " +
		"`FACTORY_HOME=<temp dir> factory <cmd>`; it cannot re-target or unset it")
}

// evalHomePrefix is EVAL_HOME_PREFIX.match(cmd) (MatchEvalHomePrefix, lookaround.go).
func evalHomePrefix(cmd string) bool { return MatchEvalHomePrefix(cmd) }

// pyLines is str.splitlines().
func pyLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == '\n' || r == '\r' || r == '\v' || r == '\f' || r == 0x1c || r == 0x1d || r == 0x1e || r == 0x85 || r == 0x2028 || r == 0x2029 {
			out = append(out, s[start:i])
			i += size
			if r == '\r' && i < len(s) && s[i] == '\n' {
				i++
			}
			start = i
			continue
		}
		i += size
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

// replaceInvalidUTF8 is Python's errors="replace": every undecodable byte becomes one U+FFFD (strings.ToValidUTF8
// collapses a run of them into one).
func replaceInvalidUTF8(b []byte) string {
	var sb strings.Builder
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		if r == utf8.RuneError && n <= 1 {
			sb.WriteRune(utf8.RuneError)
			b = b[badUTF8Len(b):]
			continue
		}
		sb.Write(b[:n])
		b = b[n:]
	}
	return sb.String()
}

// badUTF8Len is the length of the maximal ill-formed subpart at the start of b: Python's errors="replace" writes ONE
// U+FFFD for a truncated or otherwise invalid multi-byte sequence, not one per byte.
func badUTF8Len(b []byte) int {
	need, lo, hi := 1, byte(0x80), byte(0xBF)
	switch c := b[0]; {
	case c >= 0xC2 && c <= 0xDF:
		need = 2
	case c == 0xE0:
		need, lo = 3, 0xA0
	case c == 0xED:
		need, hi = 3, 0x9F
	case c >= 0xE1 && c <= 0xEF:
		need = 3
	case c == 0xF0:
		need, lo = 4, 0x90
	case c >= 0xF1 && c <= 0xF3:
		need = 4
	case c == 0xF4:
		need, hi = 4, 0x8F
	default:
		return 1
	}
	n := 1
	for n < need && n < len(b) && b[n] >= lo && b[n] <= hi {
		n++
		lo, hi = 0x80, 0xBF
	}
	return n
}

// downloadTool names the options of curl or wget that take a value: short letters, then the long ones. A value is not an
// option and not a URL, so persistDownload has to know where each one ends.
type downloadTool struct {
	short string
	long  []string
}

var downloadTools = map[string]downloadTool{
	"curl": {"AbcCdDeEFHKmoPQrtTuUwxXyYz", longNames(`abstract-unix-socket alt-svc aws-sigv4 cacert capath cert cert-type ciphers config
		connect-timeout connect-to continue-at cookie cookie-jar create-file-mode crlfile curves data data-ascii data-binary data-raw
		data-urlencode delegation dns-interface dns-ipv4-addr dns-ipv6-addr dns-servers doh-url dump-header ech egd-file engine
		etag-compare etag-save expect100-timeout form form-string ftp-account ftp-alternative-to-user ftp-method ftp-port
		ftp-ssl-ccc-mode happy-eyeballs-timeout-ms haproxy-clientip header hostpubmd5 hostpubsha256 hsts interface ipfs-gateway ip-tos
		json keepalive-cnt keepalive-time key key-type krb libcurl limit-rate local-port login-options mail-auth mail-from mail-rcpt
		max-filesize max-redirs max-time netrc-file noproxy oauth2-bearer output output-dir parallel-max pass pinnedpubkey preproxy
		proto proto-default proto-redir proxy proxy1.0 proxy-cacert proxy-capath proxy-cert proxy-cert-type proxy-ciphers proxy-crlfile
		proxy-header proxy-key proxy-key-type proxy-pass proxy-pinnedpubkey proxy-service-name proxy-tls13-ciphers proxy-tlsauthtype
		proxy-tlspassword proxy-tlsuser proxy-user pubkey quote random-file range rate referer request request-target resolve retry
		retry-delay retry-max-time sasl-authzid service-name sigalgs socks4 socks4a socks5 socks5-gssapi-service socks5-hostname
		speed-limit speed-time ssl-sessions stderr telnet-option tftp-blksize time-cond tls13-ciphers tlsauthtype tls-max tlspassword
		tlsuser trace trace-ascii trace-config unix-socket upload-file upload-flags url url-query user user-agent variable
		vlan-priority write-out`)},
	"wget": {"aABDeiIlnoOPQRtTUwX", longNames(`accept accept-regex append-output base bind-address body-data body-file ca-certificate
		ca-directory certificate certificate-type ciphers compression config connect-timeout crl-file cut-dirs default-page
		directory-prefix dns-timeout domains exclude-directories exclude-domains execute follow-tags ftp-password ftp-user header
		hsts-file http-password http-user ignore-tags include-directories input-file level limit-rate load-cookies local-encoding
		method output-document output-file password pinnedpubkey post-data post-file prefer-family private-key private-key-type
		progress proxy-password proxy-user quota read-timeout referer regex-type reject rejected-log reject-regex remote-encoding
		report-speed restrict-file-names retry-on-http-error save-cookies secure-protocol start-pos timeout tries use-askpass user
		user-agent wait waitretry warc-dedup warc-file warc-header warc-max-size warc-tempdir`)},
}

func longNames(s string) []string {
	names := strings.Fields(s)
	for i := range names {
		names[i] = "--" + names[i]
	}
	return names
}

// downloadOpt is one option of a download command. exact: name is a known option that takes a value. unsure: the word
// before it is a shortened option, so this one may be that option's value. vars: curl fills {{variables}} into val.
type downloadOpt struct {
	name, val           string
	exact, unsure, vars bool
}

// is reports that o is one of names: spelled out, a short option, or a shortened long one.
func (o downloadOpt) is(names ...string) bool {
	return containsStr(names, o.name) || (!o.exact && longOpt(o.name, names...))
}

// parse splits args into the options with their values and the other words (the URLs).
func (d downloadTool) parse(args []string) (opts []downloadOpt, words []string) {
	unsure := false
	for i := 0; i < len(args); i++ {
		w, wasUnsure := args[i], unsure
		unsure = false
		switch {
		case w == "--":
			if !wasUnsure { // else it may be a value, and the options go on
				return opts, append(words, args[i+1:]...)
			}
		case strings.HasPrefix(w, "--"):
			opt, val, eq := strings.Cut(w, "=")
			rest, vars := strings.CutPrefix(opt, "--expand-")
			if vars { // curl: the same option with {{variables}} in its value
				opt = "--" + rest
			}
			o := downloadOpt{name: opt, val: val, exact: containsStr(d.long, opt), unsure: wasUnsure, vars: vars}
			if !eq && i+1 < len(args) {
				if o.exact && !wasUnsure {
					i++
					o.val = args[i]
				} else if longOpt(opt, d.long...) { // shortened: take the next word as the value, and still read it as a word
					o.val, unsure = args[i+1], true
				}
			}
			opts = append(opts, o)
		case len(w) > 1 && w[0] == '-':
			for j := 1; j < len(w); j++ {
				o := downloadOpt{name: "-" + w[j:j+1], unsure: wasUnsure}
				if strings.IndexByte(d.short, w[j]) >= 0 {
					if o.val = w[j+1:]; o.val == "" && i+1 < len(args) {
						o.val = args[i+1]
						if unsure = wasUnsure; !unsure { // not sure this is an option: the next word may be a URL
							i++
						}
					}
					j = len(w)
				}
				opts = append(opts, o)
			}
		default:
			words = append(words, w)
		}
	}
	return opts, words
}

// curlConfigArgs turns the text of a curl config file into the arguments it stands for.
func curlConfigArgs(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.IndexByte("#=:", line[0]) >= 0 {
			continue
		}
		i := strings.IndexAny(line, " \t=:")
		if i < 0 {
			i = len(line)
		}
		key, val := line[:i], strings.TrimLeft(line[i:], " \t=:")
		if key[0] != '-' {
			key = "--" + key
		}
		out = append(out, key)
		if strings.HasPrefix(val, `"`) {
			out = append(out, curlConfigQuoted(val[1:]))
		} else if val != "" { // a bare value ends at the first blank
			out = append(out, strings.Fields(val)[0])
		}
	}
	return out
}

// curlConfigQuoted reads a double-quoted curl config value up to its closing quote.
func curlConfigQuoted(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s) && s[i] != '"'; i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			if k := strings.IndexByte("tnrv", s[i]); k >= 0 {
				sb.WriteByte("\t\n\r\v"[k])
				continue
			}
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

// wgetrcOpts are the wgetrc commands (`-e key=value`) that decide where wget writes, as the option each stands for.
var wgetrcOpts = map[string]string{"outputdocument": "--output-document", "logfile": "--output-file", "dirprefix": "--directory-prefix",
	"savecookies": "--save-cookies", "hstsfile": "--hsts-file", "warcfile": "--warc-file", "rejectedlog": "--rejected-log",
	"defaultpage": "--default-page", "dirstruct": "--force-directories", "recursive": "--recursive", "mirror": "--mirror",
	"pagerequisites": "--page-requisites"}

var (
	reCurlWriteOut = regexp.MustCompile(`%output\{(?:>>)?([^}]*)\}`)
	reCurlGlobRef  = regexp.MustCompile(`#[0-9]+`)
	reEchoFlags    = regexp.MustCompile(`^(?:-[neE]+ +)+`)
)

// downloadVerdict tells whether downloadTargets could list every path.
type downloadVerdict int

const (
	downloadRead         downloadVerdict = iota // all targets are listed
	downloadUnread                              // a name from curl variables, or stdin settings that name a protected file
	downloadTooMany                             // the URLs and names stand for more file names than curlGlobMax, or expandBytes in all
	downloadTooManyJoins                        // downloadTooMany from the output directories: no target is listed (T-2536)
)

// downloadTargets lists the paths a curl or wget command writes, as far as its words tell. With downloadUnread there are
// none; with downloadTooMany the oversized URL is in them as one word with an expansion.
func (a *Analyzer) downloadTargets(name string, args []string, stdin stdinChannel) (targets []string, verdict downloadVerdict) {
	tool := downloadTools[name]
	opts, words := tool.parse(args)
	pipe := reEchoFlags.ReplaceAllString(stdin.pipe, "")
	input := append(append([]string{}, stdin.hs...), strings.ReplaceAll(pipe, `\n`, "\n")) // echo -e and printf
	isStdin := func(v string) bool { return v == "-" || rePTStdinPath.MatchString(ptNormpath(v)) }
	expand := func(w string) string { return a.cfgExpand(substVars(w, a.vars)) }
	urls := words[:0:0]
	for _, w := range words { // a local path is no URL: `wget` may be a word another command searches for
		if x := expand(w); !strings.HasPrefix(x, "/") || strings.HasPrefix(x, "//") {
			urls = append(urls, w)
		}
	}
	words = urls
	add := func(vals ...string) {
		for _, v := range vals {
			if v != "" && v != "-" {
				targets = append(targets, expand(v))
			}
		}
	}
	var outs, dirs, pages []string // curl -o values (relative to its output directory), directories, wget's --default-page
	byURL, tree := false, false    // the file takes its name from the URL; from the URL's whole path
	onlyHeader := true             // curl: byURL is from -J alone, which names no file without -O
	if name == "curl" {
		for _, o := range opts {
			if o.is("-K", "--config") && isStdin(o.val) {
				for _, t := range input {
					if PersistCode(t) {
						return nil, downloadUnread
					}
					more, urls := tool.parse(curlConfigArgs(t))
					opts, words = append(opts, more...), append(words, urls...)
				}
				break
			}
		}
		next, urlVars := false, false
		for _, o := range opts {
			output := o.is("-o", "--output")
			switch {
			case o.is("--output-dir") && !output:
				dirs = append(dirs, o.val)
			case output:
				outs = append(outs, reCurlGlobRef.ReplaceAllString(o.val, "*")) // #1 is a part of the URL's glob
				if o.is("--output-dir") {
					dirs = append(dirs, o.val)
				}
			case o.is("-D", "-c", "--dump-header", "--cookie-jar", "--trace", "--trace-ascii", "--stderr", "--etag-save", "--hsts",
				"--alt-svc", "--libcurl", "--ssl-sessions"):
				add(o.val)
			case o.is("-w", "--write-out"):
				format := o.val
				if f, at := strings.CutPrefix(format, "@"); at && isStdin(f) {
					format = strings.Join(input, "\n")
				}
				for _, m := range reCurlWriteOut.FindAllStringSubmatch(format, -1) {
					add(m[1])
				}
			case o.name == "--url":
				if f, at := strings.CutPrefix(o.val, "@"); at { // a list of URLs, each saved under its own name
					byURL, onlyHeader = true, false
					if isStdin(f) {
						words = append(words, strings.Fields(strings.Join(input, "\n"))...)
					}
					continue
				}
				words = append(words, o.val)
				urlVars = urlVars || (o.vars && strings.Contains(o.val, "{{"))
				continue
			case o.is("-O", "-J", "--remote-name", "--remote-name-all", "--remote-header-name"):
				byURL = true
				onlyHeader = onlyHeader && !o.is("-O", "--remote-name", "--remote-name-all")
				continue
			case o.is("-:", "--next"):
				next = true
				continue
			default:
				continue
			}
			if o.vars && strings.Contains(o.val, "{{") {
				return nil, downloadUnread
			}
		}
		if byURL && urlVars {
			return nil, downloadUnread
		}
		if next && len(dirs) > 0 { // each --next part has its own output directory, or none
			dirs = append(dirs, "")
		}
	} else {
		for _, o := range opts {
			if o.is("-e", "--execute") {
				key, val, _ := strings.Cut(o.val, "=")
				key = strings.ToLower(strings.NewReplacer("-", "", "_", "").Replace(strings.TrimSpace(key)))
				if long := wgetrcOpts[key]; long != "" {
					opts = append(opts, downloadOpt{name: long, val: strings.TrimSpace(val), exact: true, unsure: o.unsure})
				}
			}
		}
		byURL = true
		for _, o := range opts {
			switch {
			case o.is("-O", "--output-document"):
				add(o.val)
				byURL = byURL && o.unsure
			case o.is("-i", "--input-file") && isStdin(o.val):
				words = append(words, strings.Fields(strings.Join(input, "\n"))...)
			case o.is("-o", "-a", "--output-file", "--append-output", "--save-cookies", "--hsts-file", "--warc-file", "--rejected-log"):
				add(o.val)
			case o.is("-P", "--directory-prefix"):
				dirs = append(dirs, o.val)
			case o.is("--default-page"):
				pages = append(pages, o.val)
			case o.is("-x", "-r", "-m", "-p", "--force-directories", "--recursive", "--mirror", "--page-requisites"):
				tree = true
			}
		}
		for _, o := range opts {
			byURL = byURL && (o.name != "--spider" || o.unsure) // --spider saves nothing
		}
	}
	if len(dirs) == 0 {
		dirs = []string{""}
	}
	budget := newExpandBudget() // one for the whole command, across its URLs and names (T-2536)
	if byURL {
		for _, w := range words {
			names, ok := urlFileNames(name, expand(w), tree, &budget)
			if !ok && (name != "curl" || !onlyHeader) { // also when an output option may name this one: which URL an option is for is not certain from the words
				verdict = downloadTooMany
			}
			outs = append(outs, names...)
		}
		outs = append(outs, pages...)
	}
	namesBytes := 0
	for _, f := range outs {
		namesBytes += len(expand(f))
	}
	joinN, joinBytes := 0, 0 // every name is checked again in each further directory, with the directory in front
	for i, d := range dirs {
		if i > 0 {
			joinN += len(outs) + 1
		}
		if d != "" {
			joinBytes += (len(outs)+1)*(len(expand(d))+2) + namesBytes
		}
	}
	if !budget.take(joinN, joinBytes) { // too many to check: refuse without building the joins
		return nil, downloadTooManyJoins
	}
	for _, d := range dirs {
		if byURL {
			if d == "" {
				add(".")
			} else {
				add(strings.TrimRight(expand(d), "/") + "/.")
			}
		}
		for _, f := range outs {
			if d == "" || f == "-" || f == "" {
				add(f)
			} else {
				add(strings.TrimRight(expand(d), "/") + "/" + expand(f))
			}
		}
	}
	retro := a.Role == retroRole && !a.HQ
	for _, t := range targets { // persistHit expands the brace groups of a name with no expansion left
		if verdict != downloadRead {
			break
		}
		if retro && strings.ContainsAny(t, "$`") { // the retro role expands the path a substitution resolves to
			if r, ok := retroResolvePathExpr(retroPathExpr(t)); ok {
				t = r
			}
		}
		if strings.Contains(t, "{") && !strings.ContainsAny(t, "$`") {
			if _, ok := braceExpandIn(t, &budget); !ok {
				verdict = downloadTooMany
			}
		}
	}
	return targets, verdict
}

// rawDownloadWords lists the arguments of every name command in the raw command text, quotes dropped and each
// substitution kept whole in its word: the analyzer cuts an unquoted one out, with the text after it.
func rawDownloadWords(text, name string) [][]string {
	var out [][]string
	for i := 0; i < len(text); {
		k := strings.Index(text[i:], name)
		if k < 0 {
			break
		}
		start := i + k
		i = start + len(name)
		if i < len(text) && start > 0 && (text[i] == '"' || text[i] == '\'') && text[start-1] == text[i] {
			i++ // the name itself is quoted
		}
		if i < len(text) && isSpaceAt(text, i) && (start == 0 || strings.IndexByte(" \t\n;|&(/`'\"", text[start-1]) >= 0) {
			out = append(out, rawWords(text[i:]))
		}
	}
	return out
}

// downloadScan is the result of one rawDownloadWords pass: the commands with a substitution, and the text they are from.
type downloadScan struct {
	text string
	cmds [][]string
	// the verdicts of persistDownload's pass over cmds, one for each state of what the words read (downloadStateKey)
	refs    []string // the variable names the words of cmds name
	tilde   bool     // a word of cmds has a tilde
	refsSet bool
	raw     map[string]error
}

// downloadStateKey names what downloadTargets reads from the analyzer for the words of scan: the variables they name and,
// where a tilde can expand to it, the config directory.
func (a *Analyzer) downloadStateKey(scan *downloadScan) string {
	if !scan.refsSet {
		seen := map[string]bool{}
		for _, words := range scan.cmds {
			for _, w := range words {
				scan.tilde = scan.tilde || strings.Contains(w, "~")
				for i := 0; i < len(w); i++ { // the names substVars reads
					if w[i] != '$' {
						continue
					}
					j := i + 1
					if j < len(w) && w[j] == '{' {
						j++
					}
					k := j
					for k < len(w) && wordAt(w, k) {
						k += runeLen(w, k)
					}
					if n := w[j:k]; n != "" && !seen[n] {
						seen[n] = true
						scan.refs = append(scan.refs, n)
					}
				}
			}
		}
		sort.Strings(scan.refs)
		scan.refsSet = true
	}
	var b strings.Builder
	tilde := scan.tilde
	for _, n := range scan.refs {
		v, ok := a.vars[n]
		tilde = tilde || strings.Contains(v, "~")
		b.WriteString(n + "=" + strconv.FormatBool(ok) + ":" + strconv.Quote(v) + "\x00")
	}
	if tilde {
		b.WriteString(strconv.FormatBool(a.ccwdKnown) + ":" + a.ccwd)
	}
	sum := sha256.Sum256([]byte(b.String())) // a fixed size for each kept verdict, however long the values
	return string(sum[:])
}

// substDownloadsBlock judges the names in the commands substDownloads lists, once per text, tool and state.
func (a *Analyzer) substDownloadsBlock(name string) error {
	cmds := a.substDownloads(name)
	if len(cmds) == 0 {
		return nil
	}
	scan := a.downloadScans[name]
	key := a.downloadStateKey(&scan)
	if err, ok := scan.raw[key]; ok {
		return err
	}
	var err error
	for _, words := range cmds {
		// this text may never run, so only its names count: a command that runs had its verdict in persistDownload
		raw, v := a.downloadTargets(name, words, stdinChannel{})
		if v == downloadTooManyJoins { // its names were not built: too many to check, so refuse (T-2536)
			err = blockf("`" + name + "` in text with a substitution, with URLs, names or output directories that expand past " +
				"the limit of names to check against the protected config/init files; split the download into smaller ones")
			break
		}
		for _, t := range raw { // a substitution that spells a protected name, also together with the text around it
			if hasSubst(t) && (PersistCode(t) || PersistCode(strings.NewReplacer(")", "", "`", "").Replace(t))) {
				err = blockf("`" + name + "` downloading onto a path built by a substitution that names a protected config/init file: " + persistWhy)
				break
			}
		}
		if err != nil {
			break
		}
	}
	if scan.raw == nil {
		scan.raw = map[string]error{}
	}
	scan.raw[key] = err
	a.downloadScans[name] = scan
	a.downloadRawCount++
	return err
}

// substDownloads lists the name commands of the script text that have a substitution in their words. The text is scanned
// once per tool: the result is kept for the next download command, and only used for the same text.
func (a *Analyzer) substDownloads(name string) [][]string {
	if s, ok := a.downloadScans[name]; ok && s.text == a.text {
		return s.cmds
	}
	scan := downloadScan{text: a.text}
	// an escaped substitution in a double-quoted script is one of the inner shell
	for _, words := range rawDownloadWords(strings.NewReplacer(`\$(`, "$(", "\\`", "`").Replace(a.text), name) {
		if anyOf(words, hasSubst) {
			scan.cmds = append(scan.cmds, words)
		}
	}
	if a.downloadScans == nil {
		a.downloadScans = map[string]downloadScan{}
	}
	a.downloadScans[name] = scan
	a.downloadScanCount++
	return scan.cmds
}

// rawWords splits the rest of one simple command into words.
func rawWords(s string) []string {
	var words []string
	var cur strings.Builder
	in := false
	end := func() {
		if in {
			words = append(words, cur.String())
		}
		cur.Reset()
		in = false
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && i+1 < len(s):
			if i++; s[i] != '\n' {
				cur.WriteByte(s[i])
				in = true
			}
		case c == '\'' || c == '"':
			in = true
			j := i + 1
			for ; j < len(s) && s[j] != c; j++ {
				if c == '"' && s[j] == '\\' && j+1 < len(s) {
					j++
				}
				cur.WriteByte(s[j])
			}
			i = j
		case strings.HasPrefix(s[i:], "$("):
			j, depth := i+2, 1
			for ; j < len(s) && depth > 0; j++ {
				switch s[j] {
				case '(':
					depth++
				case ')':
					depth--
				}
			}
			cur.WriteString(s[i:j])
			i, in = j-1, true
		case c == '`':
			j := len(s)
			if k := strings.IndexByte(s[i+1:], '`'); k >= 0 {
				j = i + k + 2
			}
			cur.WriteString(s[i:j])
			i, in = j-1, true
		case c == '&' && i > 0 && (s[i-1] == '>' || s[i-1] == '<'), c == '&' && strings.HasPrefix(s[i:], "&>"), c == '>', c == '<':
			end()
		case strings.IndexByte(";|&)\n", c) >= 0:
			end()
			return words
		case isSpaceAt(s, i):
			end()
		default:
			cur.WriteByte(c)
			in = true
		}
	}
	end()
	return words
}

// hasSubst reports a command substitution in raw shell text.
func hasSubst(s string) bool { return strings.Contains(s, "$(") || strings.Contains(s, "`") }

// splitVars replaces each argument that is a known variable holding options by the words the shell makes of it: one
// word when the command text only has the variable in double quotes.
func (a *Analyzer) splitVars(args []string) []string {
	var out []string
	for _, w := range args {
		v := w
		if strings.HasPrefix(w, "$") {
			v = substVars(w, a.vars)
		}
		if v != w && strings.Contains(" "+v, " -") {
			if strings.Count(a.text, w) == strings.Count(a.text, `"`+w+`"`) {
				out = append(out, v)
			} else {
				out = append(out, strings.Fields(v)...)
			}
		} else {
			out = append(out, w)
		}
	}
	return out
}

// curlGlobMax is the largest number of URLs curlGlob expands one URL to.
const curlGlobMax = 1024

// curlGroup finds the first {a,b} group of u; u[i:j] is the group with its braces.
func curlGroup(u string) (i, j int, ok bool) {
	if i = strings.IndexByte(u, '{'); i >= 0 {
		if j = strings.IndexByte(u[i:], '}'); j >= 0 {
			return i, i + j + 1, true
		}
	}
	return 0, 0, false
}

// curlGlob expands the {a,b} groups of a curl URL, also those with one entry. ok is false when there are more than
// curlGlobMax: it stops there, and out is the unfinished list.
func curlGlob(u string) (out []string, ok bool) {
	b := newExpandBudget()
	return curlGlobIn(u, &b)
}

// curlGlobIn is curlGlob within b (T-2536): the list it ends with is paid from b, entries and bytes. ok is false when
// that is more than b has left; b is then unchanged and out is the unfinished list.
func curlGlobIn(u string, b *expandBudget) (out []string, ok bool) {
	out = []string{""}
	var lit strings.Builder // the text since the last group with a choice
	for {
		i, j, found := curlGroup(u)
		if !found {
			break
		}
		lit.WriteString(u[:i])
		group := u[i+1 : j-1]
		u = u[j:]
		if !strings.Contains(group, ",") { // no choice: the list does not grow, so do not copy it
			lit.WriteString(group)
			continue
		}
		alts := strings.Split(group, ",")
		var next []string
		size := 0 // bytes in next: a list is never larger than the one after it, so the last one is what counts
		for _, o := range out {
			for _, alt := range alts {
				n := len(o) + lit.Len() + len(alt)
				if !b.fits(len(next)+1, size+n) {
					return next, false
				}
				next = append(next, o+lit.String()+alt)
				size += n
			}
		}
		out = next
		lit.Reset()
	}
	size := 0
	for _, o := range out {
		size += len(o) + lit.Len() + len(u)
	}
	if !b.take(len(out), size) {
		return out, false
	}
	for i := range out {
		out[i] += lit.String() + u
	}
	return out, true
}

// curlNamePart cuts a curl URL at the first ? or # outside its groups: what follows is never in a file name. end is where
// the last group before the cut ends.
func curlNamePart(u string) (part string, end int) {
	for {
		i, j, found := curlGroup(u[end:])
		lit := u[end:]
		if found {
			lit = lit[:i]
		}
		if k := strings.IndexAny(lit, "?#"); k >= 0 {
			return u[:end+k], end
		}
		if !found {
			return u, end
		}
		end += j
	}
}

// curlFixedName gives a URL without groups that has the same file name as every expansion of u, where u and end are from
// curlNamePart. ok is false when the groups have a part in the name.
func curlFixedName(u string, end int) (fixed string, ok bool) {
	first, _, _ := curlGroup(u)
	rest := u
	if i := strings.Index(u[:first], "://"); i >= 0 {
		rest = u[i+3:]
	}
	if !strings.ContainsAny(rest, "/$`?#") {
		return "", true // a host alone
	}
	if strings.ContainsAny(u[:end], "?#") { // a group can end the path
		return "", false
	}
	var segs []string // the path after the groups, its dot segments resolved as curl does: an empty segment counts
	for _, seg := range strings.Split(u[end:], "/")[1:] {
		if strings.ContainsAny(seg, "$`") || (strings.Contains(seg, "%") && strings.Contains(seg, "[")) {
			return "", false // a variable, or a code spelled with a range, can be a dot segment
		}
		switch strings.ReplaceAll(strings.ToLower(seg), "%2e", ".") {
		case ".":
		case "..":
			if len(segs) > 0 { // with none, it leads back into the groups: a fixed name after it still names the file
				segs = segs[:len(segs)-1]
			}
		default:
			segs = append(segs, seg)
		}
	}
	for len(segs) > 0 && segs[len(segs)-1] == "" {
		segs = segs[:len(segs)-1]
	}
	if len(segs) == 0 { // the last part is in a group
		return "", false
	}
	return "http://host/" + segs[len(segs)-1], true
}

// urlFileNames lists the names a download of u gets on disk: the last part of its path, and with tree (wget's directory
// options) the host and path with any number of leading directories cut. ok is false when u stands for too many names
// for what is left of b: out then has u itself, as a word with an expansion.
func urlFileNames(tool, u string, tree bool, b *expandBudget) (out []string, ok bool) {
	if tool == "curl" && strings.Contains(u, "{") && !strings.Contains(u, "${") && !hasSubst(u) {
		urls, ok := curlGlobIn(u, b)
		if !ok { // still fine when the groups that are too many have no part in the name
			b.take(0, min(len(u), b.bytes)) // the failed expansion is paid too (T-2536)
			out = []string{"$" + u}         // persistHit reads a word with an expansion for the protected names in it
			part, end := curlNamePart(u)
			if strings.Contains(part, `\`) { // an escaped brace: curlGroup does not see where the groups end
				return out, false
			}
			if urls, ok = curlGlobIn(part, b); !ok {
				fixed, ok := curlFixedName(part, end)
				if !ok || !b.take(1, len(fixed)) {
					return out, false
				}
				urls = []string{fixed}
			}
			if !PersistCode(u) { // the names are known: the word only stays for a protected name in the groups
				out = nil
			}
		}
		for _, x := range urls {
			names, _ := urlFileNames(tool, strings.ReplaceAll(x, "{", ""), tree, nil) // no group is left
			out = append(out, names...)
		}
		return out, true
	}
	if i := strings.IndexAny(u, "$`"); i >= 0 && hasSubst(u[i:]) && !strings.ContainsAny(u[:i], "?#") {
		if strings.LastIndexByte(u, '/') < strings.LastIndexAny(u, ")`") { // the substitution is in the last part
			n := u[strings.LastIndexByte(u[:i], '/')+1:]
			if b != nil && !b.take(1, len(n)) {
				return nil, false
			}
			return []string{n}, true
		}
	}
	if i := strings.IndexByte(u, '#'); i >= 0 {
		u = u[:i]
	}
	if i := strings.IndexByte(u, '?'); i >= 0 {
		if tool == "wget" { // wget keeps the query in the name, so it is never a protected name
			return nil, true
		}
		u = u[:i]
	}
	if i := strings.Index(u, "://"); i >= 0 {
		u = u[i+3:]
	}
	if tool == "curl" {
		u = path.Clean(u) // curl resolves the dot segments, and takes the last part that is not empty
	} else if dec, err := url.PathUnescape(u); err == nil { // wget decodes the name
		u = dec
	}
	if !strings.ContainsAny(u, "/$`") {
		return nil, true // a host alone
	}
	// every name is paid, before any is dropped (T-2536); one with a brace group and no expansion is paid when
	// downloadTargets expands it
	// as an entry; its bytes are paid here
	paid := func(n string) bool { return !strings.Contains(n, "{") || strings.ContainsAny(n, "$`") }
	names := []string{pyBasename(u)}
	count, size := 0, len(names[0])
	if paid(names[0]) {
		count = 1
	}
	for p, more := u, tree; more; _, p, more = strings.Cut(p, "/") {
		names = append(names, p)
		size += len(p)
		if paid(p) {
			count++
		}
		if b != nil && !b.fits(count, size) {
			return nil, false
		}
	}
	if b != nil && !b.take(count, size) {
		return nil, false
	}
	for _, n := range names {
		if n != "" && (!strings.ContainsAny(n, "$`") || PersistCode(n)) {
			out = append(out, n)
		}
	}
	return out, true
}

// ordinaryVarPath reports an absolute download target with an expansion we cannot resolve whose fixed leading directory
// is an ordinary folder: not protected, and with no protected file below it (as the home and ~/.config have).
func (a *Analyzer) ordinaryVarPath(t string) bool {
	i := strings.IndexAny(t, "$`")
	if i < 0 || !strings.HasPrefix(t, "/") || a.Role == retroRole || strings.Contains(t, "~") || strings.Contains(t, "HOME") || PersistCode(t) {
		return false
	}
	dir := t[:strings.LastIndexByte(t[:i], '/')+1]
	if hasGlob(dir) || strings.Contains(dir, "{") {
		return false
	}
	real := pyRealpath(dir)
	parts := strings.FieldsFunc(t+"/"+real, func(r rune) bool { return strings.ContainsRune("/{},", r) })
	if containsStr(parts, "..") || containsStr(parts, ".git") {
		return false
	}
	h := mustHost()
	for _, d := range []string{pyNormpath(dir), real} {
		for f := range h.persistFiles {
			if Under(f, d) {
				return false
			}
		}
		for _, tree := range h.persistTrees {
			if Under(tree, d) {
				return false
			}
		}
	}
	return !persistPath(dir+"config", false, !a.noPush()) // inside a protected folder, or a bare repository
}

// persistDownload (T-2496, T-0337) checks the files curl and wget write against the protected config/init files: the
// output options, and the URL's own name in the directory the download lands in.
func (a *Analyzer) persistDownload(name string, args []string, stdin stdinChannel) error {
	if _, ok := downloadTools[name]; !ok {
		return nil
	}
	targets, verdict := a.downloadTargets(name, a.splitVars(args), stdin)
	switch verdict {
	case downloadTooMany, downloadTooManyJoins:
		return blockf("`" + name + "` with URLs or names that expand to more than " + strconv.Itoa(curlGlobMax) + " file names, or " +
			strconv.Itoa(expandBytes>>20) + " MiB of them, in one command, too many to check against the protected config/init " +
			"files; split the download into smaller ones")
	case downloadUnread:
		return blockf("`" + name + "` with an output name from its variables or from stdin settings, which cannot be checked against " +
			"the protected config/init files; write the name out as an option")
	}
	if err := a.substDownloadsBlock(name); err != nil {
		return err
	}
	for _, t := range targets {
		if !a.ordinaryVarPath(t) && a.persistHit(t, false, true) {
			return blockf("`" + name + "` downloading onto a protected config/init file: " + persistWhy)
		}
	}
	return nil
}

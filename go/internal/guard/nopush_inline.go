package guard

import (
	"os"
	"regexp"
	"strings"
)

// T-0789 (worker-guard.py:interp_inline_push): NO_PUSH_ROLES may not run inline interpreter code that names `git`
// and `push` as words, or a gh write. Incomplete by design (defense in depth, string obfuscation beats it).

// inlineCodeInterp ports INLINE_CODE_INTERPS.match: ^(python[\d.]*|perl|ruby|node|nodejs)$, widened (T-2522) to a
// version suffix on every listed name and to pypy and jruby (rePrefixRunner names whose options match python or ruby).
// The suffix is digits and dots only, so names that merely start like an interpreter (perldoc, nodemon) stay out.
func inlineCodeInterp(name string) bool {
	return inlineInterpFamily(name) != ""
}

// inlineInterpFamily returns the interpreter whose options InterpArgs should use for name ("python", "perl", "ruby"
// or "node"), or "" when name is not an inline-code interpreter.
func inlineInterpFamily(name string) string {
	s := strings.TrimSuffix(name, "\n")
	for _, f := range [][2]string{{"python", "python"}, {"pypy", "python"}, {"perl", "perl"}, {"jruby", "ruby"},
		{"ruby", "ruby"}, {"nodejs", "node"}, {"node", "node"}} {
		if rest, ok := strings.CutPrefix(s, f[0]); ok && digitsDots(rest) {
			return f[1]
		}
	}
	return ""
}

// digitsDots reports whether s holds only decimal digits and dots (the empty string included), as python[\d.]* does.
func digitsDots(s string) bool {
	for _, r := range s {
		if r != '.' && !isDecimal(r) {
			return false
		}
	}
	return true
}

// stdinDataModules are the python -m modules known to read stdin as data only (they parse, encode or print it and
// run none of it), so stdin piped to them is not a program (T-2537). Any other module may run what it reads (pickle,
// doctest, code, pdb, timeit setup code) and keeps the stdin scan.
var stdinDataModules = set("json", "json.tool", "base64", "gzip", "tokenize", "ast", "quopri", "uu")

// interpStdinEnv names, per interpreter family, the variables that turn its stdin back into code (an interactive or
// debugger mode, preloaded modules or options, a module search path): when the command line or the environment names
// one of the family's variables, the stdin scan stays.
var interpStdinEnv = map[string][]string{
	"python": {"PYTHONINSPECT", "PYTHONSTARTUP", "PYTHONPATH", "PYTHONHOME", "PYTHONUSERBASE", "PYTHONWARNINGS",
		"PYTHON_PRESITE"},
	"perl": {"PERL5OPT", "PERL5DB", "PERLDB_OPTS", "PERL5LIB", "PERLLIB"},
	"ruby": {"RUBYOPT", "RUBYLIB", "JRUBY_OPTS", "JAVA_TOOL_OPTIONS", "JAVA_OPTS", "_JAVA_OPTIONS", "JDK_JAVA_OPTIONS",
		"RUBYGEMS_GEMDEPS", "GEM_HOME", "GEM_PATH", "JAVA_HOME", "JAVACMD", "JRUBY_HOME"},
	"node": {"NODE_OPTIONS", "NODE_PATH"},
}

// envSourceWords are command words that can set variables the command text does not name (a sourced file, eval, a
// dynamic export) or make the interpreter's name run something else (a function, alias or hash entry, a substituting
// wrapper); envSourceText are text forms that can (a startup file, any expansion, a function definition, a search
// path, a brace, glob or backslash form that can build a name). Either keeps the stdin scan.
var (
	envSourceWords = set(".", "source", "eval", "export", "declare", "typeset", "readonly", "local", "set", "function",
		"alias", "hash", "xargs", "enable", "builtin", "uv", "uvx", "dotenv", "env-cmd", "direnv")
	envSourceText = []string{"BASH_ENV", "ZDOTDIR", "$", "`", "<(", "ENV=", "PATH=", "{", "\\", "*", "?", "["}
	reFuncParens  = regexp.MustCompile(`\(\s*\)`)
)

// attachedCodeFlags are the switches that may come before an attached code letter in one word (perl -neCODE).
var attachedCodeFlags = map[string]string{"perl": "anpslw", "ruby": "anpslw", "node": ""}

// safeCodeWords are the only identifiers attached code may use for its stdin to count as data (it prints or
// measures what it reads); safeCodeChars are the only other characters. Anything else (a string eval, a command
// runner, a method lookup, a sigil, a substitution) keeps the stdin scan (T-2537).
var safeCodeWords = set("_", "print", "puts", "say", "p", "console", "log", "chomp", "chop", "length", "size", "uc", "lc",
	"upcase", "downcase", "toUpperCase", "toLowerCase", "trim", "strip")

const safeCodeChars = " .,;:'\"()$_+-*0123456789"

var reCodeWord = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// interpStdinEnvSet reports whether the command line or the environment names a variable of interpStdinEnv for
// family, or the command line can set variables it does not name. Only the top-level command line is in a.text, so
// a command inside a script file or a nested shell (scriptDepth > 0) always counts as set.
func (a *Analyzer) interpStdinEnvSet(family string) bool {
	if a.scriptDepth > 0 {
		return true
	}
	for _, f := range envSourceText {
		if strings.Contains(a.text, f) {
			return true
		}
	}
	if reFuncParens.MatchString(a.text) {
		return true // a function definition may take the interpreter's name
	}
	t := strings.NewReplacer("'", "", "\"", "", "\\", "").Replace(a.text)
	for _, w := range strings.FieldsFunc(t, func(r rune) bool { return strings.ContainsRune(" \t\n;|&()", r) }) {
		if in(envSourceWords, w) {
			return true
		}
		if k := strings.LastIndexByte(w, '/'); k >= 0 && inlineCodeInterp(w[k+1:]) {
			return true // an interpreter run by path may be any program planted there
		}
	}
	for _, n := range interpStdinEnv[family] {
		if _, ok := os.LookupEnv(n); ok || hasWordToken(t, n) {
			return true
		}
	}
	return false
}

// attachedCodeIsData reports whether attached inline code can be trusted to treat its stdin as data: it uses only
// safeCodeWords and safeCodeChars.
func attachedCodeIsData(code string) bool {
	for _, w := range reCodeWord.FindAllString(code, -1) {
		if !in(safeCodeWords, w) {
			return false
		}
	}
	for _, r := range reCodeWord.ReplaceAllString(code, "") {
		if !strings.ContainsRune(safeCodeChars, r) {
			return false
		}
	}
	return true
}

// stdinIsData reports whether interpreter family takes its program from attached inline code (-eCODE, -neCODE,
// --eval=CODE) or a python module of stdinDataModules, so that its stdin is data and not the program (T-2537). It
// reads the options before the script operand only, and answers false for anything it does not know, for an
// interactive or debugger switch, a preloaded module and code that can run its input: the stdin scan then stays.
func stdinIsData(family string, rest []string) bool {
	if family == "python" {
		return pyModuleProgram(rest)
	}
	spec, ok := interpOpts[family]
	if !ok {
		return false
	}
	data, noGems := false, family != "ruby"
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if a == "--" || a == "-" || !strings.HasPrefix(a, "-") {
			break
		}
		if family == "ruby" && a == "--disable-gems" {
			noGems = true // rubygems would load default gems from a user gem directory an agent can write
			continue
		}
		switch {
		case family == "node" && (a == "-i" || a == "--interactive" || in(spec.value, a) && a != "--input-type" &&
			a != "--stack-size" || strings.HasPrefix(a, "--require=") || strings.HasPrefix(a, "--import=") ||
			strings.HasPrefix(a, "--loader=") || strings.HasPrefix(a, "--experimental-loader=")):
			return false // the REPL reads stdin as code; a preloaded module may
		case family == "perl" && (strings.HasPrefix(a, "-M") || strings.HasPrefix(a, "-m")):
			return false // a preloaded module may read stdin as code
		case family == "ruby" && strings.HasPrefix(a, "-r"):
			return false // a required library (debug, irb) may read stdin as code
		case (family == "perl" || family == "ruby") && strings.HasPrefix(a, "-I"), family == "ruby" && strings.HasPrefix(a, "-C"):
			return false // a module search path (or directory) ahead of the system one may load a planted file
		case strings.HasPrefix(a, "--"):
			if k := strings.IndexByte(a, '='); k > 0 && in(spec.longCode, a[:k]) && k+1 < len(a) {
				if !attachedCodeIsData(a[k+1:]) {
					return false
				}
				data = true
			} else {
				return false // an unmodelled long option (--env-file) may preload code
			}
		case in(spec.value, a):
			i++
		default:
			runes := []rune(a)
			for j := 1; j < len(runes); j++ {
				if family == "perl" && runes[j] == 'd' {
					return false // the debugger (-d, -wd) reads its commands on stdin
				}
				if in(spec.code, string(runes[j])) {
					if j+1 < len(runes) {
						if !attachedCodeIsData(string(runes[j+1:])) {
							return false
						}
						data = true
					}
					break
				}
				if !strings.ContainsRune(attachedCodeFlags[family], runes[j]) {
					return false // a switch this scan does not model may take a debugger or a module
				}
			}
		}
	}
	return data && noGems
}

// pyModuleProgram reports whether python's options run a module of stdinDataModules (-m mod, -mmod) with -I (without
// it sys.path starts with the current directory, where a local file of that name can run stdin) and -S (without it
// the site module runs .pth files and sitecustomize from writable site directories) and with no -i (which reads stdin as code after the module) and no -W or -X (a warning filter imports a module by name).
func pyModuleProgram(rest []string) bool {
	isolated, noSite := false, false
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if a == "--" || a == "-" || !strings.HasPrefix(a, "-") || strings.HasPrefix(a, "--") {
			return false
		}
		for j := 1; j < len(a); j++ {
			ch := a[j]
			if ch == 'm' {
				mod := a[j+1:]
				if mod == "" && i+1 < len(rest) {
					mod = rest[i+1]
				}
				return isolated && noSite && in(stdinDataModules, mod)
			}
			if ch == 'i' || !in(PyFlags, string(ch)) {
				return false
			}
			isolated = isolated || ch == 'I'
			noSite = noSite || ch == 'S'
		}
	}
	return false
}

// versionedInterpNoPush runs the no-push inline-code and stdin scans for the inline-code interpreter names that the
// interpreterFull dispatch in cmd never reaches (a version suffix, pypy, jruby). Names interpreterFull accepts are
// scanned there and skipped here.
func (a *Analyzer) versionedInterpNoPush(name string, rest []string, ch stdinChannel) error {
	if interpreterFull(name) || !inlineCodeInterp(name) {
		return nil
	}
	if err := a.interpInlinePush(name, rest); err != nil {
		return err
	}
	if !a.stdinProgram(name, rest) {
		return nil
	}
	if ch.proc { // T-2493: same refusal as the interpreter branch in commands.go
		return blockf("`" + name + "` reading its program from a process substitution on stdin cannot be inspected; " +
			"write the code to a file and run that")
	}
	scan := append([]string(nil), ch.hs...)
	if ch.piped && ch.pipe != "" {
		scan = append(scan, ch.pipe)
	}
	for _, h := range scan {
		if err := a.stdinScan(name, h); err != nil {
			return err
		}
	}
	return nil
}

// hasWordToken reports whether w occurs in s with a \b on both sides (re.search(r"\bw\b"), case-sensitive).
func hasWordToken(s, w string) bool {
	for i := 0; i+len(w) <= len(s); i++ {
		if hasAt(s, i, w) && boundary(s, i) && boundary(s, i+len(w)) {
			return true
		}
	}
	return false
}

// nonWordEnds returns every end index of \W+ starting at i (one per run length >= 1).
func nonWordEnds(s string, i int) []int {
	var ends []int
	for i < len(s) {
		if isWord(nextRune(s, i)) {
			break
		}
		i += runeLen(s, i)
		ends = append(ends, i)
	}
	return ends
}

// runEnds returns every end index of (class)* starting at i, including i itself.
func runEnds(s string, i int, class func(rune) bool) []int {
	ends := []int{i}
	for i < len(s) {
		if !class(nextRune(s, i)) {
			break
		}
		i += runeLen(s, i)
		ends = append(ends, i)
	}
	return ends
}

func isFlagNameRune(r rune) bool { return isWord(r) || r == '-' }

func isFlagValueRune(r rune) bool { return isWord(r) || r == '.' || r == '/' || r == ':' || r == '-' }

// ghFlagGroupEnds ports one iteration of the optional gh global flag group of INLINE_GH_WRITE,
// \W+-{1,2}[A-Za-z][\w-]*(?:\W+[\w./:-]+)?, and returns every position it can end at.
func ghFlagGroupEnds(s string, p int) []int {
	var out []int
	for _, a := range nonWordEnds(s, p) {
		for dashes := 1; dashes <= 2; dashes++ {
			if !hasAt(s, a, strings.Repeat("-", dashes)) {
				continue
			}
			b := a + dashes
			c := nextRune(s, b)
			if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z') {
				continue
			}
			for _, e := range runEnds(s, b+1, isFlagNameRune) {
				out = append(out, e)
				for _, f := range nonWordEnds(s, e) {
					for _, g := range runEnds(s, f, isFlagValueRune) {
						if g > f {
							out = append(out, g)
						}
					}
				}
			}
		}
	}
	return out
}

// foldWordAt reports whether the text at i is one of words ignoring case ((?i:..) of a str pattern) and ends at a \b.
func foldWordAt(s string, i int, words ...string) bool {
	for _, w := range words {
		j := i
		ok := true
		for _, want := range w {
			if j >= len(s) || !strings.EqualFold(string(nextRune(s, j)), string(want)) {
				ok = false
				break
			}
			j += runeLen(s, j)
		}
		if ok && boundary(s, j) {
			return true
		}
	}
	return false
}

// ghSubVerb reports whether s has gh ... sub W+ verb with a word boundary after verb (INLINE_GH_WRITE tail).
func ghSubVerb(s string, q int, sub string, verbs ...string) bool {
	if !hasAt(s, q, sub) || !boundary(s, q+len(sub)) {
		return false
	}
	for _, e := range nonWordEnds(s, q+len(sub)) {
		for _, v := range verbs {
			if hasAt(s, e, v) && boundary(s, e+len(v)) {
				return true
			}
		}
	}
	return false
}

// ghWriteTail matches what follows `\bgh\b(flags)*?\W+` at q (worker-guard.py:INLINE_GH_WRITE; `gh pr comment` is not included).
func ghWriteTail(s string, q int) bool {
	if ghSubVerb(s, q, "pr", "merge", "create", "new", "edit", "close", "reopen", "ready", "review", "lock", "unlock", "update-branch", "revert") {
		return true
	}
	if ghSubVerb(s, q, "issue", "create", "new", "edit", "close", "reopen", "comment", "delete", "transfer", "pin", "unpin", "lock", "unlock", "develop") {
		return true
	}
	if ghSubVerb(s, q, "workflow", "run", "enable", "disable") {
		return true
	}
	if hasAt(s, q, "repo") && boundary(s, q+4) {
		return true
	}
	if ghSubVerb(s, q, "label", "create") {
		return true
	}
	if ghSubVerb(s, q, "secret", "set") {
		return true
	}
	if ghSubVerb(s, q, "variable", "set") {
		return true
	}
	if ghSubVerb(s, q, "release", "create", "new", "edit", "delete-asset", "delete", "upload") {
		return true
	}
	if hasAt(s, q, "api") && boundary(s, q+3) {
		for m := q + 3; m <= len(s); m++ {
			if r := prevRune(s, m); r >= 0 && isWord(r) {
				continue // (?<!\w)
			}
			for _, flag := range []string{"-X", "--method"} {
				if !hasAt(s, m, flag) {
					continue
				}
				j := m + len(flag)
				for _, e := range append([]int{j}, nonWordEnds(s, j)...) {
					if foldWordAt(s, e, "POST", "PUT", "PATCH", "DELETE") {
						return true
					}
				}
			}
		}
	}
	return false
}

// matchInlineGhWrite ports INLINE_GH_WRITE.search(text) (the regex needs a lookbehind, so it is hand-written).
func matchInlineGhWrite(s string) bool {
	for i := 0; i+2 <= len(s); i++ {
		if !hasAt(s, i, "gh") || !boundary(s, i) || !boundary(s, i+2) {
			continue
		}
		seen := map[int]bool{i + 2: true}
		queue := []int{i + 2}
		for len(queue) > 0 {
			p := queue[0]
			queue = queue[1:]
			for _, q := range nonWordEnds(s, p) {
				if ghWriteTail(s, q) {
					return true
				}
			}
			for _, e := range ghFlagGroupEnds(s, p) {
				if !seen[e] {
					seen[e] = true
					queue = append(queue, e)
				}
			}
		}
	}
	return false
}

// bodyFlagAt reports whether one of -f -F --field --raw-field --input starts at m with (?<![\w-]) before and (?![\w-]) after.
func bodyFlagAt(s string, m int) bool {
	if r := prevRune(s, m); r >= 0 && isFlagNameRune(r) {
		return false
	}
	for _, flag := range []string{"-f", "-F", "--field", "--raw-field", "--input"} {
		if hasAt(s, m, flag) {
			if e := m + len(flag); e >= len(s) || !isFlagNameRune(nextRune(s, e)) {
				return true
			}
		}
	}
	return false
}

// matchInlineGhAPIBody ports INLINE_GH_API_BODY.search(c) for a c that starts at a `gh` word:
// \bgh\b(flags)*?\W+api\b[\s\S]*?<body flag>.
func matchInlineGhAPIBody(s string) bool {
	if !hasAt(s, 0, "gh") || !boundary(s, 2) {
		return false
	}
	seen := map[int]bool{2: true}
	queue := []int{2}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		for _, q := range nonWordEnds(s, p) {
			if hasAt(s, q, "api") && boundary(s, q+3) {
				for m := q + 3; m <= len(s); m++ {
					if bodyFlagAt(s, m) {
						return true
					}
				}
			}
		}
		for _, e := range ghFlagGroupEnds(s, p) {
			if !seen[e] {
				seen[e] = true
				queue = append(queue, e)
			}
		}
	}
	return false
}

// matchInlineGhMethod reports whether s names one of methods in a method flag:
// (?<![\w-])(-X|--method)\W*(?i:methods)\b.
func matchInlineGhMethod(s string, methods ...string) bool {
	for m := 0; m < len(s); m++ {
		if r := prevRune(s, m); r >= 0 && isFlagNameRune(r) {
			continue
		}
		for _, flag := range []string{"-X", "--method"} {
			if !hasAt(s, m, flag) {
				continue
			}
			j := m + len(flag)
			for _, e := range append([]int{j}, nonWordEnds(s, j)...) {
				if foldWordAt(s, e, methods...) {
					return true
				}
			}
		}
	}
	return false
}

// matchInlineGhGet ports INLINE_GH_GET.search.
func matchInlineGhGet(s string) bool { return matchInlineGhMethod(s, "GET") }

// bodyFlagIn reports whether a body flag stands anywhere in s.
func bodyFlagIn(s string) bool {
	for m := range s {
		if bodyFlagAt(s, m) {
			return true
		}
	}
	return false
}

// ghSubcommands are the gh commands that end the search for `api` in ghAPICall.
var ghSubcommands = map[string]bool{
	"alias": true, "attestation": true, "auth": true, "browse": true, "cache": true, "codespace": true, "config": true,
	"extension": true, "gist": true, "gpg-key": true, "issue": true, "label": true, "org": true, "pr": true,
	"project": true, "release": true, "repo": true, "ruleset": true, "run": true, "search": true, "secret": true,
	"ssh-key": true, "status": true, "variable": true, "workflow": true,
}

// ghAPICall reports whether api is the subcommand of the gh call c, with any flags before it. The first known
// subcommand decides, so a flag value of several words does not hide it; a known name next to a flag is a value.
func ghAPICall(c string) bool {
	flags := false
	words := strings.FieldsFunc(c[len("gh"):], func(r rune) bool {
		return isSpaceRune(r) || strings.ContainsRune("\"'`,()[]\\+", r)
	})
	isFlag := func(k int) bool { return k >= 0 && k < len(words) && strings.HasPrefix(words[k], "-") }
	for k, w := range words {
		switch {
		case w == "api":
			return true
		case isFlag(k):
			flags = true
		case ghSubcommands[w] && !isFlag(k-1) && !isFlag(k+1) || !flags && w != "n": // n: the rest of an escaped line break
			return false
		}
	}
	return false
}

func isSpaceRune(r rune) bool { return r == ' ' || r == '\t' || r == '\n' || r == '\r' }

// quoteAt returns the string delimiter that opens at i ("" when none does).
func quoteAt(s string, i int) string {
	for _, q := range []string{`"""`, `'''`, `"`, `'`, "`"} {
		if hasAt(s, i, q) {
			return q
		}
	}
	return ""
}

// commentAt reports whether a # comment starts at i of the code.
func commentAt(s string, i int) bool {
	return s[i] == '#' && (i == 0 || isSpaceRune(rune(s[i-1])))
}

var closerOf = map[byte]byte{'(': ')', '[': ']', '{': '}'}

// codeState is the lexical state of inline code at one position: the open string delimiter ("\n" in a comment), the
// shell text in that string so far, and the open brackets.
type codeState struct {
	quote    string
	shell    shellText
	brackets []byte
}

// advance moves the state over s[from:to].
func (st *codeState) advance(s string, from, to int) {
	for i := from; i < to; {
		if st.quote != "" {
			switch {
			case hasAt(s, i, st.quote):
				i += len(st.quote)
				st.quote = ""
			case s[i] == '\n' && (st.quote == `"` || st.quote == `'`):
				st.quote = "" // a stray quote, not a string
				i++
			case st.quote == "\n":
				i++
			default:
				if st.shell.commentAt(s, i) {
					for i < to && s[i] != '\n' && !hasAt(s, i, `\n`) && !hasAt(s, i, st.quote) {
						i++
					}
					continue
				}
				i, _ = st.shell.step(s, i, to, st.quote)
			}
			continue
		}
		q := quoteAt(s, i)
		if commentAt(s, i) {
			q = "\n"
		}
		if q != "" {
			st.quote = q
			st.shell = shellText{base: -1, format: formatAt(s, i)} // no command ends before a gh word
			if q == "\n" {
				i++
			} else {
				i += len(q)
			}
			continue
		}
		switch s[i] {
		case '(', '[', '{':
			st.brackets = append(st.brackets, s[i])
		case ')', ']', '}':
			if n := len(st.brackets); n > 0 {
				st.brackets = st.brackets[:n-1]
			}
		}
		i++
	}
}

// formatAt reports whether the literal that opens at i is a Python f-string.
func formatAt(s string, i int) bool {
	for k := i - 1; k >= 0 && k >= i-2; k-- {
		if strings.IndexByte("fF", s[k]) >= 0 {
			return k == 0 || boundary(s, k)
		}
	}
	return false
}

// nestedQuote stands in shellText.open for an escaped quote inside a quoted word, as in bash -c "... \"a;b\"".
const nestedQuote = 'Q'

// shellText follows shell text inside a string literal: open holds the quotes and parentheses that are open, base how
// many of them were open where the gh call starts, and format whether {v} is an interpolation.
type shellText struct {
	open   []byte
	base   int
	format bool
}

// commentAt reports whether a shell comment starts at i, outside any quote of the text before a gh word.
func (sh *shellText) commentAt(s string, i int) bool {
	return s[i] == '#' && len(sh.open) == 0 && !hasAt(s, i+1, "{") && (isSpaceRune(rune(s[i-1])) || quoteAt(s, i-1) != "")
}

// nested consumes an escaped quote inside a quoted word and reports whether it ends the command.
func (sh *shellText) nested() bool {
	n := len(sh.open)
	if n > 0 && sh.open[n-1] == nestedQuote {
		sh.open = sh.open[:n-1]
		return n == sh.base
	}
	if n > 0 && sh.open[n-1] == '"' {
		sh.open = append(sh.open, nestedQuote)
	}
	return false
}

// feed consumes s[i] and reports whether it ends the simple command that started at depth base.
func (sh *shellText) feed(s string, i int) bool {
	c, n := s[i], len(sh.open)
	top := byte(0)
	if n > 0 {
		top = sh.open[n-1]
	}
	if top != 0 && (c == top || top == '(' && c == ')') && c != '(' {
		sh.open = sh.open[:n-1]
		return n == sh.base
	}
	command := n == 0 || n == sh.base || top == '(' || top == '`' // else the inside of a quoted word
	switch c {
	case '"', '\'':
		if command {
			sh.open = append(sh.open, c)
		}
	case '`':
		if command || top == '"' {
			sh.open = append(sh.open, c)
		}
	case '(':
		if command || top == '"' && s[i-1] == '$' {
			sh.open = append(sh.open, c)
		}
	case ')', ';', '\n':
		return n == sh.base
	case '|': // not the redirect >|
		return n == sh.base && s[i-1] != '>'
	case '&': // not a redirect such as 2>&1
		return n == sh.base && s[i-1] != '>' && s[i-1] != '<' && !hasAt(s, i+1, ">")
	case '#':
		return n == sh.base && isSpaceRune(rune(s[i-1]))
	}
	return false
}

// step consumes the shell text at i, an escape sequence or an interpolation as a whole, and returns the next position
// and whether the command ended. quote is the delimiter of the string literal that holds the text ("" when none does).
func (sh *shellText) step(s string, i, end int, quote string) (int, bool) {
	if s[i] == '\\' && i+1 < end {
		if quote == "" {
			return i + 2, false
		}
		switch s[i+1] {
		case 'n':
			return i + 2, len(sh.open) == sh.base
		case '\\': // a shell backslash: it also escapes what follows
			if i+3 < end && s[i+2] == '\\' {
				return i + 4, s[i+3] == '"' && sh.nested()
			}
			if i+2 < end && !hasAt(s, i+2, quote) {
				return i + 3, false
			}
		case '"', '\'', '`':
			return i + 2, sh.feed(s, i+1)
		}
		return i + 2, false
	}
	open := i + 1 // #{v}, ${v} or the {v} of an f-string
	if sh.format && s[i] == '{' {
		open = i
	}
	if (s[i] == '#' || s[i] == '$' || open == i) && hasAt(s, open, "{") {
		depth := 0
		for j := open; j < end && s[j] != '\n'; j++ {
			switch s[j] {
			case '{':
				depth++
			case '}':
				if depth--; depth == 0 {
					return j + 1, false
				}
			}
		}
	}
	return i + 1, sh.feed(s, i)
}

// skipBlank returns the first position from i on that holds no blank (nor a line break, when lines is set).
func skipBlank(s string, i int, lines bool) int {
	for i < len(s) && isSpaceRune(rune(s[i])) && (lines || s[i] != '\n') {
		i++
	}
	return i
}

// skipComments is skipBlank that also passes over # comments.
func skipComments(s string, i int, lines bool) int {
	for {
		i = skipBlank(s, i, lines)
		if i >= len(s) || !commentAt(s, i) {
			return i
		}
		for i < len(s) && s[i] != '\n' {
			i++
		}
	}
}

// literalJoined reports whether the string literal that ended before i is continued: by an operator, a method call or
// an adjacent literal, or by an operator after the brackets around it.
func literalJoined(s string, i int, lines bool) bool {
	if j := skipComments(s, i, true); j < len(s) && (s[j] == '+' || s[j] == '.') {
		return true
	}
	i = skipComments(s, i, lines)
	if i >= len(s) {
		return false
	}
	if s[i] == '%' || s[i] == '\\' || quoteAt(s, i) != "" || s[i] == ')' && bracketJoined(s, i+1) {
		return true
	}
	return strings.IndexByte("fFrRbBuU", s[i]) >= 0 && quoteAt(s, i+1) != ""
}

// bracketJoined reports whether a literal or a list is added after the bracket that closed before i, as in
// split("...") + ["..."].
func bracketJoined(s string, i int) bool {
	i = skipBlank(s, i, true)
	if !hasAt(s, i, "+") {
		return false
	}
	i = skipBlank(s, i+1, true)
	return hasAt(s, i, "[") || hasAt(s, i, "(") || quoteAt(s, i) != ""
}

// skipLiteral returns the position after the string literal that opens at i with delimiter q.
func skipLiteral(s string, i, end int, q string) int {
	for i += len(q); i < end; i++ {
		if s[i] == '\\' {
			i++
		} else if hasAt(s, i, q) {
			return i + len(q)
		}
	}
	return end
}

// ghCallText returns the text of the gh call that starts at i, at most up to end and without the comments between its
// words; st is the state of the code at i. The scan is a tripwire for the usual shapes, not a parser of each language.
// A wrong guess never allows more than before, because inlineGhAPIBody keeps the rule that reads up to the next gh word.
func ghCallText(s string, i, end int, st codeState) string {
	from := i
	i += len("gh")
	if st.quote == "" || hasAt(s, i, st.quote) {
		j := skipBlank(s, i+len(st.quote), true)
		if j < len(s) && (s[j] == ',' || s[j] == ']' || s[j] == ')' && st.quote != "") {
			return ghWordsText(s, from, j, end, st)
		}
	}
	return ghShellText(s, from, i, end, st)
}

// inArguments reports whether the innermost open bracket is one of a call or a list, not of a block: a line break
// does not end the statement there.
func (st codeState) inArguments() bool {
	n := len(st.brackets)
	return n > 0 && st.brackets[n-1] != '{'
}

// ghShellText returns the text of a gh call in shell text: it ends at a shell separator, or with the literal that holds
// it and the literals joined to that one. from is the gh word, i the text after it.
func ghShellText(s string, from, i, end int, st codeState) string {
	var out strings.Builder
	upTo := func(i int) string { return out.String() + s[min(from, i):i] }
	var sh shellText
	quote, args := st.quote, st.inArguments()
	var opener, closer byte // no literal we know: the text of a quote operator such as q{...}
	if quote == "" {
		if n := len(st.brackets); n > 0 {
			opener = st.brackets[n-1]
			closer = closerOf[opener]
		}
	} else {
		sh.open = append(sh.open, st.shell.open...)
		sh.format = st.shell.format
	}
	sh.base = len(sh.open)
	if sh.base > 0 { // the gh word itself is quoted
		j := i
		if hasAt(s, j, `\`) {
			j++
		}
		if c := sh.open[sh.base-1]; c != '(' && hasAt(s, j, string(c)) && !hasAt(s, i, quote) {
			sh.open = sh.open[:sh.base-1]
			sh.base--
			i = j + 1
		}
	}
	nest, same := 0, 0
	for i < end {
		c := s[i]
		if quote != "" && hasAt(s, i, quote) {
			i += len(quote)
			if quote == "\n" || !literalJoined(s, i, args) {
				return upTo(i)
			}
			quote = ""
			for i < end { // the code between joined literals
				if q := quoteAt(s, i); q != "" {
					if nest == 0 {
						quote = q
						sh.format = formatAt(s, i)
						i += len(q)
						break
					}
					i = skipLiteral(s, i, end, q)
					continue
				}
				if commentAt(s, i) {
					out.WriteString(s[from:i])
					for i < end && s[i] != '\n' {
						i++
					}
					from = i
					continue
				}
				switch s[i] {
				case '(', '[', '{':
					nest++
				case ')', ']', '}':
					if nest > 0 {
						nest--
					} else if s[i] != ')' || !bracketJoined(s, i+1) {
						return upTo(i)
					}
				case ',', ';':
					if nest == 0 {
						return upTo(i)
					}
				}
				if nest == 0 && !args && codeStatementEnd(s, i) {
					return upTo(i)
				}
				i++
			}
			if quote == "" {
				return upTo(end)
			}
			continue
		}
		if closer != 0 && c == closer && len(sh.open) == sh.base {
			if same == 0 {
				return upTo(i)
			}
			same--
		} else if opener != '(' && opener != 0 && c == opener && len(sh.open) == sh.base {
			same++
		}
		next, done := sh.step(s, i, end, quote)
		if done {
			return upTo(i)
		}
		i = next
	}
	return upTo(end)
}

// ghWordsText returns the text of a gh call given as a list of words, as in ["gh","api"] or ("gh",["api"]): it ends
// with the bracket around the words, and a list added to it with + belongs to it. from is the gh word, i the code after it.
func ghWordsText(s string, from, i, end int, st codeState) string {
	var out strings.Builder
	args, nest := st.inArguments(), 0
	argv := s[i] == ',' && hasAt(s, skipBlank(s, i+1, true), "[") // ("gh", [words], options)
	joined := func(i int) bool {
		j := skipBlank(s, i, args)
		return hasAt(s, j, "+") || hasAt(s, j, ".concat")
	}
	for i < end {
		if q := quoteAt(s, i); q != "" {
			i = skipLiteral(s, i, end, q)
			continue
		}
		if commentAt(s, i) {
			out.WriteString(s[from:i])
			for i < end && s[i] != '\n' {
				i++
			}
			from = i
			continue
		}
		switch s[i] {
		case '(', '[', '{':
			nest++
		case ')', ']', '}':
			if nest > 0 {
				nest--
				if argv && nest == 0 && s[i] == ']' && !joined(i+1) {
					return out.String() + s[from:i]
				}
			} else if !(s[i] == ']' && joined(i+1) || s[i] == ')' && bracketJoined(s, i+1)) {
				return out.String() + s[from:i]
			} else if n := len(st.brackets); n > 0 { // ["gh", ...] + [...]
				st.brackets = st.brackets[:n-1]
				args = st.inArguments()
			}
		case ';':
			if nest == 0 {
				return out.String() + s[from:i]
			}
		}
		if nest == 0 && !args && codeStatementEnd(s, i) {
			return out.String() + s[from:i]
		}
		i++
	}
	if from > end {
		from = end
	}
	return out.String() + s[from:end]
}

// codeStatementEnd reports whether the code at i, outside any bracket, starts something other than the current call.
func codeStatementEnd(s string, i int) bool {
	switch s[i] {
	case '\n': // unless an operator before or after it continues the statement
		last := strings.TrimRight(s[:i], " \t\r\n")
		next := skipBlank(s, i, true)
		return (last == "" || strings.IndexByte("\\+,.", last[len(last)-1]) < 0) &&
			(next >= len(s) || strings.IndexByte("+,.", s[next]) < 0)
	case '&', '|', '#':
		return true
	}
	if !boundary(s, i) {
		return false
	}
	for _, w := range []string{"and", "or", "if", "unless"} {
		if hasAt(s, i, w) && boundary(s, i+len(w)) {
			return true
		}
	}
	return false
}

// ghAPICallWrites reports whether the single gh call c is an api call with a write method, or with a body and no GET,
// wherever the method stands.
func ghAPICallWrites(c string) bool {
	if !ghAPICall(c) && !matchInlineGhAPIBody(c) {
		return false
	}
	return matchInlineGhMethod(c, "POST", "PUT", "PATCH", "DELETE") || bodyFlagIn(c) && !matchInlineGhGet(c)
}

// ghCallWords is how many `gh` words one call may hold, its own and those in an endpoint or a value. The bound keeps
// the scan of a long text linear.
const ghCallWords = 8

// inlineGhAPIBody ports inline_gh_api_body (T-0881): the text is cut at each `gh` word, so a GET on another gh call
// exempts nothing. T-0994 adds a second look at the call alone, so a GET in later code exempts nothing either.
func inlineGhAPIBody(s string) bool {
	var starts []int
	for i := 0; i+2 <= len(s); i++ {
		if hasAt(s, i, "gh") && boundary(s, i) && boundary(s, i+2) {
			starts = append(starts, i)
		}
	}
	var state codeState
	prev := 0
	for k, st := range starts {
		end := len(s)
		if k+1 < len(starts) {
			end = starts[k+1]
		}
		if c := s[st:end]; matchInlineGhAPIBody(c) && !matchInlineGhGet(c) {
			return true
		}
		state.advance(s, prev, st)
		prev = st
		end = len(s)
		if k+ghCallWords < len(starts) {
			end = starts[k+ghCallWords]
		}
		if ghAPICallWrites(ghCallText(s, st, end, state)) {
			return true
		}
	}
	return false
}

// interpInlinePush is a port of Analyzer.interp_inline_push.
func (a *Analyzer) interpInlinePush(name string, rest []string) error {
	if !inlineCodeInterp(name) {
		return nil
	}
	iname := name
	if !strings.HasSuffix(name, "\n") { // a trailing newline keeps the unknown-options parse, which scans more words
		iname = inlineInterpFamily(name)
	}
	_, ci, unknown := InterpArgs(iname, rest)
	looksLikeCode := func(x string) bool { return hasSpace(x) || strings.ContainsAny(x, "\"'();") }
	var texts []string
	if unknown { // cannot tell which word is the code: look at every code-looking word
		for _, x := range rest {
			if looksLikeCode(x) {
				texts = append(texts, x)
			}
		}
	} else if ci >= 0 {
		texts = []string{rest[ci]}
	}
	// attached code (`perl -e'CODE'`, `node --eval=CODE`) is not a separate word: scan option words that look like code
	for _, x := range rest {
		if strings.HasPrefix(x, "-") && looksLikeCode(x) {
			texts = append(texts, x)
		}
	}
	for _, t := range texts {
		if err := a.scanInlineText(name, t, "inline code"); err != nil {
			return err
		}
	}
	return nil
}

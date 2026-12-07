package guard

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"factory/go/internal/shlex"
)

// PublicBlock is worker-guard.py:PublicBlock, the owner-terms / public-text refusal.
type PublicBlock struct{ Msg string }

func (b *PublicBlock) Error() string { return b.Msg }

// Port of worker-guard.py:terms_bash and its helpers (T-0600): a Bash command that would read the owner-terms
// file. The source of the terms path here is the exported terms-file variable (spawn exports the configured path to
// every worker); Python also reads the `scrub_terms_file` key of the factory DB, which Go reads from the guard export
// (termsPaths below; no sqlite).

const (
	termsVar = "SCRUB_TERMS_FILE"
	termsWhy = "the owner-terms file may only be read by ci/scrub_scan.py and ci/public_text_guard.py (run them with " +
		"SCRUB_TERMS_FILE as spawn exported it); ask your lead if you need a scan"
)

const (
	rxWord  = `\p{L}\p{N}_`
	rxSpace = `\t-\r\x1c-\x20\x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}`
)

var (
	reTermsScanner = regexp.MustCompile(`(?:^|/)ci/(?:scrub_scan|public_text_guard)\.py\n?\z`)
	reTermsBrace   = regexp.MustCompile(`\{[^{}` + rxSpace + `]*,[^{}` + rxSpace + `]*\}|\{[` + rxWord + `]+\.\.[` + rxWord + `]+\}`)
	reTermsFds     = regexp.MustCompile(`(?:\p{Nd}*>&\p{Nd}*-?|&>)`)
	reTermsSubst   = regexp.MustCompile("\\$\\(|[`()]")
	reTermsSubst2  = regexp.MustCompile("\\$\\(|[`()'\"\\\\]")
	reRecFlag      = regexp.MustCompile(`^(?:-[A-Za-z]*[rRa][A-Za-z]*|--recursive|--dereference-recursive|--archive)\n?$`)
	reTermsSegBad  = regexp.MustCompile("`|\\$\\(|<")

	termsRecursive = set("rg", "find", "tar", "bsdtar", "zip", "rsync", "ag", "ack")
	termsGreps     = set("grep", "egrep", "fgrep", "cp", "scp")
	termsWrappers  = set("env", "command", "nice", "time", "nohup", "xargs", "heavy")
	termsShells    = set("bash", "sh", "zsh", "dash", "ksh")

	termsBraceHeads        = set("grep", "egrep", "rg", "jq", "gh", "git", "awk", "sed", "sort", "head", "tail", "cut", "wc", "uniq")
	termsBraceGit          = set("diff", "log", "show") // T-1617: read-only first stages; none of their words is blanked
	reTermsBraceGrepFlags  = regexp.MustCompile(`-[EFGHIPRUZachilnoqrsvwxz]+`)
	reTermsBraceEgrepFlags = regexp.MustCompile(`-[EFGHIPRUZachilnoqrsvwxz]+`)
	reTermsBraceRgFlags    = regexp.MustCompile(`-[FHILPSUchilnopqsuvwxz]+`)
	reTermsBraceJqFlags    = regexp.MustCompile(`-[CMRSaceJjnrst]+`)

	// T-1617 (TERMS_AWK_UNSAFE, TERMS_SED_*, TERMS_HEREDOC in worker-guard.py)
	reTermsAwkUnsafe     = regexp.MustCompile(`system|getline|ARGV|ARGC|ENVIRON|@|>|\|`)
	reTermsSedFlags      = regexp.MustCompile(`\A-[nErsuz]+\z`)
	reTermsSedPlain      = regexp.MustCompile(`\A(?:(?:[0-9]+|\$)?(?:,(?:[0-9]+|\$))?[pdq]|/(?:[^/\\\n]|\\.)*/[pd])\z`)
	reTermsSedSubstFlags = regexp.MustCompile(`\A[gpI0-9]*\z`)
	reTermsHeredoc       = regexp.MustCompile("(?s)\\A[ \\t]*factory((?:[ \\t]+(?:[A-Za-z0-9_@%+=:,./-]+|'[^'\\n]*'|\"[^\"\\n$`\\\\]*\"))*)" +
		"[ \\t]*<<'([A-Za-z_][A-Za-z0-9_]*)'[ \\t]*\\n(.*)\\z")
)

const termsSedDelims = "/|#,:@!%+=~"

var termsBraceGhSub = map[string]struct{}{
	"pr|list": {}, "pr|view": {}, "pr|checks": {}, "pr|status": {}, "pr|diff": {},
	"issue|list": {}, "issue|view": {}, "issue|status": {},
	"run|list": {}, "run|view": {}, "repo|view": {},
}

// isTermsEnvAssign is TERMS_ENV_ASSIGN.match: ^[A-Za-z_]\w*=
func isTermsEnvAssign(s string) bool {
	if s == "" || !(s[0] == '_' || s[0] >= 'A' && s[0] <= 'Z' || s[0] >= 'a' && s[0] <= 'z') {
		return false
	}
	for _, r := range s[1:] {
		if r == '=' {
			return true
		}
		if !isWord(r) {
			return false
		}
	}
	return false
}

// pyRealpath is os.path.realpath(p) (non-strict): symlinks of the existing part resolved, the rest kept.
func pyRealpath(p string) string {
	if !strings.HasPrefix(p, "/") {
		wd, err := os.Getwd()
		if err != nil {
			wd = "/"
		}
		p = pyJoin(wd, p)
	}
	resolved := "/"
	pending := strings.Split(p, "/")
	links := 0
	for len(pending) > 0 {
		c := pending[0]
		pending = pending[1:]
		switch c {
		case "", ".":
			continue
		case "..":
			resolved = filepath.Dir(resolved)
			continue
		}
		next := pyJoin(resolved, c)
		fi, err := os.Lstat(next)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			resolved = next
			continue
		}
		if links++; links > 40 { // a loop: Python keeps the path as it stands
			return pyJoin(next, strings.Join(pending, "/"))
		}
		target, err := os.Readlink(next)
		if err != nil {
			resolved = next
			continue
		}
		if strings.HasPrefix(target, "/") {
			resolved = "/"
		}
		pending = append(strings.Split(target, "/"), pending...)
	}
	return resolved
}

// termsPaths is a port of terms_paths(cwd): every spelling of the scrub_terms_file config row (read from the guard
// export, T-0767; the DB file must exist) and of the exported terms-file variable. The error is the fail-closed
// "guard export unusable" one.
func termsPaths() (map[string]struct{}, error) {
	out := map[string]struct{}{}
	// Always read the export row and union it with the exported variable, as Python's terms_paths does: with the
	// variable set to file A and the row naming file B, both are protected. An unusable export fails closed (exit 2).
	cfgPath, err := scrubTermsFile()
	if err != nil {
		return nil, err
	}
	for _, v := range []string{cfgPath, os.Getenv(termsVar)} {
		v = strings.TrimFunc(v, pyIsSpace)
		if v != "" {
			v = expandUser(v)
			out[v] = struct{}{}
			out[pyNormpath(v)] = struct{}{}
			out[pyRealpath(v)] = struct{}{}
		}
	}
	return out, nil
}

type inode struct{ dev, ino uint64 }

// termsIDs is a port of terms_ids; ok is false where Python returns None (a spelling cannot be stat'ed).
func termsIDs(paths map[string]struct{}) (map[inode]struct{}, bool) {
	ids := map[inode]struct{}{}
	for p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			return nil, false
		}
		sys, ok := st.Sys().(*syscall.Stat_t)
		if !ok {
			return nil, false
		}
		ids[inode{uint64(sys.Dev), uint64(sys.Ino)}] = struct{}{}
	}
	return ids, true
}

// isPythonCmd is the Python hook's fullmatch of an optional directory, "python" and an optional 3 (`.` does not
// match a newline): the base name is python or python followed by 3 (py3, commands.go).
func isPythonCmd(s string) bool {
	for _, base := range []string{"python", py3} {
		if s == base {
			return true
		}
		if pre, ok := strings.CutSuffix(s, "/"+base); ok && !strings.Contains(pre, "\n") {
			return true
		}
	}
	return false
}

// termsSegmentOK is a port of terms_segment_ok.
func termsSegmentOK(seg string) bool {
	if reTermsSegBad.MatchString(seg) {
		return false
	}
	toks, err := shlex.Split(seg)
	if err != nil {
		return false
	}
	for len(toks) > 0 && (isTermsEnvAssign(toks[0]) || toks[0] == "env" || (strings.HasPrefix(toks[0], "-") && len(toks) > 1)) {
		toks = toks[1:]
	}
	if len(toks) > 0 && isPythonCmd(toks[0]) {
		toks = toks[1:]
	}
	return len(toks) > 0 && reTermsScanner.MatchString(toks[0])
}

func hasMagic(s string) bool { return strings.ContainsAny(s, "*?[") }

// pyGlob is glob.glob(pattern): a pattern without magic is returned when the path exists; Go's matcher is
// used otherwise (a superset of Python's, which skips dot files for a leading `*`: a wider match only blocks more).
func pyGlob(pattern string) []string {
	if !hasMagic(pattern) {
		if _, err := os.Lstat(pattern); err == nil {
			return []string{pattern}
		}
		return nil
	}
	m, err := filepath.Glob(strings.ReplaceAll(pattern, "[!", "[^"))
	if err != nil {
		return nil
	}
	return m
}

func baseNames(paths map[string]struct{}) map[string]struct{} {
	names := map[string]struct{}{}
	for p := range paths {
		names[pyBasename(p)] = struct{}{}
	}
	return names
}

// termsTokenHits is a port of terms_token_hits.
func termsTokenHits(tok, cwd string, paths map[string]struct{}, ids map[inode]struct{}, idsOK bool) bool {
	names := baseNames(paths)
	cands := []string{tok}
	if k := strings.IndexByte(tok, '='); k >= 0 {
		cands = append(cands, tok[k+1:])
	}
	for _, c := range cands {
		c = strings.TrimLeft(c, "<>(")
		if c == "" {
			continue
		}
		full := pyJoin(cwd, expandUser(c))
		found := pyGlob(full)
		if len(found) == 0 {
			found = []string{full}
		}
		for _, f := range found {
			real := pyRealpath(f)
			if in(paths, real) || in(names, pyBasename(real)) {
				return true
			}
			st, err := os.Stat(real)
			if err != nil {
				continue
			}
			if sys, ok := st.Sys().(*syscall.Stat_t); ok && idsOK {
				if _, hit := ids[inode{uint64(sys.Dev), uint64(sys.Ino)}]; hit {
					return true
				}
			}
		}
		if !idsOK && hasMagic(c) {
			for p := range paths {
				if fnmatchCase(pyBasename(p), pyBasename(c)) {
					return true
				}
			}
		}
	}
	return false
}

// termsRecDirflag is a port of terms_rec_dirflag.
func termsRecDirflag(toks []string) bool {
	for i, t := range toks {
		if t == "--directories=recurse" || t == "-drecurse" || (t == "recurse" && i > 0 && (toks[i-1] == "-d" || toks[i-1] == "--directories")) {
			return true
		}
	}
	return false
}

// termsRecursiveHits is a port of terms_recursive_hits.
func termsRecursiveHits(toks []string, cwd string, paths map[string]struct{}) bool {
	toks = append([]string(nil), toks...)
	xargs := false
	for len(toks) > 0 && (isTermsEnvAssign(toks[0]) || in(termsWrappers, pyBasename(toks[0]))) {
		xargs = xargs || pyBasename(toks[0]) == "xargs"
		toks = toks[1:]
	}
	if len(toks) == 0 {
		return false
	}
	name := pyBasename(toks[0])
	if !(in(termsRecursive, name) || (in(termsGreps, name) &&
		(anyOf(toks[1:], reRecFlag.MatchString) || termsRecDirflag(toks[1:])))) {
		return false
	}
	if xargs { // the paths arrive on stdin, so the target cannot be judged: fail closed
		return true
	}
	var reals []string
	for p := range paths {
		reals = append(reals, pyRealpath(p))
	}
	var targets []string
	anyPath := false
	for _, t := range toks[1:] {
		if strings.HasPrefix(t, "-") && name != "tar" {
			continue
		}
		cs := []string{t}
		if k := strings.IndexByte(t, '='); k >= 0 {
			cs = append(cs, t[k+1:])
		}
		seen := map[string]bool{}
		for _, c := range cs {
			if seen[c] {
				continue
			}
			seen[c] = true
			full := pyJoin(cwd, expandUser(c))
			found := pyGlob(full)
			if len(found) == 0 {
				found = []string{full}
			}
			for _, f := range found {
				if _, err := os.Lstat(f); err == nil {
					anyPath = true
					targets = append(targets, pyRealpath(f))
				}
			}
		}
	}
	if !anyPath {
		targets = append(targets, pyRealpath(cwd))
	}
	for _, t := range targets {
		for _, r := range reals {
			if strings.HasPrefix(r, strings.TrimRight(t, "/")+"/") {
				return true
			}
		}
	}
	return false
}

// termsExpand is a port of terms_expand: $VAR / ${VAR} from env, $HOME from the hook's env; unknown names stay.
func termsExpand(text string, env map[string]string) string {
	var b strings.Builder
	for i := 0; i < len(text); {
		if text[i] != '$' {
			b.WriteByte(text[i])
			i++
			continue
		}
		name, end := "", -1
		if i+1 < len(text) && text[i+1] == '{' {
			j := i + 2
			for j < len(text) && wordAt(text, j) {
				j += runeLen(text, j)
			}
			if j > i+2 && j < len(text) && text[j] == '}' {
				name, end = text[i+2:j], j+1
			}
		}
		if end < 0 {
			j := i + 1
			for j < len(text) && wordAt(text, j) {
				j += runeLen(text, j)
			}
			if j > i+1 {
				name, end = text[i+1:j], j
			}
		}
		if end < 0 {
			b.WriteByte('$')
			i++
			continue
		}
		if v, ok := env[name]; ok {
			b.WriteString(v)
		} else if v, ok := os.LookupEnv(name); ok && name == "HOME" {
			b.WriteString(v)
		} else {
			b.WriteString(text[i:end])
		}
		i = end
	}
	return b.String()
}

// termsSplit is a port of terms_split: split on ; & | and newlines outside quotes.
func termsSplit(cmd string) []string {
	var segs []string
	var cur []byte
	var quote byte
	for i := 0; i < len(cmd); {
		c := cmd[i]
		switch {
		case quote != 0:
			if c == '\\' && quote == '"' && i+1 < len(cmd) {
				cur = append(cur, c)
				i++
				c = cmd[i]
			} else if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '\\' && i+1 < len(cmd):
			cur = append(cur, c)
			i++
			c = cmd[i]
		case c == ';' || c == '&' || c == '|' || c == '\n':
			segs = append(segs, string(cur))
			cur = nil
			i++
			continue
		}
		cur = append(cur, c)
		i++
	}
	return append(segs, string(cur))
}

// termsBraceDollarEnd is TERMS_BRACE_DOLLAR.match in worker-guard.py without a regex lookahead (Go has none).
func termsBraceDollarEnd(t string, i int) int {
	if i >= len(t) || t[i] != '$' {
		return -1
	}
	j := i + 1
	if j >= len(t) {
		return -1
	}
	c := t[j]
	if c != '_' && (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') {
		return -1
	}
	j++
	for j < len(t) {
		c = t[j]
		if c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			j++
			continue
		}
		break
	}
	if j < len(t) {
		switch t[j] {
		case ' ', '\t', ';', '&', '|':
		default:
			return -1
		}
	}
	return j
}

// termsBraceFlagRe is TERMS_BRACE_FLAGS[head] in worker-guard.py.
func termsBraceFlagRe(head string) *regexp.Regexp {
	switch head {
	case "grep":
		return reTermsBraceGrepFlags
	case "egrep":
		return reTermsBraceEgrepFlags
	case "rg":
		return reTermsBraceRgFlags
	case "jq":
		return reTermsBraceJqFlags
	}
	return nil
}

// termsBraceFlagWord is Python TERMS_BRACE_FLAGS[head].fullmatch(s).
func termsBraceFlagWord(re *regexp.Regexp, s string) bool {
	if re == nil || s == "" {
		return false
	}
	loc := re.FindStringIndex(s)
	return loc != nil && loc[0] == 0 && loc[1] == len(s)
}

// termsAwkSafe is terms_awk_safe: a single-quoted awk program with no way to run a command or to name a file.
func termsAwkSafe(prog string) bool {
	return !reTermsAwkUnsafe.MatchString(strings.ReplaceAll(prog, "||", ""))
}

// termsSedSafe is terms_sed_safe: one sed command that only prints, deletes, quits or substitutes.
func termsSedSafe(prog string) bool {
	if reTermsSedPlain.MatchString(prog) {
		return true
	}
	if len(prog) < 4 || prog[0] != 's' || !strings.ContainsRune(termsSedDelims, rune(prog[1])) || prog[1] >= 0x80 {
		return false
	}
	d, seen := prog[1], 0
	for i := 2; i < len(prog); i++ {
		if prog[i] == '\\' {
			i++
			continue
		}
		if prog[i] == d {
			seen++
			if seen == 2 {
				return reTermsSedSubstFlags.MatchString(prog[i+1:])
			}
		}
	}
	return false
}

// termsHeredocView is terms_heredoc_view (T-1617): for a command that is exactly one `factory ...` line with a
// quoted-delimiter heredoc and nothing after the terminator, the brace rule reads the factory line alone.
func termsHeredocView(cmd string) string {
	m := reTermsHeredoc.FindStringSubmatch(cmd)
	if m == nil {
		return cmd
	}
	lines := strings.Split(m[3], "\n")
	end := -1
	for i, l := range lines {
		if l == m[2] {
			end = i
			break
		}
	}
	if end < 0 {
		return cmd
	}
	for _, l := range lines[end+1:] {
		if l != "" {
			return cmd
		}
	}
	return "factory" + m[1]
}

// termsBraceView is a port of worker-guard.py:terms_brace_view (T-1121): the text TERMS_BRACE is searched in at depth 0.
func termsBraceView(cmd string) string {
	t := strings.Trim(cmd, " \t\n")
	if t == "" {
		return cmd
	}
	for _, c := range t {
		if (c < 32 && c != ' ' && c != '\t') || c == 127 {
			return cmd
		}
	}
	type word struct {
		start, end, quoted int
	}
	type segWords []word

	var segs []segWords
	words := segWords{}
	ws := -1
	parts := 0
	n := len(t)

	endWord := func(at int) {
		if ws >= 0 {
			words = append(words, word{ws, at, parts})
		}
		ws, parts = -1, 0
	}

	for i := 0; i < n; {
		c := t[i]
		switch {
		case c == '\'':
			j := strings.IndexByte(t[i+1:], '\'')
			if j < 0 {
				return cmd
			}
			j += i + 1
			if ws < 0 {
				ws = i
			}
			parts++
			i = j + 1
		case c == ' ' || c == '\t':
			endWord(i)
			i++
		case c == ';' || c == '&' || c == '|':
			endWord(i)
			two := t[i:]
			if len(two) >= 2 {
				two = two[:2]
			}
			if (c == '&' && two != "&&") || two == "|&" {
				return cmd
			}
			segs = append(segs, words)
			words = segWords{}
			if two == "&&" || two == "||" {
				i += 2
			} else {
				i++
			}
		case c == '"' || c == '\\' || c == '`' || c == '(' || c == ')' || c == '{' || c == '}' || c == '#' || c == '<' || c == '>' || c > 126:
			return cmd
		case c == '$':
			end := termsBraceDollarEnd(t, i)
			if end < 0 {
				return cmd
			}
			if ws < 0 {
				ws = i
			}
			i = end
		default:
			if ws < 0 {
				ws = i
			}
			i++
		}
	}
	endWord(n)
	segs = append(segs, words)

	var blank [][2]int
	for _, words := range segs {
		if len(words) == 0 {
			return cmd
		}
		txt := make([]string, len(words))
		for i, w := range words {
			if w.quoted == 0 {
				txt[i] = t[w.start:w.end]
			}
		}
		head := txt[0]
		if head == "cd" || head == "pushd" {
			continue
		}
		if !in(termsBraceHeads, head) {
			return cmd
		}
		if head == "gh" {
			if len(txt) < 3 {
				return cmd
			}
			if _, ok := termsBraceGhSub[txt[1]+"|"+txt[2]]; !ok {
				return cmd
			}
			whole := func(k int) bool {
				w := words[k]
				return w.quoted == 1 && t[w.start] == '\'' && t[w.end-1] == '\''
			}
			for k := 1; k < len(words)-1; k++ {
				if (txt[k] == "--jq" || txt[k] == "-q" || txt[k] == "--template") && whole(k+1) {
					blank = append(blank, [2]int{words[k+1].start, words[k+1].end})
				}
			}
			continue
		}
		whole := func(k int) bool {
			w := words[k]
			return w.quoted == 1 && t[w.start] == '\'' && t[w.end-1] == '\''
		}
		if head == "git" {
			if len(txt) < 2 || !in(termsBraceGit, txt[1]) {
				return cmd
			}
			continue
		}
		if head == "awk" {
			k := 1
			for k < len(words) && t[words[k].start] == '-' {
				w := words[k]
				switch {
				case txt[k] == "-F" || txt[k] == "-v": // the value word stays in the view
					k += 2
				case w.end-w.start >= 2 && (t[w.start:w.start+2] == "-F" || t[w.start:w.start+2] == "-v"):
					k++
				default:
					return cmd
				}
			}
			if k < len(words) && whole(k) {
				if !termsAwkSafe(t[words[k].start+1 : words[k].end-1]) {
					return cmd
				}
				blank = append(blank, [2]int{words[k].start, words[k].end})
			}
			continue
		}
		if head == "sed" {
			k := 1
			for k < len(words) && txt[k] != "" && reTermsSedFlags.MatchString(txt[k]) {
				k++
			}
			if k < len(words) && txt[k] == "-e" {
				k++
			}
			// GNU sed takes options after the script too (sed 's/a/b/' -i f): any later dash or quoted word gives up
			for j := k + 1; j < len(words); j++ {
				if words[j].quoted != 0 || t[words[j].start] == '-' {
					return cmd
				}
			}
			if k < len(words) && whole(k) && termsSedSafe(t[words[k].start+1:words[k].end-1]) {
				blank = append(blank, [2]int{words[k].start, words[k].end})
			}
			continue
		}
		k := 1
		flagRe := termsBraceFlagRe(head)
		if flagRe == nil { // sort, head, tail, cut, wc, uniq: nothing is blanked
			continue
		}
		for k < len(words) && txt[k] != "" && termsBraceFlagWord(flagRe, txt[k]) {
			k++
		}
		if head != "jq" && k < len(words) && (txt[k] == "-e" || txt[k] == "--regexp") {
			k++
		}
		if k < len(words) && whole(k) && t[words[k].start+1] != '-' {
			blank = append(blank, [2]int{words[k].start, words[k].end})
		}
	}
	out := t
	for i := len(blank) - 1; i >= 0; i-- {
		a, b := blank[i][0], blank[i][1]
		out = out[:a] + "''" + out[b:]
	}
	return out
}

// TermsBash is a port of terms_bash(cmd, cwd): nil when the command does not read the owner-terms file.
func TermsBash(cmd, cwd string) error { return termsBash(cmd, cwd, map[string]string{}, 0) }

func termsBash(cmd, cwd string, env map[string]string, depth int) error {
	paths, err := termsPaths()
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return nil
	}
	ids, idsOK := termsIDs(paths)
	if cwd == "" {
		wd, err := os.Getwd()
		if err != nil {
			return blockf("cannot determine the working directory: " + err.Error())
		}
		cwd = wd
	}
	home := os.Getenv("HOME")
	if home == "" {
		home = expandUser("~")
	}
	names := map[string]struct{}{"scrub": {}, "terms": {}}
	for p := range paths {
		for _, n := range []string{pyBasename(p), pyBasename(filepath.Dir(p))} {
			if n != "" {
				names[strings.ToLower(n)] = struct{}{}
			}
		}
	}
	braceView := cmd
	if depth == 0 {
		braceView = termsBraceView(termsHeredocView(cmd))
	}
	if strings.Contains(cmd, "${!") || reTermsBrace.MatchString(braceView) {
		low := strings.ToLower(cmd)
		for n := range names {
			if strings.Contains(low, n) {
				return &PublicBlock{Msg: "variable indirection or brace expansion next to the owner-terms file is refused: " + termsWhy}
			}
		}
	}
	for _, rawSeg := range termsSplit(reTermsFds.ReplaceAllString(cmd, " ")) {
		mentions := strings.Contains(rawSeg, termsVar)
		for p := range paths {
			mentions = mentions || strings.Contains(rawSeg, p)
		}
		if mentions && !termsSegmentOK(rawSeg) {
			return &PublicBlock{Msg: "reading the owner-terms file is refused: " + termsWhy}
		}
		seg := termsExpand(rawSeg, env)
		toks, err := shlex.Split(reTermsSubst.ReplaceAllString(seg, " "))
		if err != nil { // unbalanced quote from a split inside quotes: judge the raw words instead
			toks = pyFields(reTermsSubst2.ReplaceAllString(seg, " "))
		}
		for len(toks) > 0 && toks[0] == "export" && len(toks) > 1 {
			toks = toks[1:]
		}
		for _, t := range toks { // VAR=value (also as a command prefix) feeds later expansion
			if !isTermsEnvAssign(t) {
				break
			}
			k := strings.IndexByte(t, '=')
			env[t[:k]] = expandUser(t[k+1:])
		}
		if len(toks) > 0 && (toks[0] == "cd" || toks[0] == "pushd") {
			if len(toks) > 1 {
				cwd = pyRealpath(pyJoin(cwd, expandUser(toks[1])))
			} else {
				cwd = pyRealpath(pyJoin(cwd, home))
			}
			continue
		}
		if termsSegmentOK(seg) {
			continue
		}
		core := append([]string(nil), toks...)
		for len(core) > 0 && (isTermsEnvAssign(core[0]) || (in(termsWrappers, pyBasename(core[0])) && pyBasename(core[0]) != "xargs")) {
			core = core[1:]
		}
		if len(core) > 0 && core[0] == "eval" && depth < 4 {
			if err := termsBash(strings.Join(core[1:], " "), cwd, copyEnv(env), depth+1); err != nil {
				return err
			}
		}
		if len(core) > 0 && in(termsShells, pyBasename(core[0])) && depth < 4 { // bash -c 'payload' is its own script
			for i := 1; i < len(core); i++ {
				if isShellDashC(core[i]) && i+1 < len(core) {
					if err := termsBash(core[i+1], cwd, copyEnv(env), depth+1); err != nil {
						return err
					}
					break
				}
			}
		}
		if termsRecursiveHits(toks, cwd, paths) {
			return &PublicBlock{Msg: "recursive or archive reads of the directory holding the owner-terms file are refused: " + termsWhy}
		}
		for _, t := range toks {
			if termsTokenHits(t, cwd, paths, ids, idsOK) {
				return &PublicBlock{Msg: "reading the owner-terms file is refused: " + termsWhy}
			}
		}
	}
	return nil
}

func copyEnv(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// isShellDashC is re.fullmatch(r"-[A-Za-z]*c[A-Za-z]*", t).
func isShellDashC(t string) bool { return isDashC(t) }

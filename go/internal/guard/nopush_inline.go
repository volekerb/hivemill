package guard

import "strings"

// T-0789 (worker-guard.py:interp_inline_push): NO_PUSH_ROLES may not run inline interpreter code that names `git`
// and `push` as words, or a gh write. Incomplete by design (defense in depth, string obfuscation beats it).

// inlineCodeInterp ports INLINE_CODE_INTERPS.match: ^(python[\d.]*|perl|ruby|node|nodejs)$.
func inlineCodeInterp(name string) bool {
	switch strings.TrimSuffix(name, "\n") {
	case "php", "lua", "deno", "bun":
		return false
	}
	return interpreterFull(name)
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

// ghAPICall reports whether api is the subcommand of the gh call c, with any flags before it. Like gh, it reads the
// word after `-x` or `--long` as the value of that flag.
func ghAPICall(c string) bool {
	words := strings.FieldsFunc(c[len("gh"):], func(r rune) bool {
		return isSpaceRune(r) || strings.ContainsRune("\"'`,()[]\\", r)
	})
	for i := 0; i < len(words); i++ {
		w := words[i]
		if !strings.HasPrefix(w, "-") {
			return w == "api"
		}
		if !strings.Contains(w, "=") && (len(w) == 2 || strings.HasPrefix(w, "--")) {
			i++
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

// codeState is the lexical state of inline code at one position: the open string delimiter and the bracket depth.
type codeState struct {
	quote string
	depth int
}

// advance moves the state over s[from:to].
func (st *codeState) advance(s string, from, to int) {
	for i := from; i < to; {
		if st.quote != "" {
			switch {
			case s[i] == '\\':
				i += 2
			case hasAt(s, i, st.quote):
				i += len(st.quote)
				st.quote = ""
			default:
				if s[i] == '\n' && (st.quote == `"` || st.quote == `'`) {
					st.quote = "" // a stray quote, such as an apostrophe in a comment
				}
				i++
			}
			continue
		}
		if q := quoteAt(s, i); q != "" {
			st.quote = q
			i += len(q)
			continue
		}
		switch s[i] {
		case '(', '[', '{':
			st.depth++
		case ')', ']', '}':
			st.depth--
		}
		i++
	}
}

// shellText follows a shell command that stands inside a string literal.
type shellText struct {
	quote byte // open shell quote
	nest  int  // open shell parentheses
}

// ends consumes s[i] and reports whether it ends the simple command.
func (sh *shellText) ends(s string, i int) bool {
	c := s[i]
	if sh.quote != 0 {
		if c == sh.quote {
			sh.quote = 0
		}
		return false
	}
	switch c {
	case '"', '\'', '`':
		sh.quote = c
	case '(':
		sh.nest++
	case ')':
		if sh.nest == 0 {
			return true
		}
		sh.nest--
	case '&':
		redirect := s[i-1] == '>' || s[i-1] == '<' || hasAt(s, i+1, ">")
		return sh.nest == 0 && !redirect
	case ';', '|', '\n':
		return sh.nest == 0
	case '#':
		return sh.nest == 0 && isSpaceRune(rune(s[i-1]))
	}
	return false
}

// skipBlank returns the first position from i on that holds no blank (nor a line break, when lines is set).
func skipBlank(s string, i int, lines bool) int {
	for i < len(s) && isSpaceRune(rune(s[i])) && (lines || s[i] != '\n') {
		i++
	}
	return i
}

// literalJoined reports whether the string literal that ended before i is continued: by an operator, a method call or
// an adjacent literal.
func literalJoined(s string, i int, lines bool) bool {
	i = skipBlank(s, i, lines)
	if i >= len(s) {
		return false
	}
	if strings.IndexByte("+.%\\", s[i]) >= 0 || quoteAt(s, i) != "" {
		return true
	}
	return strings.IndexByte("fFrRbBuU", s[i]) >= 0 && quoteAt(s, i+1) != ""
}

// ghCallEnd returns where the gh call that starts at i ends, at most end; st is the state of the code at i. The call is
// shell text in a string literal (it ends at a shell separator or with the literal), or a list of words, as in
// ["gh","api"] (it ends with the bracket around it). A wrong guess can only refuse more: inlineGhAPIBody keeps the
// rule that reads up to the next gh word.
func ghCallEnd(s string, i, end int, st codeState) int {
	i += len("gh")
	quote, depth := st.quote, st.depth
	// list: gh is a word of its own, a literal or a variable
	list := quote != "" && hasAt(s, i, quote) || quote == "" && hasAt(s, skipBlank(s, i, false), ",")
	bare := quote == "" && !list // shell text without a literal that we know, such as perl q(...)
	var sh shellText
	nest := 0
	for i < end {
		c := s[i]
		if quote != "" || bare {
			if quote != "" && hasAt(s, i, quote) {
				i += len(quote)
				quote = ""
				if !list && !literalJoined(s, i, depth > 0) {
					return i
				}
				continue
			}
			if c == '\\' && i+1 < end {
				e := s[i+1]
				switch {
				case list || bare:
				case e == 'n':
					if sh.quote == 0 && sh.nest == 0 {
						return i
					}
				case e == '\\': // a shell backslash: it also escapes what follows
					if i+3 < end && s[i+2] == '\\' {
						i += 2
					}
				case e == '"' || e == '\'' || e == '`':
					sh.ends(s, i+1)
				}
				i += 2
				continue
			}
			if !list && sh.ends(s, i) {
				return i
			}
			i++
			continue
		}
		if q := quoteAt(s, i); q != "" {
			quote = q
			i += len(q)
			continue
		}
		switch c {
		case '(', '[', '{':
			nest++
		case ')', ']', '}':
			if nest > 0 {
				nest--
			} else if c == ']' && hasAt(s, skipBlank(s, i+1, false), "+") {
				depth-- // ["gh", ...] + [...]
			} else {
				return i
			}
		}
		if nest == 0 {
			if c == ';' || c == ',' && !list {
				return i
			}
			if depth <= 0 && codeStatementEnd(s, i) {
				return i
			}
		}
		i++
	}
	return end
}

// codeStatementEnd reports whether the code at i, outside any bracket, starts something other than the current call.
func codeStatementEnd(s string, i int) bool {
	switch s[i] {
	case '\n':
		return s[i-1] != '\\'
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
		if ghAPICallWrites(s[st:ghCallEnd(s, st, end, state)]) {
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
	if name == "nodejs" {
		iname = "node"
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

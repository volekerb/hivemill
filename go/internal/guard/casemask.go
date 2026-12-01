package guard

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// T-2223: the pattern list of a `case W in` arm (`*)`, `--a|--b)`) is data to bash, yet the analyzer's lexer reads
// a pattern on its own line as a command word, and in worker mode the glob `*` matched doas. MaskCasePatterns blanks
// those pattern lists before the lexer runs. It is a small bash scanner that follows quotes, escapes, comments,
// heredocs, $( ), ${ }, $(( )), $[ ], backquotes and [[ ]] the way bash does. It masks a pattern list only when the
// whole text scans cleanly; anything it does not model (an unbalanced paren, ;; outside an arm, an esac bash might
// read in an odd place, extglob, a case inside an opaque region) leaves the text as it was, so the guard never sees
// less than before. A pattern list holding $ or a backquote is never masked: its expansions run.
// worker-guard.py:mask_case_patterns is the same scanner.

type caseScan struct {
	r       []rune
	i       int
	spans   [][2]int
	pending []caseHeredoc
	depth   int
}

// caseMaxDepth caps the nesting of lists, double quotes, $ expansions and arrays, the scan's recursive paths; past it the
// scan gives up, as worker-guard.py does at the same depth. It also bounds the work per char.
const caseMaxDepth = 64

// enter counts one nesting level and reports whether it is within caseMaxDepth; leave undoes it.
func (s *caseScan) enter() bool {
	s.depth++
	return s.depth <= caseMaxDepth
}

func (s *caseScan) leave() { s.depth-- }

type caseHeredoc struct {
	delim string
	strip bool
}

// MaskCasePatterns returns text with every case pattern list replaced by spaces (newlines kept) and its closing ) by
// a ;, or text unchanged
// when the scan does not complete.
func MaskCasePatterns(text string) string {
	// invalid UTF-8 would come back from []rune as U+FFFD and change text outside the spans
	if !strings.Contains(text, "case") || !strings.Contains(text, "esac") || !utf8.ValidString(text) {
		return text
	}
	s := &caseScan{r: []rune(text)}
	if !s.list(0) || s.i != len(s.r) || len(s.pending) > 0 || len(s.spans) == 0 {
		return text
	}
	for _, sp := range s.spans {
		// a backslash-newline joins lines for bash; masked, its newline would stay and could end a heredoc line early
		if strings.Contains(string(s.r[sp[0]:sp[1]]), "\\\n") {
			return text
		}
	}
	out := append([]rune(nil), s.r...)
	for _, sp := range s.spans {
		for k := sp[0]; k < sp[1]; k++ {
			if out[k] != '\n' {
				out[k] = ' '
			}
		}
		// the closing ) becomes a ; so the parens around the case stay balanced: a lone ) would end a $( ) early
		out[sp[1]] = ';'
	}
	return string(out)
}

func (s *caseScan) at(k int) rune {
	if s.i+k < len(s.r) {
		return s.r[s.i+k]
	}
	return 0
}

func (s *caseScan) has(p string) bool {
	return strings.HasPrefix(string(s.r[s.i:min(len(s.r), s.i+len(p))]), p)
}

func caseMeta(c rune) bool { return strings.ContainsRune(" \t\n;&|()<>", c) }

var caseWordRe = regexp.MustCompile(`(^|[^A-Za-z0-9_])case([^A-Za-z0-9_]|$)`)

// opaqueOK reports whether the region r[from:s.i], which bash reads as one piece, holds no case word and no <<.
func (s *caseScan) opaqueOK(from int) bool {
	t := string(s.r[from:s.i])
	return !caseWordRe.MatchString(t) && !strings.Contains(t, "<<")
}

func (s *caseScan) blanks() {
	for s.i < len(s.r) {
		if c := s.r[s.i]; c == ' ' || c == '\t' {
			s.i++
		} else if c == '\\' && s.at(1) == '\n' {
			s.i += 2
		} else {
			return
		}
	}
}

// newline consumes a newline and the bodies of the heredocs started on its line.
func (s *caseScan) newline() bool {
	s.i++
	for _, h := range s.pending {
		for {
			if s.i >= len(s.r) {
				return false
			}
			e := s.i
			for e < len(s.r) && s.r[e] != '\n' {
				e++
			}
			line := string(s.r[s.i:e])
			if strings.HasSuffix(line, "\\") { // bash may join it with the next line: not modelled
				return false
			}
			if h.strip {
				line = strings.TrimLeft(line, "\t")
			}
			s.i = min(e+1, len(s.r))
			if line == h.delim {
				break
			}
		}
	}
	s.pending = nil
	return true
}

// gaps skips blanks, newlines and comments.
func (s *caseScan) gaps() bool {
	for {
		s.blanks()
		switch s.at(0) {
		case '\n':
			if !s.newline() {
				return false
			}
		case '#':
			for s.i < len(s.r) && s.r[s.i] != '\n' {
				s.i++
			}
		default:
			return true
		}
	}
}

// list scans commands up to term: 0 the end of the text, ')' a closing paren (left unconsumed), 'a' a case arm,
// which ends before ;; ;& ;;& or an esac at a command start.
func (s *caseScan) list(term rune) bool {
	if !s.enter() {
		return false
	}
	defer s.leave()
	start := true
	for {
		s.blanks()
		if s.i >= len(s.r) {
			return term == 0
		}
		c := s.at(0)
		switch {
		case c == '#':
			for s.i < len(s.r) && s.r[s.i] != '\n' {
				s.i++
			}
		case c == '\n':
			if !s.newline() {
				return false
			}
			start = true
		case c == ';':
			if s.at(1) == ';' || s.at(1) == '&' {
				return term == 'a'
			}
			s.i++
			start = true
		case c == '&' && s.at(1) == '>':
			s.i += 2
			if s.at(0) == '>' {
				s.i++
			}
			if !s.target() {
				return false
			}
			start = false
		case c == '&' || c == '|':
			s.i++
			if s.at(0) == c || (c == '|' && s.at(0) == '&') {
				s.i++
			}
			start = true
		case c == '(':
			if !start {
				return false
			}
			if s.at(1) == '(' {
				if !s.arith() {
					return false
				}
			} else if s.i++; !s.list(')') {
				return false
			} else {
				s.i++
			}
			start = false
		case c == ')':
			return term == ')'
		case c == '<' || c == '>':
			if s.at(1) == '(' { // a process substitution: a word
				s.i += 2
				if !s.sub() {
					return false
				}
				if s.i < len(s.r) && !caseMeta(s.at(0)) { // <(x)#y is one word: the rest is no comment
					if _, ok := s.word(); !ok {
						return false
					}
				}
				start = false
				continue
			}
			if !s.redirect() {
				return false
			}
			start = false
		default:
			ws := s.i
			quoted, ok := s.word()
			if !ok {
				return false
			}
			w := string(s.r[ws:s.i])
			if quoted {
				start = false
				continue
			}
			if !start {
				if w == "esac" && term == 'a' { // bash may close the case here (`[[ a ]] esac`): not modelled
					return false
				}
				if s.blanks(); s.at(0) == '(' { // name() { ...: a function definition
					s.i++
					if s.blanks(); s.at(0) != ')' {
						return false
					}
					s.i++
					start = true
				}
				continue
			}
			switch w {
			case "case":
				if !s.caseStmt() {
					return false
				}
				start = false
			case "esac":
				if term != 'a' {
					return false
				}
				s.i = ws
				return true
			case "[[":
				if !s.dbracket() {
					return false
				}
				start = false
			// time is no keyword here: after | bash reads it as a command, and `time case` then holds no pattern list
			case "then", "do", "else", "elif", "if", "while", "until", "!", "{":
			case "for", "select":
				if s.blanks(); s.has("((") {
					if !s.arith() {
						return false
					}
				}
				start = false
			case "function":
				if s.blanks(); s.i >= len(s.r) || caseMeta(s.at(0)) {
					return false
				}
				if _, ok := s.word(); !ok {
					return false
				}
				if s.blanks(); s.at(0) == '(' {
					s.i++
					if s.blanks(); s.at(0) != ')' {
						return false
					}
					s.i++
				}
			default:
				if s.blanks(); s.at(0) == '(' {
					s.i++
					if s.blanks(); s.at(0) != ')' {
						return false
					}
					s.i++
				} else {
					start = false
				}
			}
		}
	}
}

// sub scans a $( ) or <( ) body from after its open paren to after its close. Bash reads a heredoc started inside
// at the substitution's own newlines, before those of the outer line, so the outer pending list waits.
func (s *caseScan) sub() bool {
	outer := s.pending
	s.pending = nil
	if !s.list(')') || len(s.pending) > 0 {
		return false
	}
	s.pending = outer
	s.i++
	return true
}

// target reads the word after a redirect operator.
func (s *caseScan) target() bool {
	if s.blanks(); s.i >= len(s.r) || caseMeta(s.at(0)) {
		return false
	}
	_, ok := s.word()
	return ok
}

func (s *caseScan) redirect() bool {
	if s.has("<<<") {
		s.i += 3
		return s.target()
	}
	if s.has("<<") {
		s.i += 2
		strip := s.at(0) == '-'
		if strip {
			s.i++
		}
		if s.blanks(); s.i >= len(s.r) || caseMeta(s.at(0)) {
			return false
		}
		ws := s.i
		if _, ok := s.word(); !ok {
			return false
		}
		raw := string(s.r[ws:s.i])
		if strings.ContainsAny(raw, "$`") {
			return false
		}
		d := heredocWord(raw)
		if d == "" {
			return false
		}
		s.pending = append(s.pending, caseHeredoc{d, strip})
		return true
	}
	s.i++
	if c := s.at(0); c == '>' || c == '&' || c == '|' || (s.r[s.i-1] == '<' && c == '>') {
		s.i++
	}
	return s.target()
}

// heredocWord is a heredoc delimiter word after bash's quote removal: a backslash keeps its next char outside quotes,
// is plain inside single quotes, and inside double quotes escapes only $ ` " and \.
func heredocWord(raw string) string {
	var b strings.Builder
	r := []rune(raw)
	var q rune
	for k := 0; k < len(r); k++ {
		c := r[k]
		switch {
		case q == 0 && (c == '\'' || c == '"'):
			q = c
		case q != 0 && c == q:
			q = 0
		case c == '\\' && k+1 < len(r) && (q == 0 || (q == '"' && strings.ContainsRune("$`\"\\", r[k+1]))):
			k++
			b.WriteRune(r[k])
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

// caseStmt scans from after the case keyword to after its esac.
func (s *caseScan) caseStmt() bool {
	if s.blanks(); s.i >= len(s.r) || caseMeta(s.at(0)) {
		return false
	}
	if _, ok := s.word(); !ok {
		return false
	}
	if !s.gaps() {
		return false
	}
	ws := s.i
	if q, ok := s.word(); !ok || q || string(s.r[ws:s.i]) != "in" {
		return false
	}
	for {
		if !s.gaps() || s.i >= len(s.r) {
			return false
		}
		// look for esac without scanning the word: a scan and a rewind here would redo every nested case twice
		if s.has("esac") && (s.i+4 == len(s.r) || caseMeta(s.r[s.i+4])) {
			s.i += 4
			return true
		}
		ps := s.i
		if s.at(0) == '(' {
			s.i++
		}
		for {
			if s.blanks(); s.i >= len(s.r) || caseMeta(s.at(0)) {
				return false
			}
			if _, ok := s.word(); !ok {
				return false
			}
			if s.blanks(); s.at(0) == '|' {
				s.i++
				continue
			}
			if s.at(0) != ')' {
				return false
			}
			break
		}
		if strings.Contains(string(s.r[ps:s.i]), "=(") { // bash rejects it here: not modelled
			return false
		}
		if !strings.ContainsAny(string(s.r[ps:s.i]), "$`") {
			s.spans = append(s.spans, [2]int{ps, s.i})
		}
		s.i++
		if !s.list('a') {
			return false
		}
		switch {
		case s.has(";;&"):
			s.i += 3
		case s.has(";;"), s.has(";&"):
			s.i += 2
		default: // the esac at a command start
			s.i += 4
			return true
		}
	}
}

// dbracket scans from after [[ to after its ]]: ( ) < > | are plain inside.
func (s *caseScan) dbracket() bool {
	for {
		if !s.gaps() || s.i >= len(s.r) {
			return false
		}
		if s.has("]]") && (s.i+2 == len(s.r) || caseMeta(s.r[s.i+2])) {
			s.i += 2
			return true
		}
		switch c := s.at(0); {
		case c == ';':
			return false
		case caseMeta(c):
			s.i++
		default:
			if _, ok := s.word(); !ok {
				return false
			}
		}
	}
}

// opaque moves past a region bash reads as one piece, ending at the matching close; the region may not hold a case.
func (s *caseScan) opaque(open, close rune, from int) bool {
	depth := 1
	for s.i < len(s.r) {
		c := s.r[s.i]
		switch {
		case c == '\'' || c == '"' || c == '`' || (c == '\n' && len(s.pending) > 0):
			return false
		case c == '\\':
			s.i++
		case c == open:
			depth++
		case c == close:
			if depth--; depth == 0 {
				s.i++
				return s.opaqueOK(from)
			}
		}
		s.i++
	}
	return false
}

// arith skips (( ... )) or $(( ... )) from its first paren; it must close with )).
func (s *caseScan) arith() bool {
	from, depth := s.i, 0
	for s.i < len(s.r) {
		c := s.r[s.i]
		switch {
		case c == '\'' || c == '"' || c == '`' || (c == '\n' && len(s.pending) > 0):
			return false
		case c == '\\':
			s.i++
		case c == '(':
			depth++
		case c == ')':
			if depth--; depth == 1 && s.at(1) != ')' { // bash reads ( ( ... ) ... ) as subshells: not modelled
				return false
			} else if depth == 0 {
				s.i++
				return s.opaqueOK(from)
			}
		}
		s.i++
	}
	return false
}

func (s *caseScan) squote() bool {
	for s.i++; s.i < len(s.r); s.i++ {
		if s.r[s.i] == '\n' && len(s.pending) > 0 {
			return false
		}
		if s.r[s.i] == '\'' {
			s.i++
			return true
		}
	}
	return false
}

func (s *caseScan) ansi() bool { // $'...': a backslash escapes the next char, \' too
	for s.i++; s.i < len(s.r); s.i++ {
		switch s.r[s.i] {
		case '\\':
			s.i++
		case '\n':
			if len(s.pending) > 0 {
				return false
			}
		case '\'':
			s.i++
			return true
		}
	}
	return false
}

func (s *caseScan) dquote() bool {
	if !s.enter() {
		return false
	}
	defer s.leave()
	for s.i++; s.i < len(s.r); {
		switch c := s.r[s.i]; {
		case c == '"':
			s.i++
			return true
		case c == '\n' && len(s.pending) > 0:
			return false
		case c == '\\':
			s.i += 2
		case c == '`':
			if !s.backquote() {
				return false
			}
		case c == '$' && (s.at(1) == '(' || s.at(1) == '{' || s.at(1) == '['):
			if !s.dollar() {
				return false
			}
		default:
			s.i++
		}
	}
	return false
}

func (s *caseScan) backquote() bool {
	from := s.i
	for s.i++; s.i < len(s.r); s.i++ {
		switch s.r[s.i] {
		case '\\':
			s.i++
		case '\n':
			if len(s.pending) > 0 {
				return false
			}
		case '`':
			s.i++
			return s.opaqueOK(from)
		}
	}
	return false
}

// dollar scans a $ expansion at s.i.
func (s *caseScan) dollar() bool {
	if !s.enter() {
		return false
	}
	defer s.leave()
	switch {
	case s.has("$(("):
		s.i++
		return s.arith()
	case s.has("$("):
		s.i += 2
		return s.sub()
	case s.has("${"):
		from := s.i
		if c := s.at(2); c == ' ' || c == '\t' || c == '\n' || c == '|' { // ${ cmd; } runs commands: not modelled
			return false
		}
		s.i += 2
		depth := 1
		for s.i < len(s.r) {
			switch c := s.r[s.i]; {
			case c == '$' && s.at(1) == '\'':
				// $'\r': bash reads it as $'...' or as '...' here; both end at the next ' unless a \' comes first
				e := s.i + 2
				for e < len(s.r) && s.r[e] != '\'' && s.r[e] != '\n' {
					e++
				}
				if e >= len(s.r) || s.r[e] != '\'' || s.r[e-1] == '\\' {
					return false
				}
				s.i = e + 1
			case c == '\'' || (c == '\n' && len(s.pending) > 0):
				return false
			case c == '\\':
				s.i += 2
			case c == '"':
				if !s.dquote() {
					return false
				}
			case c == '`':
				if !s.backquote() {
					return false
				}
			case c == '$' && (s.at(1) == '(' || s.at(1) == '{' || s.at(1) == '['):
				if s.at(1) == '{' {
					depth++
					s.i += 2
				} else if !s.dollar() {
					return false
				}
			case c == '}':
				s.i++
				if depth--; depth == 0 {
					return s.opaqueOK(from)
				}
			default:
				s.i++
			}
		}
		return false
	case s.has("$["):
		from := s.i
		s.i += 2
		return s.opaque('[', ']', from)
	case s.has("$'"):
		s.i++
		return s.ansi()
	case s.has("$\""):
		s.i++
		return s.dquote()
	}
	s.i++
	return true
}

// word scans one shell word; quoted is true when it holds a quote, an escape or an expansion.
func (s *caseScan) word() (quoted bool, ok bool) {
	ws := s.i
	for s.i < len(s.r) && !caseMeta(s.r[s.i]) {
		c := s.r[s.i]
		switch {
		case c == '\\':
			quoted = true
			if s.at(1) == '\n' && len(s.pending) > 0 {
				return quoted, false
			}
			s.i += 2
		case c == '\'':
			quoted = true
			if !s.squote() {
				return quoted, false
			}
		case c == '"':
			quoted = true
			if !s.dquote() {
				return quoted, false
			}
		case c == '`':
			quoted = true
			if !s.backquote() {
				return quoted, false
			}
		case c == '$':
			quoted = true
			if !s.dollar() {
				return quoted, false
			}
		case c == '=' && s.at(1) == '(': // name=( ... ): an array assignment
			if !s.array() {
				return quoted, false
			}
		case strings.ContainsRune("@!?*+", c) && s.at(1) == '(': // extglob
			return quoted, false
		default:
			s.i++
		}
	}
	if s.i > len(s.r) {
		s.i = len(s.r)
		return quoted, false
	}
	return quoted, s.i > ws
}

// array scans an array assignment's ( ... ) from its =; its words may nest arrays, so it counts a depth level.
func (s *caseScan) array() bool {
	if !s.enter() {
		return false
	}
	defer s.leave()
	for s.i += 2; ; {
		if !s.gaps() || s.i >= len(s.r) {
			return false
		}
		if s.at(0) == ')' {
			s.i++
			return true
		}
		if caseMeta(s.at(0)) {
			return false
		}
		if _, ok := s.word(); !ok {
			return false
		}
	}
}

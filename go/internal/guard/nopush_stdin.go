package guard

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// T-0882 (worker-guard.py:stdin_program, stdin_scan): NO_PUSH_ROLES may not feed an interpreter program on stdin
// (heredoc, here-string, echo/printf pipe, cat heredoc pipe) that launches git push or a gh write, or (python)
// extracts an archive.

// stdinChannel is worker-guard.py:Analyzer.cmd's stdin= tuple: piped flag, here-string/heredoc bodies, echo|printf|cat literal.
// proc is set when stdin (the command's own or an enclosing group's) is a process substitution: its content is not
// attached, so an interpreter reading its program from stdin is refused (T-2493).
type stdinChannel struct {
	piped bool
	hs    []string
	pipe  string
	proc  bool
	group []string // T-2493: the part of hs inherited from enclosing groups (uvCheck forwards only this part)
}

// groupIn is the stdin a command inherits from the command groups around it (T-2493): the heredoc, here-string and
// echo|printf|cat pipe texts of each enclosing { }, ( ), while/until/for/select … done, if … fi or case … esac, and
// whether one of them reads a process substitution.
type groupIn struct {
	texts []string
	proc  bool
}

// Paren events script() records on the command a piece ended: a subshell opens after it, an input or output process
// substitution opens after it, or a subshell or process substitution closes with it.
const (
	parenSub  = '('
	parenProc = 'p'
	parenOut  = 'o' // an output process substitution, `>(…)` (T-2540)
	parenEnd  = ')'
)

// groupCloser maps each group opener word to the word that closes it.
var groupCloser = map[string]string{"{": "}", "while": "done", "until": "done", "for": "done", "select": "done",
	"if": "fi", "case": "esac"}

var groupClosers = set("}", "done", "fi", "esac")

// maxGroupStdinWork bounds the copies groupStdin makes of group stdin texts (T-2540): every command a group encloses
// gets its own list, so deeply nested redirected groups would otherwise cost time and memory quadratic in the input.
// A script past the bound is refused.
const maxGroupStdinWork = 1 << 16

// groupStdin attaches the stdin of each enclosing command group to the commands inside it (T-2493). A group's stdin
// is what redirects its closing word or paren (heredoc, here-string, `< <(…)`) plus the pipe into its opening
// command. It only adds stdin to scan; it never removes a command's own. When the openers and closers do not pair up
// (a construct this walk does not model), every group stdin in the script is attached to every command: fail closed.
// A quoted or escaped group word is a plain word, as in the shell (T-2540). An interpreter inside an output process
// substitution reads a stream that cannot be attached, so it is marked proc (T-2540). An inherited process
// substitution does not reach a command or group whose own stdin is a heredoc or here-string and that has no other
// input redirect, unless the script redirects a numbered or named descriptor (fdRedir): then nothing is dropped.
// It returns the stdin per command, the union of every group stdin, and false when the work bound is exceeded.
func groupStdin(cmds []pcmd, trail map[int]byte, procIn, otherIn map[int]bool, hds map[int][]string, fdRedir,
	inhProc bool, pipeSrc func(int) string) (map[int]*groupIn, groupIn, bool) {
	type open struct {
		start, outer int
		closer       string // "}", "done", "fi", "esac", or ")" for a subshell or process substitution
		proc, out    bool   // a process substitution; out: an output one, `>(…)`
	}
	var stack []open
	out := map[int]*groupIn{}
	var all []groupIn // every group stdin, for the unbalanced case
	balanced := true
	work := 0
	// ownIn is whether cmds[h] reads only its own heredoc or here-string: an inherited process substitution is masked
	// A command whose words or program text name a descriptor path (`/dev/fd/63`, `/proc/self/fd/0`) may open the
	// outer descriptor itself: never shielded (T-2540).
	ownIn := func(h int) bool {
		return !fdRedir && h < len(cmds) && (len(cmds[h].hs) > 0 || len(hds[h]) > 0) && !otherIn[h] && !procIn[h] &&
			!namesFdPath(cmds[h].words) && !namesFdPath(cmds[h].hs) && !namesFdPath(hds[h])
	}
	shield := map[int]bool{}
	for n := range cmds {
		if ownIn(n) {
			shield[n] = true
		}
	}
	add := func(from, to int, g groupIn, masked bool) {
		for m := from; m <= to && m < len(cmds); m++ {
			work += 1 + len(g.texts)
			if work > maxGroupStdinWork {
				return
			}
			o := out[m]
			if o == nil {
				o = &groupIn{}
				out[m] = o
			}
			o.texts = append(o.texts, g.texts...)
			// a command with an input redirect of its own may read the outer descriptor (`< /dev/fd/63`): never shielded
			o.proc = o.proc || (g.proc && !(masked && shield[m] && !otherIn[m] && !procIn[m]))
		}
	}
	// pop closes the top frame with closer at cmds[end]; holder is the command its redirects landed on.
	pop := func(closer string, end, holder int) {
		var g groupIn
		if holder < len(cmds) {
			g.texts = append(append(g.texts, cmds[holder].hs...), hds[holder]...)
			g.proc = procIn[holder]
		}
		if len(stack) == 0 {
			balanced = false
			all = append(all, g)
			return
		}
		o := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if o.closer != closer {
			balanced = false
		}
		if o.proc {
			// the holder's redirects belong to the command around the substitution: kept for the fallback (T-2540)
			if len(g.texts) > 0 || g.proc {
				all = append(all, g)
			}
			if o.out {
				og := groupIn{proc: true}
				all = append(all, og)
				add(o.start, end, og, true)
			}
			return
		}
		if o.outer >= 0 && o.outer < len(cmds) && cmds[o.outer].piped {
			if p := pipeSrc(o.outer); p != "" {
				g.texts = append(g.texts, p)
			}
		}
		if len(g.texts) == 0 && !g.proc {
			return
		}
		all = append(all, g)
		add(o.start, end, g, true)
		if ownIn(holder) {
			for m := o.start; m <= end && m < len(cmds); m++ {
				work++
				shield[m] = true
			}
		}
	}
	// startOf is where a frame opened by cmds[n] begins: the commands of an unquoted command substitution in cmds[n]
	// come before it (T-2540).
	startOf := func(n int) int {
		if f := cmds[n].from; f > 0 && f-1 < n {
			return f - 1
		}
		return n
	}
	for n, c := range cmds {
		k := 0
		for k < len(c.words) && in(groupClosers, c.words[k]) && !c.qw[k] {
			pop(c.words[k], n, n)
			k++
		}
		for ; k < len(c.words); k++ {
			w := c.words[k]
			if c.qw[k] {
				break // a quoted or escaped word is never a reserved word (T-2540)
			}
			if cl, ok := groupCloser[w]; ok {
				stack = append(stack, open{start: startOf(n), outer: n, closer: cl})
				if w == "for" || w == "select" || w == "case" {
					break // the next words are a name and a list, not a command
				}
				continue
			}
			if w == "function" || w == "coproc" {
				if k+1 < len(c.words) && (c.words[k+1] != "{" || c.qw[k+1]) {
					k++ // the name; its body `{` comes next
				}
				continue
			}
			if !in(Reserved, w) {
				break
			}
		}
		inCase := len(stack) > 0 && stack[len(stack)-1].closer == "esac"
		switch trail[n] {
		case parenSub:
			if !inCase { // `(` before a case pattern
				stack = append(stack, open{start: n + 1, outer: n, closer: ")"})
			} else if n < len(cmds) && cmds[n].piped {
				// a subshell piped into inside a case branch is not tracked as a frame: its pipe text goes everywhere
				if p := pipeSrc(n); p != "" {
					balanced = false
					all = append(all, groupIn{texts: []string{p}})
				}
			}
		case parenProc, parenOut:
			stack = append(stack, open{start: n + 1, outer: -1, closer: ")", proc: true, out: trail[n] == parenOut})
		case parenEnd:
			if !inCase {
				pop(")", n, n+1)
			} else if h := n + 1; h < len(cmds) && (len(cmds[h].hs) > 0 || len(hds[h]) > 0 || procIn[h]) {
				// a case pattern `)` and a subshell `)` inside a branch look alike: stdin after one goes everywhere
				balanced = false
				all = append(all, groupIn{texts: append(append([]string{}, cmds[h].hs...), hds[h]...), proc: procIn[h]})
			}
		}
		if work > maxGroupStdinWork {
			return nil, groupIn{}, false
		}
	}
	if len(stack) > 0 {
		balanced = false
	}
	if inhProc { // T-2540: an inherited process substitution is an outer frame around the whole script
		if balanced {
			add(0, len(cmds)-1, groupIn{proc: true}, true)
		} else {
			all = append(all, groupIn{proc: true})
		}
	}
	if !balanced {
		for _, g := range all {
			add(0, len(cmds)-1, g, false)
		}
	}
	var union groupIn
	for _, g := range all {
		union.texts = append(union.texts, g.texts...)
		union.proc = union.proc || g.proc
	}
	if work > maxGroupStdinWork || len(union.texts) > maxGroupStdinWork {
		return nil, groupIn{}, false
	}
	return out, union, true
}

func (a *Analyzer) activeStdin(stdin *stdinChannel, piped bool, hstrs []string) stdinChannel {
	if stdin != nil {
		return *stdin
	}
	return stdinChannel{piped: piped, hs: hstrs, pipe: a.pipeSrc}
}

// stdinProgram is a port of Analyzer.stdin_program.
func stdinProgram(name string, rest []string) bool {
	if !inlineCodeInterp(name) {
		return false
	}
	iname := name
	if strings.HasPrefix(name, "nodejs") {
		iname = "node"
	}
	if !strings.HasSuffix(name, "\n") { // pypy and jruby take python and ruby options (T-2522)
		iname = inlineInterpFamily(name)
	}
	si, ci, unknown := InterpArgs(iname, rest)
	if unknown {
		return true
	}
	if ci >= 0 {
		return false
	}
	if si >= 0 && rePTStdinPath.MatchString(ptNormpath(rest[si])) {
		return true
	}
	return si < 0 || rest[si] == "-" || rePTStdinPath.MatchString(ptNormpath(rest[si]))
}

// scanInlineText is a port of Analyzer.scan_inline_text (T-0789 / T-0882).
func (a *Analyzer) scanInlineText(name, t, what string) error {
	if hasWordToken(t, "git") && hasWordToken(t, "push") {
		return blockf(name + " " + what + " that runs `git push` (no-push roles never push; ask your lead)")
	}
	if matchInlineGhWrite(t) || inlineGhAPIBody(t) {
		return blockf(name + " " + what + " that runs a gh write (pr merge/create, repo, api with a write method or body, release write); " +
			"no-push roles never write to GitHub; ask your lead")
	}
	return nil
}

// stdinExtractArchive matches worker-guard.py stdin_scan's re.search(r"extractall|extract\s*\(|unpack_archive", text).
func stdinExtractArchive(text string) bool {
	if strings.Contains(text, "extractall") || strings.Contains(text, "unpack_archive") {
		return true
	}
	const needle = "extract"
	for i := 0; i <= len(text)-len(needle); i++ {
		if text[i:i+len(needle)] != needle {
			continue
		}
		p := i + len(needle)
		for p < len(text) {
			r, w := utf8.DecodeRuneInString(text[p:])
			if r == '(' {
				return true
			}
			if !pyIsSpace(r) {
				break
			}
			p += w
		}
	}
	return false
}

// stdinScan is a port of Analyzer.stdin_scan.
func (a *Analyzer) stdinScan(name, text string) error {
	if err := a.scanInlineText(name, text, "stdin code"); err != nil {
		return err
	}
	if isPythonName(name) && stdinExtractArchive(text) {
		return blockf("`" + name + "` stdin code that extracts an archive cannot be bounded (it may write .git/config or hooks); " +
			"use unzip -d or tar -C")
	}
	return nil
}

// splitCloseRedirect splits a token such as `)<<`, `)<<<`, `)<` or `)>` into its closing parens and the redirect
// operator (T-2493): the tokenizer joins a run of punctuation, and script() would read the whole token as a redirect,
// losing the `)` that closes a subshell and the heredoc slot of a `<<`. Quoted punctuation words are left alone.
func splitCloseRedirect(toks []string, pwords map[string]string) []string {
	var out []string
	for _, t := range toks {
		if _, quoted := pwords[t]; !quoted && IsPunct(t) && !strings.Contains(t, "(") {
			if j := strings.IndexAny(t, "<>"); j > 0 && strings.Trim(t[:j], ")") == "" {
				out = append(out, t[:j], t[j:])
				continue
			}
		}
		out = append(out, t)
	}
	return out
}

// groupWordsQuotable are the words groupStdin reads as group syntax; quoted or escaped, the shell reads each as a
// plain word (T-2540).
var groupWordsQuotable = set("{", "}", "done", "fi", "esac", "while", "until", "for", "select", "if", "case",
	"function", "coproc", "then", "else", "elif", "do", "time", "!", "in", "(", ")", "((", "))", "<(", ">(")

// markGroupWords replaces each word that holds a quote or a backslash and whose dequoted value is a group word with a
// sentinel word (T-2540): shlex drops quote state, and groupStdin must not read `"}"` or `\{` as a group closer or
// opener. A word ends at whitespace or `();<>|&` outside quotes. Returns the text and {sentinel: value}.
func markGroupWords(text string) (string, map[string]string) {
	if !strings.ContainsAny(text, `'"\`) {
		return text, nil
	}
	sent := "__GROUP_WORD__"
	for strings.Contains(text, sent) {
		sent += "_"
	}
	isSep := func(c byte) bool {
		return c == ' ' || c == '\t' || c == '\r' || c == '\n' || strings.IndexByte(punctChars, c) >= 0
	}
	var vals map[string]string
	var out strings.Builder
	for i, n := 0, len(text); i < n; {
		if isSep(text[i]) {
			out.WriteByte(text[i])
			i++
			continue
		}
		j, q, quoted := i, byte(0), false
		var val []byte
		for j < n && (q != 0 || !isSep(text[j])) {
			c := text[j]
			switch {
			case q == '\'':
				if c == '\'' {
					q = 0
				} else {
					val = append(val, c)
				}
			case q == '"':
				if c == '"' {
					q = 0
				} else if c == '\\' && j+1 < n && strings.IndexByte("\"\\$`", text[j+1]) >= 0 {
					val = append(val, text[j+1])
					j++
				} else {
					val = append(val, c)
				}
			case c == '\'' || c == '"':
				q, quoted = c, true
			case c == '\\' && j+1 < n:
				quoted = true
				val = append(val, text[j+1])
				j++
			default:
				val = append(val, c)
			}
			j++
		}
		if q == 0 && quoted && in(groupWordsQuotable, string(val)) {
			if vals == nil {
				vals = map[string]string{}
			}
			key := sent + strconv.Itoa(len(vals)) + "__"
			vals[key] = string(val)
			out.WriteString(key)
		} else {
			out.WriteString(text[i:j])
		}
		i = j
	}
	return out.String(), vals
}

// reFdInRedirect matches an input redirect of a numbered or named descriptor (`3<`, `{fd}<<<`): the tokenizer blanks
// the descriptor, so a command's own heredoc or here-string cannot be shown to replace its stdin (T-2540).
var reFdInRedirect = regexp.MustCompile(`(?:[0-9]|\{[A-Za-z_][A-Za-z_0-9]*\})<`)

// procStdinProgram narrows stdinProgram for the process-substitution refusal (T-2540): the standard-library JSON
// formatter run as the first option (`-m json.tool`) reads its input as data, never as a program. A PYTHON* variable
// anywhere in the command (PYTHONINSPECT, PYTHONSTARTUP, ...) can turn the rest of stdin into a program: no exemption.
func procStdinProgram(name string, rest []string, text string) bool {
	if isPythonName(name) && len(rest) >= 2 && rest[0] == "-m" && rest[1] == "json.tool" && !strings.Contains(text, "PYTHON") {
		return false
	}
	return stdinProgram(name, rest)
}

// shellStdin is the stdin a shell command passes on (T-2540): its own heredocs, here-strings and echo|printf|cat pipe
// text, the stdin of its enclosing groups, and whether a process substitution feeds it. A sh -c script's commands
// inherit it, and a shell reading its script from stdin reads it.
func shellStdin(ch *stdinChannel) *groupIn {
	if ch == nil || (len(ch.hs) == 0 && ch.pipe == "" && !ch.proc) {
		return nil
	}
	texts := append([]string{}, ch.hs...)
	if ch.pipe != "" {
		texts = append(texts, ch.pipe)
	}
	return &groupIn{texts: texts, proc: ch.proc}
}

// namesFdPath is whether a text may name a descriptor path: any "fd", "stdin", "/dev" or "/proc" (fails closed).
func namesFdPath(texts []string) bool {
	for _, t := range texts {
		for _, k := range []string{"fd", "stdin", "/dev", "/proc"} {
			if strings.Contains(t, k) {
				return true
			}
		}
	}
	return false
}

// subStdin is the stdin a quoted command substitution inherits (T-2540): the group stdin of each command whose words
// hold it, and the stdin inherited by the script around it. A substitution no command word holds gets the stdin of
// every group in the script (fails closed). Nil when there is none.
func subStdin(sub string, cmds []pcmd, groups map[int]*groupIn, union groupIn, inh *groupIn) (*groupIn, error) {
	var g groupIn
	hit := false
	for n, c := range cmds {
		for _, w := range c.words {
			if strings.Contains(w, sub) {
				hit = true
				if gn := groups[n]; gn != nil {
					g.texts = append(g.texts, gn.texts...)
					g.proc = g.proc || gn.proc
				}
				break
			}
		}
		if len(g.texts) > maxGroupStdinWork {
			return nil, blockf("too much nested group stdin to scan; split the command")
		}
	}
	// shlex drops the quotes and escapes inside the holder word, so a substitution with any of them is matched
	// only by chance (perhaps by a decoy word): it gets the union too (T-2540).
	if !hit || strings.ContainsAny(sub, "\"'\\") {
		g.texts = append(g.texts, union.texts...)
		g.proc = g.proc || union.proc
	}
	if inh != nil {
		g.texts = append(g.texts, inh.texts...)
		g.proc = g.proc || inh.proc
	}
	if len(g.texts) == 0 && !g.proc {
		return nil, nil
	}
	return &g, nil
}

package guard

import (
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

// stdinAliases name the inherited stdin itself: a `<` redirect from one of them keeps the group's stdin (T-2493).
var stdinAliases = set("/dev/stdin", "/dev/fd/0", "/proc/self/fd/0")

// groupIn is the stdin a command inherits from the command groups around it (T-2493): the heredoc, here-string and
// echo|printf|cat pipe texts of each enclosing { }, ( ), while/until/for/select … done, if … fi or case … esac, and
// whether one of them reads a process substitution.
type groupIn struct {
	texts []string
	proc  bool
}

// Paren events script() records on the command a piece ended: a subshell opens after it, a process substitution
// opens after it, or a subshell or process substitution closes with it.
const (
	parenSub  = '('
	parenProc = 'p'
	parenEnd  = ')'
)

// groupCloser maps each group opener word to the word that closes it.
var groupCloser = map[string]string{"{": "}", "while": "done", "until": "done", "for": "done", "select": "done",
	"if": "fi", "case": "esac"}

var groupClosers = set("}", "done", "fi", "esac")

// groupStdin attaches the stdin of each enclosing command group to the commands inside it (T-2493). A group's stdin
// is what redirects its closing word or paren (heredoc, here-string, `< <(…)`) plus the pipe into its opening
// command. It only adds stdin to scan; it never removes a command's own. When the openers and closers do not pair up
// (a quoted `}` or `done` the tokenizer cannot tell apart, a construct this walk does not model), every group stdin
// in the script is attached to every command: fail closed.
func groupStdin(cmds []pcmd, trail map[int]byte, procIn map[int]bool, hds map[int][]string, pipeSrc func(int) string) map[int]*groupIn {
	type open struct {
		start, outer int
		closer       string // "}", "done", "fi", "esac", or ")" for a subshell or process substitution
		proc         bool
	}
	var stack []open
	out := map[int]*groupIn{}
	var all []groupIn // every group stdin, for the unbalanced case
	balanced := true
	add := func(from, to int, g groupIn) {
		for m := from; m <= to && m < len(cmds); m++ {
			o := out[m]
			if o == nil {
				o = &groupIn{}
				out[m] = o
			}
			o.texts = append(o.texts, g.texts...)
			o.proc = o.proc || g.proc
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
		add(o.start, end, g)
	}
	for n, c := range cmds {
		k := 0
		for k < len(c.words) && in(groupClosers, c.words[k]) {
			pop(c.words[k], n, n)
			k++
		}
		for ; k < len(c.words); k++ {
			w := c.words[k]
			if cl, ok := groupCloser[w]; ok {
				stack = append(stack, open{start: n, outer: n, closer: cl})
				if w == "for" || w == "select" || w == "case" {
					break // the next words are a name and a list, not a command
				}
				continue
			}
			if w == "function" || w == "coproc" {
				if k+1 < len(c.words) && c.words[k+1] != "{" {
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
		case parenProc:
			stack = append(stack, open{start: n + 1, outer: -1, closer: ")", proc: true})
		case parenEnd:
			if !inCase {
				pop(")", n, n+1)
			} else if h := n + 1; h < len(cmds) && (len(cmds[h].hs) > 0 || len(hds[h]) > 0 || procIn[h]) {
				// a case pattern `)` and a subshell `)` inside a branch look alike: stdin after one goes everywhere
				balanced = false
				all = append(all, groupIn{texts: append(append([]string{}, cmds[h].hs...), hds[h]...), proc: procIn[h]})
			}
		}
	}
	if len(stack) > 0 {
		balanced = false
	}
	if !balanced {
		for _, g := range all {
			add(0, len(cmds)-1, g)
		}
	}
	return out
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

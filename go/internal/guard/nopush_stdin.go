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
}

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

var (
	groupOpeners = set("{", "while", "until", "for", "select", "if", "case")
	groupClosers = set("}", "done", "fi", "esac")
)

// groupStdin attaches the stdin of each enclosing command group to the commands inside it (T-2493). A group's stdin
// is what redirects its closing word or paren (heredoc, here-string, `< <(…)`) plus the pipe into its opening
// command. It only adds stdin to scan; it never removes a command's own.
func groupStdin(cmds []pcmd, trail map[int]byte, procIn map[int]bool, hds map[int][]string, pipeSrc func(int) string) map[int]*groupIn {
	type open struct {
		start, outer int
		proc         bool
	}
	var stack []open
	out := map[int]*groupIn{}
	attach := func(o open, end, holder int) {
		if o.proc {
			return
		}
		var texts []string
		if holder < len(cmds) {
			texts = append(append(texts, cmds[holder].hs...), hds[holder]...)
		}
		if o.outer >= 0 && o.outer < len(cmds) && cmds[o.outer].piped {
			if p := pipeSrc(o.outer); p != "" {
				texts = append(texts, p)
			}
		}
		proc := procIn[holder]
		if len(texts) == 0 && !proc {
			return
		}
		for m := o.start; m <= end && m < len(cmds); m++ {
			g := out[m]
			if g == nil {
				g = &groupIn{}
				out[m] = g
			}
			g.texts = append(g.texts, texts...)
			g.proc = g.proc || proc
		}
	}
	pop := func(end, holder int) {
		if len(stack) == 0 {
			return
		}
		o := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		attach(o, end, holder)
	}
	for n, c := range cmds {
		k := 0
		for k < len(c.words) && in(groupClosers, c.words[k]) {
			pop(n, n)
			k++
		}
		for ; k < len(c.words); k++ {
			w := c.words[k]
			if in(groupOpeners, w) {
				stack = append(stack, open{start: n, outer: n})
				if w == "for" || w == "select" || w == "case" {
					break // the next words are a name and a list, not a command
				}
				continue
			}
			if !in(Reserved, w) {
				break
			}
		}
		switch trail[n] {
		case parenSub:
			stack = append(stack, open{start: n + 1, outer: n})
		case parenProc:
			stack = append(stack, open{start: n + 1, outer: -1, proc: true})
		case parenEnd:
			pop(n, n+1)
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

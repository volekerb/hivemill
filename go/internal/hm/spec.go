package hm

import (
	"fmt"
	"go/scanner"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"factory/go/internal/shlex"
)

// Criterion is one acceptance criterion and the proof it names.
type Criterion struct {
	ID         int    `json:"id"`
	Text       string `json:"text"`
	Kind       string `json:"kind"`  // test | cmd | flow | manual | "" (none)
	Proof      string `json:"proof"` // what follows "kind:"
	Expect     string `json:"expect,omitempty"`
	RunnerOnly bool   `json:"runner_only,omitempty"`
}

var (
	itemRe  = regexp.MustCompile(`(?m)(?:^|\s)(?:AC)?(\d+)[.)]\s+`)
	proofRe = regexp.MustCompile(`(?:^|[^\w-])(test|cmd|flow|manual):`)
)

// Criteria parses acceptance text. Numbered items (`1.`, `2)`, `AC3.`) are criteria and text before the first one is a
// preamble; without numbers each `- ` line is one; else the whole text is one criterion.
func Criteria(acceptance string) []Criterion {
	text := strings.TrimSpace(acceptance)
	if text == "" {
		return nil
	}
	type item struct {
		n    int
		body string
	}
	var items []item
	marks := itemMarks(text)
	if len(marks) > 0 {
		for i, m := range marks {
			end := len(text)
			if i+1 < len(marks) {
				end = marks[i+1][0]
			}
			n, _ := strconv.Atoi(text[m[2]:m[3]])
			items = append(items, item{n, text[m[1]:end]})
		}
	} else {
		n := 0
		for _, ln := range strings.Split(text, "\n") {
			ln = strings.TrimSpace(ln)
			if strings.HasPrefix(ln, "- ") || strings.HasPrefix(ln, "* ") {
				n++
				items = append(items, item{n, ln[2:]})
			}
		}
		if len(items) == 0 {
			items = []item{{1, text}}
		}
	}
	out := make([]Criterion, 0, len(items))
	for _, it := range items {
		body := strings.Join(strings.Fields(it.body), " ")
		c := Criterion{ID: it.n, Text: body}
		if m := proofRe.FindStringSubmatchIndex(body); m != nil {
			c.Kind = body[m[2]:m[3]]
			c.Proof = strings.TrimSpace(strings.Trim(strings.TrimSpace(body[m[1]:]), "`"))
			if c.Kind == "cmd" {
				if i := strings.LastIndex(c.Proof, "=>"); i >= 0 {
					c.Expect = strings.TrimSpace(strings.Trim(strings.TrimSpace(c.Proof[i+2:]), "`"))
					c.Proof = strings.TrimSpace(strings.Trim(strings.TrimSpace(c.Proof[:i]), "`"))
				}
			}
		}
		if c.Kind == "cmd" || c.Kind == "test" {
			c.Proof, c.RunnerOnly = strings.CutPrefix(c.Proof, "[runner] ")
		}
		out = append(out, c)
	}
	return out
}

// itemMarks finds the criterion numbers. A number at the start of a line always starts a criterion; a number inside
// a line (the inline form `1) a 2) b`) starts one only when it is the next number in sequence, so prose such as
// "(exit 3) naming" or "cache write 2000)" stays part of its criterion.
func itemMarks(text string) [][]int {
	var out [][]int
	prev := 0
	for _, m := range itemRe.FindAllStringSubmatchIndex(text, -1) {
		n, _ := strconv.Atoi(text[m[2]:m[3]])
		lead := strings.TrimSpace(text[strings.LastIndex(text[:m[2]], "\n")+1 : m[2]])
		lineStart := lead == "" || lead == "AC"
		if lineStart || len(out) == 0 || n == prev+1 {
			out = append(out, m)
			prev = n
		}
	}
	return out
}

// LintProblems says why the criteria fail the spec gate (nil = they pass).
func LintProblems(acceptance string) []string {
	crit := Criteria(acceptance)
	if len(crit) == 0 {
		return []string{"no acceptance criteria"}
	}
	var probs []string
	seen := map[int]bool{}
	for _, c := range crit {
		if seen[c.ID] {
			probs = append(probs, fmt.Sprintf("criterion %d is numbered twice", c.ID))
		}
		seen[c.ID] = true
		if _, err := c.runnerProof(); err != nil {
			probs = append(probs, fmt.Sprintf("criterion %d: %s", c.ID, err))
			continue
		}
		switch {
		case c.Kind == "":
			probs = append(probs, fmt.Sprintf("criterion %d names no proof: add test:<name>, cmd:<command> => exit N, "+
				"flow:<flow> or manual:<why only the owner can check>", c.ID))
		case c.Proof == "":
			probs = append(probs, fmt.Sprintf("criterion %d: %s: has nothing after it", c.ID, c.Kind))
		case c.Kind == "cmd" && c.Expect == "":
			probs = append(probs, fmt.Sprintf("criterion %d: cmd: needs `=> exit N`", c.ID))
		case c.Kind == "cmd" && proseExpectRe.MatchString(c.Expect):
			probs = append(probs, fmt.Sprintf("criterion %d: `=> %s` is prose and is matched literally, so it can never pass: "+
				"use `exit 0` with grep ... >/dev/null", c.ID, c.Expect))
		case c.Kind == "test" && jsTestFileProblem(c.Proof) != "":
			probs = append(probs, fmt.Sprintf("criterion %d: %s", c.ID, jsTestFileProblem(c.Proof)))
		case c.Kind == "test" && proseTestProof(c.Proof):
			probs = append(probs, fmt.Sprintf("criterion %d: test:%s has prose after the test name or file: "+
				"use cmd:<the exact test command> => exit 0", c.ID, c.Proof))
		}
	}
	return probs
}

// jsTestFileRe is a JavaScript or TypeScript test file by its name.
var jsTestFileRe = regexp.MustCompile(`\.(?:test|spec)\.[cm]?[jt]sx?$`)

// jsTestFileProblem refuses a test: proof that starts with a JavaScript or TypeScript test file ("" = it does not):
// the gate would execute the file itself (exit 126), because only the project knows its test runner.
func jsTestFileProblem(proof string) string {
	f := strings.Fields(proof)
	if len(f) == 0 {
		return ""
	}
	file, _, _ := strings.Cut(f[0], ":") // a line number or test selector: x.test.ts:12, x.test.ts::name
	file = strings.TrimRight(file, "`,.")
	if !jsTestFileRe.MatchString(file) {
		return ""
	}
	form := "cmd:pnpm --dir PKG test FILE => exit 0 (FILE is the path inside the package PKG)"
	if pkg, inner, ok := strings.Cut(file, "/src/"); ok && pkg != "" {
		form = fmt.Sprintf("cmd:pnpm --dir %s test %s => exit 0", shlex.Quote(pkg), shlex.Quote("src/"+inner))
	}
	if strings.Contains(file, "$") { // quoted or escaped, LiteralDollarProblems refuses it
		form = "cmd:<a script file that runs the package's test command on it> => exit 0"
	}
	return fmt.Sprintf("test:%s names a test file, not a command, so the gate cannot run it: "+
		"use the package's test command, such as %s", strings.TrimSpace(proof), form)
}

// proseExpectRe matches an expectation that starts with a comparison phrase: ExpectOK would match it literally.
var proseExpectRe = regexp.MustCompile(`(?i)^(?:(?:at\s+least|at\s+most|more\s+than|less\s+than|greater|fewer)\b|[<>]=?\s*\d|[<>]=\s)`)

var testIDRe = regexp.MustCompile(`^[\w./~-]+$`)

// proseTestProof reports a test: proof that cannot run: prose after a file or path, or a name TestArgv cannot resolve.
func proseTestProof(proof string) bool {
	p := strings.TrimSpace(proof)
	if f := strings.Fields(p); len(f) > 1 {
		first := f[0]
		if strings.HasPrefix(f[1], "-") {
			return false
		}
		return strings.HasSuffix(first, ".py") || strings.HasSuffix(first, ".go")
	}
	if strings.HasSuffix(p, ".py") {
		return false
	}
	return strings.HasSuffix(p, ".go") || !testIDRe.MatchString(p)
}

// RunnableTestProblems reports each test: proof that cannot run as the project test command in repo (the project
// checkout; "" = unknown, so the tests/ dir checks are skipped). It is a filing rule (task add, update and lint):
// dispatch keeps to LintProblems, so a task filed before it still runs. A proof LintProblems already refuses as prose
// is left to that message.
func RunnableTestProblems(acceptance, repo string) []string {
	var probs []string
	for _, c := range Criteria(acceptance) {
		if c.Kind != "test" || c.Proof == "" || proseTestProof(c.Proof) || jsTestFileProblem(c.Proof) != "" ||
			wholeModuleGoTest(c.Proof) {
			continue
		}
		pyTests := -1 // a checkout not on this host is unknown, not a repo without tests/
		if st, err := os.Stat(repo); repo != "" && err == nil && st.IsDir() {
			pyTests = 0
			if st, err := os.Stat(filepath.Join(repo, "tests")); err == nil && st.IsDir() {
				pyTests = 1
			}
		}
		if p := testProofProblem(c.Proof, pyTests); p != "" {
			probs = append(probs, fmt.Sprintf("criterion %d: %s", c.ID, p))
		}
	}
	return probs
}

// TestProofProblem says why the gate cannot run a test: proof in a worktree with (pyTests) or without a Python
// tests/ dir, with the cmd: form to write instead ("" = it can run). The gate rerun and the spec gate share it.
func TestProofProblem(proof string, pyTests bool) string {
	return testProofProblem(proof, map[bool]int{true: 1, false: 0}[pyTests])
}

// goTestNameRe is a bare Go test name (Test, then no lower-case letter), optionally with a /subtest.
var goTestNameRe = regexp.MustCompile(`^Test[A-Z0-9_]\w*(?:/[\w/-]+)?$`)

// proseWordRe is a plain word of a sentence (an apostrophe only inside it, as in don't), with the punctuation that
// may follow it.
var proseWordRe = regexp.MustCompile(`^[A-Za-z]+(?:'[A-Za-z]+)*[,.;:]?$`)

// testProofProblem is TestProofProblem with pyTests -1 when the tests/ dir is unknown.
func testProofProblem(proof string, pyTests int) string {
	p := strings.TrimSpace(proof)
	f := strings.Fields(p)
	if len(f) == 0 {
		return ""
	}
	if why := jsTestFileProblem(p); why != "" {
		return why
	}
	suggest := "use cmd:<the exact test command> => exit 0"
	if name := strings.TrimRight(f[0], ":,"); goTestNameRe.MatchString(name) {
		suggest = "use " + GoTestCmdForm(name)
	}
	switch {
	case len(f) == 1 && strings.HasSuffix(p, ".py"):
		return ""
	case len(f) == 1 && pyTests == 0 && goTestNameRe.MatchString(p):
		return fmt.Sprintf("test:%s is a Go test name and the repo has no Python tests/ dir, so the gate cannot run it: %s",
			p, suggest)
	case len(f) == 1 && pyTests == 0:
		return fmt.Sprintf("test:%s: no Python tests/ dir, so the gate cannot run it: "+
			"write the proof as the project's test command (test:pnpm test) or as cmd:", p)
	case len(f) == 1:
		return ""
	case goTestNameRe.MatchString(strings.TrimRight(f[0], ":,")):
		return fmt.Sprintf("test:%s starts with a Go test name, which is not a command, so the gate cannot run it: %s", p, suggest)
	case proseWords(f):
		return fmt.Sprintf("test:%s is prose, not a command, a path or a test id, so the gate cannot run it: %s", p, suggest)
	}
	if bash, err := exec.LookPath("bash"); err == nil {
		check := exec.Command(bash, "-n", "-c", p)
		check.Env = append(os.Environ(), "LC_ALL=C") // the parenthesis wording reads bash's English message
		if out, err := check.CombinedOutput(); err != nil {
			what := "is a shell syntax error"
			if strings.Contains(string(out), "unexpected token `('") || strings.Contains(string(out), "unexpected token `)'") {
				what = "has parenthesised text, a shell syntax error"
			}
			return fmt.Sprintf("test:%s %s when the gate runs it as bash -c (%s): %s",
				p, what, truncate(strings.TrimSpace(string(out)), 80), suggest)
		}
	}
	return ""
}

// proseWords reports words that read as a sentence, not a command: only plain words, with a clause-ending comma or
// at least three of them after a capitalised first word. A path, flag, assignment or quote is a command.
func proseWords(words []string) bool {
	comma := false
	for _, w := range words {
		if !proseWordRe.MatchString(w) {
			return false
		}
		comma = comma || strings.HasSuffix(w, ",")
	}
	first := words[0]
	return comma || len(words) >= 3 && len(first) > 1 && first[0] >= 'A' && first[0] <= 'Z' &&
		strings.ToLower(first[1:]) == first[1:]
}

// GoTestCmdForm is the cmd: proof that runs one Go test and checks it passed; PKG is for the author to fill in. It holds
// no dollar sign (LiteralDollarProblems): the " (" after the name, which go test -v prints before the time, keeps a
// prefix-named test (NameOther) from matching, and pipefail keeps a failing test process failed after its PASS line.
func GoTestCmdForm(name string) string {
	return fmt.Sprintf(`cmd: set -o pipefail; cd go && go test ./PKG/ -run %s -count=1 -v 2>&1 | grep -F -- "--- PASS: %s (" => exit 0`,
		name, name)
}

// DispatchProblems rejects proofs that cannot execute before a session is started,
// including tasks filed before the transport validation existed. Cost-only filing
// rules remain separate: an older full-module test proof can still run.
func DispatchProblems(acceptance string) []string {
	return append(LintProblems(acceptance), LiteralDollarProblems(acceptance)...)
}

// LiteralDollarProblems reports each cmd: proof, and each test: proof run as a shell command, that holds a literal
// dollar sign: inside single quotes, a `$` in double quotes that starts no expansion ("^Name$"), an escaped `\$`, or a
// bash-only `$'...'` / `$"..."` quote. Such a proof did not reach the gate shell as written on the worker transport
// (T-2328 failed with no proof run), so filing and dispatch both refuse it and the refusal names the
// grep -F form (GoTestCmdForm for a go test -run proof, a plain hint for others). Expansions ($HOME, "$1", $(cmd)) pass.
func LiteralDollarProblems(acceptance string) []string {
	var probs []string
	for _, c := range Criteria(acceptance) {
		shell := c.Kind == "cmd" || c.Kind == "test" && strings.ContainsAny(strings.TrimSpace(c.Proof), " \t")
		if !shell {
			continue
		}
		if proof, _ := c.runnerProof(); proof != nil {
			continue // the anchor is part of a typed argv, never a shell command
		}
		word := literalDollar(c.Proof)
		if word == "" {
			continue
		}
		fix := "match fixed text with grep -F, or move the dollar sign into a script file the proof runs"
		if name := dollarRunName(c.Proof); name != "" && runPattern(c.Proof, word) {
			fix = "anchor with grep -F instead: use " + GoTestCmdForm(name)
		}
		probs = append(probs, fmt.Sprintf("criterion %d: %s:%s has a literal dollar sign (%s), which does not reach the gate "+
			"shell as written: %s", c.ID, c.Kind, truncate(c.Proof, 80), word, fix))
	}
	return probs
}

// literalDollar returns the word of command that holds the first literal dollar sign ("" = none).
func literalDollar(command string) string {
	const none, single, double = 0, 1, 2
	type level struct{ state, parens int }
	var outer []level // the levels around each $( ... ), whose inside has its own quotes
	state, parens := none, 0
	at := -1
	for i := 0; i < len(command) && at < 0; i++ {
		c := command[i]
		next := byte(0)
		if i+1 < len(command) {
			next = command[i+1]
		}
		switch {
		case state == single && c == '\'':
			state = none
		case state == single && c == '$':
			at = i
		case state == single:
		case c == '\\' && next == '$':
			at = i
		case c == '\\':
			i++
		case state == double && c == '"':
			state = none
		case state == none && c == '\'':
			state = single
		case state == none && c == '"':
			state = double
		case state == none && c == '#' && (i == 0 || strings.IndexByte(" \t\n;&|(", command[i-1]) >= 0):
			for i < len(command) && command[i] != '\n' { // a comment: its text is no command
				i++
			}
		case c == '$' && next == '(':
			outer = append(outer, level{state, parens})
			state, parens = none, 0
			i++
		case state == none && c == '(':
			parens++
		case state == none && c == ')' && parens > 0:
			parens--
		case state == none && c == ')' && len(outer) > 0:
			state, parens = outer[len(outer)-1].state, outer[len(outer)-1].parens
			outer = outer[:len(outer)-1]
		case c == '$' && !expansionStart(next):
			at = i
		case c == '$' && strings.IndexByte("$@*#?!-", next) >= 0:
			i++ // a special parameter ($$, $?): its second byte is no new dollar sign
		}
	}
	if at < 0 {
		return ""
	}
	start := strings.LastIndexAny(command[:at], " \t\n") + 1
	end := len(command)
	if j := strings.IndexAny(command[at:], " \t\n"); j >= 0 {
		end = at + j
	}
	return command[start:end]
}

// expansionStart reports a byte after `$` that starts a parameter, command or arithmetic expansion.
func expansionStart(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("_{([@*#?!$-", c) >= 0
}

// runPattern reports whether word is the pattern of a -run flag in command (-run X or -run=X).
func runPattern(command, word string) bool {
	f := strings.Fields(command)
	for i, w := range f {
		if w == word && (strings.HasPrefix(w, "-run=") || i > 0 && f[i-1] == "-run") {
			return true
		}
	}
	return false
}

// goTestRe finds a go test command, also one with go flags before test (go -C dir test).
var goTestRe = regexp.MustCompile(`\bgo(?:\s+-\S+(?:\s+[^-\s]\S*)?)*\s+test\b`)

// dollarRunName is the Go test name a `-run` pattern of a go test command anchors, "Name" for the author to fill in
// when the pattern is no plain name, or "" when command runs no go test -run.
func dollarRunName(command string) string {
	if !goTestRe.MatchString(command) {
		return ""
	}
	f := strings.Fields(command)
	run, found := false, ""
	for i, w := range f {
		pat := ""
		switch {
		case w == "-run" && i+1 < len(f):
			pat = f[i+1]
		case strings.HasPrefix(w, "-run="):
			pat = strings.TrimPrefix(w, "-run=")
		default:
			continue
		}
		run = true
		if q := pat[:min(1, len(pat))]; q == "'" || q == `"` {
			pat = strings.SplitN(pat[1:], q, 2)[0] // the quoted pattern, without what follows its closing quote
		} else if j := strings.IndexAny(pat, "|;&)"); j >= 0 {
			pat = pat[:j]
		}
		name := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(pat, "^"), "$"), `\`)
		if !goTestNameRe.MatchString(name) || found != "" && found != name {
			return "Name" // a pattern or several tests: the author picks what to name
		}
		found = name
	}
	switch {
	case !run:
		return ""
	case found != "":
		return found
	}
	return "Name"
}

var exitRe = regexp.MustCompile(`(?i)^(?:exit\s*|rc\s*=\s*)(\d+)$`)
var numRe = regexp.MustCompile(`^-?\d+$`)

// ExpectOK checks a cmd: proof's result against its expectation: `exit N` (or `rc=N`) is the exit code, `empty` is
// no output, a bare number is the whole output (a count such as `grep -c`), anything else is text the output contains.
func ExpectOK(expect string, rc int, out string) (bool, string) {
	e := strings.TrimSpace(expect)
	if numRe.MatchString(e) {
		got := strings.TrimSpace(out)
		return got == e, fmt.Sprintf("exit %d, output %q, want %s", rc, truncate(got, 40), e)
	}
	if m := exitRe.FindStringSubmatch(e); m != nil {
		want, _ := strconv.Atoi(m[1])
		return rc == want, fmt.Sprintf("exit %d, want %d", rc, want)
	}
	switch strings.ToLower(e) {
	case "empty", "no output", "nothing":
		empty := strings.TrimSpace(out) == ""
		return empty, map[bool]string{true: "output empty", false: "output not empty"}[empty]
	}
	has := strings.Contains(out, e)
	short := e
	if len(short) > 60 {
		short = short[:60]
	}
	return has, fmt.Sprintf("exit %d, output %s %q", rc, map[bool]string{true: "has", false: "lacks"}[has], short)
}

// PinnedTextProblems reports each path the spec forbids to edit whose _test.go files assert a string that a cmd:
// criterion greps for: the task could then never pass its gate. repo is the project checkout ("" = no such check).
// It also reports a FILES list that leaves out a doc's index entry (docIndexProblems), which needs no checkout.
func PinnedTextProblems(spec, acceptance, repo string) []string {
	excluded, allowed := specPaths(spec)
	// specPaths drops what follows a negation, so "a.md (no code), docs/README.md" would lose the index
	_, listed := specPaths(negParenRe.ReplaceAllString(spec, ""))
	probs := docIndexProblems(listed)
	if repo == "" || len(excluded) == 0 {
		return probs
	}
	var greps []grepProof
	for _, c := range Criteria(acceptance) {
		if c.Kind == "cmd" {
			greps = append(greps, grepProofs(c.ID, c.Proof)...)
		}
	}
	if len(greps) == 0 {
		return probs
	}
	seen := map[string]bool{}
	for _, name := range excluded {
		dir := resolveSpecPath(repo, name)
		if dir == "" || seen[dir] {
			continue
		}
		seen[dir] = true
		if p := pinnedProblem(repo, dir, greps, allowed); p != "" {
			probs = append(probs, p)
		}
	}
	return probs
}

// docIndexProblems reports FILES entries that name a doc under docs/ without allowing docs/README.md:
// TestDocumentationIndexContracts requires every doc to be linked from that index.
func docIndexProblems(files []string) []string {
	const index = "docs/README.md"
	if anyEntry(files, index) {
		return nil
	}
	for _, f := range files {
		if strings.HasPrefix(f, "docs/") && strings.HasSuffix(f, ".md") {
			return []string{"FILES adds a doc under docs/ but not docs/README.md: TestDocumentationIndexContracts needs its index entry; add docs/README.md to FILES"}
		}
	}
	return nil
}

var (
	excludeRe  = regexp.MustCompile(`(?i)\b(?:(?:do not|don't|never|must not|may not)\s+(?:edit|change|touch|modify)|no\s+(?:edits|changes)\s+(?:to|in|under))\b`)
	passiveRe  = regexp.MustCompile(`(?i)\b(?:must|may|should)\s+not\s+be\s+(?:edited|changed|touched|modified)\b`)
	filesNoRe  = regexp.MustCompile(`(?i)(?:^|[\s(,])(?:not|never|excluding|exclude|except|no)\s`)
	negParenRe = regexp.MustCompile(`(?i)\((?:not|never|no|excluding|except)\b[^()]*\)`)
	exceptRe   = regexp.MustCompile(`(?i)\b(?:except|other than|besides|unless)\b`)
	// the list of paths and packages right before "must not be edited"
	subjectRe = regexp.MustCompile(`(?:(?:[\w.*-]+(?:/[\w.*-]*)+|\w+\s+package)(?:\s*,\s*|\s+(?:and|or)\s+|\s+))+$`)
	// after one of these words a clause names what may be edited
	allowWordRe   = regexp.MustCompile(`(?i)\b(?:outside|except|other than|besides|beyond|but|only|unless|instead)\b`)
	sentenceEndRe = regexp.MustCompile(`;|\.(?:\s|$)`)
	specPathRe    = regexp.MustCompile(`[\w.*-]+(?:/[\w.*-]*)+`)
	specPkgRe     = regexp.MustCompile(`\bpackage\s+(\w+)|\b(\w+)\s+package\b`)
)

// specPaths reads the paths a spec forbids to edit, and the paths its FILES lines list as editable.
func specPaths(spec string) (excluded, allowed []string) {
	add := func(clause string) {
		// "no non-test file in X" leaves the tests of X editable
		if strings.Contains(strings.ToLower(clause), "non-test") {
			return
		}
		excluded = append(excluded, specPathRe.FindAllString(clause, -1)...)
		for _, m := range specPkgRe.FindAllStringSubmatch(clause, -1) {
			excluded = append(excluded, m[1]+m[2])
		}
	}
	upTo := func(re *regexp.Regexp, s string) string {
		if m := re.FindStringIndex(s); m != nil {
			return s[:m[0]]
		}
		return s
	}
	var listed []string // the FILES lines without their negated parts
	for _, line := range strings.Split(spec, "\n") {
		if files, ok := strings.CutPrefix(strings.TrimSpace(line), "FILES:"); ok {
			var keep []string
			for _, clause := range sentenceEndRe.Split(files, -1) {
				if m := filesNoRe.FindStringIndex(clause); m != nil {
					add(clause[m[1]:])
				}
				keep = append(keep, upTo(excludeRe, upTo(filesNoRe, clause)))
			}
			listed = append(listed, "FILES: "+strings.Join(keep, "; "))
		}
		for _, s := range sentenceEndRe.Split(line, -1) {
			for _, m := range excludeRe.FindAllStringIndex(s, -1) {
				rest := s[m[1]:]
				// "except its tests" leaves the tests editable
				if e := exceptRe.FindStringIndex(rest); e != nil && strings.Contains(strings.ToLower(rest[e[0]:]), "test") {
					continue
				}
				add(upTo(allowWordRe, rest))
			}
			if m := passiveRe.FindStringIndex(s); m != nil {
				add(subjectRe.FindString(s[:m[0]]))
			}
		}
	}
	return excluded, DeclaredScope(&Task{Spec: strings.Join(listed, "\n")}).Files
}

// resolveSpecPath finds the directory or test file a spec names, relative to repo ("" = none).
func resolveSpecPath(repo, name string) string {
	name = strings.TrimRight(name, ".")
	if i := strings.Index(name, "*"); i >= 0 {
		name = name[:strings.LastIndex(name[:i], "/")+1]
	}
	name = path.Clean(strings.TrimSuffix(name, "..."))
	if name == "." || !filepath.IsLocal(name) {
		return ""
	}
	tries := []string{name, "go/" + name}
	if !strings.Contains(name, "/") {
		tries = append(tries, "go/internal/"+name, "go/cmd/"+name)
	}
	for _, p := range tries {
		if st, err := os.Stat(filepath.Join(repo, p)); err == nil && (st.IsDir() || strings.HasSuffix(p, "_test.go")) {
			return p
		}
	}
	return ""
}

// grepProof is one search of files that a cmd: proof makes.
type grepProof struct {
	id      int
	pattern string
	re      *regexp.Regexp
	targets []string
}

// grepProofs finds the grep, git grep and rg calls of a command that search files. A grep that reads a pipe filters
// another command's output, and -v names the lines to leave out: neither says which text the task changes.
func grepProofs(id int, command string) []grepProof {
	words, err := shlex.Script(command)
	if err != nil {
		return nil
	}
	var out []grepProof
	var cmd []string
	piped := false
	for _, w := range append(words, ";") {
		if w == "" || strings.Trim(w, "();<>|&") != "" {
			if i, j := strings.Index(w, "$("), strings.LastIndex(w, ")"); i >= 0 && j > i { // "$(grep ...)"
				out = append(out, grepProofs(id, w[i+2:j])...)
			}
			cmd = append(cmd, w)
			continue
		}
		out = append(out, parseGrep(id, cmd, piped)...)
		cmd, piped = nil, w == "|" || w == "|&"
	}
	return out
}

func parseGrep(id int, cmd []string, piped bool) []grepProof {
	for len(cmd) > 0 && (cmd[0] == "!" || cmd[0] == "{" || strings.Contains(cmd[0], "=")) {
		cmd = cmd[1:]
	}
	if len(cmd) == 0 {
		return nil
	}
	tool := path.Base(cmd[0])
	args := cmd[1:]
	gitGrep := false
	if tool == "git" {
		for len(args) > 1 && args[0] == "-C" {
			args = args[2:]
		}
		if len(args) == 0 || args[0] != "grep" {
			return nil
		}
		tool, args, gitGrep = "grep", args[1:], true
	}
	extended := tool == "egrep" || tool == "rg"
	fixed := tool == "fgrep"
	if !extended && !fixed && tool != "grep" {
		return nil
	}
	// the short flags whose value is the rest of the word, or the next word
	valued := "efmABC"
	if tool == "rg" {
		valued += "gtTrMjdE"
	}
	var patterns, rest []string
	var fold, word, whole bool
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			rest = append(rest, args[i+1:]...)
			i = len(args)
		case a == "--invert-match":
			return nil
		case a == "--fixed-strings":
			fixed = true
		case a == "--extended-regexp" || a == "--perl-regexp":
			extended = true
		case a == "--regexp" && i+1 < len(args):
			i++
			patterns = append(patterns, args[i])
		case strings.HasPrefix(a, "--regexp="):
			patterns = append(patterns, strings.TrimPrefix(a, "--regexp="))
		case a == "--glob" || a == "--type" || a == "--include" || a == "--exclude" || a == "--exclude-dir":
			i++
		case strings.HasPrefix(a, "--"):
		case len(a) > 1 && a[0] == '-':
			for j := 1; j < len(a); j++ {
				if strings.IndexByte(valued, a[j]) >= 0 {
					v := a[j+1:]
					if v == "" && i+1 < len(args) {
						i++
						v = args[i]
					}
					if a[j] == 'e' {
						patterns = append(patterns, v)
					}
					break
				}
				switch a[j] {
				case 'v':
					return nil
				case 'E', 'P':
					extended = true
				case 'F':
					fixed = true
				case 'i':
					fold = true
				case 'w':
					word = true
				case 'x':
					whole = true
				}
			}
		default:
			rest = append(rest, a)
		}
	}
	if len(patterns) == 0 && len(rest) > 0 {
		patterns, rest = rest[:1], rest[1:]
	}
	if piped && !gitGrep && len(rest) == 0 {
		return nil
	}
	var out []grepProof
	for _, p := range patterns {
		expr := p
		switch {
		case fixed:
			expr = regexp.QuoteMeta(p)
		case !extended:
			expr = basicRegexp(p)
		}
		if !fixed {
			expr = strings.NewReplacer(`\\`, `\\`, `\<`, `\b`, `\>`, `\b`).Replace(expr)
		}
		if word {
			expr = `\b(?:` + expr + `)\b`
		}
		if whole {
			expr = `^(?:` + expr + `)$`
		}
		if fold {
			expr = `(?i)` + expr
		}
		re, err := regexp.Compile(`(?m)` + expr) // grep matches line by line
		if err != nil {
			re = regexp.MustCompile(regexp.QuoteMeta(p))
		}
		out = append(out, grepProof{id, p, re, rest})
	}
	return out
}

// basicRegexp rewrites a grep basic regular expression: there `|(){}+?` are text and their escaped forms operators.
func basicRegexp(p string) string {
	const swap = "|(){}+?"
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		switch c := p[i]; {
		case c == '\\' && i+1 < len(p):
			i++
			if !strings.ContainsRune(swap, rune(p[i])) {
				b.WriteByte('\\')
			}
			b.WriteByte(p[i])
		case c == '$' && i+1 < len(p) && p[i+1:] != `\)` && !strings.HasPrefix(p[i+1:], `\|`): // text unless it ends the expression
			b.WriteString(`\$`)
		case strings.IndexByte(swap, c) >= 0:
			b.WriteByte('\\')
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// minPinned is the shortest match that counts: `0` or `.` would match nearly every string.
const minPinned = 4

type testString struct {
	line int
	text string
}

// goStrings reads the string literals of a Go file.
func goStrings(file string) []testString {
	src, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	fset := token.NewFileSet()
	f := fset.AddFile(file, fset.Base(), len(src))
	var s scanner.Scanner
	s.Init(f, src, nil, 0)
	var out []testString
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			return out
		}
		if tok == token.STRING {
			if v, err := strconv.Unquote(lit); err == nil {
				out = append(out, testString{f.Line(pos), v})
			}
		}
	}
}

// pinnedProblem searches the test files under dir for a grepped string. A file that also names a grepped file is
// reported before one that only holds the same words.
func pinnedProblem(repo, dir string, greps []grepProof, allowed []string) string {
	var weak, strong string
	_ = filepath.WalkDir(filepath.Join(repo, dir), func(file string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && file != filepath.Join(repo, dir) && (d.Name() == "testdata" || d.Name() == "vendor") {
			return fs.SkipDir // never built, so it pins nothing
		}
		if err != nil || d.IsDir() || !strings.HasSuffix(file, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(repo, file)
		slash := filepath.ToSlash(rel)
		if err != nil || anyEntry(allowed, slash) || anyEntry(allowed, strings.TrimPrefix(slash, "go/")) {
			return nil
		}
		lits := goStrings(file)
		for _, g := range greps {
			for _, l := range lits {
				if len(g.re.FindString(l.text)) < minPinned {
					continue
				}
				msg := fmt.Sprintf("criterion %d greps for %q, which %s:%d asserts, but the spec forbids editing %s: "+
					"let the spec change that test, or change the criterion", g.id, truncate(g.pattern, 60), filepath.ToSlash(rel), l.line, dir)
				if namesTarget(lits, g.targets) {
					strong = msg
					return fs.SkipAll
				}
				if weak == "" {
					weak = msg
				}
				break
			}
		}
		return nil
	})
	if strong != "" {
		return strong
	}
	return weak
}

func namesTarget(lits []testString, targets []string) bool {
	for _, t := range targets {
		if !strings.Contains(t, "/") {
			continue
		}
		for _, l := range lits {
			if strings.Contains(l.text, t) {
				return true
			}
		}
	}
	return false
}

package hm

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"factory/go/internal/guard"
)

// A PR body or session summary that admits a cmd:/test: criterion or a required check was not run is not a finished PR:
// the worker could not run it (a guard refusal, a missing tool) and wrote so instead. Such a gate fails, the run is not
// judged, and it is held for the planner with the admitted text, so the environment or the spec is fixed before a retry.

// notRunProblem starts the gate problem of a not-run admission.
const notRunProblem = "not-run: "

var (
	// notRunRe is an admission that something was not run. Group 1 is the bare "not run"/"not executed" and group 2
	// "skipped", which also describe behaviour ("the hook does not run twice", "checks are skipped for docs"), so their
	// prefix is checked (notRunDescribeRe).
	notRunRe = regexp.MustCompile(`(?i)\b(?:(not\s+(?:been\s+)?(?:run|executed))|(?:was|were)n['’]?t\s+(?:been\s+)?(?:run|executed)|` +
		`(?:has|have)(?:\s*n['’]?t|\s+not|\s+never)\s+(?:been\s+)?(?:run|executed)|failed\s+to\s+(?:run|execute)|` +
		`never\s+(?:been\s+)?(?:run|executed)|could\s*n(?:o|['’])?t\s+(?:be\s+)?(?:run|executed?)|` +
		`can(?:\s*no|['’])t\s+(?:be\s+)?(?:run|executed?)|unable\s+to\s+(?:be\s+)?(?:run|executed?)|` +
		`did\s*n(?:o|['’])t\s+(?:run|execute)|(?:was|were)(?:\s*n['’]?t|\s+not)\s+able\s+to\s+(?:run|execute)|(skipped)|` +
		`accepted\s+by\s+construction)\b`)
	// notRunDescribeRe ends a prefix that makes a bare "not run" or "skipped" a description of behaviour, in the present
	// or future tense ("does not run", "is not executed on CI", "are skipped for docs-only PRs", "will be skipped"), not an
	// admission. "had to be skipped" is past: "to" takes no "be".
	notRunDescribeRe = regexp.MustCompile(`(?i)\b(?:(?:will|would|should|must|may|might|shall|can|could|is|are)\s+(?:be(?:ing)?\s+)?|` +
		`(?:do|does|need|to|get|gets)\s+)$`)
	// fixedRe in the clause tells of a not-run that is over ("criterion 3 previously failed to run", "skipped before, now
	// runs").
	// The time word comes before the phrase, "now runs" after it. bugRe before the phrase tells of the bug a PR fixes
	// ("fixes a bug where required checks were skipped", "before this change, ... was never executed").
	fixedRe = regexp.MustCompile(`(?i)\b(?:previously|earlier|initially|formerly|originally|at\s+first)\b`)
	nowRe   = regexp.MustCompile(`(?i)\bnow\s+(?:runs?|pass(?:es)?|passed)\b`)
	bugRe   = regexp.MustCompile(`(?i)\bbug\s+where\b|\bfix(?:es|ed)?\s+(?:a|the)\s+\w+\s+where\b|\bbefore\s+this\s+(?:change|fix|pr)\b|\bused\s+to\b`)
	// manualRe names a manual: criterion without its number ("the manual criterion was not run").
	manualRe = regexp.MustCompile(`(?i)\bmanual:?\s+(?:acceptance\s+)?criteri`)
	// subCountRe is a count of skipped subtests ("12 passed, 1 skipped", "skipped 2 subtests"): with a pass in the
	// same clause it reports a test run, not a check left out.
	subCountRe = regexp.MustCompile(`(?i)(?:\b\d+\s+` + countWords + `\s+(?:were\s+)?|\bpass(?:ed|es)?\s*[,;/]\s*\d+\s+)$`)
	// otherCritRe names a criterion: a pass after a skip shows that criterion passing, not the skipped one.
	otherCritRe = regexp.MustCompile(`(?i)\bcriteri(?:on|a)\s*#?\d`)
	// zeroRe ends a prefix that makes a pass word count nothing ("0 passed").
	zeroRe          = regexp.MustCompile(`(?i)\b0\s+(?:` + countWords + `\s+)?$`)
	subCountAfterRe = regexp.MustCompile(`(?i)^\s*\d+\s+` + countWords + `\b`)
	// pendingRe follows a phrase that is still to be done ("criterion 3 not run yet"): mid-work, not an admission.
	pendingRe = regexp.MustCompile(`(?i)^\s*yet\b`)
	// reportedRe in the clause before the phrase makes it reported speech ("admits a check was not run"); condRe opens a
	// conditional clause ("if go is missing, ..."; "when a check was not run, the gate holds").
	reportedRe = regexp.MustCompile(`(?i)\b(?:admits?|admission|whether|reported)\b`)
	condRe     = regexp.MustCompile(`(?i)^\s*once\b|\b(?:if|when|unless)\b`)
	// skipAdjRe follows a "skipped" used as an adjective ("lists skipped criteria"), which names no skip.
	skipAdjRe = regexp.MustCompile(`(?i)^\s+(?:(?:required|acceptance)\s+)?(?:criteri|checks?\b|tests?\b|proofs?\b)`)
	// skipCountRe ends a prefix that makes "skipped" a count or a denial ("0 skipped", "312 tests, 0 skipped", "nothing
	// skipped", "nothing was skipped"). Only a zero counts: "criterion 3 skipped", "criteria 2, 3 skipped", "proof 3
	// skipped" and "2 tests skipped" name what was skipped.
	// A clause that opens with the denial denies whatever it names ("No required checks were skipped", "None of the
	// criteria were skipped").
	skipCountRe = regexp.MustCompile(`(?i)(?:\b(?:no|none|nothing|zero)\s+(?:` + countWords + `\s+)?|(?:^|[,(:;/|-]\s*)0\s+(?:` +
		countWords + `\s+)?|\b0\s+` + countWords + `\s+|^\s*(?:(?:no|none)\s+(?:of\s+the\s+)?(?:(?:required|acceptance)\s+)?(?:criteri\w*|checks?|tests?|proofs?)\b|` +
		`nothing\s+(?:in|from|of)\b)[^,;]*\s)(?:(?:was|were|got|been)\s+)?$`)
	// skipCountAfterRe follows "skipped" with its count ("skipped: 0", "skipped=0", "skipped 0", "skipped: none").
	skipCountAfterRe = regexp.MustCompile(`(?i)^\s*(?:[:=]\s*(?:0|none|nothing)|0)\b`)
	// notRunReasonRe follows the phrase with why it was so: a past event ("is skipped: guard refusal", "is not run: go is
	// missing"), not a description.
	notRunReasonRe = regexp.MustCompile(`(?i)^\s*(?::|because\b|due\s+to\b)`)
	// notRunSubjectRe names a criterion, a proof or a required check.
	notRunSubjectRe = regexp.MustCompile(`(?i)\b(?:acceptance\s+)?criteri(?:on|a)\s*#?(\d*(?:\s*(?:,|&|and|or)\s*#?\d+)*)|\b(?:cmd|test|flow):|\bproofs?\b|` +
		`\brequired\s+checks?\b|\bacceptance\s+(?:checks?|tests?)\b`)
	// passRe shows a check passing: inside <details> evidence a "skipped" in the same clause is not an admission.
	passRe = regexp.MustCompile(`(?i)\bpass(?:ed|es)?\b|\bexit(?:ed)?\s+(?:code\s+)?0\b|✅`)
	// okRe is a pass the criterion's own text states before a skipped word.
	okRe = regexp.MustCompile(`(?i)(?:^|[^\w-])(?:pass(?:ed|es)?|ok)(?:$|[^\w-])|\bexit(?:ed)?\s+(?:code\s+)?0\b|✅`)
	// colonRe ends the text before a walk line result: the title and its colon.
	colonRe = regexp.MustCompile(`:\s*$`)
	failRe  = regexp.MustCompile(`(?i)\b(?:fail(?:ed|s|ure)?|error(?:ed)?)\b`)
	// negatedRe ends a prefix that negates a pass word ("could not pass", "never green").
	negatedRe = regexp.MustCompile(`(?i)(?:\bnot|n['’]t|\bnever|\bno)\s+(?:\w+\s+)?$`)
	fenceRe   = regexp.MustCompile("^\\s*(?:```|~~~)")
	// expectRe is a criterion's expected result ("=> exit 0"), which is spec text, not a result.
	expectRe   = regexp.MustCompile(`=>\s*(?:exit\s*)?\d+`)
	codeSpanRe = regexp.MustCompile("`[^`]*`")
	// clauseEndRe ends a clause: a semicolon or a sentence end.
	clauseEndRe = regexp.MustCompile(`;|[.!?](?:\s|$)`)
	critNumRe   = regexp.MustCompile(`\d+`)
	walkNumRe   = regexp.MustCompile(`^\s*(?:[-*]\s*)?(?:\*\*)?(\d+)[.)](?:\*\*)?`)
	// walkTitleRe follows the number of a walk line "N. TITLE - `COMMAND` -> RESULT": group 1 is the criterion's title,
	// which is spec text ("accepted, not run"), not a result.
	walkTitleRe = regexp.MustCompile("^(.*?)\\s-\\s+`[^`]*`\\s*->")
)

const countWords = `(?:tests?|cases?|subtests?|files?|items?|checks?)`

// notRunAdmission returns the first not-run admission in the texts (the PR body, then the session summary): the check
// it names and the admitting line. check is "" when no text admits one.
func notRunAdmission(crit []Criterion, texts ...string) (check, quote string) {
	return notRunAdmissionSkip(crit, nil, texts...)
}

// notRunAdmissionSkip is notRunAdmission that goes on past an admission for which ignore (when set) is true.
func notRunAdmissionSkip(crit []Criterion, ignore func(check, quote string) bool, texts ...string) (check, quote string) {
	for _, text := range texts {
		depth, fence := 0, ""
		for _, line := range strings.Split(text, "\n") {
			// a fenced block quotes code or logs, not the worker's own report: it ends on its own marker
			if f := fenceRe.FindString(line); f != "" && (fence == "" || strings.TrimSpace(f) == fence) {
				fence = map[bool]string{true: strings.TrimSpace(f), false: ""}[fence == ""]
				continue
			}
			if fence != "" {
				continue
			}
			// a tag in backticks ("the `<details>` block") opens nothing
			low := strings.ToLower(codeSpanRe.ReplaceAllString(line, "x"))
			opens, closes := strings.Count(low, "<details"), strings.Count(low, "</details>")
			inDetails := depth > 0 || opens > 0
			depth = max(depth+opens-closes, 0)
			if c := notRunLine(crit, line, inDetails); c != "" && (ignore == nil || !ignore(c, line)) {
				return c, strings.TrimSpace(line)
			}
		}
	}
	return "", ""
}

// notRunLine is the check one line admits was not run, or "". Each clause is read on its own: the phrase and the
// criterion or check it names must share a clause.
func notRunLine(crit []Criterion, line string, inDetails bool) string {
	// a command in backticks is not prose (`go test -run X`): it is masked, keeping offsets, so clauses map to the line
	masked := codeSpanRe.ReplaceAllStringFunc(line, func(s string) string { return strings.Repeat("x", len(s)) })
	// an acceptance-walk line ("3. Not run: ...") numbers its criterion: the number is not a clause of its own
	start, walk, subjects := 0, "", masked
	if m := walkNumRe.FindStringSubmatchIndex(masked); m != nil {
		start, walk = m[1], masked[m[2]:m[3]]
		// a title that holds a " - `command`" of its own is a report on that command, not a title
		if t := walkTitleRe.FindStringSubmatchIndex(line[start:]); t != nil && !strings.Contains(line[start:start+t[3]], " - `") {
			// a line of the walk's shape is a walk line, in <details> or not; its title can still name what was not run
			inDetails = true
			masked = masked[:start] + strings.Repeat("x", t[3]) + masked[start+t[3]:]
		}
	}
	ends := clauseEndRe.FindAllStringIndex(masked[start:], -1)
	ends = append(ends, []int{len(masked) - start, len(masked) - start})
	base := start
	for i, end := range ends {
		prose, named, orig := masked[start:base+end[0]], subjects[start:base+end[0]], line[start:base+end[0]]
		first := i == 0
		start = base + end[1]
		if !admitsNotRun(prose, inDetails, walk != "") {
			continue
		}
		if c := notRunSubject(crit, walk, first, inDetails, named, orig); c != "" {
			return c
		}
	}
	return ""
}

// admitsNotRun: some not-run phrase in the clause is an admission, not a description, a skip count or passing evidence.
func admitsNotRun(prose string, inDetails, walk bool) bool {
	for _, m := range notRunRe.FindAllStringSubmatchIndex(prose, -1) {
		before := prose[:m[0]]
		if i := strings.LastIndex(before, ","); i >= 0 {
			// "When the guard refused, criterion 3 could not be run" is an admission; "312 passed, 0 skipped" a count
			before = strings.TrimLeft(before[i+1:], " \t")
		}
		switch {
		case reportedRe.MatchString(before), condRe.MatchString(before),
			pendingRe.MatchString(prose[m[1]:]) && !notRunReasonRe.MatchString(pendingRe.ReplaceAllString(prose[m[1]:], "")),
			fixedRe.MatchString(before), m[4] >= 0 && skipAdjRe.MatchString(prose[m[1]:]), nowRe.MatchString(prose[m[1]:]), bugRe.MatchString(prose[:m[0]]):
			continue
		// "does not run", "are skipped for docs", ...; but "is skipped: guard refusal" gives why, so it happened
		case (m[2] >= 0 || m[4] >= 0) && !notRunReasonRe.MatchString(prose[m[1]:]) && notRunDescribeRe.MatchString(before):
			continue
		case m[4] >= 0 && (skipCountRe.MatchString(before) || skipCountAfterRe.MatchString(prose[m[1]:])):
			continue
		case m[4] >= 0 && negatedRe.MatchString(before): // "criterion 3 was not skipped"
			continue
		case m[4] >= 0 && (subCountRe.MatchString(prose[:m[0]]) || subCountAfterRe.MatchString(prose[m[1]:])) &&
			passes(expectRe.ReplaceAllString(prose, " ")):
			continue // "criterion 3: 12 passed, 1 skipped"
		case m[4] >= 0 && walk && passedBefore(prose[:m[0]], prose[m[1]:]):
			continue // "2. TestX: pass (red CI commit skipped; ...)": the skip describes the tested behaviour
		case m[4] >= 0 && inDetails && !otherCritRe.MatchString(prose[m[1]:]) &&
			passes(expectRe.ReplaceAllString(prose[m[1]:], " ")):
			continue // passing evidence after the skip: "3. cmd: ... => 0: skipped the cache warm-up, passed"
		}
		return true
	}
	return false
}

// passedBefore: the walk line's own result (pass, passed, ok, exit 0, a check mark) opens the result after the title's
// colon and the matched word follows it inside an open parenthesis that describes behaviour, with no reason, further
// not-run phrase, other criterion, proof subject or failure word around. "criterion 3 passed, criterion 4 skipped",
// "TestA ok, proof 3 skipped" and "2. TestX: ok but half was skipped: needs network" still admit.
func passedBefore(before, after string) bool {
	before = expectRe.ReplaceAllString(before, " ")
	if notRunReasonRe.MatchString(after) || notRunRe.MatchString(after) || failRe.MatchString(after) {
		return false
	}
	for _, m := range okRe.FindAllStringIndex(before, -1) {
		if !colonRe.MatchString(before[:m[0]]) || negatedRe.MatchString(before[:m[0]]) || zeroRe.MatchString(before[:m[0]]) {
			continue
		}
		seg := before[m[1]:]
		if otherCritRe.MatchString(seg) || notRunSubjectRe.MatchString(seg) || failRe.MatchString(seg) {
			continue
		}
		if strings.Count(seg, "(") > strings.Count(seg, ")") {
			return true
		}
	}
	return false
}

// passes: the clause shows a pass that is not negated ("could not pass" is no pass).
func passes(prose string) bool {
	for _, m := range passRe.FindAllStringIndex(prose, -1) {
		if !negatedRe.MatchString(prose[:m[0]]) && !zeroRe.MatchString(prose[:m[0]]) {
			return true
		}
	}
	return false
}

// notRunSubject is the criterion or check an admitting clause names, or "". prose is the clause with code spans masked,
// orig the clause as written; walk is the number of the acceptance-walk line, which names the line's first clause and
// any clause that names a check. A manual: criterion is left to the reviewer: saying it was not run is no admission.
func notRunSubject(crit []Criterion, walk string, first, inDetails bool, prose, orig string) string {
	if walk != "" && first && inDetails { // the walk line's own criterion, before any other it names
		if c := criterionCheck(crit, walk); c != "" {
			return c
		}
	}
	var named []string // the first subject that is not a numbered criterion
	for _, m := range notRunSubjectRe.FindAllStringSubmatch(prose, -1) {
		switch {
		case m[1] == "":
			if named == nil && !(manualRe.MatchString(prose) && strings.Contains(strings.ToLower(m[0]), "criteri")) {
				named = m
			}
		default:
			for _, n := range critNumRe.FindAllString(m[1], -1) {
				if c := criterionCheck(crit, n); c != "" { // a criterion of this task, or any when they cannot be read
					return c
				}
			}
		}
	}
	// the acceptance walk sits in <details>; a numbered list elsewhere names a criterion only next to its cmd:/test:
	if walk != "" && named != nil && (inDetails || strings.HasSuffix(named[0], ":")) {
		if c := criterionCheck(crit, walk); c != "" {
			return c
		}
	}
	if c := proofNamed(crit, orig); c != "" {
		return c
	}
	if named != nil {
		return strings.ToLower(strings.Join(strings.Fields(named[0]), " "))
	}
	return ""
}

// manual: criterion n is a manual: criterion.
func manual(crit []Criterion, n string) bool {
	for _, c := range crit {
		if fmt.Sprint(c.ID) == n && c.Kind == "manual" {
			return true
		}
	}
	return false
}

// criterionCheck names criterion n, or "" when it is a manual: criterion or the task has no criterion n.
func criterionCheck(crit []Criterion, n string) string {
	for _, c := range crit {
		if fmt.Sprint(c.ID) == n {
			if c.Kind == "manual" {
				return ""
			}
			return "criterion " + n
		}
	}
	if len(crit) == 0 { // the task's criteria cannot be read: trust the number
		return "criterion " + n
	}
	return ""
}

// proofNamed is the criterion whose proof the text quotes, or "".
func proofNamed(crit []Criterion, text string) string {
	for _, c := range crit {
		if p := strings.TrimSpace(c.Proof); c.Kind != "manual" && len(p) >= 6 && strings.Contains(text, p) {
			return fmt.Sprintf("criterion %d", c.ID)
		}
	}
	return ""
}

// notRunWhy is the hold reason of a run whose PR body (pr, when non-nil) or session summary admits a required check
// was not run, or "".
func (r *Runner) notRunWhy(run *Run, rec *GateRecord, pr *PR, summary string) string {
	why, _, _ := r.notRunFind(run, rec, pr, summary)
	return why
}

// notRunFind is notRunWhy with the check and the admitted line, and the task's criteria.
func (r *Runner) notRunFind(run *Run, rec *GateRecord, pr *PR, summary string) (why, check string, ids []int) {
	body := ""
	if pr != nil {
		body = pr.Body
	}
	t, err := r.Store.Task(run.Task)
	if err != nil {
		return "", "", nil // without the criteria a manual: one cannot be told apart: no hold on a guess
	}
	crit := Criteria(t.Acceptance)
	check, quote := notRunAdmissionSkip(crit, func(check, quote string) bool { return r.gateReran(run, rec, crit, check, quote) }, body, summary)
	if check == "" {
		return "", "", nil
	}
	why = fmt.Sprintf("required check not run: %s: %q", check, strings.ToValidUTF8(quote, ""))
	if n, ok := strings.CutPrefix(check, "criterion "); ok && len(crit) > 0 {
		all := []string{n}
		for _, m := range notRunSubjectRe.FindAllStringSubmatch(codeSpanRe.ReplaceAllString(quote, "x"), -1) {
			all = append(all, critNumRe.FindAllString(m[1], -1)...)
		}
		primary := false
		for _, c := range crit {
			if c.RunnerOnly && strings.Contains(quote, c.Proof) {
				return why, quote, nil
			}
			primary = primary || (fmt.Sprint(c.ID) == n && (c.Kind == "cmd" || c.Kind == "test"))
		}
		if !primary {
			return why, quote, nil
		}
		for _, a := range all {
			for _, c := range crit {
				if fmt.Sprint(c.ID) != a || slices.Contains(ids, c.ID) {
					continue
				}
				if c.RunnerOnly || c.Kind != "cmd" && c.Kind != "test" || guard.Check(c.Proof, run.Worktree, "coder", false) != nil {
					return why, quote, nil
				}
				ids = append(ids, c.ID)
			}
		}
	}
	return why, quote, ids
}

// notRunReturnLimit is how many times a not-run admission is sent back to the worker before the owner hold applies.
func (r *Runner) notRunReturnLimit() int {
	return min(cfgInt(r.Store, "gate_max_blocks"), cfgInt(r.Store, "ci_rounds_max"))
}

// returnNotRun sends a run whose only problem is a cmd:/test: criterion admitted as not run back to the worker for
// another round, with no owner question. It reports whether it did.
func (r *Runner) returnNotRun(run *Run, rec *GateRecord, why, quote string, ids []int) bool {
	if run.Eval || len(ids) == 0 || len(rec.Problems) > 0 || run.NotRunReturns >= r.notRunReturnLimit() {
		return false
	}
	run.NotRunReturns++
	var list []string
	for _, id := range ids {
		list = append(list, fmt.Sprint(id))
	}
	run.LastGate = rec
	run.History = append(run.History, fmt.Sprintf("round %d: required check not run (criterion %s): sent back to the worker", run.Round, strings.Join(list, ", ")))
	_ = r.Log.Emit("gate.blocked", run, Event{Role: "task", Data: map[string]any{"problems": []string{why}, "returned": true}})
	r.resumeAs(run, "not-run", fmt.Sprintf("Your PR says a required check was not run: criterion %s, in the line %q. The worker can run it, so run it "+
		"exactly as written in the criterion on the final head, record the command and its exit code in the acceptance walk of the PR body, "+
		"%s for the gate. The gate reruns every criterion on the new head.", strings.Join(list, ", "), strings.ToValidUTF8(quote, ""), pushAndStop))
	if err := r.Store.PutRun(run); err != nil {
		r.printf("%s: cannot save the not-run return: %v\n", run.Task, err)
	}
	return true
}

// holdNotRun fails the gate of a run that admits a required check was not run and holds the run for the planner
// instead of nudging the session again or failing the task. It reports whether it held the run. Only the body of the
// open PR at the gated head is read: an older body is the session's to rewrite. An eval run is never held: the
// admission is one more gate problem, nudged and failed at the cap like the others.
func (r *Runner) holdNotRun(run *Run, rec *GateRecord, sid, summary string) bool {
	pr := run.pr
	if pr != nil && (pr.State != "OPEN" || pr.HeadRefOid != rec.Head) {
		pr = nil
	}
	why, quote, ids := r.notRunFind(run, rec, pr, summary)
	if why == "" {
		return false
	}
	if r.returnNotRun(run, rec, why, quote, ids) {
		return true
	}
	rec.Checks["not-run"] = why
	rec.Problems = append(rec.Problems, notRunProblem+why)
	if run.Eval {
		return false
	}
	run.LastGate, run.LastBlock = rec, strings.Join(rec.Problems, "\n")
	run.GateBlocks, run.GateBlocksTotal, run.BlockStops = run.GateBlocks+1, run.GateBlocksTotal+1, run.BlockStops+1
	_ = r.Log.Emit("gate.blocked", run, Event{Session: sid, Role: "task", Data: map[string]any{"blocks": run.GateBlocks,
		"problems": rec.Problems, "held": why}})
	r.gateHoldKeep(run, why, r.judgeMergeStillHolds(run, rec.Head))
	return true
}

var otherSubjectRe = regexp.MustCompile(`\b(?:suite|smoke|e2e|lint|step|integration|unit\s+tests?|tests?)\b`)

// A Node test report can quote its two counters as well as the command.
// Match the entire report so an extra command or admission stays visible.
// Keep this out of admitsNotRun, which also runs without a gate record.
var nodeTestReportRe = regexp.MustCompile("^\\s*(?:[-*]\\s+)?`([^`]+)`:\\s*exit\\s+0,\\s*" +
	"(?:`# pass [1-9][0-9]*`,\\s*`# fail 0`|# pass [1-9][0-9]*,\\s*# fail 0)" +
	`,\s*\d+\s+skipped(?:\s+as on main \(main \d+ tests, branch \d+\))?\.?\s*$`)

// gateReran: the admission is about criterion N, and the gate record of the same head has a passing rerun of N and, when
// the admitting line names the required commands, a passing run of each of them. The worker's "I did not run it, the
// gate does" is then true and settled: the gate ran it. A command in backticks may be a required check or the proof of
// a criterion the gate reran green on that head: a proof the session guard denies to the coder (`hivemill proofs
// touched ...`, T-2479) is run by the gate, and the coder quoting it is no other check.
func (r *Runner) gateReran(run *Run, rec *GateRecord, crit []Criterion, check, quote string) bool {
	id, ok := strings.CutPrefix(check, "criterion ")
	if !ok || rec == nil || rec.Head == "" {
		return false
	}
	// every criterion the line names must have passed, not only the first one admitted
	verified := map[string]Criterion{}
	ids := []string{id}
	for _, m := range notRunSubjectRe.FindAllStringSubmatch(codeSpanRe.ReplaceAllString(quote, "x"), -1) {
		ids = append(ids, critNumRe.FindAllString(m[1], -1)...)
	}
	if run.pr != nil && run.pr.HeadRefOid != rec.Head {
		return false
	}
	for _, n := range ids {
		if _, ok := verified[n]; ok {
			continue
		}
		passed := false
		for _, c := range crit {
			if fmt.Sprint(c.ID) == n && (c.Kind == "cmd" || c.Kind == "test") {
				if c.RunnerOnly && run.pr == nil && run.Head != "" && run.Head != rec.Head {
					return false
				}
				if passed || rec.passingProof(c) == nil {
					return false
				}
				verified[n], passed = c, true
			}
		}
		if len(crit) == 0 { // historical number-only admission with no task text
			for _, x := range rec.Reruns {
				if fmt.Sprint(x.ID) == n && x.Receipt == nil && x.OK != nil && *x.OK {
					passed = true
				}
			}
		}
		if !passed {
			return false
		}
	}
	checks, _, err := r.RequiredChecks(run)
	if err != nil {
		return false
	}
	// Interpret counts only for a verified proof. A task may still record
	// the previous round's head in run.Head while the new gate is running.
	if m := nodeTestReportRe.FindStringSubmatch(quote); m != nil {
		if !greenProof(crit, rec, m[1]) {
			return false
		}
		quote = "`" + m[1] + "`"
	}
	// a command in backticks that is neither a required check nor a proof the gate reran green is something the gate did
	// not run: fail closed. A green proof is masked out of the words read below: `swift test ...` names no other test.
	rest := quote
	if verified[id].RunnerOnly {
		rest = runnerReport(verified, id, quote)
	}
	for _, span := range codeSpanRe.FindAllString(rest, -1) {
		cmd := strings.TrimSpace(strings.Trim(span, "`"))
		switch {
		case greenProof(crit, rec, cmd):
			rest = strings.Replace(rest, span, "x", 1)
		case !slices.Contains(checks, cmd):
			return false
		}
	}
	low := strings.ToLower(rest)
	// another thing the line names in plain words (a suite, a step, a lint) is not something the gate record covers
	if otherSubjectRe.MatchString(low) {
		return false
	}
	named := strings.Contains(low, "required") || strings.Contains(low, "build")
	for _, c := range checks {
		named = named || strings.Contains(quote, c)
	}
	if !named {
		return true
	}
	if len(checks) == 0 {
		return false
	}
	for _, c := range checks {
		if x := requiredRecord(rec.Required, c, rec.Head); x == nil || x.OK == nil || !*x.OK {
			return false
		}
	}
	return true
}

var runnerLabelRe = regexp.MustCompile("(?i)\\bcriterion\\s*#?(\\d+)\\s+(?:is\\s+an?\\s+)?`\\[runner\\]`\\s+proof\\b")
var reportedExitRe = regexp.MustCompile(`(?i)\bexit(?:s|ed)?\s+0\b`)

// runnerReport is used only after checking every named criterion's receipt.
// [runner] in the admitting clause is an ownership label. A separate success
// report may quote individual arguments of its own verified command. Leave
// all other spans visible, including additional admissions on this same line.
func runnerReport(verified map[string]Criterion, id, line string) string {
	if !strings.Contains(line, "`[runner]`") {
		return line
	}
	masked := codeSpanRe.ReplaceAllStringFunc(line, func(s string) string { return strings.Repeat("x", len(s)) })
	ends := clauseEndRe.FindAllStringIndex(masked, -1)
	ends = append(ends, []int{len(line), len(line)})
	var out strings.Builder
	start := 0
	for _, end := range ends {
		prose, clause := masked[start:end[1]], line[start:end[1]]
		start = end[1]
		if notRunRe.MatchString(prose) {
			clause = runnerLabelRe.ReplaceAllStringFunc(clause, func(label string) string {
				if runnerLabelRe.FindStringSubmatch(label)[1] == id {
					return strings.Replace(label, "`[runner]`", "runner", 1)
				}
				return label
			})
		} else if reportedExitRe.MatchString(prose) {
			for _, m := range notRunSubjectRe.FindAllStringSubmatch(prose, -1) {
				c, ok := verified[m[1]]
				if !ok || m[1] == id || c.Expect != "exit 0" {
					continue
				}
				words := strings.Fields(c.Proof)
				clause = codeSpanRe.ReplaceAllStringFunc(clause, func(span string) string {
					if slices.Contains(words, span[1:len(span)-1]) {
						return "x"
					}
					return span
				})
			}
		}
		out.WriteString(clause)
	}
	return out.String()
}

// greenProof: cmd is the proof of a cmd: or test: criterion whose rerun in the gate record passed.
func greenProof(crit []Criterion, rec *GateRecord, cmd string) bool {
	for _, c := range crit {
		if (c.Kind != "cmd" && c.Kind != "test") || cmd == "" || strings.TrimSpace(c.Proof) != cmd {
			continue
		}
		if rec.passingProof(c) != nil {
			return true
		}
	}
	return false
}

// judgeMergeStillHolds: a not-run hold keeps a judge MERGE verdict whose head is the run's head, or a main-merge-only
// ancestor of it. The hold is about the worker's words, not about the judged work.
func (r *Runner) judgeMergeStillHolds(run *Run, head string) bool {
	if run.JudgeHead == "" || run.Eval {
		return false
	}
	if v, _, err := r.Store.LaneVerdict(run.Task, run.JudgeHead); err != nil || v != "pass" {
		return false
	}
	if run.JudgeHead == head {
		return true
	}
	ok, err := r.mainMergeOnly(run, run.JudgeHead, head)
	return err == nil && ok
}

// notRunGate is the not-run problem of a gate record, or "": such a run is never judged.
func notRunGate(g *GateRecord) string {
	if g == nil {
		return ""
	}
	for _, p := range g.Problems {
		if strings.HasPrefix(p, notRunProblem) {
			return p
		}
	}
	return ""
}

package hm

import (
	"fmt"
	"regexp"
	"strings"
)

// A PR body or session summary that admits a cmd:/test: criterion or a required check was not run is not a finished PR:
// the worker could not run it (a guard refusal, a missing tool) and wrote so instead. Such a gate fails, the run is not
// judged, and it is held for the planner with the admitted text, so the environment or the spec is fixed before a retry.

// notRunProblem starts the gate problem of a not-run admission.
const notRunProblem = "not-run: "

var (
	// notRunRe is an admission that something was not run. Group 1 is the bare "not run"/"not executed", which also
	// describes behaviour ("the hook does not run twice"), so its prefix is checked (notRunDescribeRe).
	notRunRe = regexp.MustCompile(`(?i)\b(?:(not\s+(?:been\s+)?(?:run|executed))|(?:was|were|is|are)n['’]?t\s+(?:been\s+)?(?:run|executed)|` +
		`never\s+(?:been\s+)?(?:run|executed)|could\s*n(?:o|['’])t\s+(?:be\s+)?(?:run|executed?)|` +
		`can(?:\s*no|['’])t\s+(?:be\s+)?(?:run|executed?)|unable\s+to\s+(?:be\s+)?(?:run|executed?)|` +
		`did\s*n(?:o|['’])t\s+(?:run|execute)|(skipped)|accepted\s+by\s+construction)\b`)
	// notRunDescribeRe ends a prefix that makes a bare "not run" a description, not an admission ("does not run").
	notRunDescribeRe = regexp.MustCompile(`(?i)\b(?:do|does|will|would|should|must|may|might|shall|need|to)\s+$`)
	// reportedRe in the clause before the phrase makes it reported or conditional speech ("admits a check was not run").
	reportedRe = regexp.MustCompile(`(?i)\b(?:admits?|admission|whether|if|when|unless)\b`)
	// skipCountRe ends a prefix that makes "skipped" a count or a denial ("0 skipped", "312 tests, 0 skipped", "nothing
	// skipped"). A bare number counts only at the clause start or after punctuation: "criterion 3 skipped", "criteria 2
	// and 3 skipped" and "proof 3 skipped" name what was skipped.
	skipCountRe = regexp.MustCompile(`(?i)(?:\b(?:no|none|nothing|zero)\s+(?:` + countWords + `\s+)?|(?:^|[,(:;/|]\s*)\d+\s+(?:` +
		countWords + `\s+)?|\b\d+\s+` + countWords + `\s+)(?:were\s+)?$`)
	// skipCountAfterRe follows "skipped" with its count ("skipped: 0", "skipped=0").
	skipCountAfterRe = regexp.MustCompile(`^\s*[:=]?\s*\d+\b`)
	// notRunSubjectRe names a criterion, a proof or a required check.
	notRunSubjectRe = regexp.MustCompile(`(?i)\bcriteri(?:on|a)\s*#?(\d*)|\b(?:cmd|test|flow):|\bproofs?\b|\brequired\s+checks?\b|` +
		`\bacceptance\s+(?:criteri(?:on|a)|checks?|tests?)\b`)
	// passRe shows a check passing: inside <details> evidence a "skipped" in the same clause is not an admission.
	passRe = regexp.MustCompile(`(?i)\bpass(?:ed|es)?\b|\bexit(?:ed)?\s+(?:code\s+)?0\b|\bok\b|\bgreen\b|✅`)
	// negatedRe ends a prefix that negates a pass word ("could not pass", "never green").
	negatedRe = regexp.MustCompile(`(?i)(?:\bnot|n['’]t|\bnever|\bno)\s+(?:\w+\s+)?$`)
	fenceRe   = regexp.MustCompile("^\\s*(?:```|~~~)")
	// expectRe is a criterion's expected result ("=> exit 0"), which is spec text, not a result.
	expectRe   = regexp.MustCompile(`=>\s*(?:exit\s*)?\d+`)
	codeSpanRe = regexp.MustCompile("`[^`]*`")
	// clauseEndRe ends a clause: a semicolon or a sentence end.
	clauseEndRe = regexp.MustCompile(`;|[.!?](?:\s|$)`)
	walkNumRe   = regexp.MustCompile(`^\s*(?:[-*]\s*)?(?:\*\*)?(\d+)[.)](?:\*\*)?`)
)

const countWords = `(?:tests?|cases?|subtests?|files?|items?|checks?)`

// notRunAdmission returns the first not-run admission in the texts (the PR body, then the session summary): the check
// it names and the admitting line. check is "" when no text admits one.
func notRunAdmission(crit []Criterion, texts ...string) (check, quote string) {
	for _, text := range texts {
		depth, fenced := 0, false
		for _, line := range strings.Split(text, "\n") {
			if fenceRe.MatchString(line) { // a fenced block quotes code or logs, not the worker's own report
				fenced = !fenced
				continue
			}
			if fenced {
				continue
			}
			low := strings.ToLower(line)
			opens, closes := strings.Count(low, "<details"), strings.Count(low, "</details>")
			inDetails := depth > 0 || opens > 0
			depth = max(depth+opens-closes, 0)
			if c := notRunLine(crit, line, inDetails); c != "" {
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
	start, walk := 0, ""
	if m := walkNumRe.FindStringSubmatchIndex(masked); m != nil {
		start, walk = m[1], masked[m[2]:m[3]]
	}
	ends := clauseEndRe.FindAllStringIndex(masked[start:], -1)
	ends = append(ends, []int{len(masked) - start, len(masked) - start})
	base := start
	for i, end := range ends {
		prose, orig := masked[start:base+end[0]], line[start:base+end[0]]
		first := i == 0
		start = base + end[1]
		if !admitsNotRun(prose, inDetails) {
			continue
		}
		if c := notRunSubject(crit, walk, first, prose, orig); c != "" {
			return c
		}
	}
	return ""
}

// admitsNotRun: some not-run phrase in the clause is an admission, not a description, a skip count or passing evidence.
func admitsNotRun(prose string, inDetails bool) bool {
	for _, m := range notRunRe.FindAllStringSubmatchIndex(prose, -1) {
		before := prose[:m[0]]
		if i := strings.LastIndex(before, ","); i >= 0 {
			before = before[i+1:] // "When the guard refused, criterion 3 could not be run" is an admission
		}
		switch {
		case reportedRe.MatchString(before):
			continue
		case m[2] >= 0 && notRunDescribeRe.MatchString(before): // bare "not run" after "does", "will", ...
			continue
		case m[4] >= 0 && (skipCountRe.MatchString(before) || skipCountAfterRe.MatchString(prose[m[1]:])):
			continue
		case m[4] >= 0 && inDetails && passes(expectRe.ReplaceAllString(prose, " ")):
			continue // passing evidence: "3. cmd: ... => 0: exit 0; skipped the cache warm-up, ok"
		}
		return true
	}
	return false
}

// passes: the clause shows a pass that is not negated ("could not pass" is no pass).
func passes(prose string) bool {
	for _, m := range passRe.FindAllStringIndex(prose, -1) {
		if !negatedRe.MatchString(prose[:m[0]]) {
			return true
		}
	}
	return false
}

// notRunSubject is the criterion or check an admitting clause names, or "". prose is the clause with code spans masked,
// orig the clause as written; walk is the number of the acceptance-walk line, which names the line's first clause and
// any clause that names a check. A manual: criterion is left to the reviewer: saying it was not run is no admission.
func notRunSubject(crit []Criterion, walk string, first bool, prose, orig string) string {
	m := notRunSubjectRe.FindStringSubmatch(prose)
	if m != nil && m[1] != "" {
		return criterionCheck(crit, m[1])
	}
	if walk != "" && (m != nil || first) {
		return criterionCheck(crit, walk)
	}
	if c := proofNamed(crit, orig); c != "" {
		return c
	}
	if m != nil {
		return strings.ToLower(strings.Join(strings.Fields(m[0]), " "))
	}
	return ""
}

// criterionCheck names criterion n, or "" when it is a manual: criterion.
func criterionCheck(crit []Criterion, n string) string {
	for _, c := range crit {
		if fmt.Sprint(c.ID) == n && c.Kind == "manual" {
			return ""
		}
	}
	return "criterion " + n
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
func (r *Runner) notRunWhy(run *Run, pr *PR, summary string) string {
	body := ""
	if pr != nil {
		body = pr.Body
	}
	var crit []Criterion
	if t, err := r.Store.Task(run.Task); err == nil {
		crit = Criteria(t.Acceptance)
	}
	check, quote := notRunAdmission(crit, body, summary)
	if check == "" {
		return ""
	}
	return fmt.Sprintf("required check not run: %s: %q", check, truncate(quote, 300))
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
	why := r.notRunWhy(run, pr, summary)
	if why == "" {
		return false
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
	r.gateHold(run, why)
	return true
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

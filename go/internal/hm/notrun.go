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
	// notRunRe is an admission that something was not run.
	notRunRe = regexp.MustCompile(`(?i)\b(not\s+(?:been\s+)?(?:run|executed)|could\s*n[o']t\s+(?:be\s+)?run|can(?:no|')t\s+(?:be\s+)?run|` +
		`unable\s+to\s+(?:run|execute)|did\s*n[o']t\s+run|skipped|accepted\s+by\s+construction)\b`)
	// notSkippedRe is a count or denial of skips ("0 skipped", "nothing skipped"): not an admission.
	notSkippedRe = regexp.MustCompile(`(?i)\b(?:no|none|nothing|zero|\d+|not)\s+(?:\w+\s+)?skipped\b`)
	// notRunSubjectRe names a criterion, a proof or a required check.
	notRunSubjectRe = regexp.MustCompile(`(?i)\bcriteri(?:on|a)\s*#?(\d*)|\b(?:cmd|test|flow):|\bproofs?\b|\brequired\s+checks?\b|` +
		`\bacceptance\s+(?:criteri(?:on|a)|checks?|tests?)\b`)
	// passRe shows a check passing; inside <details> evidence such a line is not an admission.
	passRe = regexp.MustCompile(`(?i)\bpass(?:ed|es)?\b|\bexit(?:ed)?\s+(?:code\s+)?0\b|\bok\b|\bgreen\b|✅`)
	// expectRe is a criterion's expected result ("=> exit 0"), which is spec text, not a result.
	expectRe   = regexp.MustCompile(`=>\s*(?:exit\s*)?\d+`)
	codeSpanRe = regexp.MustCompile("`[^`]*`")
	walkNumRe  = regexp.MustCompile(`^\s*(?:[-*]\s*)?(?:\*\*)?(\d+)[.)]`)
)

// notRunAdmission returns the first not-run admission in the texts (the PR body, then the session summary): the check
// it names and the admitting line. check is "" when no text admits one.
func notRunAdmission(crit []Criterion, texts ...string) (check, quote string) {
	for _, text := range texts {
		depth := 0
		for _, line := range strings.Split(text, "\n") {
			low := strings.ToLower(line)
			opens, closes := strings.Count(low, "<details"), strings.Count(low, "</details>")
			inDetails := depth > 0 || opens > 0
			depth += opens - closes
			if depth < 0 {
				depth = 0
			}
			if c := notRunLine(crit, line, inDetails); c != "" {
				return c, strings.TrimSpace(line)
			}
		}
	}
	return "", ""
}

// notRunLine is the check one line admits was not run, or "".
func notRunLine(crit []Criterion, line string, inDetails bool) string {
	prose := codeSpanRe.ReplaceAllString(line, " ") // a command in backticks is not prose: `go test -run X`
	loc := notRunRe.FindStringIndex(prose)
	if loc == nil {
		return ""
	}
	if m := strings.ToLower(prose[loc[0]:loc[1]]); m == "skipped" && notSkippedRe.MatchString(prose) {
		return ""
	}
	if inDetails && passRe.MatchString(expectRe.ReplaceAllString(prose, " ")) {
		return "" // passing evidence, e.g. "criterion 2: re-ran, exit 0; skipped the cache"
	}
	if m := notRunSubjectRe.FindStringSubmatch(line); m != nil {
		if m[1] != "" {
			return "criterion " + m[1]
		}
		if n := walkNumRe.FindStringSubmatch(line); n != nil {
			return "criterion " + n[1] // the acceptance walk numbers its lines by criterion
		}
		if c := proofNamed(crit, line); c != "" {
			return c
		}
		return strings.TrimSpace(strings.ToLower(m[0]))
	}
	return proofNamed(crit, line)
}

// proofNamed is the criterion whose proof the line quotes, or "".
func proofNamed(crit []Criterion, line string) string {
	for _, c := range crit {
		if p := strings.TrimSpace(c.Proof); len(p) >= 6 && strings.Contains(line, p) {
			return fmt.Sprintf("criterion %d", c.ID)
		}
	}
	return ""
}

// notRunWhy is the hold reason of a run whose PR body or session summary admits a required check was not run, or "".
func (r *Runner) notRunWhy(run *Run, summary string) string {
	body := ""
	if run.pr != nil {
		body = run.pr.Body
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
// instead of nudging the session again or failing the task. It reports whether it held the run.
func (r *Runner) holdNotRun(run *Run, rec *GateRecord, sid, summary string) bool {
	why := r.notRunWhy(run, summary)
	if why == "" {
		return false
	}
	rec.Checks["not-run"] = why
	rec.Problems = append(rec.Problems, notRunProblem+why)
	run.LastGate, run.GateBlocksTotal = rec, run.GateBlocksTotal+1
	_ = r.Log.Emit("gate.blocked", run, Event{Session: sid, Role: "task", Data: map[string]any{"blocks": run.GateBlocks,
		"problems": rec.Problems}})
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

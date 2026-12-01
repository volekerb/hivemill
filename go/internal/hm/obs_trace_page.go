package hm

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// The run on a task's page: the trace of /api/obs/v1/task laid out as phases (build, gate, CI, judge, merge), each
// with its time and cost. Steps that repeat one after another (a gate deferred ten times) are one row with a count.

// RunRow is one step, or several equal steps in a row.
type RunRow struct {
	TS     string
	Text   string
	Times  int
	Bad    bool
	USD    float64
	Prompt *TracePrompt
}

// RunPhase is the steps of one phase.
type RunPhase struct {
	Name string
	Day  string // the day it started, local time
	Sec  int64
	USD  float64
	Rows []RunRow
}

// RunView is a task's run for the page.
type RunView struct {
	Lede   string
	Phases []RunPhase
}

var phaseNames = map[string]string{"build": "Build", "gate": "Gate", "ci": "CI", "judge": "Judge", "merge": "Merge", "end": "End"}

func phaseOf(st TraceStep, cur string) string {
	k := st.Kind
	switch {
	case k == "task.dispatched":
		return "build"
	case k == "task.failed" || k == "task.cancelled":
		return "end"
	case st.Role == "judge" || strings.HasPrefix(k, "judge."):
		return "judge"
	case strings.HasPrefix(k, "gate.") || strings.HasPrefix(k, "review."):
		return "gate"
	case strings.HasPrefix(k, "ci."):
		return "ci"
	case strings.HasPrefix(k, "pr.") || strings.HasPrefix(k, "merge.") || k == "run.held":
		return "merge"
	}
	if cur == "" {
		return "build"
	}
	return cur
}

var promptKindRe = regexp.MustCompile(`^prompt sent: (\S+)`)

func stepText(st TraceStep) string {
	if st.Kind == "prompt.sent" {
		kind := ""
		if m := promptKindRe.FindStringSubmatch(st.Summary); m != nil {
			kind = m[1]
		}
		to := "the " + or(st.Role, "session")
		switch st.Role {
		case "judge":
			to = "the judge"
		case "task":
			to = "the task session"
		}
		switch {
		case kind == "first":
			return "First prompt to " + to
		case kind != "" && kind != st.Role:
			return "Prompt to " + to + ": " + kind
		}
		return "Prompt to " + to
	}
	if st.Summary == "" {
		return st.Kind
	}
	return strings.ToUpper(st.Summary[:1]) + st.Summary[1:]
}

func badStep(st TraceStep) bool {
	switch st.Kind {
	case "gate.blocked", "ci.red", "task.failed", "run.held", "run.stalled":
		return true
	}
	return strings.HasPrefix(st.Summary, "judge REJECT")
}

// runView lays a trace out. now ends the last phase of a task that is still open.
func runView(tr *TraceV1, now time.Time) *RunView {
	v := &RunView{}
	if tr == nil || len(tr.Steps) == 0 {
		return v
	}
	var from []time.Time
	cur := ""
	count := map[string]int{}
	for i, st := range tr.Steps {
		count[st.Kind]++
		ph := phaseOf(st, cur)
		if ph != cur || len(v.Phases) == 0 {
			at := parseTS(st.TS)
			ph := RunPhase{Name: phaseNames[ph]}
			if !at.IsZero() {
				ph.Day = time.Unix(at.Unix(), 0).Format("Jan 2")
			}
			v.Phases = append(v.Phases, ph)
			from = append(from, at)
		}
		cur = ph
		p := &v.Phases[len(v.Phases)-1]
		usd := 0.0
		if st.CostUSD != nil {
			usd = *st.CostUSD
		}
		p.USD += usd
		text, prompt := stepText(st), tr.Prompts[i]
		if n := len(p.Rows); n > 0 && p.Rows[n-1].Text == text && prompt == nil && p.Rows[n-1].Prompt == nil {
			p.Rows[n-1].Times++
			p.Rows[n-1].USD += usd
			continue
		}
		p.Rows = append(p.Rows, RunRow{TS: st.TS, Text: text, Times: 1, Bad: badStep(st), USD: usd, Prompt: prompt})
	}
	open := tr.Outcome == "" || strings.HasPrefix(tr.Outcome, "held")
	end := parseTS(tr.Steps[len(tr.Steps)-1].TS)
	if open {
		end = now
	}
	for i := range v.Phases {
		next := end
		if i+1 < len(v.Phases) {
			next = from[i+1]
		}
		if !from[i].IsZero() && next.After(from[i]) {
			v.Phases[i].Sec = int64(next.Sub(from[i]).Seconds())
		}
	}
	state := "Running"
	switch o := tr.Outcome; {
	case strings.HasPrefix(o, "held"):
		state = "Held for you"
	case o == "merged":
		state = "Merged"
	case strings.HasPrefix(o, "FAIL"):
		state = "Failed"
	case o != "":
		state = strings.ToUpper(o[:1]) + o[1:]
	}
	total := ""
	if !from[0].IsZero() && end.After(from[0]) {
		word := " after "
		if open {
			word = " for "
		}
		total = word + dur(int64(end.Sub(from[0]).Seconds()))
	}
	v.Lede = fmt.Sprintf("%s%s: %s, %s, %s.", state, total,
		plural(count["session.started"], "session", "sessions"),
		plural(count["gate.passed"]+count["gate.blocked"], "gate round", "gate rounds"),
		plural(count["prompt.sent"], "prompt", "prompts"))
	return v
}

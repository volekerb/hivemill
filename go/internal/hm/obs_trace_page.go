package hm

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// A task's page, built from the trace of /api/obs/v1/task. It answers four questions in order: what state the task
// is in (one sentence, and whether it waits for the owner), where the time and the money went (phases), what
// happened (steps under their attempt, the latest attempt open), and the reference data (sessions, raw events).
// Steps that repeat one after another (a gate deferred ten times) are one row with a count.

// RunRow is one step, or several equal steps in a row.
type RunRow struct {
	TS       string
	Clock    string // the local time; with the day when it differs from the row above
	Phase    string // build, gate, ci, judge, merge or end
	NewPhase bool   // the first row of a spell in this phase
	Text     string
	Long     bool // more than two lines of text: clamped until opened
	Times    int
	Bad      bool
	USD      float64
	Prompt   *TracePrompt
	Session  string // the session's id, on a session's own steps
	ID       string // the anchor a link in the page's head jumps to
}

// RunAttempt is the steps from one dispatch (or resume) to the next.
type RunAttempt struct {
	N      int
	Open   bool   // shown open: the latest attempt
	When   string // "Jan 2 15:04 to 16:10"
	Sec    int64
	Steps  int
	End    string // how it ended, in words
	Bad    bool
	Rows   []RunRow
	StepID string // Investigate's id of the attempt's first step (investigationID): its link selects that step
}

// RunPhase is one phase of the task over all its attempts.
type RunPhase struct {
	Name    string
	Sec     int64
	USD     float64
	Text    string // what happened, one sentence
	Reached bool
	Now     bool // the task is here
}

// RunJump is a link from the head of the page to a place further down.
type RunJump struct{ Href, Label string }

// RunFact is one line of the key facts.
type RunFact struct{ Label, Text string }

// RunView is a task's run for the page.
type RunView struct {
	UsageRead  ObsUsageRead
	Questions  []TraceStep
	State      string // the state in one sentence
	StateClass string // ok, warn, bad or ""
	More       string // what explains the state: the reason, the limit, the attempt before
	Jumps      []RunJump
	Facts      []RunFact
	Lede       string // the line above the phases
	Phases     []RunPhase
	MaxSec     int64        // the longest phase, for the bars
	Attempts   []RunAttempt // newest first
}

var phaseOrder = []string{"build", "gate", "ci", "judge", "merge", "held"}
var phaseNames = map[string]string{"build": "Build", "gate": "Gate", "ci": "CI", "judge": "Judge", "merge": "Merge", "held": "Held", "end": "End"}

// stageKey is the phase's name in the obs_stuck_<stage>_min settings.
var stageKey = map[string]string{"build": "dispatched", "gate": "gate", "ci": "ci", "judge": "judge", "merge": "merge"}

// phaseOf is the phase a step belongs to, for its row.
func phaseOf(st TraceStep) string {
	k := st.Kind
	switch {
	case k == "task.failed" || k == "task.cancelled" || k == "task.retried":
		return "end"
	case st.Role == "judge" || strings.HasPrefix(k, "judge."):
		return "judge"
	case strings.HasPrefix(k, "gate.") || strings.HasPrefix(k, "review."):
		return "gate"
	case strings.HasPrefix(k, "ci."):
		return "ci"
	case strings.HasPrefix(k, "pr.") || strings.HasPrefix(k, "merge.") || k == "run.held" || k == "run.approved":
		return "merge"
	}
	return "build"
}

// judgeRejected reads the verdict only ("judge REJECT: reasons"), so a MERGE whose reasons mention a reject stays one.
func judgeRejected(st TraceStep) bool {
	head, _, _ := strings.Cut(st.Summary, ": ")
	return st.Kind == "judge.verdict" && strings.Contains(strings.ToUpper(head), "REJECT")
}

// stageAfter is where the task is once this step happened: building, fixing what the gate blocked, in CI, with the
// judge, waiting for the merge, held; "" once it ended. It is the one stage machine behind Flow, the run view and
// Investigate; walk it with stageSpans.
func stageAfter(st TraceStep, cur string) string {
	switch k := st.Kind; {
	case k == "task.dispatched":
		return "build"
	case k == "gate.blocked":
		return "gate"
	case k == "gate.passed", k == "ci.red":
		return "ci"
	case st.Role == "judge" && (k == "session.started" || k == "prompt.sent"):
		return "judge"
	case judgeRejected(st):
		return "build"
	case k == "judge.verdict":
		return "merge"
	case k == "run.held":
		return "held"
	case k == "run.approved":
		return "merge"
	case terminalEvents[k]: // merged, failed, cancelled, reverted, eval and release ends
		return ""
	}
	return cur
}

// stageSpan is a stretch of time the task sat in one stage; step is the index of the step that began it.
type stageSpan struct {
	start, end time.Time
	stage      string
	step       int
}

// stageWalk is the steps walked through stageAfter.
type stageWalk struct {
	Spans []stageSpan
	After []string  // the stage once step i happened
	Stage string    // the stage after the last step; "" once the task ended
	Since time.Time // when the last span began (the stage entry unless split marked a later start)
	End   time.Time // the last step, or now when the task is still in a stage and now is later
}

// stageSpans walks the steps (with their times ts) through stageAfter. The task is in stage from at ts[0]; a span
// ends where the stage changes or split marks a new one; a stage still open after the last step runs to now. A
// span needs a start time and elapsed time. A stage's seconds are the sum of its spans (stageSeconds).
func stageSpans(steps []TraceStep, ts []time.Time, from string, now time.Time, split func(TraceStep) bool) stageWalk {
	w := stageWalk{Stage: from, After: make([]string, len(steps))}
	at := 0
	if len(ts) > 0 {
		w.Since = ts[0]
	}
	add := func(to time.Time) {
		if w.Stage != "" && !w.Since.IsZero() && to.After(w.Since) {
			w.Spans = append(w.Spans, stageSpan{w.Since, to, w.Stage, at})
		}
	}
	for i, st := range steps {
		if next := stageAfter(st, w.Stage); next != w.Stage || (split != nil && split(st)) {
			add(ts[i])
			w.Stage, w.Since, at = next, ts[i], i
		}
		w.After[i] = w.Stage
	}
	if len(ts) > 0 {
		w.End = ts[len(ts)-1]
	}
	if w.Stage != "" && now.After(w.End) {
		w.End = now
	}
	add(w.End)
	return w
}

// stageSeconds is the seconds per stage: the sum of its spans.
func stageSeconds(spans []stageSpan) map[string]int64 {
	secs := map[string]int64{}
	for _, s := range spans {
		secs[s.stage] += int64(s.end.Sub(s.start).Seconds())
	}
	return secs
}

// attemptStarts is true on a step that begins a new attempt (the first step of a trace always does): a dispatch or a
// resume prompt. Investigate numbers attempts the same way, so attempt N here is attempt N there.
func attemptStarts(st TraceStep) bool {
	return st.Kind == "task.dispatched" || promptKind(st) == "resume"
}

var promptKindRe = regexp.MustCompile(`^prompt sent: (\S+)`)
var longWorkRe = regexp.MustCompile(`^long in working: (\d+) minutes, (\d+)% of the (\d+) minute limit$`)

func promptKind(st TraceStep) string {
	if m := promptKindRe.FindStringSubmatch(st.Summary); st.Kind == "prompt.sent" && m != nil {
		return m[1]
	}
	return ""
}

// stepText is the step as a sentence a person reads.
func stepText(st TraceStep) string {
	if st.Kind == "prompt.sent" {
		kind := promptKind(st)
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
		case kind == "nudge":
			return "Nudge to " + to
		case kind == "resume":
			return "Resume prompt to " + to
		case kind == "ci":
			return "Prompt to " + to + ": CI is red"
		case kind == "judge" && st.Role == "judge":
			return "Prompt to the judge: the judge packet"
		case kind == "judge":
			return "Prompt to " + to + ": the judge rejected"
		case kind != "" && kind != st.Role:
			return "Prompt to " + to + ": " + kind
		}
		return "Prompt to " + to
	}
	if m := longWorkRe.FindStringSubmatch(st.Summary); m != nil {
		return fmt.Sprintf("Working for %s, %s%% of the %s limit", durMin(m[1]), m[2], durMin(m[3]))
	}
	if st.Kind == "judge.verdict" {
		verdict, why, _ := strings.Cut(strings.TrimPrefix(st.Summary, "judge "), ": ")
		head := "The judge said " + verdict
		switch strings.ToUpper(verdict) {
		case "REJECT":
			head = "The judge rejected it"
		case "MERGE":
			head = "The judge approved the merge"
		}
		if why != "" {
			return head + ": " + why
		}
		return head
	}
	if st.Summary == "" {
		return st.Kind
	}
	return strings.ToUpper(st.Summary[:1]) + st.Summary[1:]
}

func durMin(minutes string) string {
	n := 0
	_, _ = fmt.Sscan(minutes, &n)
	return dur(int64(n) * 60)
}

func badStep(st TraceStep) bool {
	switch st.Kind {
	case "gate.blocked", "ci.red", "task.failed", "run.held", "run.stalled":
		return true
	}
	return judgeRejected(st)
}

// times is "once", "twice", "3 times".
func times(n int) string {
	switch n {
	case 1:
		return "once"
	case 2:
		return "twice"
	}
	return fmt.Sprintf("%d times", n)
}

// after is what follows "x: " in a step's summary, cut to n characters.
func after(summary string, n int) string {
	_, rest, _ := strings.Cut(summary, ": ")
	return clip(strings.TrimSpace(rest), n)
}

// clip cuts s to at most n bytes at a word's end and marks the cut, so a cut text never reads as a whole one.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = strings.ToValidUTF8(s[:n], "")
	if i := strings.LastIndexByte(s, ' '); i > n/2 {
		s = s[:i]
	}
	return strings.TrimRight(s, " ,;:.") + "…"
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func sentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasSuffix(s, ".") || strings.HasSuffix(s, "…") || strings.HasSuffix(s, "...") {
		return s
	}
	return s + "."
}

// longStep is the length past which a step's text takes more than two lines of the page.
const longStep = 220

func localTime(ts string) time.Time {
	t := parseTS(ts)
	if t.IsZero() {
		return t
	}
	return time.Unix(t.Unix(), 0)
}

// runView lays a trace out. now ends the last phase of a task that is still open.
func runView(tr *TraceV1, now time.Time) *RunView { return runViewLimits(tr, now, nil) }

// runViewLimits is runView with the stage limits (obs_stuck_<stage>_min) the state sentence measures against.
func runViewLimits(tr *TraceV1, now time.Time, limits map[string]time.Duration) *RunView {
	v := &RunView{}
	if tr != nil {
		v.UsageRead, v.Questions = tr.UsageRead, tr.Questions
	}
	if tr == nil || len(tr.Steps) == 0 {
		v.State = "No step is recorded yet."
		v.More = "Steps appear here once the task is dispatched."
		return v
	}
	steps := tr.Steps
	ts := make([]time.Time, len(steps))
	for i, st := range steps {
		ts[i] = parseTS(st.TS)
	}
	walk := stageSpans(steps, ts, "build", now, nil)
	secs := stageSeconds(walk.Spans)
	count := map[string]int{}
	reached := map[string]bool{}
	var (
		atts      []*RunAttempt
		attFrom   []time.Time // the first step of each attempt
		attTo     []time.Time // its last step
		stage     = "build"
		rejects   int
		approvals int
		workMin   int // from the last "long in working" of the working spell the task is in
		workLimit int
		workAt    time.Time
		lastBad   = [2]int{-1, -1} // attempt and row of the latest trouble
		lastJudge = [2]int{-1, -1}
		failed    = map[int]string{} // attempt -> why it failed
		ended     = map[int]string{} // attempt -> the kind of its terminal step
	)
	for i, st := range steps {
		at := ts[i]
		count[st.Kind]++
		if len(atts) == 0 || attemptStarts(st) {
			atts = append(atts, &RunAttempt{N: len(atts) + 1, StepID: investigationID(st)})
			attFrom, attTo = append(attFrom, at), append(attTo, at)
		}
		a := atts[len(atts)-1]
		n := len(atts) - 1
		attTo[n] = at
		a.Steps++
		if next := walk.After[i]; next != stage {
			stage = next
			if st.Kind != "gate.blocked" {
				workMin, workLimit = 0, 0
			}
		}
		if stage != "" {
			reached[stage] = true
		}
		ph := phaseOf(st)
		if ph != "end" {
			reached[ph] = true
		}
		if m := longWorkRe.FindStringSubmatch(st.Summary); m != nil {
			_, _ = fmt.Sscan(m[1], &workMin)
			_, _ = fmt.Sscan(m[3], &workLimit)
			workAt = at
		}
		switch {
		case judgeRejected(st):
			rejects++
		case st.Kind == "judge.verdict":
			approvals++
		case st.Kind == "task.failed":
			failed[n] = after(st.Summary, 200)
		}
		if st.Kind == "task.failed" || st.Kind == "task.cancelled" || st.Kind == "pr.merged" || st.Kind == "run.held" {
			ended[n] = st.Kind
		} else if ended[n] == "run.held" && stage != "held" { // released: the run moved on
			delete(ended, n)
		}
		usd := 0.0
		if st.CostUSD != nil {
			usd = *st.CostUSD
		}
		text, prompt := stepText(st), tr.Prompts[i]
		if k := len(a.Rows); k > 0 && a.Rows[k-1].Text == text && prompt == nil && a.Rows[k-1].Prompt == nil {
			a.Rows[k-1].Times++
			a.Rows[k-1].USD += usd
			continue
		}
		row := RunRow{TS: st.TS, Phase: ph, Text: text, Long: len(text) > longStep, Times: 1, Bad: badStep(st), USD: usd, Prompt: prompt}
		if lt := localTime(st.TS); !lt.IsZero() {
			row.Clock = lt.Format("15:04")
			if k := len(a.Rows); k > 0 && localTime(a.Rows[k-1].TS).Format("Jan 2") != lt.Format("Jan 2") {
				row.Clock = lt.Format("Jan 2 15:04")
			}
		}
		if k := len(a.Rows); k == 0 || a.Rows[k-1].Phase != ph {
			row.NewPhase = true
		}
		if strings.HasPrefix(st.Kind, "session.") {
			if id, err := url.QueryUnescape(strings.TrimPrefix(st.Links.Session, "/session?s=")); err == nil {
				row.Session = id
			}
		}
		a.Rows = append(a.Rows, row)
		if row.Bad {
			lastBad = [2]int{n, len(a.Rows) - 1}
		}
		if st.Kind == "judge.verdict" {
			lastJudge = [2]int{n, len(a.Rows) - 1}
		}
	}
	last := len(atts) - 1
	open := stage != "" // the latest attempt has not ended; a held task stays open
	end, stageAt := walk.End, walk.Since

	// attempts: when, how long, how each ended
	for n, a := range atts {
		from, to := attFrom[n], attTo[n]
		if n == last && open {
			to = end
		}
		if !from.IsZero() {
			lf, lt := time.Unix(from.Unix(), 0), time.Unix(attTo[n].Unix(), 0)
			a.When = lf.Format("Jan 2 15:04")
			switch {
			case n == last && open:
				a.When += " to now"
			case lf.Format("Jan 2") == lt.Format("Jan 2"):
				a.When += " to " + lt.Format("15:04")
			default:
				a.When += " to " + lt.Format("Jan 2 15:04")
			}
			if to.After(from) {
				a.Sec = int64(to.Sub(from).Seconds())
			}
		}
		switch ended[n] {
		case "task.failed":
			a.End, a.Bad = "failed: "+clip(or(failed[n], "no reason recorded"), 80), true
		case "task.cancelled":
			a.End = "cancelled"
		case "pr.merged":
			a.End = "merged"
		case "run.held":
			a.End, a.Bad = "held for you", true
		default:
			a.End = "started again"
			if n == last {
				a.End = "running"
			}
		}
		a.Open = n == last
	}

	// the state in one sentence, and what explains it
	total := int64(0)
	if first := attFrom[0]; !first.IsZero() && end.After(first) {
		total = int64(end.Sub(first).Seconds())
	}
	lastSec := atts[last].Sec
	stageSec := int64(0)
	if !stageAt.IsZero() && end.After(stageAt) {
		stageSec = int64(end.Sub(stageAt).Seconds())
	}
	switch {
	case tr.Outcome == "reverted" || strings.HasPrefix(tr.Outcome, "eval"):
		v.State = sentence(strings.ToUpper(tr.Outcome[:1]) + tr.Outcome[1:])
	case ended[last] == "pr.merged":
		v.State, v.StateClass = "Merged after "+dur(total)+".", "ok"
	case ended[last] == "task.failed":
		v.State, v.StateClass = "Failed after "+dur(lastSec)+".", "bad"
		v.More = capital(sentence(or(failed[last], "No reason was recorded")))
	case ended[last] == "task.cancelled":
		v.State = "Cancelled after " + dur(lastSec) + "."
	case stage == "held":
		v.State, v.StateClass = "Held for you for "+dur(stageSec)+".", "warn"
		for i := len(steps) - 1; i >= 0; i-- {
			if steps[i].Kind == "run.held" {
				v.More = capital(sentence(or(after(steps[i].Summary, 300), "No reason was recorded")))
				break
			}
		}
	default:
		doing := map[string]string{"build": "Building", "gate": "Fixing what the gate blocked", "ci": "In CI",
			"judge": "With the judge", "merge": "Approved, waiting to merge"}[stage]
		spent, limit := stageSec, int64(limits[stageKey[stage]].Seconds())
		if workLimit > 0 && (stage == "build" || stage == "gate") { // the working limit counts the whole working spell
			spent, limit = int64(workMin)*60+max(0, int64(end.Sub(workAt).Seconds())), int64(workLimit)*60
			doing = "Working"
		}
		v.State = doing + " for " + dur(spent) + "."
		switch {
		case limit > 0 && spent > limit:
			v.State, v.StateClass = "Past the "+dur(limit)+" limit.", "bad"
			v.More = doing + " for " + dur(spent) + "."
		case limit > 0:
			v.More = "The limit is " + dur(limit) + "."
		}
	}
	if last > 0 {
		note := fmt.Sprintf("This is attempt %d.", last+1)
		if why, ok := failed[last-1]; ok && ended[last] != "task.failed" {
			note += fmt.Sprintf(" Attempt %d failed: %s", last, sentence(clip(or(why, "no reason recorded"), 110)))
		}
		v.More = strings.TrimSpace(v.More + " " + note)
	}

	// anchors: a row of the open attempt, or the closed attempt that holds it
	target := func(at [2]int, id string) string {
		if at[0] < 0 {
			return ""
		}
		if at[0] != last {
			return fmt.Sprintf("#attempt-%d", at[0]+1)
		}
		if r := &atts[at[0]].Rows[at[1]]; r.ID == "" {
			r.ID = id
		} else {
			id = r.ID
		}
		return "#" + id
	}
	seen := map[string]bool{}
	for _, j := range []RunJump{{target(lastBad, "trouble"), "Latest trouble"}, {target(lastJudge, "verdict"), "The judge's verdict"}} {
		if j.Href != "" && !seen[j.Href] {
			seen[j.Href] = true
			v.Jumps = append(v.Jumps, j)
		}
	}

	// phases: time from the stages, cost from the session steps by role
	usd := map[string]float64{}
	for _, st := range steps {
		if st.CostUSD == nil {
			continue
		}
		switch st.Role {
		case "judge":
			usd["judge"] += *st.CostUSD
		case "review":
			usd["gate"] += *st.CostUSD
		default:
			usd["build"] += *st.CostUSD
		}
	}
	work := int64(0)
	for _, id := range phaseOrder {
		if id == "held" && !reached[id] {
			continue
		}
		p := RunPhase{Name: phaseNames[id], Sec: secs[id], USD: usd[id], Reached: reached[id], Now: open && stage == id}
		var parts []string
		say := func(n int, one, many string) {
			if n > 0 {
				parts = append(parts, plural(n, one, many))
			}
		}
		switch id {
		case "build":
			sessions := 0
			for _, st := range steps {
				if st.Kind == "session.started" && st.Role != "judge" {
					sessions++
				}
			}
			say(sessions, "session", "sessions")
			say(count["prompt.sent"], "prompt sent", "prompts sent")
		case "gate":
			if n := count["gate.blocked"]; n > 0 {
				parts = append(parts, "blocked "+times(n))
			}
			if n := count["gate.passed"]; n > 0 {
				parts = append(parts, "passed "+times(n))
			}
			if n := count["gate.deferred"]; n > 0 {
				parts = append(parts, "deferred "+times(n))
			}
		case "ci":
			if n := count["ci.red"]; n > 0 {
				parts = append(parts, "red "+times(n))
			} else if p.Reached {
				parts = append(parts, "no red run")
			}
		case "judge":
			if rejects > 0 {
				parts = append(parts, "rejected "+times(rejects))
			}
			if approvals > 0 {
				parts = append(parts, "approved "+times(approvals))
			}
			if rejects+approvals == 0 && p.Reached {
				parts = append(parts, "no verdict yet")
			}
		case "merge":
			if count["pr.merged"] > 0 {
				parts = append(parts, "merged")
			} else if p.Reached {
				parts = append(parts, "not merged")
			}
		case "held":
			parts = append(parts, "waiting for you "+times(count["run.held"]))
		}
		if len(parts) > 0 {
			p.Text = capital(strings.Join(parts, ", ")) + "."
		}
		if p.Now {
			p.Text = strings.TrimSpace(p.Text + " The task is here now.")
		}
		work += p.Sec
		v.MaxSec = max(v.MaxSec, p.Sec)
		v.Phases = append(v.Phases, p)
	}
	v.Lede = fmt.Sprintf("%s in %s, %s, %s.", dur(work), plural(len(atts), "attempt", "attempts"),
		plural(count["session.started"], "session", "sessions"), plural(count["prompt.sent"], "prompt", "prompts"))
	if len(atts) > 1 {
		v.Lede += " The time between attempts is not counted."
	}
	for i := len(atts) - 1; i >= 0; i-- {
		v.Attempts = append(v.Attempts, *atts[i])
	}
	return v
}

// SessionUsageView is one session's cost and tokens with the page's usage read: the argument of the "sessioncost" and
// "sessiontokens" templates, so every place that prices a session says waiting, pending and unknown the same way.
type SessionUsageView struct {
	Read ObsUsageRead
	S    *ObsSession
}

// SessionUsage pairs a session with the page's usage read for the "sessioncost" and "sessiontokens" templates.
func (p *obsPage) SessionUsage(s *ObsSession) SessionUsageView {
	return SessionUsageView{p.UsageRead, s}
}

// taskFacts are the key facts of a task's head, at most five lines of plain words. It also prices the phases from
// the sessions, so the phases, the facts and the Sessions table show the same money.
func taskFacts(t *ObsTask, v *RunView, sessions []*ObsSession) []RunFact {
	row := t.Row
	var out []RunFact
	pending := 0
	usd := map[string]float64{}
	for _, s := range sessions {
		if !s.CostKnown {
			pending++
			continue
		}
		switch s.Role {
		case "judge":
			usd["Judge"] += s.Usage.USD
		case "review":
			usd["Gate"] += s.Usage.USD
		default:
			usd["Build"] += s.Usage.USD
		}
	}
	for i := range v.Phases {
		v.Phases[i].USD = usd[v.Phases[i].Name]
	}
	cost := fmt.Sprintf("$%.2f in total: task $%.2f, judge $%.2f.", row.USD, row.USDTask, row.USDJudge)
	if v.UsageRead.Pending() {
		cost = v.UsageRead.Cost(row.USD) + "; cost totals are incomplete."
	} else if pending > 0 {
		cost += " " + plural(pending, "session is", "sessions are") + " not priced yet."
	}
	out = append(out, RunFact{"Cost", cost})
	if n := len(v.Attempts); n > 0 {
		out = append(out, RunFact{"Attempts", plural(n, "attempt", "attempts") + ", " + plural(len(sessions), "session", "sessions") + "."})
	}
	gate := "Never blocked."
	if row.GateBlocks > 0 {
		gate = "Blocked " + times(row.GateBlocks) + "."
	}
	if row.Findings > 0 {
		gate += fmt.Sprintf(" The review found %s, %d fixed.", plural(row.Findings, "problem", "problems"), row.Fixed)
	}
	out = append(out, RunFact{"Gate", gate})
	rejects := 0
	for _, x := range row.Judge {
		if strings.Contains(strings.ToUpper(x), "REJECT") {
			rejects++
		}
	}
	judge := "No verdict yet."
	switch ok := len(row.Judge) - rejects; {
	case rejects > 0 && ok > 0:
		judge = "Rejected " + times(rejects) + ", then approved."
	case rejects > 0:
		judge = "Rejected " + times(rejects) + "."
	case ok > 0:
		judge = "Approved."
	}
	if row.CIRounds > 0 {
		judge += " CI was red " + times(row.CIRounds) + "."
	}
	if row.Refreshes > 0 {
		judge += " Refreshed from the base branch " + times(row.Refreshes) + "."
	}
	out = append(out, RunFact{"Judge and CI", judge})
	if row.Criteria > 0 {
		crit := fmt.Sprintf("%d of %d proven.", row.Proven, row.Criteria)
		if row.Manual > 0 {
			crit += fmt.Sprintf(" %d left for a manual check.", row.Manual)
		}
		out = append(out, RunFact{"Criteria", crit})
	}
	return out
}

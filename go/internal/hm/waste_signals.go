package hm

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// wake is one planner.woken line with the planner session $ it is priced at.
type wake struct {
	at      time.Time
	items   []int64
	reasons []string
	usd     float64
}

type wasteCtx struct {
	r        *Runner
	o        *Obs
	evs      []Event // every event, oldest first
	now      time.Time
	from     time.Time
	wakes    []wake // every wake (the per-wake price needs the whole history)
	byTask   map[string][]Event
	obsTask  map[string]*ObsTask
	outcomes int
	wakeLeft []float64          // $ of each wake no finding has claimed yet: a wake is priced once
	taskLeft map[string]float64 // the same for a task's $ in the window
}

func newWasteCtx(r *Runner, o *Obs, evs []Event, now, from time.Time) *wasteCtx {
	w := &wasteCtx{r: r, o: o, evs: evs, now: now, from: from, byTask: map[string][]Event{}, obsTask: map[string]*ObsTask{}, taskLeft: map[string]float64{}}
	for _, e := range evs {
		if e.TaskID != "" {
			w.byTask[e.TaskID] = append(w.byTask[e.TaskID], e)
		}
		if e.Event == "planner.woken" {
			wk := wake{at: evTime(e)}
			if xs, ok := e.Data["items"].([]any); ok {
				for _, x := range xs {
					if f, ok := x.(float64); ok {
						wk.items = append(wk.items, int64(f))
					}
				}
			}
			if xs, ok := e.Data["reasons"].([]any); ok {
				for _, x := range xs {
					if s, ok := x.(string); ok {
						wk.reasons = append(wk.reasons, s)
					}
				}
			}
			w.wakes = append(w.wakes, wk)
		}
	}
	for _, t := range o.Tasks {
		w.obsTask[t.Task] = t
	}
	// a planner session's $ is shared by the wakes that fell in its life
	var ps []*ObsSession
	for _, s := range o.Sessions {
		if s.Role == "planner" {
			ps = append(ps, s)
		}
	}
	sort.Slice(ps, func(i, j int) bool { return parseTS(ps[i].Start).Before(parseTS(ps[j].Start)) })
	owner := make([]*ObsSession, len(w.wakes))
	n := map[*ObsSession]int{}
	for i, wk := range w.wakes {
		for _, s := range ps {
			if !parseTS(s.Start).After(wk.at) {
				owner[i] = s
			}
		}
		if owner[i] != nil {
			n[owner[i]]++
		}
	}
	for i := range w.wakes {
		if s := owner[i]; s != nil {
			w.wakes[i].usd = s.Usage.USD / float64(n[s])
		}
		w.wakeLeft = append(w.wakeLeft, w.wakes[i].usd)
	}
	return w
}

// claimWake takes up to share of wake i's $ (share 1 = all of it) from what is left, so two findings never count a wake twice.
func (w *wasteCtx) claimWake(i int, share float64) float64 {
	want := w.wakes[i].usd * share
	if want > w.wakeLeft[i] {
		want = w.wakeLeft[i]
	}
	w.wakeLeft[i] -= want
	return want
}

// claimTask is claimWake for a task: its $ in the window from `from` on is counted by one finding only.
func (w *wasteCtx) claimTask(task string, from time.Time) float64 {
	left, ok := w.taskLeft[task]
	if !ok {
		left = w.taskSpend(task, w.from, w.now)
	}
	want := w.taskSpend(task, from, w.now)
	if want > left {
		want = left
	}
	w.taskLeft[task] = left - want
	return want
}

func (w *wasteCtx) inWindow(t time.Time) bool { return !t.Before(w.from) && !t.After(w.now) }

// sessionSpan is the time a session ran: start to its end, else its last line (a planner session lives until now).
func sessionSpan(s *ObsSession, now time.Time) (time.Time, time.Time) {
	a := parseTS(s.Start)
	b := parseTS(s.End)
	if b.IsZero() && len(s.Events) > 0 {
		b = evTime(s.Events[len(s.Events)-1])
	}
	if s.Role == "planner" && s.End == "" {
		b = now
	}
	if b.Before(a) {
		b = a
	}
	return a, b
}

// spendBetween is the $ of the sessions that match (nil = all) inside [from, to]: a session's total is spread evenly
// over the time it ran; one with no extent counts whole at its start.
func (o *Obs) spendBetween(match func(*ObsSession) bool, from, to time.Time) float64 {
	var sum float64
	for _, s := range o.Sessions {
		if match != nil && !match(s) {
			continue
		}
		a, b := sessionSpan(s, o.Now)
		if !b.After(a) {
			if !a.Before(from) && !a.After(to) {
				sum += s.Usage.USD
			}
			continue
		}
		lo, hi := a, b
		if from.After(lo) {
			lo = from
		}
		if to.Before(hi) {
			hi = to
		}
		if hi.After(lo) {
			sum += s.Usage.USD * float64(hi.Sub(lo)) / float64(b.Sub(a))
		}
	}
	return sum
}

// taskSpend is the $ of one task's sessions inside [from, to].
func (w *wasteCtx) taskSpend(task string, from, to time.Time) float64 {
	t := w.obsTask[task]
	if t == nil {
		return 0
	}
	return w.o.spendBetween(func(s *ObsSession) bool { return s.TaskKey == t.Key }, from, to)
}

// productiveEvents are the planner-visible steps that show a wake did something. Task creation and edits are not
// logged, so a dispatch right after a wake counts as one too.
var productiveEvents = map[string]bool{"task.cancelled": true, "task.retried": true, "task.dispatched": true,
	"ask.added": true, "ask.answered": true, "ask.withdrawn": true, "goal.checked": true, "goal.closed": true,
	"goal.changed": true, "task.added": true, "task.updated": true}

// idleWakes: a wake whose gap to the next wake holds nothing but planner.work_done.
func (w *wasteCtx) idleWakes() []WasteFinding {
	var f WasteFinding
	for i, wk := range w.wakes {
		if !w.inWindow(wk.at) {
			continue
		}
		end := w.now
		if i+1 < len(w.wakes) {
			end = w.wakes[i+1].at
		}
		idle := true
		for _, e := range w.evs {
			if t := evTime(e); t.After(wk.at) && t.Before(end) && productiveEvents[e.Event] {
				idle = false
				break
			}
		}
		if !idle {
			continue
		}
		if f.Count == 0 {
			f = WasteFinding{Kind: WasteIdleWake, Subject: "planner", Since: wk.at.Format(time.RFC3339),
				Hint: "the planner woke and changed nothing; wake it only for a decision, and close work rows without a wake"}
		}
		f.Count++
		f.USD += w.claimWake(i, 1)
	}
	if f.Count == 0 {
		return nil
	}
	return []WasteFinding{f}
}

// redelivery: the same planner work row delivered in 3 or more wakes.
func (w *wasteCtx) redelivery() []WasteFinding {
	seen := map[int64]int{}
	for _, wk := range w.wakes {
		if w.inWindow(wk.at) {
			for _, id := range wk.items {
				seen[id]++
			}
		}
	}
	var f WasteFinding
	var ids []string
	first := map[int64]int{}
	for i, wk := range w.wakes {
		if !w.inWindow(wk.at) || len(wk.items) == 0 {
			continue
		}
		for _, id := range wk.items {
			if seen[id] < 3 {
				continue
			}
			first[id]++
			if first[id] == 1 {
				ids = append(ids, fmt.Sprint(id))
				continue
			}
			if f.Count == 0 {
				f = WasteFinding{Kind: WasteRedelivery, Since: wk.at.Format(time.RFC3339)}
			}
			f.Count++
			f.USD += w.claimWake(i, 1/float64(len(wk.items)))
		}
	}
	if f.Count == 0 {
		return nil
	}
	if len(ids) > 6 {
		ids = append(ids[:6], "...")
	}
	f.Subject = "work rows " + strings.Join(ids, ",")
	f.Hint = fmt.Sprintf("%d rows came back %d extra times; the planner must close or ack a row it has seen", len(ids), f.Count)
	return []WasteFinding{f}
}

// headEvents walks a task's events and calls fn with the head known at that line (set by the events that carry one).
func headEvents(evs []Event, fn func(e Event, head string)) {
	head := ""
	for _, e := range evs {
		if h, _ := e.Data["head"].(string); h != "" {
			head = h
		}
		fn(e, head)
	}
}

func (w *wasteCtx) sortedTasks() []string {
	var ids []string
	for id := range w.byTask {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// churn finds tasks where the same head (or the same gate block) repeats; kind, event and key pick the signal.
func (w *wasteCtx) churn(kind, hint string, min int, match func(Event) bool, key func(e Event, head string) string) []WasteFinding {
	var out []WasteFinding
	for _, id := range w.sortedTasks() {
		count := map[string]int{}
		var first time.Time
		headEvents(w.byTask[id], func(e Event, head string) {
			if !match(e) || !w.inWindow(evTime(e)) {
				return
			}
			k := key(e, head)
			count[k]++
			if count[k] == 2 && (first.IsZero() || evTime(e).Before(first)) {
				first = evTime(e)
			}
		})
		n := 0
		for _, c := range count {
			if c >= min && c > n {
				n = c
			}
		}
		if n == 0 {
			continue
		}
		out = append(out, WasteFinding{Kind: kind, Subject: id, Since: first.Format(time.RFC3339), Count: n,
			USD: w.claimTask(id, first), Hint: hint})
	}
	return out
}

func (w *wasteCtx) ciChurn() []WasteFinding {
	out := w.churn(WasteCIChurn, "CI went red again on the same head; fix the cause locally before pushing, or hold the run", 2,
		func(e Event) bool { return e.Event == "ci.red" }, func(_ Event, head string) string { return head })
	have := map[string]bool{}
	for _, f := range out {
		have[f.Subject] = true
	}
	runs, err := w.r.Store.Runs()
	if err != nil {
		return out
	}
	max := cfgInt(w.r.Store, "ci_rounds_max")
	for _, run := range runs {
		if have[run.Task] || run.Eval || run.State == "merged" || run.CIRounds < max {
			continue
		}
		var first time.Time
		for _, e := range w.byTask[run.Task] {
			if e.Event == "ci.red" && w.inWindow(evTime(e)) {
				first = evTime(e)
				break
			}
		}
		if first.IsZero() {
			continue
		}
		out = append(out, WasteFinding{Kind: WasteCIChurn, Subject: run.Task, Since: first.Format(time.RFC3339), Count: run.CIRounds,
			USD: w.claimTask(run.Task, first), Hint: "red CI rounds reached ci_rounds_max without a merge"})
	}
	return out
}

func (w *wasteCtx) reviewChurn() []WasteFinding {
	return w.churn(WasteReviewChurn, "the judge rejected the same head more than once; check that the spec and the acceptance list agree", 2,
		func(e Event) bool {
			v, _ := e.Data["verdict"].(string)
			return e.Event == "judge.verdict" && strings.EqualFold(v, "reject")
		}, func(_ Event, head string) string { return head })
}

func (w *wasteCtx) gateChurn() []WasteFinding {
	return w.churn(WasteGateChurn, "the Stop gate blocked on the same problems again; the session is not reading the block message", 2,
		func(e Event) bool { return e.Event == "gate.blocked" },
		func(e Event, _ string) string { return fmt.Sprint(e.Data["problems"]) })
}

// heldWaiting: runs held longer than waste_held_h and the planner wakes that named them.
func (w *wasteCtx) heldWaiting() []WasteFinding {
	limit := time.Duration(wasteF(w.r.Store, "waste_held_h") * float64(time.Hour))
	var out []WasteFinding
	for _, id := range w.sortedTasks() {
		var held time.Time
		for _, e := range w.byTask[id] {
			switch e.Event {
			case "run.held":
				if held.IsZero() {
					held = evTime(e)
				}
			case "pr.merged", "task.cancelled", "task.failed", "run.approved", "task.retried", "task.dispatched":
				if !held.IsZero() && evTime(e).After(held) {
					held = time.Time{}
				}
			}
		}
		if held.IsZero() || w.now.Sub(held) < limit {
			continue
		}
		f := WasteFinding{Kind: WasteHeld, Subject: id, Since: held.Format(time.RFC3339),
			Hint: fmt.Sprintf("held for %s; answer the owner question or cancel the run so it stops waking the planner", w.now.Sub(held).Round(time.Minute))}
		for i, wk := range w.wakes {
			if !w.inWindow(wk.at) || wk.at.Before(held) {
				continue
			}
			for _, rs := range wk.reasons {
				if strings.Contains(rs, id) {
					f.Count++
					f.USD += w.claimWake(i, 1/float64(len(wk.reasons)))
					break
				}
			}
		}
		if f.Count > 0 {
			out = append(out, f)
		}
	}
	return out
}

// mainRed: a main_ci.red until the next passing main gate_cmd of that project; the $ is all spend meanwhile (soft).
func (w *wasteCtx) mainRed() []WasteFinding {
	var out []WasteFinding
	for i, e := range w.evs {
		if e.Event != "main_ci.red" {
			continue
		}
		start, end := evTime(e), w.now
		for _, g := range w.evs[i+1:] {
			if g.Event == "ci_gate.gate_cmd" && g.Project == e.Project && g.Data["main"] == true && g.Data["exit"] == float64(0) {
				end = evTime(g)
				break
			}
		}
		if end.Before(w.from) || start.After(w.now) {
			continue
		}
		lo := start
		if w.from.After(lo) {
			lo = w.from
		}
		slug, _ := e.Data["repo"].(string)
		out = append(out, WasteFinding{Kind: WasteMainRed, Subject: or(slug, e.Project), Since: start.Format(time.RFC3339), Count: 1, Soft: true,
			USD:  w.o.spendBetween(nil, lo, end),
			Hint: fmt.Sprintf("main was red for %s; all spend in that time is shown (fixing it is not waste)", end.Sub(start).Round(time.Minute))})
	}
	return out
}

// noOutcome: a task over task_budget_usd with no merge, and windows of waste_window_h with money and no outcome.
func (w *wasteCtx) noOutcome() []WasteFinding {
	var out []WasteFinding
	if budget := wasteF(w.r.Store, "task_budget_usd"); budget > 0 {
		keys := make([]string, 0, len(w.o.Tasks))
		for k := range w.o.Tasks {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			t := w.o.Tasks[k]
			if t.Row.Eval || t.Row.Outcome == "merged" || t.Row.USD <= budget {
				continue
			}
			spent := w.claimTask(t.Task, w.from) // only the part inside the window is waste of this report
			if spent < 0.01 {
				continue
			}
			out = append(out, WasteFinding{Kind: WasteNoOutcome, Subject: t.Task, USD: spent, Since: t.Start, Count: len(t.Sessions),
				Hint: fmt.Sprintf("the task cost more than task_budget_usd ($%.0f) and has no merge (%s); read why before retrying", budget, t.Row.Outcome)})
		}
	}
	span := time.Duration(wasteF(w.r.Store, "waste_window_h") * float64(time.Hour))
	limit := wasteF(w.r.Store, "waste_window_usd")
	if span <= 0 || limit <= 0 {
		return out
	}
	var outcomeAt []time.Time
	for _, e := range w.evs {
		if outcomeEvents[e.Event] {
			outcomeAt = append(outcomeAt, evTime(e))
		}
	}
	hasOutcome := func(a, b time.Time) bool {
		for _, t := range outcomeAt {
			if !t.Before(a) && t.Before(b) {
				return true
			}
		}
		return false
	}
	step := span / 2
	if span >= w.now.Sub(w.from) { // one window covers the report
		step = span
	}
	var f WasteFinding
	for a := w.from; a.Before(w.now); {
		b := a.Add(span)
		if b.After(w.now) {
			b = w.now
		}
		if usd := w.o.spendBetween(nil, a, b); usd > limit && !hasOutcome(a, b) {
			if f.Count == 0 {
				f = WasteFinding{Kind: WasteNoOutcome, Subject: "factory", Soft: true, Since: a.Format(time.RFC3339),
					Hint: fmt.Sprintf("no merge in %s windows that spent over $%.0f (context: the causes are the other findings); look at what the sessions were doing (hivemill report, obs Spend)", span, limit)}
			}
			f.Count++
			f.USD += usd * float64(step) / float64(span) // windows overlap by half: count each half once
		}
		if !b.Before(w.now) {
			break
		}
		a = a.Add(step)
	}
	if f.Count > 0 {
		out = append(out, f)
	}
	return out
}

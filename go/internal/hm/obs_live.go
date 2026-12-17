package hm

import (
	"encoding/json"
	"time"
)

func onlySupportingEvents(events []Event) bool {
	for _, e := range events {
		if e.Event != "boss.decision" && e.Event != "gate.proof_run" {
			return false
		}
	}
	return true
}

// reconcileObs reads a single snapshot for both the page and its unfiltered
// summary. Fetch open runs (including retries) and the few finished records
// whose terminal event is missing. Pulled logs have a separate task namespace.
func (r *Runner) reconcileObs(page, full *Obs) error {
	sq, ok := r.Store.(*SQLite)
	if !ok {
		return nil
	}
	me := r.Machine()
	var ids []string
	for _, t := range full.Tasks {
		if t.Origin == me && t.Terminal == "" && !t.Row.release {
			ids = append(ids, t.Task)
		}
	}
	b, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	runs, err := sq.queryRuns(`SELECT task,data FROM hm_runs WHERE `+openRunWhere+
		` OR task IN (SELECT value FROM json_each(?))`, string(b))
	if err != nil {
		return err
	}
	for i := range runs {
		full.applyRun(me, &runs[i])
		if page != full {
			page.applyRun(me, &runs[i])
		}
	}
	return nil
}

func (o *Obs) applyRun(me string, x *Run) {
	k := TaskKey(me, x.Task)
	t := o.Tasks[k]
	open := Active(x.State) || heldForOwner(x)
	machine := or(x.Machine, me)
	if machine == localMachine {
		machine = me
	}
	if t == nil {
		// A run can precede its dispatch event. Its harness is unknown.
		if !open || x.Eval || !o.Filter.onMachine(machine) || o.Filter.Harness != "" {
			return
		}
		t = &ObsTask{Key: k, Origin: me, Task: x.Task, Machine: machine, Start: x.Dispatched,
			Last: x.Dispatched, Row: Row{Task: x.Task, Outcome: "open"}}
		o.Tasks[k] = t
	}
	if t.Row.release {
		return
	}
	t.Row.stateFrom(x)
	t.PR = or(x.PRURL, t.PR)
	t.Goal, t.Project = or(x.Goal, t.Goal), or(x.Project, t.Project)
	if open {
		if !o.Filter.onMachine(machine) {
			delete(o.Tasks, k)
			return
		}
		t.Machine = machine
		t.live, t.Terminal, t.Row.Eval = x, "", x.Eval
	} else if t.Terminal == "" {
		t.Terminal = or(x.Ended, or(x.Merged, t.Last))
	}
}

// Apply a stage change missing from the log to elapsed time as well as the
// label. Do not keep charging the old stage while the run waits elsewhere.
func (w *stageWalk) applyCurrent(x *Run, now time.Time) {
	stage, since := currentStage(x, w.Stage, w.Since)
	if stage == w.Stage && since.Equal(w.Since) {
		return
	}
	w.Stage, w.Since = stage, since
	if since.IsZero() || since.After(now) {
		return
	}
	for len(w.Spans) > 0 && !w.Spans[len(w.Spans)-1].start.Before(since) {
		w.Spans = w.Spans[:len(w.Spans)-1]
	}
	if n := len(w.Spans); n > 0 && w.Spans[n-1].end.After(since) {
		w.Spans[n-1].end = since
	}
	w.Spans = append(w.Spans, stageSpan{start: since, end: now, stage: stage})
}

// currentStage retains the event clock when it still describes this run.
// In particular, a PR in merging can be back in CI on its current head.
func currentStage(x *Run, stage string, since time.Time) (string, time.Time) {
	next, at := "build", x.RoundStart
	switch {
	case heldForOwner(x):
		next, at = "held", x.HeldAt
	case x.State == Working:
		if (stage == "gate" || stage == "ci") && !since.Before(parseTS(x.Dispatched)) {
			next = stage
		}
	case x.State == Judging:
		next = "judge"
	case x.State == Gated:
		next, at = "ci", x.Gated
	default:
		next, at = "merge", x.Gated
	}
	if f := x.Flow; f != nil && (f.Head == "" || f.Head == x.Head) && (x.State == Gated || x.State == Merging) {
		switch f.State {
		case FlowCIQueued, FlowCIRunning:
			next, at = "ci", f.Since
		case FlowReview:
			next, at = "judge", f.Since
		case FlowMergeReady, FlowMainWait, FlowRefresh:
			next, at = "merge", f.Since
		}
	}
	start := parseTS(x.Dispatched)
	if stage == next && !since.Before(start) && !since.IsZero() {
		return next, since
	}
	if ts := parseTS(at); !ts.IsZero() && !ts.Before(start) {
		return next, ts
	}
	return next, start
}

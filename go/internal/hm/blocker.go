package hm

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// The blocker alert: once no task could start for blocker_alert_s, the owner hears which tasks the queue waits on, so
// they never have to ask what blocks what. The text comes from the store alone.

const (
	blockerKind  = "hivemill-blocked"
	blockerLines = 5 // blocking tasks named in one alert
)

// blockerAlert is each pass's look at a starved queue (noneStartable). It alerts once the queue has been starved for
// blocker_alert_s, again every alert_every_s at most, and closes the feed row when a task is startable.
func (r *Runner) blockerAlert(now time.Time) error {
	s, err := r.sq()
	if err != nil {
		return err
	}
	ready, blocked, err := r.Queue(csv(r.Store.Cfg("projects")))
	if err != nil {
		return err
	}
	// a preflight hold has its own owner alert (hivemill-preflight) naming the missing item
	blocked = slices.DeleteFunc(blocked, func(b BlockedTask) bool { return b.Kind == BlockedPreflight })
	if r.noneStartable(ready, blocked) == "" {
		// drain or a full cap restarts the delay but starts nothing: only a startable task, or no todo task, closes
		if len(ready) > 0 || len(blocked) == 0 {
			if err := s.CloseAlertKind(blockerKind); err != nil {
				return err
			}
		}
		if r.Store.Meta("blocked_since") == "" {
			return nil
		}
		return r.Store.SetMeta("blocked_since", "")
	}
	since, err := time.Parse(time.RFC3339, r.Store.Meta("blocked_since"))
	if err != nil {
		since = now
		if err := r.Store.SetMeta("blocked_since", now.Format(time.RFC3339)); err != nil {
			return err
		}
	}
	if now.Sub(since) < time.Duration(cfgInt(r.Store, "blocker_alert_s"))*time.Second {
		return nil
	}
	every := time.Duration(cfgInt(r.Store, "alert_every_s")) * time.Second
	if ts, err := time.Parse(time.RFC3339, r.Store.Meta("blocked_alerted")); err == nil && now.Sub(ts) < every {
		return nil
	}
	text := r.blockerText(now, since, blocked)
	if _, err := s.ReplaceAlert(blockerKind, "queue", "hivemill task list --blocked"); err != nil {
		return err
	}
	if err := r.Store.SetMeta("blocked_alerted", now.Format(time.RFC3339)); err != nil {
		return err
	}
	_ = r.Log.Emit("owner.alert", nil, Event{Data: map[string]any{"kind": blockerKind, "text": truncate(text, 500)}})
	r.ownerAlert(blockerKind, text)
	return nil
}

// blockerText names the unfinished dependencies of the blocked todo tasks, most dependents first.
func (r *Runner) blockerText(now, since time.Time, blocked []BlockedTask) string {
	waiting := map[string]int{}
	for _, b := range blocked {
		var deps []string
		_ = json.Unmarshal([]byte(b.Task.DependsOn), &deps)
		slices.Sort(deps)
		for _, id := range slices.Compact(deps) {
			if r.depStatus(id) != "done" {
				waiting[id]++
			}
		}
	}
	ids := make([]string, 0, len(waiting))
	for id := range waiting {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int { return cmp.Or(cmp.Compare(waiting[b], waiting[a]), cmp.Compare(a, b)) })
	n := blockedCounts(blocked)
	lines := []string{fmt.Sprintf("no task can start for %s: %d todo (%d blocked by deps, %d by lint, %d by preflight, %d have a run%s)",
		waitText(now.Sub(since)), len(blocked), n[BlockedDeps], n[BlockedLint], n[BlockedPreflight], n[BlockedRun], reservedNote(n))}
	for _, id := range ids[:min(len(ids), blockerLines)] {
		state, stop := r.blockerState(id, now)
		lines = append(lines, fmt.Sprintf("%s: %d todo waiting; %s", id, waiting[id], state))
		if stop {
			// Retry preserves holds and failure budgets; never bypass it with a fresh run.
			lines = append(lines, "hivemill run stop "+id, "after resolving the cause: hivemill task retry "+id)
		}
	}
	return strings.Join(lines, "\n")
}

// blockerState says what a blocking task is doing and for how long, with its PR; stop reports a local CI wait past a
// limit, which `hivemill run stop` ends: the job running past gate_timeout_s, or the whole wait past ci_timeout_s.
func (r *Runner) blockerState(id string, now time.Time) (text string, stop bool) {
	if IsGoalDep(id) {
		return "goal " + r.depStatus(id), false
	}
	run, err := r.Store.Run(id)
	if err != nil || run == nil {
		t, err := r.Store.Task(id)
		if err != nil {
			return "missing", false
		}
		return t.Status + ", no run", false
	}
	state, since := run.State, run.Ended
	var flow FlowState
	if run.Flow != nil {
		flow = *run.Flow
	}
	local := "" // "queued" or "running"
	switch {
	case heldForOwner(run) || stoppedOwnerHold(run):
		state = "held for the owner"
		if flow.State == FlowHeldOwner {
			since = flow.Since
		}
	case run.State == Working:
		since = run.RoundStart
	case run.State == Judging || run.State == Judged:
		state, since = "judging", run.Gated
		if flow.State == FlowJudge {
			since = flow.Since
		}
	case run.State == Gated || run.State == Merging:
		since = or(flow.Since, run.Gated)
		if run.State == Gated {
			switch flow.State {
			case FlowCIQueued:
				state = "CI queued"
			case FlowCIRunning:
				state = "CI running"
			}
			if run.CI != nil && flow.State == "" {
				since = time.Unix(run.CI.Since, 0).Format(time.RFC3339)
			}
		}
		// localjob.go writes the hold as "local CI queued since <t>" or "local CI running since <t>"
		// a finished job (LocalCI on this head) leaves the hold in place until the next poll
		done := run.LocalCI != nil && run.LocalCI.Head == run.Head
		if hold, ok := strings.CutPrefix(run.MergeHold, errLocalCIRunning.Error()+" "); ok && !done {
			if what, at, ok := strings.Cut(hold, " since "); ok {
				state, since, local = "local CI "+what, strings.TrimSuffix(at, " ("+ciRequeued+")"), what
			}
		}
	}
	at, err := time.Parse(time.RFC3339, since)
	if err == nil {
		state += " for " + waitText(now.Sub(at))
	}
	if local != "" {
		// the gate's limit counts the job's own time, never its time in the queue
		_, limit := r.projectGate(run.Project)
		stop = local == "running" && err == nil && limit > 0 && now.Sub(at) >= limit
		// ci_timeout_s counts the whole wait on this head, queued time included
		if run.CI != nil && (err != nil || run.CI.Since < at.Unix()) {
			at, err = time.Unix(run.CI.Since, 0), nil
		}
		stop = stop || err == nil && now.Sub(at) >= time.Duration(cfgInt(r.Store, "ci_timeout_s"))*time.Second
	}
	if run.PRURL != "" {
		state += " " + run.PRURL
	}
	return state, stop
}

// waitText is a wait in whole minutes: "45m", "2h05m".
func waitText(d time.Duration) string {
	m := max(0, int(d/time.Minute))
	if m < 60 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dh%02dm", m/60, m%60)
}

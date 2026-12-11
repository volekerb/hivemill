package hm

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// Why a pass skips a todo task.
const (
	BlockedRun = "run"
	// BlockedReserved is a task an outside owner finishes by hand: no run, so it is counted apart from BlockedRun.
	BlockedReserved = "reserved"
	BlockedLint     = "lint"
	BlockedDeps     = "deps"
	// BlockedPreflight is a task of a project whose environment lacks what its sessions or gate need (projectpreflight.go).
	BlockedPreflight = "preflight"
)

// BlockedTask is a todo task a pass skips: Kind is one of the Blocked constants, Reason is what the owner reads.
type BlockedTask struct {
	Task         Task
	Kind, Reason string
}

// Queue splits the todo coder tasks of the active goals of these projects into those a pass would start (deps done, spec
// set, spec gate passing, never run, or retried: a task with a run is started again only after `hivemill task retry`,
// on its own branch and PR) and those it skips, each with the first reason that holds: reserved, a run, then lint, deps, then the project preflight.
func (r *Runner) Queue(projects []string) (ready []Task, blocked []BlockedTask, err error) {
	ts, err := r.Store.ReadyTasks(projects)
	if err != nil || len(ts) == 0 {
		return nil, nil, err
	}
	done, err := r.Store.DoneTasks()
	if err != nil {
		return nil, nil, err
	}
	preflight := map[string][]string{}
	now := time.Now()
	for _, t := range ts {
		skip := func(kind, reason string) { blocked = append(blocked, BlockedTask{t, kind, reason}) }
		if why := r.reservedWork(t.ID); why != "" {
			skip(BlockedReserved, why)
			continue
		}
		if old, _ := r.Store.Run(t.ID); old != nil && !r.retryPending(t.ID, old) {
			why := "has a run (`hivemill task retry` starts a failed one again)"
			switch {
			case stoppedOwnerHold(old):
				why = "stopped by run stop while held for the owner: ask the owner"
			case old.State == Cancelled && old.Eval:
				why = "has a stopped eval run"
			case old.State == Cancelled:
				why = "stopped by run stop (`hivemill task retry` starts it again)"
			}
			skip(BlockedRun, why)
			continue
		}
		release := t.Kind == KindRelease // it has no session, so no spec and no criteria to gate
		if !release && strings.TrimSpace(t.Spec) == "" {
			skip(BlockedLint, "lint: no spec")
			continue
		}
		if probs := DispatchProblems(t.Acceptance); !release && len(probs) > 0 {
			skip(BlockedLint, "lint: "+probs[0])
			continue
		}
		var deps, open []string
		_ = json.Unmarshal([]byte(t.DependsOn), &deps)
		_, dead := r.deadDeps(t)
		for _, d := range deps {
			if done[d] {
				continue
			}
			if why := dead[d]; why != "" { // can never be done: re-point or drop it
				open = append(open, d+" "+why)
				continue
			}
			state := r.depStatus(d)
			if state == "done" { // a done goal; done tasks are skipped above
				continue
			}
			open = append(open, fmt.Sprintf("%s (%s)", d, state))
		}
		if len(open) > 0 {
			skip(BlockedDeps, "deps: "+strings.Join(open, ", "))
			continue
		}
		if !release {
			problems, ok := preflight[t.Project]
			if !ok {
				problems = r.projectPreflight(t.Project, now)
				preflight[t.Project] = problems
			}
			if len(problems) > 0 {
				skip(BlockedPreflight, "preflight: "+strings.Join(problems, "; "))
				continue
			}
		}
		ready = append(ready, t)
	}
	return ready, blocked, nil
}

// depStatus is the status of the task or goal a depends entry names, "missing" when there is none.
func (r *Runner) depStatus(id string) string {
	if IsGoalDep(id) {
		if g, err := r.Store.Goal(id); err == nil {
			return g.Status
		}
	} else if t, err := r.Store.Task(id); err == nil {
		return t.Status
	}
	return "missing"
}

// ReadyIn are the tasks of these projects a pass would start (see Queue).
func (r *Runner) ReadyIn(projects []string) ([]Task, error) {
	ready, _, err := r.Queue(projects)
	return ready, err
}

// ListQueue is `hivemill task list --startable|--blocked` over the configured projects.
func (r *Runner) ListQueue(w io.Writer, showBlocked bool) error {
	ready, blocked, err := r.Queue(csv(r.Store.Cfg("projects")))
	if err != nil {
		return err
	}
	if showBlocked {
		for _, b := range blocked {
			fmt.Fprintf(w, "%s %s %s: %s\n", b.Task.ID, b.Task.Goal, b.Task.Title, b.Reason)
		}
		return nil
	}
	for _, t := range ready {
		fmt.Fprintf(w, "%s %s %s\n", t.ID, t.Goal, t.Title)
	}
	return nil
}

// reservedNote is ", N reserved for an outside owner" when n tasks are reserved, "" otherwise.
func reservedNote(n map[string]int) string {
	if n[BlockedReserved] == 0 {
		return ""
	}
	return fmt.Sprintf(", %d reserved for an outside owner", n[BlockedReserved])
}

func blockedCounts(blocked []BlockedTask) map[string]int {
	n := map[string]int{}
	for _, b := range blocked {
		n[b.Kind]++
	}
	return n
}

// noneStartable is the planner's level reason for a starved queue: a run slot is free, no task of the configured projects
// is startable and todo tasks exist ("" otherwise, and while drain or max_waiting holds dispatch). Once the planner heard
// it, it holds with every slot busy too, so a slot that fills and frees again is not news. planner_fp says it was heard
// while it holds; planner_heard still says so after it flapped and left planner_fp. No spaces, as every level.
func (r *Runner) noneStartable(ready []Task, blocked []BlockedTask) string {
	// a drained project's tasks are neither startable nor news
	ready = slices.DeleteFunc(slices.Clone(ready), func(t Task) bool { return r.ProjectDraining(t.Project) })
	blocked = slices.DeleteFunc(slices.Clone(blocked), func(b BlockedTask) bool { return r.ProjectDraining(b.Task.Project) })
	if len(ready) > 0 || len(blocked) == 0 {
		return ""
	}
	working, waits, err := r.runCounts()
	if err != nil || r.Draining() || waits >= cfgInt(r.Store, "max_waiting") ||
		(working >= cfgInt(r.Store, "max_concurrent") && !strings.Contains(r.Store.Meta("planner_fp"), "none_startable:") &&
			!strings.Contains(r.Store.Meta("planner_heard"), "none_startable=")) {
		return ""
	}
	n := blockedCounts(blocked)
	why := fmt.Sprintf("none_startable:todo=%d,blocked_by_deps=%d,blocked_by_lint=%d", len(blocked), n[BlockedDeps], n[BlockedLint])
	if n[BlockedRun] > 0 {
		why += fmt.Sprintf(",have_a_run=%d", n[BlockedRun])
	}
	if n[BlockedPreflight] > 0 {
		why += fmt.Sprintf(",blocked_by_preflight=%d", n[BlockedPreflight])
	}
	if n[BlockedReserved] > 0 {
		why += fmt.Sprintf(",reserved=%d", n[BlockedReserved])
	}
	return why
}

// reportUnstartable emits one task.unstartable event for each task that newly fails the spec gate. A task that was fixed
// leaves the remembered list, so a later failure is reported again; one that only left the queue for a while (its goal
// paused, its project out of config projects) stays on it.
func (r *Runner) reportUnstartable() error {
	ready, blocked, err := r.Queue(csv(r.Store.Cfg("projects")))
	if err != nil {
		return err
	}
	told := csv(r.Store.Meta("unstartable"))
	var now []string
	queued := map[string]bool{}
	for _, t := range ready {
		queued[t.ID] = true
	}
	for _, b := range blocked {
		queued[b.Task.ID] = true
		if b.Kind != BlockedLint {
			continue
		}
		if !slices.Contains(told, b.Task.ID) {
			if err := r.Log.Emit("task.unstartable", nil, Event{TaskID: b.Task.ID, GoalID: b.Task.Goal, Project: b.Task.Project,
				Data: map[string]any{"reason": b.Reason}}); err != nil {
				return err
			}
			r.printf("%s: unstartable: %s\n", b.Task.ID, b.Reason)
		}
		now = append(now, b.Task.ID)
	}
	for _, id := range told {
		if t, err := r.Store.Task(id); err == nil && !queued[id] && t.Status == "todo" && t.Kind != KindRelease &&
			(strings.TrimSpace(t.Spec) == "" || len(DispatchProblems(t.Acceptance)) > 0) {
			now = append(now, id)
		}
	}
	slices.Sort(told)
	slices.Sort(now)
	if slices.Equal(told, now) {
		return nil
	}
	return r.Store.SetMeta("unstartable", strings.Join(now, ","))
}

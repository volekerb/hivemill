package hm

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// The build cop (docs/option-b-runner.md): a failure outside any task (main red, a gate that cannot run, a worker guard
// binary that is missing or stale, a run held for a mechanical reason) had no owner, so it waited for a person. When the
// runner's own retry has not cleared it, the pass files one top-priority task for the incident, which a normal task
// session fixes through the normal gate and judge. There is no resident session and no timer: detection reads data the
// pass already holds, and an incident that is quiet costs nothing.
//
// One incident is one key. The key's entry (hm_config meta "buildcop") names its task. While that task is open nothing
// more is filed. A failed task is retried in place once (`hivemill task retry`, never re-filed: owner 2026-11-27); when
// it has failed twice the owner is alerted once with the diagnosis, and nothing more is filed for the incident.

const (
	buildCopGoal   = "Build cop"           // the project's standing goal of incident tasks
	buildCopIntent = "build cop incidents" // marks it, as "release builds" marks the release bucket
	buildCopMeta   = "buildcop"            // meta key of the incident entries
	buildCopAlert  = "buildcop"            // owner alert kind of an escalation
	// buildCopGuardAge is how long a settled guard incident is remembered: the pass does not look for it, so no
	// undetected key could release it.
	buildCopGuardAge = 24 * time.Hour
)

// Incident kinds.
const (
	incMain  = "redmain" // main red after the automatic recheck
	incGate  = "gate"    // gate infrastructure failed again after its one retry
	incGuard = "guard"   // a machine's worker guard binary is missing or stale
	incHeld  = "held"    // a run held for a mechanical reason, with no question to a person
)

// buildCopPreamble opens the spec of every build cop task: the whole brief, as the kickoff shows the spec.
const buildCopPreamble = `You are the build cop for one incident outside any task. Fix its cause so the runner's own check clears it.

Scope: CI, the gate, main and the toolchain only (workflows, gate_cmd and the scripts it runs, build and test tooling, runner
configuration). Never change product code to make a check pass, and never skip, weaken or delete a check. If the cause is a
product defect, stop and write .hivemill/blocked.md naming it. Your fix is a normal PR: it goes through the normal gate and
judge, and nothing is merged around them.

`

// buildCopAcceptance is the acceptance of every build cop task. Both criteria are proofs the gate reruns itself: a
// manual: criterion is checked by the owner at merge and so never auto-merges, and a build cop task must not wait on the
// owner. That the incident clears is the runner's own check, made after the merge.
const buildCopAcceptance = "1. The fix is a commit on the task branch - cmd:git rev-parse HEAD => exit 0\n" +
	"2. Nothing is left uncommitted - cmd:git diff --quiet HEAD => exit 0\n"

type buildCopIncident struct {
	Key, Kind, Project, Slug, Title, Evidence string
}

// buildCopEntry is the runner's record of one incident key.
type buildCopEntry struct {
	Task    string `json:"task"`
	Project string `json:"project"`
	Kind    string `json:"kind"`
	Esc     bool   `json:"esc,omitempty"`  // escalated or closed without a task: nothing more is filed
	Done    bool   `json:"done,omitempty"` // its task merged: nothing more is filed while the incident is still reported
	At      string `json:"at"`
}

func (r *Runner) buildCopOn() bool { return strings.TrimSpace(r.Store.Cfg("buildcop")) != "off" }

func (r *Runner) buildCopRead() map[string]*buildCopEntry {
	m := map[string]*buildCopEntry{}
	_ = json.Unmarshal([]byte(r.Store.Meta(buildCopMeta)), &m)
	if m == nil {
		m = map[string]*buildCopEntry{}
	}
	return m
}

func (r *Runner) buildCopSave(m map[string]*buildCopEntry) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return r.Store.SetMeta(buildCopMeta, string(b))
}

// buildCop is the pass's look at the incidents of the projects `mine` accepts. It files, retries or escalates, and
// forgets the incidents that are over.
func (r *Runner) buildCop(mine func(string) bool) {
	if !r.buildCopOn() {
		return
	}
	var incs []buildCopIncident
	incs = append(incs, r.buildCopMainIncidents(mine)...)
	runs, err := r.Store.Runs()
	if err != nil {
		r.printf("build cop: %v\n", err)
		return
	}
	incs = append(incs, r.buildCopRunIncidents(runs, mine)...)
	l := r.lock("buildcop", true)
	if l == nil {
		return
	}
	defer l.Close()
	state := r.buildCopRead()
	changed := false
	seen := map[string]bool{}
	for _, inc := range incs {
		seen[inc.Key] = true
		changed = r.buildCopHandle(state, inc) || changed
	}
	for key, e := range state {
		if seen[key] || !mine(e.Project) || r.buildCopOpen(e) {
			continue
		}
		if e.Kind != incGuard || buildCopOld(e) { // a guard incident is not looked for here: it ages out
			delete(state, key)
			changed = true
		}
	}
	if changed {
		if err := r.buildCopSave(state); err != nil {
			r.printf("build cop: %v\n", err)
		}
	}
}

func buildCopOld(e *buildCopEntry) bool {
	at, err := time.Parse(time.RFC3339, e.At)
	return err == nil && time.Since(at) > buildCopGuardAge
}

// Task states for an incident's task.
const (
	bcOpen = iota
	bcDone
	bcCancelled
	bcFailed
)

func (r *Runner) buildCopTaskState(id string) (int, *Run) {
	t, err := r.Store.Task(id)
	if err != nil {
		return bcOpen, nil // unreadable: nothing says it ended
	}
	switch t.Status {
	case "done":
		return bcDone, nil
	case "cancelled":
		return bcCancelled, nil
	}
	run, _ := r.Store.Run(id)
	if run == nil {
		return bcOpen, nil
	}
	switch {
	case run.State == Merged:
		return bcDone, run
	case run.State == Failed || run.State == Reverted:
		if r.retryPending(id, run) {
			return bcOpen, run
		}
		return bcFailed, run
	case run.State == Cancelled && !r.retryPending(id, run):
		return bcCancelled, run // the owner stopped it: not ours to refile
	}
	return bcOpen, run
}

func (r *Runner) buildCopOpen(e *buildCopEntry) bool {
	if e.Esc || e.Done || e.Task == "" {
		return false
	}
	st, _ := r.buildCopTaskState(e.Task)
	return st == bcOpen
}

// buildCopHandle moves one incident one step and reports whether the state changed.
func (r *Runner) buildCopHandle(state map[string]*buildCopEntry, inc buildCopIncident) bool {
	e := state[inc.Key]
	if e == nil {
		return r.buildCopFile(state, inc)
	}
	if e.Esc {
		return false
	}
	if e.Done {
		// its fix merged and the incident is still reported past the grace: the owner hears once, never silence
		hours := max(cfgInt(r.Store, "buildcop_held_hours"), 2)
		if at, err := time.Parse(time.RFC3339, e.At); err != nil || time.Since(at) < time.Duration(hours)*time.Hour {
			return false
		}
		e.Esc, e.At = true, nowISO()
		r.buildCopEscalate(inc, e, fmt.Sprintf("its task merged more than %dh ago and the incident is still reported", hours))
		return true
	}
	st, run := r.buildCopTaskState(e.Task)
	switch st {
	case bcDone:
		e.Done, e.At = true, nowISO()
		return true
	case bcCancelled:
		e.Esc, e.At = true, nowISO()
		return true
	case bcFailed:
		why := "no diagnosis recorded"
		if run != nil && run.FailReason != "" {
			why = run.FailReason
		}
		if r.retryMark(e.Task).N < 1 {
			note := "The build cop incident is still open after your attempt: " + truncate(why, 600)
			_, err := r.Retry(e.Task, note)
			if err == nil {
				return false
			}
			if !errors.Is(err, ErrRefused) {
				r.printf("build cop: retry %s: %v\n", e.Task, err) // transient: the next pass tries again
				return false
			}
			why += "; retry refused: " + firstLine(err.Error())
		}
		e.Esc, e.At = true, nowISO()
		r.buildCopEscalate(inc, e, "failed twice: "+why)
		return true
	}
	return false
}

func (r *Runner) buildCopEscalate(inc buildCopIncident, e *buildCopEntry, why string) {
	text := fmt.Sprintf("build cop: %s is still open (task %s): %s. No further task is filed; fix it by hand. Evidence: %s",
		inc.Title, e.Task, truncate(why, 800), truncate(strings.Join(strings.Fields(inc.Evidence), " "), 600))
	if err := r.Store.AlertFeed(buildCopAlert, inc.Key, ""); err != nil {
		r.printf("build cop: %v\n", err)
	}
	_ = r.Log.Emit("buildcop.escalated", nil, Event{Project: inc.Project, Data: map[string]any{"key": inc.Key, "task": e.Task, "why": truncate(why, 500)}})
	r.ownerAlert(buildCopAlert, text)
}

// buildCopFile files the one task of a new incident.
func (r *Runner) buildCopFile(state map[string]*buildCopEntry, inc buildCopIncident) bool {
	s, err := r.sq()
	if err != nil {
		return false
	}
	spec := buildCopPreamble + "Incident: " + inc.Title + "\n\nEvidence:\n" + strings.TrimSpace(inc.Evidence) + "\n"
	id, err := s.AddBuildCopTask(inc.Project, truncate("Build cop: "+inc.Title, 120), spec, buildCopAcceptance)
	if err != nil {
		r.printf("build cop: %s: %v\n", inc.Key, err)
		return false
	}
	state[inc.Key] = &buildCopEntry{Task: id, Project: inc.Project, Kind: inc.Kind, At: nowISO()}
	if inc.Kind == incMain && inc.Slug != "" {
		// the task that fixes a red main may merge while main is red: the same record `hivemill redmain fix` writes
		if err := r.nameRedMainFix(inc.Slug, id, r.actor()); err != nil {
			r.printf("build cop: %s: %v\n", id, err)
		}
	}
	_ = r.Store.Event(r.actor(), "task", id, "buildcop-filed", inc.Key)
	_ = r.Log.Emit("buildcop.filed", nil, Event{Project: inc.Project, Data: map[string]any{"key": inc.Key, "task": id, "kind": inc.Kind}})
	r.printf("build cop: %s filed for %s\n", id, inc.Title)
	return true
}

// logTail is the last lines of a log, scrubbed and bounded, or "" when it cannot be read.
func (r *Runner) buildCopTail(path string) string {
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return ""
	}
	if len(b) > 64<<10 {
		b = b[len(b)-64<<10:]
	}
	return truncate(ScrubSecrets(r.replaceHomes(lastLines(string(b), 40))), 1500)
}

// buildCopMainIncidents: main of a project is red by its own main CI, no main job is queued or running (a retry after a
// timeout, or after main moved, has had its turn), and nobody else has named a fix task that is still open.
func (r *Runner) buildCopMainIncidents(mine func(string) bool) []buildCopIncident {
	ids, err := r.Store.ProjectIDs()
	if err != nil {
		return nil
	}
	var out []buildCopIncident
	for _, p := range ids {
		if !mine(p) {
			continue
		}
		m, err := r.readMainCI(p)
		if err != nil || m.Slug == "" || m.Want {
			continue
		}
		st, red := r.Store.RedMain(m.Slug)
		if !red || st["by"] != mainCIBy {
			continue
		}
		failures, _ := st["main_failures"].(map[string]any)
		sha, _ := failures[p].(string)
		if sha == "" || slices.ContainsFunc(r.ciJobs(), func(j *ciJob) bool { return j.Main == p && !j.Dropped }) {
			continue
		}
		if fix, _ := st["task"].(string); fix != "" {
			if e := r.buildCopRead()[incKey(incMain, m.Slug, fmt.Sprint(st["since"]))]; e == nil || e.Task != fix {
				if t, err := r.Store.Task(fix); err != nil || (t.Status != "done" && t.Status != "cancelled") {
					continue // another owner has it
				}
			}
		}
		dir := filepath.Join(r.mainCIDir(), p, fmt.Sprintf("%.12s", sha))
		tail := r.buildCopTail(filepath.Join(dir, "failing-output.log"))
		if tail == "" {
			tail = r.buildCopTail(filepath.Join(dir, "gate-cmd.log"))
		}
		var merged []string
		for _, x := range m.Merged {
			merged = append(merged, fmt.Sprintf("#%d", x.PR))
		}
		out = append(out, buildCopIncident{Key: incKey(incMain, m.Slug, fmt.Sprint(st["since"])), Kind: incMain, Project: p, Slug: m.Slug,
			Title: fmt.Sprintf("main of %s is red", m.Slug),
			Evidence: fmt.Sprintf("Failing job: main CI of %s, gate_cmd, on head %s (red since %v, rechecked by the runner).\nMerged since the last green head: %s.\nLog tail (%s):\n%s",
				m.Slug, sha, st["since"], or(strings.Join(merged, ", "), "unknown"), filepath.Join(dir, "gate-cmd.log"), or(tail, "(no log kept)"))})
	}
	return out
}

func incKey(parts ...string) string { return strings.Join(parts, ":") }

func shortHash(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))[:8] }

// buildCopHoldClass says what mechanical cause holds a run ("" = not mechanical) and the key part that names the cause,
// not the run: nine runs held by one broken machine are one incident.
func buildCopHoldClass(x *Run) (class, cause string) {
	why := x.MergeHold
	switch {
	case infraHeld(x):
		return incGate, x.LocalCI.Blocked
	case x.LocalCI != nil && x.LocalCI.baseline() && strings.Contains(why, baselineFails):
		return "baseline", ""
	case strings.HasPrefix(why, "required checks missing: "):
		return "checks", strings.TrimPrefix(why, "required checks missing: ")
	case strings.HasPrefix(why, "main is red;"), strings.HasPrefix(why, "main's push run for its head"):
		return "mainhold", ""
	}
	return "", ""
}

// buildCopRunIncidents: gate infrastructure that failed again after its retry, and runs held longer than
// buildcop_held_hours for a mechanical reason with no question of another kind open for a person.
func (r *Runner) buildCopRunIncidents(runs []Run, mine func(string) bool) []buildCopIncident {
	limit := time.Duration(cfgInt(r.Store, "buildcop_held_hours")) * time.Hour
	var asks []Ask
	if limit > 0 {
		if sq, err := r.sq(); err == nil {
			asks, _ = sq.Asks("open")
		}
	}
	redSlug := func(slug string) bool { _, red := r.Store.RedMain(slug); return red }
	var out []buildCopIncident
	infra := map[string]*gateGroup{}
	for i := range runs {
		x := &runs[i]
		if !mine(x.Project) || x.State != Held || x.Eval {
			continue
		}
		class, cause := buildCopHoldClass(x)
		if class == "" {
			continue
		}
		slug := strings.ToLower(x.Repo)
		if class == incGate {
			g := infra[x.Project]
			if g == nil {
				g = &gateGroup{slug: slug, machines: map[string]bool{}}
				infra[x.Project] = g
			}
			g.runs = append(g.runs, x)
			for _, m := range gateMachineRe.FindAllStringSubmatch(cause, -1) {
				g.machines[m[1]] = true
			}
			continue
		}
		at, err := time.Parse(time.RFC3339, x.HeldAt)
		if limit <= 0 || err != nil || time.Since(at) < limit {
			continue
		}
		if slices.ContainsFunc(asks, func(a Ask) bool { return a.Task == x.Task && !strings.HasPrefix(a.Ref, "held:") }) {
			continue // a person has been asked something beyond the hold's own notice
		}
		if class == "mainhold" && redSlug(slug) {
			continue // main's own incident covers it
		}
		tail := ""
		if c := x.LocalCI; c != nil && !c.Private {
			tail = truncate(ScrubSecrets(r.replaceHomes(lastLines(c.Tail, 40))), 1500)
		}
		inc := buildCopIncident{Project: x.Project, Slug: slug, Kind: incHeld}
		held := fmt.Sprintf("Run %s (PR %s) is held: %s (since %s, head %.12s).", x.Task, or(x.PRURL, "-"), x.MergeHold, or(x.HeldAt, "?"), x.Head)
		inc.Key = incKey(incHeld, class, slug, shortHash(cause))
		inc.Title = fmt.Sprintf("runs of %s are held longer than %dh for a mechanical reason (%s)", x.Project, int(limit/time.Hour), class)
		inc.Evidence = held + "\nNo question to a person is open for it.\nLog tail:\n" + or(tail, "(withheld or none)")
		out = append(out, inc)
	}
	// Gate infrastructure: the existing retry and the hold stand for one failure. It is an incident when the same project's
	// gate fails on two machines, or for three runs, which points at the gate script and not at a loaded machine.
	for _, project := range slices.Sorted(maps.Keys(infra)) {
		g := infra[project]
		if len(g.machines) < 2 && len(g.runs) < 3 {
			continue
		}
		var lines []string
		tail := ""
		for _, x := range g.runs {
			lines = append(lines, fmt.Sprintf("Run %s (PR %s): %s (head %.12s).", x.Task, or(x.PRURL, "-"), x.MergeHold, x.Head))
			if c := x.LocalCI; tail == "" && c != nil && !c.Private {
				tail = truncate(ScrubSecrets(r.replaceHomes(lastLines(c.Tail, 40))), 1500)
			}
		}
		out = append(out, buildCopIncident{Key: incKey(incGate, project), Kind: incGate, Project: project, Slug: g.slug,
			Title:    fmt.Sprintf("the gate of %s cannot run (exit 75 on %d machines, %d runs)", project, len(g.machines), len(g.runs)),
			Evidence: strings.Join(lines, "\n") + "\nThe runner retried each gate job once on another machine; it failed again with exit 75, which is the gate's own infrastructure and not the head.\nLog tail:\n" + or(tail, "(withheld or none)")})
	}
	return out
}

// gateGroup is the infrastructure-held runs of one project.
type gateGroup struct {
	slug     string
	machines map[string]bool
	runs     []*Run
}

// gateMachineRe finds each machine a hold reason names ("exit 75 on A, then on B").
var gateMachineRe = regexp.MustCompile(`(?:exit 75 on|then on) ([^\s,;)]+)`)

// guardShimRefusal says whether a tool result is the worker-guard shim's refusal for a binary that is missing or stale.
func guardShimRefusal(text string) bool {
	line := guardLine(text)
	return strings.HasPrefix(line, "worker-guard shim:") && strings.Contains(line, "missing or stale")
}

// buildCopGuard handles a run whose session was refused by the guard shim, once per machine and incident. A task session
// cannot fix a machine through a PR, so no task is filed: the runner rebuilds the binary itself when a helper exists
// (rebuildGuard) and records an event, and otherwise tells the owner once, naming the machine and the command.
func (r *Runner) buildCopGuard(run *Run, text string) {
	if !r.buildCopOn() {
		return
	}
	machine := or(run.Machine, localMachine)
	key := incKey(incGuard, machine)
	l := r.lock("buildcop", true)
	if l == nil {
		return
	}
	defer l.Close()
	state := r.buildCopRead()
	if e := state[key]; e != nil && !buildCopOld(e) {
		return // this incident was handled; a fresh one starts after buildCopGuardAge
	}
	state[key] = &buildCopEntry{Project: run.Project, Kind: incGuard, Esc: true, At: nowISO()}
	if err := r.buildCopSave(state); err != nil {
		r.printf("build cop: %v\n", err)
		return
	}
	how, err := r.rebuildGuard(run.Machine)
	if err == nil {
		_ = r.Log.Emit("buildcop.guard_rebuilt", run, Event{Project: run.Project, Data: map[string]any{"machine": machine, "how": how}})
		r.printf("build cop: guard binary of %s rebuilt (%s)\n", machine, how)
		return
	}
	_ = r.Log.Emit("buildcop.guard_rebuild_failed", run, Event{Project: run.Project, Data: map[string]any{"machine": machine, "why": truncate(err.Error(), 300)}})
	if err := r.Store.AlertFeed(buildCopAlert, key, ""); err != nil {
		r.printf("build cop: %v\n", err)
	}
	r.ownerAlert(buildCopAlert, fmt.Sprintf("build cop: the worker guard binary on %s is missing or stale and every command there is refused (run %s). The runner could not rebuild it: %s. Rebuild it on that machine: bash ci/build_guard.sh <checkout>. Refusal: %s",
		machine, run.Task, truncate(firstLine(err.Error()), 300), truncate(strings.TrimSpace(ScrubSecrets(text)), 300)))
}

// rebuildGuard is the helper the runner has for a machine's guard: on this machine ci/build_guard.sh of the home checkout
// (Linux), which builds and stamps the binary; on a clone-mode machine the build push of the self-update. It names how it
// fixed the machine, or why it could not.
func (r *Runner) rebuildGuard(machine string) (string, error) {
	if machine != "" {
		if !r.cloneMode(machine) {
			return "", fmt.Errorf("no helper for machine %s (not clone mode)", machine)
		}
		self, err := SelfBinary()
		if err != nil {
			return "", err
		}
		if err := r.pushBuild(machine, self); err != nil {
			return "", err
		}
		return "build push to " + machine, nil
	}
	script := filepath.Join(r.Env.Home, "ci", "build_guard.sh")
	if _, err := os.Stat(script); err != nil || GOOS != "linux" || r.Tools.Sh == nil {
		return "", fmt.Errorf("no helper here (ci/build_guard.sh needs a Linux home checkout)")
	}
	if rc, out := r.Tools.Sh(r.Env.Home, 10*time.Minute, os.Environ(), "bash", script, r.Env.Home); rc != 0 {
		return "", fmt.Errorf("ci/build_guard.sh exited %d: %s", rc, firstLine(lastLines(out, 2)))
	}
	return "ci/build_guard.sh", nil
}

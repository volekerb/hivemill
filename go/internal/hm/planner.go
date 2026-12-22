package hm

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The planner (docs/hivemill-planner.md) is one long-lived interactive session, named `planner`, that keeps each
// project's ready queue full of small lint-passing tasks and turns failed and held runs into a next step. It never
// writes code. The daemon keeps it alive and wakes it on events; it sleeps otherwise.

// PlannerName is the planner's hc terminal, FACTORY_AGENT and agents row name (role planner).
const PlannerName = "planner"

// sq is the SQLite store (the planner, the owner queue and the digest read goals, tasks and asks through it).
func (r *Runner) sq() (*SQLite, error) {
	s, ok := r.Store.(*SQLite)
	if !ok {
		return nil, errors.New("the planner needs the SQLite store")
	}
	return s, nil
}

func (r *Runner) plannerModel() (string, string, error) {
	m, eff := r.Store.Cfg("planner_model"), r.Store.Cfg("planner_effort")
	if err := CheckModel(m); err != nil {
		return "", "", err
	}
	switch eff {
	case "low", "medium", "high", "xhigh", "max":
	default:
		return "", "", fmt.Errorf("planner_effort %q must be low, medium, high, xhigh or max", eff)
	}
	return m, eff, nil
}

// PlannerStart turns the planner on (the daemon keeps it alive from now on) and starts its session unless it runs.
func (r *Runner) PlannerStart(now time.Time) error {
	if _, _, err := r.plannerModel(); err != nil {
		return err
	}
	l := r.lock("planner", true) // a daemon pass never revives or wakes the planner while it starts
	if l != nil {
		defer l.Close()
	}
	on := func() {
		_ = r.Store.SetMeta("planner", "on")
		_ = r.Store.SetMeta("planner_lost", "")
		_ = r.Store.SetMeta("planner_resumes", "")
		_ = r.Store.SetMeta("planner_busy_since", "")
		_ = r.Store.SetMeta("planner_alerted", "")
		// a started planner reads the state itself (its kickoff): the event log's history is not news
		_ = r.Store.SetMeta("planner_cursor", strconv.FormatInt(fileSize(r.Log.Path), 10))
		_ = r.Store.SetMeta("planner_last_wake", strconv.FormatInt(now.Unix(), 10)) // the kickoff is a wake
	}
	if list, ok := Terminals(r.Tools); ok && alive(list, true, PlannerName) {
		on()
		r.printf("planner already runs\n")
		return nil
	}
	if err := r.launchPlanner("", r.plannerKickoff()); err != nil {
		return err
	}
	r.redeliverOpenWork() // only for a new session: one that already runs has its rows
	on()
	r.printf("planner started (%s)\n", r.Store.Meta("planner_sid"))
	return nil
}

// PlannerStop turns the planner off and closes its terminal (its transcript stays resumable).
func (r *Runner) PlannerStop() error {
	_ = r.Store.SetMeta("planner", "off")
	r.Close(PlannerName)
	r.printf("planner off\n")
	return nil
}

func (r *Runner) launchPlanner(resume, kickoff string) error {
	model, effort, err := r.plannerModel()
	if err != nil {
		return err
	}
	cwd := filepath.Join(r.Env.StateDir(), "planner")
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		return err
	}
	if err := trustPath(r.Env, cwd); err != nil {
		fmt.Fprintf(os.Stderr, "hivemill: trust %s: %v (the trust dialog may show)\n", cwd, err)
	}
	sid, err := r.StartSession(nil, Launch{Role: "planner", Name: PlannerName, Cwd: cwd, Model: model, Effort: effort,
		PromptFile: filepath.Join(r.Env.Home, "roles", "hivemill", "planner.md"), Kickoff: kickoff, Resume: resume,
		SessRole: "planner", Task: PlannerName})
	if sid != "" {
		_ = r.Store.SetMeta("planner_sid", sid)
	}
	return err
}

// notePlannerSession records a new planner session id (/clear, resume), so a later resume picks the current one.
func (r *Runner) notePlannerSession(sid string) error {
	if sid == r.Store.Meta("planner_sid") {
		return nil
	}
	_ = r.Store.SetMeta("planner_sid", sid)
	_ = r.Store.AddSession(Session{SID: sid, Task: PlannerName, Role: "planner", Agent: PlannerName, Started: nowISO()})
	return r.Store.AgentSession(PlannerName, sid)
}

func (r *Runner) plannerKickoff() string {
	levels, _ := r.PlannerLevels()
	return "You are the hivemill planner. Do one planning round now: read the state (`hivemill goal list --status active`, " +
		"`hivemill task list --status todo`, `hivemill run status`, `hivemill ask list`), then follow your role steps for every " +
		"project with an active goal, and stop. Later messages that start with `hivemill-wake` say why you were woken. " +
		"State now: " + or(strings.Join(levels, " "), "nothing below the queue minimum")
}

// PlannerPass is the daemon's planner step: file an owner question for each held run, keep the planner alive, restart a
// stuck one (plannerStuck) and wake it when something changed (DecideWake). It is a no-op for the session while the planner is off.
func (r *Runner) PlannerPass(now time.Time) {
	r.syncHeldAsks()
	r.plannerKeep(now, true, true)
}

// plannerKeep restarts a dead planner (revive) and wakes a live one (wake). It reports whether it found the planner
// dead and went to restart it.
func (r *Runner) plannerKeep(now time.Time, revive, wake bool) (revived bool) {
	if r.Store.Meta("planner") != "on" {
		return
	}
	l := r.lock("planner", false)
	if l == nil {
		return // `planner start` is launching it
	}
	defer l.Close()
	list, ok := Terminals(r.Tools)
	if !ok {
		return // hc cannot say: never restart or wake blind
	}
	var t *Terminal
	for i := range list {
		if list[i].Name == PlannerName && list[i].State == "live" {
			t = &list[i]
		}
	}
	switch {
	case t == nil && revive:
		r.plannerRevive(now, "session lost")
		return true
	case t != nil && wake:
		idle := t.Status == "idle" || t.Status == "done"
		r.notePlannerBusy(now, idle)
		r.plannerWake(now, idle, false, "")
	}
	return
}

// plannerBusyGap is the longest time between two passes that still counts as one busy spell: after a longer one (the
// daemon was down, hc did not answer) nobody knows what the planner did.
const plannerBusyGap = 10 * time.Minute

// notePlannerBusy keeps planner_busy_since, the first pass of the busy spell this pass belongs to.
func (r *Runner) notePlannerBusy(now time.Time, idle bool) {
	seen, _ := strconv.ParseInt(r.Store.Meta("planner_busy_seen"), 10, 64)
	stamp := strconv.FormatInt(now.Unix(), 10)
	_ = r.Store.SetMeta("planner_busy_seen", stamp)
	if idle {
		_ = r.Store.SetMeta("planner_busy_since", "")
	} else if r.Store.Meta("planner_busy_since") == "" || now.Sub(time.Unix(seen, 0)) > plannerBusyGap {
		_ = r.Store.SetMeta("planner_busy_since", stamp)
	}
}

// plannerRestarts are the restart times (unix seconds) of the last 24 h.
func (r *Runner) plannerRestarts(now time.Time) []string {
	return recentStamps(r.Store.Meta("planner_resumes"), now)
}

// recentStamps are the unix-second stamps of a comma list (meta planner_resumes, boss_resumes) from the last 24 h.
func recentStamps(list string, now time.Time) []string {
	var recent []string
	for _, x := range csv(list) {
		if ts, err := strconv.ParseInt(x, 10, 64); err == nil && now.Sub(time.Unix(ts, 0)) < 24*time.Hour {
			recent = append(recent, x)
		}
	}
	return recent
}

// plannerMaxAttempts is how often a work row is typed before a planner that leaves it open counts as stuck.
const plannerMaxAttempts = 3

// plannerStuck restarts a live planner that no longer works its queue: a row typed plannerMaxAttempts times is still open
// planner_ack_s after the last time, or the planner has not been idle for over planner_busy_max_s (0 or less: no limit)
// while a row is due. Past the restart limit the planner is left running and the owner is alerted once per row. It
// reports whether it restarted the planner.
func (r *Runner) plannerStuck(s *SQLite, now time.Time, work []PlannerWork) bool {
	due := dueWork(work, now, time.Duration(cfgInt(r.Store, "planner_ack_s"))*time.Second, false, nil)
	var stuck []PlannerWork
	var why string
	for _, w := range due {
		if w.Attempts >= plannerMaxAttempts && w.Delivered != "" { // a row to be typed again gets its ack time first
			stuck = append(stuck, w)
		}
	}
	if len(stuck) > 0 {
		why = fmt.Sprintf("work #%d %s %s still open after %d deliveries", stuck[0].ID, stuck[0].Kind, stuck[0].Ref, stuck[0].Attempts)
	} else if ts, err := strconv.ParseInt(r.Store.Meta("planner_busy_since"), 10, 64); err == nil && len(due) > 0 {
		max := time.Duration(cfgInt(r.Store, "planner_busy_max_s")) * time.Second
		if busy := now.Sub(time.Unix(ts, 0)); max > 0 && busy > max {
			stuck, why = due, fmt.Sprintf("busy for %s with work due", busy.Round(time.Second))
		}
	}
	if len(stuck) == 0 {
		return false
	}
	if r.Store.Meta("planner_lost") != "" || len(r.plannerRestarts(now)) >= cfgInt(r.Store, "resume_max") {
		r.alertStuckRows(s, work, stuck, why)
		return false
	}
	// StartSession adopts a live terminal. Do not spend a restart or clear work
	// delivery evidence unless the old terminal is confirmed gone.
	if rc, _, errText := r.Tools.HC("kill", PlannerName); rc != 0 {
		r.printf("planner: cannot stop stuck session: %s\n", firstLine(errText))
		return true
	}
	if list, ok := Terminals(r.Tools); !ok || alive(list, true, PlannerName) {
		r.printf("planner: waiting to confirm stuck session stopped\n")
		return true
	}
	_ = r.Store.AgentEnded(PlannerName)
	_ = os.RemoveAll(filepath.Join(sessionTmpRoot(r.Env.UserHome), PlannerName))
	r.plannerRevive(now, why)
	return true
}

// redeliverOpenWork marks every open row as not delivered, for a new planner session: it is typed them again, and they
// count as stuck only planner_ack_s after that.
func (r *Runner) redeliverOpenWork() {
	// A replacement session has not heard the old session's levels.
	_ = r.Store.SetMeta("planner_heard", "")
	_ = r.Store.SetMeta("planner_gone", "")
	s, err := r.sq()
	if err != nil {
		r.printf("planner: work queue: %v\n", err)
		return
	}
	work, err := s.OpenPlannerWork()
	if err != nil {
		r.printf("planner: work queue: %v\n", err)
		return
	}
	for _, w := range work {
		if err := s.RedeliverPlannerWork(w.Kind, w.Ref); err != nil {
			r.printf("planner: work queue: %v\n", err)
		}
	}
}

// alertStuckRows tells the owner about each stuck row once: one hivemill-planner alert for all the rows that are new to
// it, as alert_cmd runs inside the pass. The meta planner_alerted keeps the ids of the open rows already told.
func (r *Runner) alertStuckRows(s *SQLite, work, stuck []PlannerWork, why string) {
	told := map[string]bool{}
	for _, x := range csv(r.Store.Meta("planner_alerted")) {
		told[x] = true
	}
	var fresh []PlannerWork
	for _, w := range stuck {
		if !told[strconv.FormatInt(w.ID, 10)] {
			fresh = append(fresh, w)
		}
	}
	if len(fresh) == 0 {
		return
	}
	what := fmt.Sprintf("planner stuck on work #%d %s %s", fresh[0].ID, fresh[0].Kind, fresh[0].Ref)
	if len(fresh) > 1 {
		what += fmt.Sprintf(" and %d more", len(fresh)-1)
	}
	what += ", restart limit reached"
	if err := s.AlertFeed("hivemill-planner", what, "hivemill planner status"); err != nil {
		r.printf("planner: alert: %v\n", err)
		return
	}
	r.ownerAlert("hivemill-planner", what+" ("+why+"). See `hivemill planner status`.")
	r.printf("%s; owner alerted\n", what)
	for _, w := range fresh {
		told[strconv.FormatInt(w.ID, 10)] = true
	}
	var keep []string
	for _, w := range work {
		if id := strconv.FormatInt(w.ID, 10); told[id] {
			keep = append(keep, id)
		}
	}
	_ = r.Store.SetMeta("planner_alerted", strings.Join(keep, ","))
}

// plannerRevive starts a planner that is not running (why: lost, or closed as stuck) with `claude --resume` of its last
// session, at most resume_max times in 24 h; after that it opens one owner alert and stops trying until
// `hivemill planner start`.
func (r *Runner) plannerRevive(now time.Time, why string) {
	if r.Store.Meta("planner_lost") != "" {
		return
	}
	recent := r.plannerRestarts(now)
	if max := cfgInt(r.Store, "resume_max"); len(recent) >= max {
		_ = r.Store.SetMeta("planner_lost", now.Format(time.RFC3339))
		what := fmt.Sprintf("planner lost after %d restarts in 24h", len(recent))
		_ = r.Store.AlertFeed("hivemill-planner", what, "hivemill planner start")
		r.ownerAlert("hivemill-planner", what+". Restart it with `hivemill planner start`.")
		_ = r.Log.Emit("planner.lost", nil, Event{Data: map[string]any{"restarts_24h": len(recent)}})
		r.printf("planner: lost after %d restarts in 24h; owner alerted\n", len(recent))
		return
	}
	recent = append(recent, strconv.FormatInt(now.Unix(), 10))
	_ = r.Store.SetMeta("planner_resumes", strings.Join(recent, ","))
	_ = r.Store.SetMeta("planner_busy_since", "") // the new session's busy time starts afresh
	r.redeliverOpenWork()
	sid := r.Store.Meta("planner_sid")
	if sid != "" && !r.resumable(sid) { // never saved: `claude --resume` of it exits at once
		r.printf("planner: no transcript for %s; starting a new session\n", sid)
		sid = ""
	}
	cause := "it was lost"
	if why != "session lost" {
		cause = "it was stuck: " + why
	}
	kick := "The factory restarted your session after " + cause + ". Re-read the state and continue your role steps."
	if sid == "" {
		kick = r.plannerKickoff()
	}
	err := r.launchPlanner(sid, kick)
	if err == nil {
		err = r.launchedLive(PlannerName)
	}
	if err != nil && sid != "" && !startupBlocked(err) { // one fresh session, never a loop
		r.printf("planner: resume of %s failed (%v); starting a new session\n", sid, firstLine(err.Error()))
		r.Close(PlannerName)
		if err = r.launchPlanner("", r.plannerKickoff()); err == nil {
			err = r.launchedLive(PlannerName)
		}
	}
	_ = r.Store.SetMeta("planner_last_wake", strconv.FormatInt(now.Unix(), 10)) // the restart kickoff counts as a wake
	data := map[string]any{"resumed": sid, "restarts_24h": len(recent), "why": why}
	if err != nil {
		data["error"] = firstLine(err.Error())
	}
	_ = r.Log.Emit("planner.restarted", nil, Event{Session: sid, Role: "planner", Data: data})
	r.printf("planner: restarted (%d in 24h)\n", len(recent))
}

// PlannerWake wakes the planner now, past the debounce (`hivemill planner wake`).
func (r *Runner) PlannerWake(now time.Time, why string) error {
	list, ok := Terminals(r.Tools)
	if ok && !alive(list, true, PlannerName) {
		return fmt.Errorf("%w: the planner is not running (`hivemill planner start`)", ErrRefused)
	}
	if !r.plannerWake(now, true, true, why) {
		return errors.New("the wake was not delivered")
	}
	return nil
}

// plannerWake is one delivery pass: it records the new events and the current levels as work rows, then types one wake
// line for the rows that are due, past the gap and only while the planner is idle (force skips both and sends every open
// row). A row that could not go out stays undelivered, so a later pass sends it.
func (r *Runner) plannerWake(now time.Time, idle, force bool, manual string) bool {
	s, err := r.sq()
	if err != nil {
		r.printf("planner: %v\n", err)
		return false
	}
	levels, err := r.PlannerLevels()
	if err != nil {
		r.printf("planner: %v\n", err)
		return false
	}
	evs, evFPs, cursor := r.wakeEvents()
	// a red main is the owner's news, not the planner's: a short queue there is no reason to wake the planner. The levels stay
	// live (their rows and fingerprints survive the red spell); only their wake is held back.
	muted := map[string]bool{}
	if reds, all := redProjects(s, csv(r.Store.Cfg("projects"))); len(reds) > 0 && !force {
		for _, x := range levels {
			kind, ref := levelRow(x)
			if (kind == "none_startable" && all) || (kind == "queue_low" && reds[strings.ToLower(ref)]) { // none_startable names no project
				muted[kind+":"+ref] = true
			}
		}
		if len(muted) > 0 {
			r.noteSkip(now, "main is red: queue_low and none_startable do not wake the planner")
		}
	}
	r.observeState(evFPs, levels)
	if manual != "" {
		// no spaces or commas: both separate things in the wake line
		evs = append(evs, "manual:"+strings.ReplaceAll(strings.Join(strings.Fields(manual), "_"), ",", ";"))
	}
	current := map[string]bool{} // the rows of this call's events and manual wake go first, so the cut cannot drop them
	for _, x := range evs {
		kind, ref, _ := strings.Cut(x, ":")
		current[kind+":"+ref] = true
	}
	if r.enqueuePlannerWork(evs, levels, true, muted) { // the cursor moves only once the events are rows
		_ = r.Store.SetMeta("planner_cursor", strconv.FormatInt(cursor, 10))
	}
	work, err := s.OpenPlannerWork()
	if err != nil {
		r.printf("planner: work queue: %v\n", err)
		return false
	}
	if len(muted) > 0 {
		var kept []PlannerWork
		for _, w := range work {
			if !muted[w.Kind+":"+w.Ref] {
				kept = append(kept, w)
			}
		}
		work = kept
	}
	if !force && r.plannerStuck(s, now, work) { // before the delivery, which would mark an unacked row as just typed
		return false
	}
	due := dueWork(work, now, time.Duration(cfgInt(r.Store, "planner_ack_s"))*time.Second, force, current)
	live := map[string]string{}
	for _, x := range levels {
		kind, ref := levelRow(x)
		live[kind+":"+ref] = x
	}
	var newLevels []string // due levels whose row was never delivered
	for _, w := range due {
		if x, ok := live[w.Kind+":"+w.Ref]; ok && plannerLevelKinds[w.Kind] && w.Delivered == "" {
			newLevels = append(newLevels, x)
		}
	}
	quiet := time.Duration(cfgInt(r.Store, "planner_level_quiet_s")) * time.Second
	heard := r.flappedHeard(levels, newLevels)
	quietLast(due, live, parseHeard(heard), now, quiet)
	news := r.productiveRow(parseHeard(heard), now, quiet)
	sort.SliceStable(due, func(i, j int) bool { return news(due[i]) && !news(due[j]) }) // the cut cannot drop the news
	batch, items := wakeBatch(due)
	var dueEvents, dueLevels []string
	for _, w := range batch {
		if x, ok := live[w.Kind+":"+w.Ref]; ok && plannerLevelKinds[w.Kind] {
			dueLevels = append(dueLevels, x)
		} else if w.Ref == "" {
			dueEvents = append(dueEvents, w.Kind)
		} else {
			dueEvents = append(dueEvents, w.Kind+":"+w.Ref)
		}
	}
	var last time.Time
	if ts, err := strconv.ParseInt(r.Store.Meta("planner_last_wake"), 10, 64); err == nil {
		last = time.Unix(ts, 0)
	}
	d := DecideWake(WakeInput{Now: now, LastWake: last, Levels: dueLevels, Events: dueEvents,
		LastHeard: heard, Quiet: quiet,
		MinGap: time.Duration(r.plannerMinGap()) * time.Second, Idle: idle, Force: force})
	// planner_fp keeps a none_startable level the planner heard: noneStartable then holds it while every slot is busy
	fp := ""
	if strings.Contains(r.Store.Meta("planner_fp"), "none_startable:") {
		fp = live["none_startable:"]
	}
	_ = r.Store.SetMeta("planner_fp", fp)
	if d.Wake && !force && !slices.ContainsFunc(batch, news) {
		// only levels the planner already heard, unchanged: a session for them finds nothing to do
		d.Wake, d.Why = false, "no productive event since the last wake"
		r.noteSkip(now, d.Why)
	}
	if !d.Wake {
		if d.Advance {
			_ = r.Store.SetMeta("planner_heard", markHeard(r.Store.Meta("planner_heard"), nil, now, quiet)) // expire old keys
		}
		pending := ""
		if len(d.Reasons) > 0 {
			pending = d.Why + ": " + strings.Join(d.Reasons, " ")
		}
		_ = r.Store.SetMeta("planner_pending", pending)
		return false
	}
	open, _ := s.Asks("open")
	msg := WakeMessage(now, d.Reasons, len(open))
	if items != "" {
		msg += " items=" + items
	}
	if ids := r.specDefectRefs(batch); len(ids) > 0 {
		msg += " spec_defect=" + strings.Join(ids, ",") // the reason kind: repair the proof and retry in place
	}
	if err := r.Prompt(PlannerName, msg); err != nil {
		_ = r.Store.SetMeta("planner_pending", "send failed: "+firstLine(err.Error()))
		return false
	}
	ids := make([]int64, len(batch))
	for i, w := range batch {
		ids[i] = w.ID
		if w.Kind == "none_startable" {
			_ = r.Store.SetMeta("planner_fp", live["none_startable:"])
		}
	}
	told, state := r.metaMap("planner_told"), r.metaMap("planner_state")
	for _, w := range batch {
		if k := w.Kind + ":" + w.Ref; stateKinds[w.Kind] || plannerLevelKinds[w.Kind] {
			if fp := state[k]; fp != "" { // no observed state: nothing to compare against later
				told[k] = fp
			}
		}
	}
	r.setMetaMap("planner_told", told)
	if err := s.DeliverPlannerWork(ids, now); err != nil {
		r.printf("planner: work queue: %v\n", err)
	}
	r.markDelivered(dueLevels, now, quiet)
	_ = r.Store.SetMeta("planner_last_wake", strconv.FormatInt(now.Unix(), 10))
	_ = r.Store.SetMeta("planner_pending", "")
	_ = r.Log.Emit("planner.woken", nil, Event{Role: "planner", Data: map[string]any{"reasons": d.Reasons, "items": ids}})
	return true
}

// productiveRow reports whether a due row is news for the planner: an event or manual row (a failure, a hold, an ask, a
// goal check, a manual wake), a level row never delivered (a new item), or a level whose state changed since it was told.
// A level row told before with the same state is not: it held, and waking the planner for it again is an idle wake. Nor
// is a new row of a level heard within quiet (it flapped away and back, as in DecideWake).
func (r *Runner) productiveRow(heard map[string]time.Time, now time.Time, quiet time.Duration) func(PlannerWork) bool {
	told, state := r.metaMap("planner_told"), r.metaMap("planner_state")
	return func(w PlannerWork) bool {
		if !plannerLevelKinds[w.Kind] {
			return true
		}
		k := w.Kind + ":" + w.Ref
		if state[k] == "" {
			return false // the level no longer holds: its row is closing as cleared
		}
		if w.Delivered == "" {
			at, ok := heard[levelKey(state[k])]
			return !ok || now.Sub(at) >= quiet
		}
		return levelKey(state[k]) != levelKey(told[k]) // none_startable's live counts are no news (levelKey)
	}
}

// specDefectRefs are the tasks of the task.failed items whose run failed on a spec defect.
func (r *Runner) specDefectRefs(batch []PlannerWork) []string {
	var out []string
	for _, w := range batch {
		if w.Kind != "task.failed" || slices.Contains(out, w.Ref) {
			continue
		}
		if run, err := r.Store.Run(w.Ref); err == nil && specDefectFail(run) {
			out = append(out, w.Ref)
		}
	}
	return out
}

// plannerMinGap is planner_min_gap_s; an owner's stored planner_wake_gap_s (its old name) applies while the new key is unset.
func (r *Runner) plannerMinGap() int {
	if s, err := r.sq(); err == nil {
		if _, set := s.CfgStored("planner_min_gap_s"); !set {
			if v, old := s.CfgStored("planner_wake_gap_s"); old {
				if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
					return n
				}
			}
		}
	}
	return cfgInt(r.Store, "planner_min_gap_s")
}

// redProjects are the projects among ps (by lowercased id) whose main is red; all says every one of them is. Red state is
// kept per repo, so each project is looked up by its GitHub repo.
func redProjects(s *SQLite, ps []string) (map[string]bool, bool) {
	repo := map[string]string{}
	if all, err := s.Projects(); err == nil {
		for _, p := range all {
			repo[strings.ToLower(p.ID)] = strings.ToLower(p.GHRepo)
		}
	}
	out := map[string]bool{}
	all, n := true, 0
	for _, p := range ps {
		id := strings.ToLower(strings.TrimSpace(p))
		if id == "" {
			continue
		}
		if _, dup := out[id]; dup {
			continue
		}
		n++
		_, red := s.RedMain(repo[id])
		out[id] = red
		all = all && red
	}
	for id, red := range out {
		if !red {
			delete(out, id)
		}
	}
	return out, all && n > 0
}

// noteSkip emits planner.wake_skipped for a reason at most once an hour, so the obs page shows why without a line per pass.
func (r *Runner) noteSkip(now time.Time, why string) {
	seen := r.metaMap("planner_skipped")
	if at, err := strconv.ParseInt(seen[why], 10, 64); err == nil && now.Sub(time.Unix(at, 0)) < time.Hour {
		return
	}
	seen[why] = strconv.FormatInt(now.Unix(), 10)
	r.setMetaMap("planner_skipped", seen)
	_ = r.Log.Emit("planner.wake_skipped", nil, Event{Role: "planner", Data: map[string]any{"why": why}})
}

// quietLast moves the rows of quiet levels (never delivered, key heard within quiet) behind the others, so they cannot
// push news past the cut of the wake line.
func quietLast(due []PlannerWork, live map[string]string, heard map[string]time.Time, now time.Time, quiet time.Duration) {
	isQuiet := func(w PlannerWork) bool {
		x, ok := live[w.Kind+":"+w.Ref]
		at, told := heard[levelKey(x)]
		return ok && told && w.Delivered == "" && now.Sub(at) < quiet
	}
	sort.SliceStable(due, func(i, j int) bool { return !isQuiet(due[i]) && isQuiet(due[j]) })
}

// flappedHeard marks in meta planner_gone each heard key whose work row (kind and ref) no level has now. It returns planner_heard cut to the marked
// keys of newLevels: those went away and came back. A row the planner closed while its level held is not marked, nor is
// the redelivery of an unclosed row, so both are told again.
func (r *Runner) flappedHeard(levels, newLevels []string) string {
	present := map[string]bool{}
	for _, x := range levels {
		kind, ref := levelRow(x)
		present[kind+":"+ref] = true
	}
	was := map[string]bool{}
	for _, k := range strings.Fields(r.Store.Meta("planner_gone")) {
		was[k] = true
	}
	heard := parseHeard(r.Store.Meta("planner_heard"))
	var gone []string
	for k := range heard {
		kind, ref := levelRow(k)
		if was[k] || !present[kind+":"+ref] {
			was[k] = true
			gone = append(gone, k)
		}
	}
	sort.Strings(gone)
	_ = r.Store.SetMeta("planner_gone", strings.Join(gone, " "))
	var out []string
	for _, x := range newLevels {
		k := levelKey(x)
		if at, ok := heard[k]; ok && was[k] {
			out = append(out, fmt.Sprintf("%s=%d", k, at.Unix()))
		}
	}
	return strings.Join(out, " ")
}

// markDelivered records the levels of a delivered wake as heard now; no key of their rows is gone any more.
func (r *Runner) markDelivered(levels []string, now time.Time, quiet time.Duration) {
	_ = r.Store.SetMeta("planner_heard", markHeard(r.Store.Meta("planner_heard"), levels, now, quiet))
	told := map[string]bool{}
	for _, x := range levels {
		kind, ref := levelRow(x)
		told[kind+":"+ref] = true
	}
	var gone []string
	for _, k := range strings.Fields(r.Store.Meta("planner_gone")) {
		if kind, ref := levelRow(k); !told[kind+":"+ref] {
			gone = append(gone, k)
		}
	}
	_ = r.Store.SetMeta("planner_gone", strings.Join(gone, " "))
}

// dueWork are the open rows to type now: never delivered, or delivered more than ack ago and still open (all: every open
// row). First goes this call's manual wake, then this call's repeats of rows already told (current is keyed kind:ref), as
// their attempts would sort them behind new rows and the cut could drop them. Then a manual wake not yet delivered, then
// the rows told least often; dead_dep goes last, as there can be many.
func dueWork(work []PlannerWork, now time.Time, ack time.Duration, all bool, current map[string]bool) []PlannerWork {
	var due []PlannerWork
	for _, w := range work {
		t, err := time.Parse(time.RFC3339, w.Delivered)
		if all || err != nil || now.Sub(t) > ack {
			due = append(due, w)
		}
	}
	rank := func(w PlannerWork) int {
		switch {
		case !current[w.Kind+":"+w.Ref]:
			return 2
		case w.Kind == "manual":
			return 0
		case w.Attempts > 0:
			return 1
		}
		return 2
	}
	sort.SliceStable(due, func(i, j int) bool {
		a, b := due[i], due[j]
		if x, y := rank(a), rank(b); x != y {
			return x < y
		}
		if first := a.Kind == "manual" && a.Attempts == 0; first != (b.Kind == "manual" && b.Attempts == 0) {
			return first
		}
		if a.Attempts != b.Attempts {
			return a.Attempts < b.Attempts
		}
		return a.Kind != "dead_dep" && b.Kind == "dead_dep"
	})
	return due
}

// maxWakeItems bounds the items= list of one wake line, in bytes.
const maxWakeItems = 600

// wakeBatch takes the rows that fit one wake line (at least one) and writes them as "<id>:<kind>:<ref>,...". The rows
// left out are not marked delivered, so the next wake carries them.
func wakeBatch(due []PlannerWork) ([]PlannerWork, string) {
	var b strings.Builder
	for i, w := range due {
		item := fmt.Sprintf("%d:%s:%s", w.ID, w.Kind, w.Ref)
		if i > 0 {
			if b.Len()+1+len(item) > maxWakeItems {
				return due[:i], b.String()
			}
			b.WriteByte(',')
		}
		b.WriteString(item)
	}
	return due, b.String()
}

// levelRow is the work row of a level: "queue_low:www=0/3" is kind queue_low, ref www.
func levelRow(level string) (kind, ref string) {
	kind, ref, _ = strings.Cut(level, ":")
	ref, _, _ = strings.Cut(ref, "=")
	if kind == "none_startable" {
		ref = "" // what follows is live counts, not a subject
	}
	return kind, ref
}

// enqueuePlannerWork records wake reasons as open planner_work rows ("task.failed:T-1" is kind task.failed, ref T-1). A level
// ("queue_low:www=0/3", kind queue_low, ref www) is a state: its row is open while it holds, a closed one is opened again,
// and it is closed as cleared once the level no longer holds. It reports whether every row was recorded.
func (r *Runner) enqueuePlannerWork(events, levels []string, syncLevels bool, muted ...map[string]bool) bool {
	s, err := r.sq()
	if err != nil {
		return false
	}
	ok := true
	closed, state := r.metaMap("planner_closed"), r.metaMap("planner_state")
	changed := false
	// a state the planner closed with `planner done` stays closed until the state changes
	unchanged := func(kind, ref string) bool {
		k := kind + ":" + ref
		if fp, was := closed[k]; was {
			if fp != "" && fp == state[k] {
				return true
			}
			delete(closed, k)
			changed = true
		}
		return false
	}
	defer func() {
		if changed {
			r.setMetaMap("planner_closed", closed)
		}
	}()
	add := func(kind, ref string) {
		if err := s.EnqueuePlannerWork(kind, ref); err != nil {
			r.printf("planner: work queue: %v\n", err)
			ok = false
		}
	}
	for _, x := range events {
		kind, ref, _ := strings.Cut(x, ":")
		if stateKinds[kind] && unchanged(kind, ref) {
			continue
		}
		add(kind, ref)
		if err := s.RedeliverPlannerWork(kind, ref); err != nil { // a repeat of an open event is news again
			r.printf("planner: work queue: %v\n", err)
			ok = false
		}
	}
	if !syncLevels {
		return ok
	}
	live := map[string]bool{}
	for _, x := range levels {
		kind, ref := levelRow(x)
		live[kind+":"+ref] = true
		if unchanged(kind, ref) || (len(muted) > 0 && muted[0][kind+":"+ref]) {
			continue
		}
		add(kind, ref)
	}
	for k := range closed {
		if kind, _, _ := strings.Cut(k, ":"); plannerLevelKinds[kind] && !live[k] {
			delete(closed, k) // the level is gone: its next appearance is news
			changed = true
		}
	}
	open, err := s.OpenPlannerWork()
	if err != nil {
		r.printf("planner: work queue: %v\n", err)
		return false
	}
	for _, w := range open {
		if plannerLevelKinds[w.Kind] && !live[w.Kind+":"+w.Ref] {
			_ = s.ClosePlannerWork([]int64{w.ID}, "cleared")
		}
	}
	return ok
}

var plannerLevelKinds = map[string]bool{"queue_low": true, "not_dispatched": true, "goal_done": true, "unstartable": true,
	"none_startable": true, "dead_dep": true}

// PlannerDone closes planner work rows with close_reason done. An unknown or closed id fails and closes none.
func (r *Runner) PlannerDone(ids []int64, note string) error {
	s, err := r.sq()
	if err != nil {
		return err
	}
	open, err := s.OpenPlannerWork()
	if err != nil {
		return err
	}
	if err := s.ClosePlannerWork(ids, "done"); err != nil {
		return err
	}
	closed, state := r.metaMap("planner_closed"), r.metaMap("planner_told") // the state the planner was told, not a newer one
	for _, w := range open {
		k := w.Kind + ":" + w.Ref
		if fp, ok := state[k]; ok && (stateKinds[w.Kind] || plannerLevelKinds[w.Kind]) && slices.Contains(ids, w.ID) {
			closed[k] = fp
		}
	}
	r.setMetaMap("planner_closed", closed)
	_ = r.Log.Emit("planner.work_done", nil, Event{Role: r.Env.Actor, Data: map[string]any{"ids": ids, "note": note}})
	return nil
}

// WakeInput is what DecideWake reads: level reasons (a state that holds, such as a short queue) and event reasons (what
// happened since the last delivered wake).
type WakeInput struct {
	Now, LastWake   time.Time
	Levels, Events  []string
	LastFingerprint string        // the levels the planner last heard about
	LastHeard       string        // when each level key was last in a delivered wake (markHeard)
	Quiet           time.Duration // a level key heard this recently is no news
	MinGap          time.Duration
	Idle, Force     bool // Idle: the planner waits for input; Force: a manual wake (no debounce, no busy check)
}

// WakeDecision says whether to wake the planner now and with what.
type WakeDecision struct {
	Wake        bool
	Reasons     []string
	Fingerprint string
	Advance     bool   // no wake, and nothing is pending: record the cursor and the fingerprint
	Why         string // why there is no wake
}

// DecideWake is the pure wake rule: wake when there is an event or a level not in LastFingerprint, at most once per MinGap
// and only while the planner is idle. A level in LastHeard within Quiet is no news either; it wakes once if it still
// holds after Quiet. The delivery pass gives it the due work rows only, and in LastHeard only those that flapped.
func DecideWake(in WakeInput) WakeDecision {
	levels := append([]string(nil), in.Levels...)
	sort.Strings(levels)
	d := WakeDecision{Fingerprint: strings.Join(levels, " ")}
	heard := map[string]bool{}
	for _, x := range strings.Fields(in.LastFingerprint) {
		heard[levelKey(x)] = true
	}
	changed := len(in.Events) > 0
	last := parseHeard(in.LastHeard)
	var known []string
	for _, x := range levels { // a level that went away (a refilled queue) is no news
		k := levelKey(x)
		if heard[k] {
			known = append(known, x)
		} else if at, ok := last[k]; !ok || in.Now.Sub(at) >= in.Quiet {
			changed = true
		}
	}
	if !changed && !in.Force {
		d.Fingerprint = strings.Join(known, " ")
		d.Advance, d.Why = true, "nothing changed"
		return d
	}
	// dead_dep items go last: there can be many, and WakeMessage cuts the end of a long list
	sort.SliceStable(levels, func(i, j int) bool {
		return !strings.HasPrefix(levels[i], "dead_dep:") && strings.HasPrefix(levels[j], "dead_dep:")
	})
	d.Reasons = Coalesce(in.Events, levels)
	if !in.Force {
		answered := false // an owner's answer is never held back by the gap
		for _, e := range in.Events {
			answered = answered || strings.HasPrefix(e, "ask.answered")
		}
		if !answered && !in.LastWake.IsZero() && in.Now.Sub(in.LastWake) < in.MinGap {
			d.Why = fmt.Sprintf("debounce: next wake after %s", in.LastWake.Add(in.MinGap).Format(time.RFC3339))
			return d
		}
		if !in.Idle {
			d.Why = "planner busy"
			return d
		}
	}
	if len(d.Reasons) == 0 {
		d.Reasons = []string{"manual"}
	}
	d.Wake = true
	return d
}

// Coalesce groups event reasons by kind ("task.failed:T-1" + "task.failed:T-2" = "task.failed:T-1,T-2"), keeps first-seen
// order, drops duplicates and appends the levels.
func Coalesce(events, levels []string) []string {
	var kinds []string
	ids := map[string][]string{}
	seen := map[string]bool{}
	for _, e := range events {
		if seen[e] {
			continue
		}
		seen[e] = true
		k, id, _ := strings.Cut(e, ":")
		if _, ok := ids[k]; !ok {
			kinds = append(kinds, k)
		}
		if id != "" {
			ids[k] = append(ids[k], id)
		} else if ids[k] == nil {
			ids[k] = []string{}
		}
	}
	var out []string
	for _, k := range kinds {
		if len(ids[k]) == 0 {
			out = append(out, k)
		} else {
			out = append(out, k+":"+strings.Join(ids[k], ","))
		}
	}
	return append(out, groupUnstartable(levels)...)
}

// levelKey is what makes a level news: none_startable carries live counts, which change with every filed or finished task,
// so only its appearing counts.
func levelKey(level string) string {
	if strings.HasPrefix(level, "none_startable:") {
		return "none_startable"
	}
	return level
}

// parseHeard reads meta planner_heard: space-separated key=unix pairs. A key may hold "=" itself, so the last one splits.
func parseHeard(s string) map[string]time.Time {
	out := map[string]time.Time{}
	for _, x := range strings.Fields(s) {
		i := strings.LastIndex(x, "=")
		if i < 0 {
			continue
		}
		if ts, err := strconv.ParseInt(x[i+1:], 10, 64); err == nil {
			out[x[:i]] = time.Unix(ts, 0)
		}
	}
	return out
}

// markHeard is planner_heard with these levels (those of a delivered wake) heard now; keys older than quiet are dropped.
func markHeard(prev string, levels []string, now time.Time, quiet time.Duration) string {
	heard := parseHeard(prev)
	for _, x := range levels {
		heard[levelKey(x)] = now
	}
	var out []string
	for k, at := range heard {
		if now.Sub(at) < quiet {
			out = append(out, fmt.Sprintf("%s=%d", k, at.Unix()))
		}
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

// maxUnstartableIDs keeps the unstartable reason inside the wake line.
const maxUnstartableIDs = 20

// groupUnstartable writes the per-task unstartable levels as one reason ("unstartable:T-1,T-2,+3_more"), so many of them
// are not cut from the wake line one by one. It goes before the other levels: those hold and are listed again by
// `planner status`, while a task id cut here would not be heard again.
func groupUnstartable(levels []string) []string {
	var out, ids []string
	for _, x := range levels {
		if id, ok := strings.CutPrefix(x, "unstartable:"); ok {
			ids = append(ids, id)
		} else {
			out = append(out, x)
		}
	}
	if n := len(ids) - maxUnstartableIDs; n > 0 {
		ids = append(ids[:maxUnstartableIDs], fmt.Sprintf("+%d_more", n))
	}
	if len(ids) > 0 {
		out = append([]string{"unstartable:" + strings.Join(ids, ",")}, out...)
	}
	return out
}

// WakeMessage is the one machine-readable line typed into the planner.
func WakeMessage(now time.Time, reasons []string, asksOpen int) string {
	var b strings.Builder
	n := 0
	for _, x := range reasons {
		if b.Len()+len(x) > 600 {
			break
		}
		if n > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(x)
		n++
	}
	if n < len(reasons) {
		fmt.Fprintf(&b, " +%d more", len(reasons)-n)
	}
	return fmt.Sprintf("hivemill-wake v1 at=%s asks_open=%d reasons=%s", now.UTC().Format(time.RFC3339), asksOpen, b.String())
}

// wakeKinds are the event-log kinds that wake the planner.
var wakeKinds = map[string]bool{"task.failed": true, "run.held": true, "budget.reached": true, "goal.checked": true, "ask.answered": true,
	"release.failed": true}

// wakeEvents reads the event log from the planner's byte cursor: the wake reasons in it, and the offset after its last
// complete line. A log shorter than the cursor was replaced, so it is read from the start.
func (r *Runner) wakeEvents() ([]string, map[string]string, int64) {
	cur, _ := strconv.ParseInt(r.Store.Meta("planner_cursor"), 10, 64)
	f, err := os.Open(r.Log.Path)
	if err != nil {
		return nil, nil, cur
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() < cur {
		cur = 0
	}
	if _, err := f.Seek(cur, io.SeekStart); err != nil {
		return nil, nil, cur
	}
	var out []string
	fps := map[string]string{}
	rd := bufio.NewReaderSize(f, 1<<16)
	for {
		line, err := rd.ReadBytes('\n')
		if err != nil {
			break // EOF, or a line still being written: it is read on the next pass
		}
		cur += int64(len(line))
		if reason := wakeReason(line); reason != "" {
			out = append(out, reason)
			if fp := wakeFingerprint(line); fp != "" {
				fps[reason] = fp
			}
		}
	}
	return out, fps, cur
}

// stateKinds are the event kinds whose row the planner closes with `planner done` and that stay closed while the run's
// state (the event data: hold reason, PR, failure reason) is unchanged.
var stateKinds = map[string]bool{"run.held": true, "task.failed": true}

// wakeFingerprint is the state a run.held or task.failed line reports (its data, session and task), "" for other kinds.
func wakeFingerprint(line []byte) string {
	var e Event
	if json.Unmarshal(line, &e) != nil || !stateKinds[e.Event] {
		return ""
	}
	b, _ := json.Marshal(e.Data) // map keys are sorted: the same state is the same text
	return e.Session + "|" + string(b)
}

// metaMap reads a meta key holding a JSON object of strings.
func (r *Runner) metaMap(key string) map[string]string {
	m := map[string]string{}
	_ = json.Unmarshal([]byte(r.Store.Meta(key)), &m)
	return m
}

func (r *Runner) setMetaMap(key string, m map[string]string) {
	b, _ := json.Marshal(m)
	_ = r.Store.SetMeta(key, string(b))
}

// observeState records the current state of each event and level row (meta planner_state), so a `planner done` can
// remember it (planner_closed) and a repeat of the same state does not open the row again.
func (r *Runner) observeState(evFPs map[string]string, levels []string) {
	st := r.metaMap("planner_state")
	for k, v := range evFPs {
		st[k] = v
	}
	live := map[string]bool{}
	for _, x := range levels {
		kind, ref := levelRow(x)
		st[kind+":"+ref] = x
		live[kind+":"+ref] = true
	}
	for k := range st {
		if kind, _, _ := strings.Cut(k, ":"); plannerLevelKinds[kind] && !live[k] {
			delete(st, k)
		}
	}
	r.setMetaMap("planner_state", st)
}

func wakeReason(line []byte) string {
	var e Event
	if json.Unmarshal(line, &e) != nil || !wakeKinds[e.Event] {
		return ""
	}
	switch e.Event {
	case "budget.reached":
		return "budget.reached"
	case "goal.checked":
		return "goal.checked:" + e.GoalID
	case "ask.answered":
		return fmt.Sprintf("ask.answered:#%v", e.Data["id"])
	case "task.failed":
		if why, _ := e.Data["reason"].(string); strings.HasPrefix(why, blockedPrefix) {
			return "task.refile:" + e.TaskID
		}
	}
	return e.Event + ":" + e.TaskID
}

func fileSize(p string) int64 {
	fi, err := os.Stat(p)
	if err != nil {
		return 0
	}
	return fi.Size()
}

// PlannerLevels are the level reasons: projects with an active goal whose startable tasks are below planner_queue_min,
// projects with an active goal that a pass never dispatches (not in config projects), todo tasks of active goals that
// depend on a cancelled or failed task (deadDepLevel), active goals whose tasks are all done, one unstartable item per
// todo task that fails the spec gate, and none_startable when the queue is starved.
func (r *Runner) PlannerLevels() ([]string, error) {
	s, err := r.sq()
	if err != nil {
		return nil, err
	}
	goals, err := s.Goals("active")
	if err != nil {
		return nil, err
	}
	dispatched := map[string]bool{}
	for _, p := range csv(r.Store.Cfg("projects")) {
		dispatched[p] = true
	}
	want := cfgInt(r.Store, "planner_queue_min")
	projects := map[string]bool{}
	var out []string
	ready, blocked, err := r.Queue(csv(r.Store.Cfg("projects")))
	if err != nil {
		return nil, err
	}
	// one work item per task that fails the spec gate: it stays until the task is fixed or cancelled
	for _, b := range blocked {
		if b.Kind == BlockedLint {
			out = append(out, "unstartable:"+b.Task.ID)
		}
	}
	// Releases consume neither coding sessions nor the coding-work queue target.
	ready = slices.DeleteFunc(ready, func(t Task) bool { return t.Kind == KindRelease })
	// a task held by its project's preflight waits on the owner (health names the item), not on more planning
	blocked = slices.DeleteFunc(blocked, func(b BlockedTask) bool { return b.Task.Kind == KindRelease || b.Kind == BlockedPreflight })
	if why := r.noneStartable(ready, blocked); why != "" {
		out = append(out, why)
	}
	for _, g := range goals {
		ts, err := s.Tasks(g.ID, "")
		if err != nil {
			return nil, err
		}
		// The CLI's recurring release bucket is not a request for coding work or
		// a goal to close after every upload. Mixed or explicitly named goals retain
		// normal planning semantics.
		if isReleaseBucket(g, ts) {
			if g.Project != "" && !dispatched[g.Project] {
				out = append(out, "not_dispatched:"+g.Project)
			}
			for _, t := range ts {
				if l := r.deadDepLevel(t); l != "" {
					out = append(out, l)
				}
			}
			continue
		}
		if g.Project != "" && !projects[g.Project] {
			projects[g.Project] = true
			startable, err := r.ReadyIn([]string{g.Project})
			if err != nil {
				return nil, err
			}
			startable = slices.DeleteFunc(startable, func(t Task) bool { return t.Kind == KindRelease })
			// a project failing preflight holds its queue until health's named item is fixed: more tasks would wait too
			if len(startable) < want && len(r.projectPreflight(g.Project, time.Now())) == 0 {
				out = append(out, fmt.Sprintf("queue_low:%s=%d/%d", g.Project, len(startable), want))
			}
			if !dispatched[g.Project] {
				out = append(out, "not_dispatched:"+g.Project)
			}
		}
		open, done := 0, 0
		for _, t := range ts {
			if l := r.deadDepLevel(t); l != "" {
				out = append(out, l)
			}
			if t.Kind == KindRelease && t.Status == "done" {
				state, _, err := s.Release(t.ID)
				if err != nil {
					return nil, err
				}
				if state == releaseQueued || state == releaseRunning {
					open++ // Its upload may be done while goal verification is still running.
					continue
				}
			}
			switch t.Status {
			case "done":
				done++
			case "cancelled":
			default:
				open++
			}
		}
		if open == 0 && done > 0 {
			out = append(out, "goal_done:"+g.ID)
		}
	}
	sort.Strings(out)
	return slices.Compact(out), nil
}

// syncHeldAsks files one owner question per held run (a run is never held silently), and withdraws the question once the
// run is no longer held (the owner merged or closed the PR).
func (r *Runner) syncHeldAsks() {
	s, err := r.sq()
	if err != nil {
		return
	}
	// Snapshot questions first: a hold filed during the run read must wait for the next pass.
	open, err := s.Asks("open")
	if err != nil {
		return
	}
	runs, err := r.Store.Runs()
	if err != nil {
		return // an unreadable run is not evidence that its hold ended
	}
	held := map[string]bool{}
	for i := range runs {
		x := &runs[i]
		if !heldForOwner(x) || x.Eval {
			continue
		}
		held[heldRef(x)] = true
		r.fileHeldAsk(s, x, truncate(or(x.MergeHold, x.FailReason), 300))
	}
	for _, a := range open {
		if strings.HasPrefix(a.Ref, "held:") && !held[a.Ref] {
			_ = s.CloseAsk(a.ID, "withdrawn", "the run is no longer held", "runner")
		}
	}
}

func tierHoldReason(why string) bool {
	return baseHold(why) == "tier T3 is above "+MaxMechTier+"; the owner merges"
}

func heldRef(x *Run) string {
	ref := fmt.Sprintf("held:%s:%d", x.Task, x.Round)
	if x.LocalCI != nil && x.LocalCI.blocked(x.LocalCI.Head) { // its own question: an earlier hold of the round may have had one
		ref += fmt.Sprintf(":gate:%.12s", x.LocalCI.Head)
	} else if tierHoldReason(x.MergeHold) {
		ref += ":tier:" + x.JudgeHead
	} else if x.Handoff != "" { // a head that moved after a release waits again, with its own question
		ref += fmt.Sprintf(":handoff:%.12s:%d", x.Handoff, x.HeldAnswer)
	}
	return ref
}

// fileHeldAsk files the one owner question of a held round; a second call for the round adds nothing.
func (r *Runner) fileHeldAsk(s *SQLite, x *Run, why string) {
	if err := s.retireOldHoldQuestion(heldRef(x), x.Dispatched); err != nil {
		r.printf("%s: cannot retire old hold question: %v\n", x.Task, err)
		return
	}
	q := fmt.Sprintf("%s is held for you: %s. PR %s. Merge it by hand, close it, or answer with what to change. Answer approved to merge it: after a judge HOLD or a tier hold, an answer that starts with approved or merge it merges the judged head as it is, or a later head that only merged origin/%s in with the same own diff and the same hold, unless another merge rule still holds it.", x.Task, why, or(x.PRURL, "-"), or(x.Base, "main"))
	if x.State == Held && x.Handoff != "" {
		q = fmt.Sprintf("%s is %s. PR %s. When the outside reviewer is done with that head, run hivemill run handoff %s; or answer with what to change. An approval does not release it.", x.Task, why, or(x.PRURL, "-"), x.Task)
	} else if limitHeld(x) {
		// a T3 hard limit settles only on an approving word (ownerWordsApprove for the owner's): never offer lettered
		// options, which the boss would record as owner words that cannot settle the hold. It keeps the opening
		// sameHold matches, so an approval still carries over a main merge. Rules a-d are the owner's alone; the boss
		// may settle rules e, f and g (owner 2026-12-09, 2026-12-10).
		who := "only you can settle a T3 hard limit of rules a-d (deny/hooks, guard tests, workflows, merge rights)"
		if !ownerOnlyHold(x) {
			who = "you or the boss can settle this T3 hard limit (it hits no deny/hooks, guard test, workflow or merge-rights rule)"
		}
		q = fmt.Sprintf("%s is held for you: %s. PR %s. Merge it by hand, close it, or settle it here: "+who+". To approve the judged head as it is, tell the boss \"approve %s\" (answering here yourself, start with \"approved\"); to send it back, \"hold %s <what to fix>\". An approval also covers a later head that only merged origin/%s in with the same own diff and the same hold.", x.Task, why, or(x.PRURL, "-"), heldAskSlot, heldAskSlot, or(x.Base, "main"))
	}
	if c := x.LocalCI; c != nil && c.blocked(c.Head) {
		tail := c.Tail
		if len(tail) > 1500 {
			tail = strings.ToValidUTF8(tail[len(tail)-1500:], "")
		}
		pr := "PR " + x.PRURL
		if x.PRURL == "" {
			pr = "It has no open PR: push that head if needed and open one from " + x.Branch + " first"
		}
		repair := "Repair the gate infrastructure, then run hivemill gate retry for this task to test the same head without a coding session."
		if c.baseline() {
			repair = "No coding session can fix this head: " + baselineWayOut + ". Run hivemill gate retry for this task once main passes; if the head still fails then, the gate sends it to a coding session as an ordinary failure."
		}
		q = fmt.Sprintf("%s is held for you: %s. %s. %s %s The PR must remain at that head. Do not merge without a successful gate. The log ends:\n%s",
			x.Task, why, pr, r.automaticRuns(x, c.Head), repair, tail)
	}
	if holdCut(x, why) { // the hold keeps its short text, which sameHold compares; the reasons are whole in run status
		q += " The judge reasons are cut above; full reasons: " + holdStatusCmd(x.Task)
	}
	to, item := heldAskRoute(x)
	if to != AskToOwner { // worded by addressee: a question to the boss does not read as the owner's
		q = strings.Replace(q, " is held for you: ", " is held for the "+to+": ", 1)
		q = strings.ReplaceAll(q, "settle it here: only you can", "settle it here: only the owner can")
	}
	if id, created, err := s.AddAsk(Ask{Ref: heldRef(x), Project: x.Project, Goal: x.Goal, Task: x.Task, Question: q, AskedBy: "runner", To: to, OwnerItem: item}); err == nil && created {
		if strings.Contains(q, heldAskSlot) { // the question names its own number, known only once it is filed
			if _, err := s.db.Exec(`UPDATE hm_asks SET question=REPLACE(question, ?, ?) WHERE id=?`, heldAskSlot, strconv.FormatInt(id, 10), id); err != nil {
				r.printf("held question #%d keeps its number placeholder: %v\n", id, err)
			}
		}
		_ = r.Log.Emit("ask.added", nil, Event{Project: x.Project, Data: map[string]any{"id": id, "by": "runner", "task": x.Task, "to": to}})
	}
}

// automaticRuns says how many times the gate ran this head by itself (a first run, plus a re-queue after exit 75 or a
// timeout) and calls the retries exhausted only when the job used its re-queue.
func (r *Runner) automaticRuns(x *Run, head string) string {
	j := r.localJobOf(x.Task, head, true)
	if j == nil {
		return "No gate job is recorded for this head."
	}
	runs := 1 + j.Timeouts + j.InfraRetries
	spent := j.Timeouts > 0 || j.InfraRetries > 0
	text := fmt.Sprintf("The gate ran this head %d time(s) automatically.", runs)
	if spent {
		text += " Automatic retries are exhausted."
	}
	return text
}

// heldAskSlot stands for a held question's own number in its text until AddAsk gives it one.
const heldAskSlot = "<question number>"

// PlannerStatus prints the planner's state.
func (r *Runner) PlannerStatus(now time.Time) error {
	on := or(r.Store.Meta("planner"), "off")
	term := "missing"
	if list, ok := Terminals(r.Tools); !ok {
		term = "unknown (hc cannot list)"
	} else {
		for _, t := range list {
			if t.Name == PlannerName && t.State == "live" {
				term = "live " + t.Status
			}
		}
	}
	model, effort, _ := r.plannerModel()
	r.printf("planner %s, terminal %s, %s effort %s, session %s\n", on, term, model, effort, or(r.Store.Meta("planner_sid"), "-"))
	if ts, err := strconv.ParseInt(r.Store.Meta("planner_last_wake"), 10, 64); err == nil {
		r.printf("last wake %s (%s ago)\n", time.Unix(ts, 0).Format(time.RFC3339), now.Sub(time.Unix(ts, 0)).Round(time.Second))
	}
	r.printf("restarts in 24h: %d of %d%s\n", len(csv(r.Store.Meta("planner_resumes"))), cfgInt(r.Store, "resume_max"),
		map[bool]string{true: ", LOST since " + r.Store.Meta("planner_lost")}[r.Store.Meta("planner_lost") != ""])
	if p := r.Store.Meta("planner_pending"); p != "" {
		r.printf("pending: %s\n", p)
	}
	levels, err := r.PlannerLevels()
	if err != nil {
		return err
	}
	r.printf("levels: %s\n", or(strings.Join(levels, " "), "none"))
	if s, err := r.sq(); err == nil {
		open, _ := s.Asks("open")
		r.printf("open owner questions: %d\n", len(open))
		work, werr := s.OpenPlannerWork()
		if werr != nil {
			return werr
		}
		r.printf("open work: %d\n", len(work))
		for _, w := range work {
			age := "?"
			if t, err := time.Parse("2006-01-02T15:04:05-07:00", w.Opened); err == nil {
				age = now.Sub(t).Round(time.Second).String()
			}
			r.printf("  #%d %s %s age %s attempts %d\n", w.ID, w.Kind, w.Ref, age, w.Attempts)
		}
	}
	return nil
}

// isReleaseBucket reports whether g is a recurring bucket: the CLI's release bucket (a "Releases" goal holding only
// release tasks) or the build cop's goal.
func isReleaseBucket(g Goal, ts []Task) bool {
	if g.Title == buildCopGoal && g.Intent == buildCopIntent {
		return true // the build cop's goal is a standing bucket too: no queue-low or goal-complete wake for it
	}
	return g.Title == "Releases" && g.Intent == "release builds" &&
		!slices.ContainsFunc(ts, func(t Task) bool { return t.Kind != KindRelease })
}

package hm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The owner queue: every question only the owner can answer goes here, from the planner (`hivemill ask add`) or the
// runner (a held run). Unblocked work goes on while a question is open; `hivemill health --alert` sends the questions
// older than ask_alert_h to the owner in one digest, and an answer wakes the planner.

// AskAdd files an owner question.
func (r *Runner) AskAdd(a Ask) (int64, error) {
	s, err := r.sq()
	if err != nil {
		return 0, err
	}
	a.Question = strings.TrimSpace(a.Question)
	if a.Question == "" {
		return 0, fmt.Errorf("%w: an empty question", ErrRefused)
	}
	if a.Task != "" && a.Goal == "" {
		if t, err := r.Store.Task(a.Task); err == nil {
			a.Goal, a.Project = t.Goal, or(a.Project, t.Project)
		} else {
			return 0, err
		}
	}
	if a.Goal != "" && a.Project == "" {
		if g, err := s.Goal(a.Goal); err == nil {
			a.Project = g.Project
		} else {
			return 0, err
		}
	}
	a.AskedBy = r.actor()
	if a.Action != "" && !r.isBoss() {
		return 0, fmt.Errorf("%w: --action is the boss's: it proposes an owner-only command the owner approves in plain words", ErrRefused)
	}
	if err := r.routeAsk(&a); err != nil {
		return 0, err
	}
	id, _, err := s.AddAsk(a)
	if err != nil {
		return 0, err
	}
	// the task goes in data, not task_id: a question is not a run, and the scoreboard makes a row per task_id
	data := map[string]any{"id": id, "by": a.AskedBy, "task": a.Task, "goal": a.Goal, "to": a.To}
	if a.OwnerItem != 0 {
		data["owner_item"] = a.OwnerItem
	}
	if args := ActionArgs(a); args != nil {
		data["action"] = truncate(ActionText(args), 300)
	}
	_ = r.Log.Emit("ask.added", nil, Event{Project: a.Project, Data: data})
	return id, nil
}

// AskClose answers (answered=true) or withdraws a question. An answer is an ask.answered event, which wakes the planner.
func (r *Runner) AskClose(id int64, answered bool, text string) error {
	if answered && strings.TrimSpace(text) == "" {
		return fmt.Errorf("%w: an empty answer", ErrRefused)
	}
	// the director session has no FACTORY_AGENT, but its answer is not the owner's: only "owner" approves a release
	by := r.actor()
	if (r.Env.Actor == "" || r.Env.Actor == "owner") && r.Env.AgentSession {
		by = "director"
	}
	via, spend, scoped := "", "", ""
	var held *answerHold
	var err error
	if answered && by == BossName && r.OwnerWords != "" {
		// the boss records an owner decision: the owner's exact words, checked against what the owner typed in the boss
		// pane (AcceptOwnerWords), go first in the answer
		if approves(text) {
			if why, err := r.ownerOnlyRefusal(id, r.OwnerWords); err != nil {
				return err
			} else if why != "" {
				// recorded, it would never settle the hold, or settle it on words that did not approve it: refuse it
				return fmt.Errorf("%w: question #%d is about a T3 hard limit, which only the owner's own approving word settles, and the owner words %q %s: ask the owner to reply \"approve %d\" (or \"hold %d <what to fix>\") and quote that; or propose the merge (`hivemill ask add --action 'merge T'`) and record the owner's plain yes",
					ErrRefused, id, r.OwnerWords, why, id, id)
			}
		}
		// an approving answer spends the quoted message, shared with `hivemill merge`: an "approved" said about one
		// question never merges another PR. One message settles each open question it covers once (BindOwnerAnswer):
		// "approve all" every question open when it was said, "approve 12 and 13" those two, a bare "approved" one.
		if approves(text) {
			// the answer lock first: waiting for a merge call of the task must not hold the owner-merge lock
			if held, err = r.holdAnswer(id); err != nil {
				return err
			}
			defer held.release()
			one := r.lock("owner-merge", false) // the list of used messages has one writer at a time
			if one == nil {
				return fmt.Errorf("%w: an owner merge is running; run it again", ErrRefused)
			}
			defer one.Close()
			spend = r.ownerSaidID(r.OwnerWordsSHA)
			if q, ok := r.openPlainAsk(id); ok {
				said, err := r.BindOwnerAnswer(&q)
				if err != nil {
					return err
				}
				if said != "" {
					spend, scoped = said, said+" #"+strconv.FormatInt(id, 10)
				}
			}
		}
		by, via, text = "owner", BossName, OwnerViaBoss(r.OwnerWords, text)
	}
	if err := r.closeAskHeld(id, answered, text, by, via, "", held); err != nil {
		return err
	}
	// the question it settled first ("TS SHA #N", as AnswerAction records a proposal), then the message itself, so no
	// direct --owner-words command takes it again
	if err := r.useOwnerMessage(scoped); err != nil {
		return err
	}
	return r.useOwnerMessage(spend)
}

// openPlainAsk is question id when it is open and carries no action (a held run's question, a planner question).
func (r *Runner) openPlainAsk(id int64) (Ask, bool) {
	if s, err := r.sq(); err == nil {
		if a, err := s.Ask(id); err == nil && a != nil && a.Status == "open" && a.Action == "" {
			return *a, true
		}
	}
	return Ask{}, false
}

// ownerOnlyRefusal says why the owner words cannot settle question id ("" = they can, or it is not the held question
// of a run on an owner-only hold, a T3 hard limit). The run lookup fails closed: an error refuses the answer.
// ownerWordsApprove keeps its meaning: owner words it accepts settle the hold as before, and only words it refuses
// (a lettered option such as "a") are refused here, since recorded they would never settle the hold.
func (r *Runner) ownerOnlyRefusal(id int64, words string) (string, error) {
	s, err := r.sq()
	if err != nil {
		return "", err
	}
	a, err := s.Ask(id)
	if err != nil {
		return "", err
	}
	if a == nil || !strings.HasPrefix(a.Ref, "held:") {
		return "", nil
	}
	runs, err := r.Store.Runs()
	if err != nil {
		return "", fmt.Errorf("%w: cannot tell whether question #%d is an owner-only hold: %v", ErrRefused, id, err)
	}
	owner := false
	for i := range runs { // the held question that settles the hold, as approveHeld matches it
		x := &runs[i]
		if x.State == Held && limitHeld(x) && a.Ref == heldRef(x) {
			owner = true
		}
	}
	if !owner {
		return "", nil
	}
	if !ownerWordsApprove(words) {
		return "do not approve", nil
	}
	return "", nil
}

// AskAnswerConsole records an answer from the signed-in obs console (docs/adr/0010-obs-console-writes.md): the session
// is the owner's, whatever the server's own environment, so the answer is answered_by owner, and its event says
// via console.
func (r *Runner) AskAnswerConsole(id int64, text string) error {
	return r.closeAsk(id, true, text, "owner", "console")
}

// AskAnswerConsoleAt is AskAnswerConsole for an answer given while the owner saw judged head seen: an approval of a held
// run is refused when the run's judged head has moved since ("" checks nothing extra).
func (r *Runner) AskAnswerConsoleAt(id int64, text, seen string) error {
	return r.closeAskAt(id, true, text, "owner", "console", seen)
}

// closeAsk closes a question as by, recorded via a channel ("" directly, the boss or the console).
func (r *Runner) closeAsk(id int64, answered bool, text, by, via string) error {
	return r.closeAskAt(id, answered, text, by, via, "")
}

// closeAskAt is closeAsk with the judged head the answerer saw ("" for none: the head at answer time is recorded).
func (r *Runner) closeAskAt(id int64, answered bool, text, by, via, seen string) error {
	return r.closeAskHeld(id, answered, text, by, via, seen, nil)
}

// closeAskHeld is closeAskAt with the answer lock already taken (holdAnswer); nil takes it here for an answer.
func (r *Runner) closeAskHeld(id int64, answered bool, text, by, via, seen string, held *answerHold) error {
	s, err := r.sq()
	if err != nil {
		return err
	}
	status, kind := "withdrawn", "ask.withdrawn"
	if answered {
		status, kind = "answered", "ask.answered"
		if strings.TrimSpace(text) == "" {
			return fmt.Errorf("%w: an empty answer", ErrRefused)
		}
	}
	if answered && actsForOwner(by) {
		// the planner and the boss answer what another role asked, never their own question: that would be self-approval
		if a, err := s.Ask(id); err != nil || a == nil || a.AskedBy == by {
			return fmt.Errorf("%w: the %s does not answer its own question; the owner does", ErrRefused, by)
		}
	}
	var before *Ask
	if answered {
		if before, err = s.Ask(id); err != nil { // its task names the answer lock: no lock, no answer
			return err
		}
		if why := r.manualRewriteRefusal(s, before, text); why != "" {
			return fmt.Errorf("%w: %s", ErrRefused, why)
		}
	}
	if held == nil && before != nil { // no answer lands between the last look and the merge call (mergeNow)
		wait := r.answerWait()
		if via == "console" && wait > consoleAnswerWait {
			wait = consoleAnswerWait
		}
		held = r.answerLock(before.Task, wait)
	}
	err = s.CloseAskAt(id, status, strings.TrimSpace(text), by, seen)
	held.release() // the merge call may go on: the answer is recorded
	if err != nil {
		return err
	}
	if answered && !approves(text) {
		r.reportMerge(held)
	}
	if before != nil && strings.HasPrefix(before.Ref, manualRefPrefix) && manualRewrite(text) { // the owner sends the task back to draft
		if err := r.rewriteManual(s, before); err != nil {
			return err
		}
	}
	a, _ := s.Ask(id)
	e := Event{Data: map[string]any{"id": id, "by": by}}
	if via != "" {
		e.Data["via"] = via
	}
	if via == BossName {
		e.Data["sha256"] = r.OwnerWordsSHA
	}
	if a != nil {
		e.Project, e.Data["task"], e.Data["goal"] = a.Project, a.Task, a.Goal
	}
	_ = r.Log.Emit(kind, nil, e)
	if via == BossName { // the owner sees every decision recorded in their name
		r.ownerAlert("hivemill-boss-answer", fmt.Sprintf("boss recorded your answer to #%d: %s", id, strings.TrimSpace(text)))
	}
	// the planner and the boss act for the owner (they may approve held merges and judge HOLDs, never a T3 hard limit or
	// a release): each of their answers is told to the owner so it stays auditable.
	if answered && actsForOwner(by) && via != viaBossDecision { // a boss decision alerts once, by itself (bossDecision)
		what := "question"
		if a != nil {
			what = fmt.Sprintf("question #%d (%s)", a.ID, or(strings.TrimSpace(a.Task+" "+a.Goal+" "+a.Project), "-"))
		}
		r.ownerAlert("hivemill-"+by+"-answer", fmt.Sprintf("the %s answered %s: %s", by, what, strings.TrimSpace(text)))
	}
	return nil
}

// answerHold is the answer lock of a task taken for one answer.
type answerHold struct {
	task   string
	l      *runnerLock // nil: not taken (no task, an unusable lock file, or the wait ran out); the answer is recorded anyway
	prev   []byte      // the merge note found under the lock, written back on release for the answers still waiting
	note   string      // its first word, mergeNoteCalling when the wait ran out
	waited bool        // a merge call of the task held the lock while the answer waited
}

// release writes the merge note back and lets the merge call, or the next answer, go on. A second call does nothing.
func (h *answerHold) release() {
	if h == nil || h.l == nil {
		return
	}
	prev := h.prev
	if h.note == mergeNoteCalling { // the lock is free, so the call that wrote it ended: no answer may wait on it
		prev = []byte(mergeNoteCalled + strings.TrimPrefix(string(prev), mergeNoteCalling))
	}
	if h.l.Truncate(0) == nil {
		_, _ = h.l.WriteAt(prev, 0)
	}
	h.l.Close()
	h.l = nil
}

// holdAnswer takes the answer lock for an answer to question id (nil when it has no task). A failed lookup refuses
// the answer: recorded without the lock, it could land unseen between the last look and the merge call.
func (r *Runner) holdAnswer(id int64) (*answerHold, error) {
	s, err := r.sq()
	if err != nil {
		return nil, err
	}
	a, err := s.Ask(id)
	if err != nil || a == nil {
		return nil, err
	}
	return r.answerLock(a.Task, r.answerWait()), nil
}

// consoleAnswerWait bounds the wait of an answer from the obs console, which holds a page request open meanwhile.
const consoleAnswerWait = time.Minute

func (r *Runner) answerWait() time.Duration {
	if r.AnswerWait > 0 {
		return r.AnswerWait
	}
	return 2 * time.Minute
}

// answerLock takes the answer lock of task, waiting at most wait for a merge call of the task to end. The answer is
// never lost: when the wait runs out (a merge call that hangs), it is recorded without the lock and reported as maybe
// merged. A lock file that cannot be opened or locked is not waited for: mergeNow cannot take it either, so no merge
// call runs. While the answer holds the lock its note says mergeNoteAnswer, so an answer that waits behind it does not
// count it as a merge call; release writes the merge call's note back for the answers still waiting on that call.
func (r *Runner) answerLock(task string, wait time.Duration) *answerHold {
	if task == "" {
		return nil
	}
	h := &answerHold{task: task}
	file := filepath.Join(r.Env.StateDir(), "locks", answerLockName(task)+".lock")
	end := time.Now().Add(wait)
	for {
		l, err := r.lockErr(answerLockName(task), false)
		if err == nil {
			b := make([]byte, 128)
			n, _ := l.ReadAt(b, 0)
			h.l, h.prev = l, b[:n]
			h.note = mergeNoteWord(h.prev)
			setMergeNote(l, mergeNoteAnswer, "-")
			return h
		}
		if !errors.Is(err, errLockBusy) {
			r.printf("%s: the answer lock cannot be taken (%v); no merge call can run without it, the answer is recorded\n", task, err)
			return h
		}
		if b, rerr := os.ReadFile(file); rerr == nil && mergeSide(mergeNoteWord(b)) {
			h.waited = true // the holder is the merge side: answers say mergeNoteAnswer while they hold the lock
		}
		if !time.Now().Before(end) {
			if !h.waited { // the holder was never seen on the merge side: another answer, no merge to report
				r.printf("%s: the answer lock stayed taken for %s; the answer is recorded without it\n", task, wait)
				return h
			}
			h.note = mergeNoteCalling
			return h
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// mergeSide reports whether a note is the merge side's while it holds the lock (or a crash left it).
func mergeSide(note string) bool { return note == mergeNoteLooking || note == mergeNoteCalling }

// mergeNoteWord is the first word of a merge note.
func mergeNoteWord(b []byte) string {
	return strings.SplitN(strings.TrimSpace(string(b)), " ", 2)[0]
}

// reportMerge says in one line, and to the owner, that the PR of the task was merged, or may have been, before an
// answer that does not approve was recorded: by the merge call that the answer waited for, or by one that crashed in
// the call (its note still says mergeNoteCalling). It says nothing when the answer waited for no merge call.
func (r *Runner) reportMerge(h *answerHold) {
	if h == nil {
		return
	}
	how := ""
	switch {
	case h.note == mergeNoteCalling: // a merge call that hangs, or one that crashed: reported once, release spends it
		how = "may have been merged"
	case !h.waited:
		return
	case h.note == mergeNoteMerged:
		how = "was merged"
	case h.note == mergeNoteCalled:
		how = "may have been merged"
	default:
		return
	}
	pr := ""
	if run, err := r.Store.Run(h.task); err == nil && run != nil && run.PRURL != "" {
		pr = " " + run.PRURL
	}
	line := fmt.Sprintf("%s: the PR%s %s before this answer was recorded; the answer does not undo a merge", h.task, pr, how)
	r.printf("%s\n", line)
	r.ownerAlert("hivemill-answer-after-merge", line) // a console answer has no terminal to print to
	_ = r.Log.Emit("ask.after_merge", nil, Event{Data: map[string]any{"task": h.task, "pr": strings.TrimSpace(pr), "merge": how}})
}

// AskLine is one question as `ask list` prints it.
func AskLine(a Ask, now time.Time) string {
	scope := strings.TrimSpace(strings.Join([]string{a.Project, a.Goal, a.Task}, " "))
	age := ""
	if at, err := time.Parse(time.RFC3339, a.Asked); err == nil {
		age = now.Sub(at).Round(time.Minute).String()
	}
	to := ""
	if a.ToWho() != AskToOwner {
		to = " to " + a.ToWho()
	} else if a.OwnerItem != 0 {
		to = fmt.Sprintf(" to owner (list item %d)", a.OwnerItem)
	}
	line := fmt.Sprintf("#%d %s %s by %s%s, %s ago: %s", a.ID, a.Status, or(scope, "-"), a.AskedBy, to, age, a.Question)
	if args := ActionArgs(a); args != nil {
		line += "\n    proposes: " + ActionText(args)
	}
	if a.Status != "open" {
		line += fmt.Sprintf("\n    %s by %s: %s", a.Status, a.AnsweredBy, a.Answer)
	}
	return line
}

// OwnerAlert is one condition `hivemill health --alert` reports to the owner.
type OwnerAlert struct {
	Kind string // hivemill-idle | hivemill-asks | hivemill-disk | hivemill-clean | hivemill-tmp | hivemill-preflight
	Ref  string // the feed row's text: the same ref while the condition is the same
	Text string // what `hivemill health` prints
}

// OwnerChecks are the starvation and owner-queue checks (they do not change the dead-man result):
//   - hivemill-idle: no task dispatched for idle_alert_min while an active goal exists and a run slot is free (drain off),
//     with the likely causes;
//   - hivemill-asks: owner questions open for longer than ask_alert_h, in one digest.
func (r *Runner) OwnerChecks(now time.Time) []OwnerAlert {
	s, err := r.sq()
	if err != nil {
		return nil
	}
	var out []OwnerAlert
	if a := r.idleCheck(s, now); a != nil {
		out = append(out, *a)
	}
	if a := r.diskCheck(); a != nil {
		out = append(out, *a)
	}
	if a := r.cleanCheck(now); a != nil {
		out = append(out, *a)
	}
	if a := r.tmpCheck(); a != nil {
		out = append(out, *a)
	}
	if a := r.buildBehindCheck(now); a != nil {
		out = append(out, *a)
	}
	if a := r.preflightCheck(now); a != nil {
		out = append(out, *a)
	}
	open, _ := s.Asks("open")
	open = ownerAsks(open) // a question to the boss or the planner reaches the owner in the digest, not here
	maxAge := time.Duration(cfgInt(r.Store, "ask_alert_h")) * time.Hour
	var refs, lines []string
	for _, a := range open {
		at, err := time.Parse(time.RFC3339, a.Asked)
		if err != nil || now.Sub(at) < maxAge {
			continue
		}
		scope := or(a.Task, or(a.Goal, or(a.Project, "-")))
		refs = append(refs, fmt.Sprintf("#%d %s: %s", a.ID, scope, truncate(a.Question, 120)))
		lines = append(lines, fmt.Sprintf("  #%d %s (%s): %s", a.ID, scope, now.Sub(at).Round(time.Minute), a.Question))
	}
	if len(refs) > 0 {
		out = append(out, OwnerAlert{Kind: "hivemill-asks",
			Ref:  truncate(fmt.Sprintf("%d owner question(s) waiting: %s", len(refs), strings.Join(refs, "; ")), 1500),
			Text: fmt.Sprintf("%d owner question(s) open for over %s (reply to the boss in plain words):\n%s", len(refs), maxAge, strings.Join(lines, "\n"))})
	}
	return out
}

func (r *Runner) idleCheck(s *SQLite, now time.Time) *OwnerAlert {
	goals, err := s.Goals("active")
	if err != nil || len(goals) == 0 || r.Draining() {
		return nil
	}
	runs, runErr := r.Store.Runs()
	if runErr == nil {
		if waiting, err := s.onlyWaitingGoals(runs); err == nil && waiting {
			return nil
		}
	}
	active := 0
	var last time.Time
	for _, x := range runs {
		if busy(x.State) {
			active++
		}
		if at, err := time.Parse(time.RFC3339, x.Dispatched); err == nil && at.After(last) {
			last = at
		}
	}
	slots := cfgInt(r.Store, "max_concurrent")
	if active >= slots {
		return nil // every slot works: busy, not starved
	}
	if last.IsZero() { // nothing was ever dispatched: count from the oldest active goal
		for _, g := range goals {
			if at, err := time.Parse(time.RFC3339, g.Created); err == nil && (last.IsZero() || at.Before(last)) {
				last = at
			}
		}
	}
	limit := time.Duration(cfgInt(r.Store, "idle_alert_min")) * time.Minute
	if limit == 0 {
		limit = time.Duration(cfgInt(r.Store, "idle_alert_h")) * time.Hour
	}
	if last.IsZero() || now.Sub(last) < limit {
		return nil
	}
	projects := csv(r.Store.Cfg("projects"))
	in := map[string]bool{}
	for _, p := range projects {
		in[p] = true
	}
	var causes []string
	if len(projects) == 0 {
		causes = append(causes, "config projects is empty, so a pass dispatches nothing (`hivemill config projects ID,...`)")
	}
	seen := map[string]bool{}
	for _, g := range goals {
		if g.Project != "" && len(projects) > 0 && !in[g.Project] && !seen[g.Project] {
			seen[g.Project] = true
			causes = append(causes, fmt.Sprintf("project %s has an active goal but is not in config projects", g.Project))
		}
	}
	caps := r.ReadCaps(now)
	if why := caps.DispatchBlock(r.Store, ""); why != "" {
		causes = append(causes, "dispatch held: "+why)
	}
	if _, waits, err := r.runCounts(); err == nil && waits >= cfgInt(r.Store, "max_waiting") {
		causes = append(causes, fmt.Sprintf("dispatch paused: %d runs wait, max_waiting=%d (see why they wait: CI, a red main or held PRs)", waits, cfgInt(r.Store, "max_waiting")))
	}
	open := r.undrained(projects)
	if len(open) < len(projects) {
		causes = append(causes, "projects in drain mode: "+strings.Join(r.DrainedProjects(), ", ")+" (`hivemill resume --project ID`)")
	}
	if len(open) > 0 {
		if ready, blocked, err := r.Queue(open); err == nil && len(ready) == 0 {
			cause := "0 startable tasks in the dispatched projects"
			if len(blocked) > 0 {
				n := blockedCounts(blocked)
				cause += fmt.Sprintf(" (%d todo: %d blocked by deps, %d by lint, %d by preflight, %d have a run%s; `hivemill task list --blocked`)",
					len(blocked), n[BlockedDeps], n[BlockedLint], n[BlockedPreflight], n[BlockedRun], reservedNote(n))
			}
			causes = append(causes, cause)
		}
	}
	if r.Store.Meta("planner") != "on" {
		causes = append(causes, "the planner is off (`hivemill planner start`)")
	} else if r.Store.Meta("planner_lost") != "" {
		causes = append(causes, "the planner is lost (`hivemill planner start`)")
	}
	if len(causes) == 0 {
		causes = append(causes, "no cause found; see `hivemill report` and `hivemill planner status`")
	}
	text := fmt.Sprintf("no task dispatched for %s while %d goal(s) are active (%d of %d run slots busy): %s",
		now.Sub(last).Round(time.Minute), len(goals), active, slots, strings.Join(causes, "; "))
	return &OwnerAlert{Kind: "hivemill-idle", Ref: truncate(text, 1500), Text: text}
}

// RaiseOwnerAlerts writes the owner alert feed rows of these checks: one open row per kind. An idle alert is
// raised at most once per alert_every_s; the question digest is raised again only when its list changes. A kind whose
// condition cleared has its open row closed.
func (r *Runner) RaiseOwnerAlerts(now time.Time, checks []OwnerAlert) ([]string, error) {
	s, err := r.sq()
	if err != nil {
		return nil, err
	}
	var sent []string
	have := map[string]bool{}
	for _, a := range checks {
		have[a.Kind] = true
		switch a.Kind {
		case "hivemill-idle":
			mark := r.Store.Meta("idle_alerted")
			if ts, err := time.Parse(time.RFC3339, mark); err == nil && now.Sub(ts) < time.Duration(cfgInt(r.Store, "alert_every_s"))*time.Second {
				continue
			}
			if _, err := s.ReplaceAlert(a.Kind, a.Ref, "hivemill planner status"); err != nil {
				return sent, err
			}
			_ = r.Store.SetMeta("idle_alerted", now.Format(time.RFC3339))
			sent = append(sent, a.Kind)
		case "hivemill-asks", "hivemill-disk", "hivemill-clean", "hivemill-tmp", "build_behind", "hivemill-preflight":
			next := "hivemill ask list"
			if a.Kind != "hivemill-asks" {
				next = "hivemill clean --dry-run"
			}
			if a.Kind == "hivemill-preflight" {
				next = "hivemill health"
			}
			if a.Kind == "build_behind" {
				next = "hivemill health"
				if err := s.narrowBuildRef(a.Ref); err != nil {
					return sent, err
				}
			}
			opened, err := s.ReplaceAlert(a.Kind, a.Ref, next)
			if err != nil {
				return sent, err
			}
			if opened {
				sent = append(sent, a.Kind)
			}
		}
		if len(sent) > 0 && sent[len(sent)-1] == a.Kind {
			_ = r.Log.Emit("owner.alert", nil, Event{Data: map[string]any{"kind": a.Kind, "text": truncate(a.Text, 500)}})
			r.ownerAlert(a.Kind, a.Text)
		}
	}
	for _, k := range []string{"hivemill-idle", "hivemill-asks", "hivemill-disk", "hivemill-clean", "hivemill-tmp", "build_behind", "hivemill-preflight"} {
		if !have[k] {
			_ = s.CloseAlertKind(k)
			if k == "hivemill-idle" {
				_ = r.Store.SetMeta("idle_alerted", "")
			}
		}
	}
	return sent, nil
}

// onlyWaitingGoals distinguishes a fully waiting workload from starvation. An
// active goal without unfinished tasks still needs planning or closure and must
// not be hidden. A failed read cannot establish that all work is waiting.
func (s *SQLite) onlyWaitingGoals(runs []Run) (bool, error) {
	states := map[string]Run{}
	for _, run := range runs {
		states[run.Task] = run
	}
	rows, err := s.db.Query(`SELECT coalesce(t.id,''),coalesce(t.status,''),coalesce(t.waits,'')
 FROM goals g LEFT JOIN tasks t ON t.goal_id=g.id AND t.status NOT IN ('done','cancelled')
 WHERE g.status='active'`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	seen := false
	for rows.Next() {
		var id, status, waits string
		if err := rows.Scan(&id, &status, &waits); err != nil {
			return false, err
		}
		if id == "" {
			return false, nil
		}
		seen = true
		if run, ok := states[id]; ok {
			if run.State == Gated || run.State == Merging || run.State == Held || heldForOwner(&run) {
				continue
			}
			return false, nil
		}
		if status == "in_review" || (status == "blocked" && waits == "owner") {
			continue
		}
		return false, nil
	}
	return seen, rows.Err()
}

// retireOldHoldQuestion frees a reused ref without deleting the prior run's history.
func (s *SQLite) retireOldHoldQuestion(ref, dispatched string) error {
	since, err := time.Parse(time.RFC3339, dispatched)
	if err != nil {
		return nil
	}
	var id int64
	var asked string
	rows, err := s.db.Query("SELECT id,asked FROM hm_asks WHERE ref=?", ref)
	if err != nil {
		return err
	}
	var old []int64
	for rows.Next() {
		if err = rows.Scan(&id, &asked); err != nil {
			rows.Close()
			return err
		}
		at, e := time.Parse(time.RFC3339, asked)
		if e != nil || at.Before(since) {
			old = append(old, id)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range old {
		_, err = s.db.Exec(`UPDATE hm_asks SET ref='used:' || id || ':' || ref,
   status=CASE WHEN status='open' THEN 'withdrawn' ELSE status END, answered=CASE WHEN status='open' THEN ? ELSE answered END
   WHERE id=? AND ref=?`, s.now(), id, ref)
		if err != nil {
			return err
		}
	}
	return nil
}

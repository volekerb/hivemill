package hm

import (
	"fmt"
	"math"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The boss's own decisions (owner 2026-12-09: "these I want boss to be unblocked. i want to be informed about such but
// not approve each such action"). Without the owner's words the boss may:
//   - merge a held run (`hivemill merge T --reason WHY`): a tier hold, a refresh-limit hold and a T3 hard limit of rules e,
//     f and g (PR state, the gate's own rule files and the t3_auto_merge default, Go guard source that touches no guard test case, deny rule or hook entry),
//     never one of rules a-d (deny/ask/hooks, guard tests, workflows, merge rights) and never over a judge HOLD;
//   - set task_budget_usd, or one task's budget, up to boss_budget_max_usd (lowering task_budget_usd is always allowed);
//   - bring back a held run that `run stop` ended (`hivemill task retry T`), which the owner and the planner may too.
//   - retry the gate of a run held on a gate infrastructure or baseline failure (`hivemill gate retry T --reason WHY`),
//     once per head (RetryGate).
//
// And (owner 2026-12-09, a second decision) with --reason (boss_decisions.go):
//   - reserve a task for an outside owner to finish by hand, and give it back (`task update T --reserve|--unreserve`);
//   - amend a `manual:` criterion of a task with a run to accept equivalent evidence (`task update T --acceptance`):
//     never an automatic criterion, never adding or removing one;
//   - add required checks to a project (`project checks P`): the new list keeps every current check; removing or
//     replacing checks and `project gate` stay the owner's.
//
// Each decision is recorded by=boss with its reason (event boss.decision) and told to the owner in one alert line: the
// owner is informed, not asked. Everything else stays the owner's: public releases, resume after a halt, the weekly
// usage halt keys and every other reserved key (boss_budget_max_usd among them), guard and deny rules, credentials and
// new recurring cost.

func init() {
	Defaults["boss_budget_max_usd"] = "40" // the highest task budget the boss sets on its own; above it the owner's words
}

// viaBossDecision marks an answer the boss recorded as its own decision (closeAskAt): the decision alerts by itself.
const viaBossDecision = "boss-decision"

// bossMergePrefix starts Run.OwnerMerge of a boss merge, before the boss's reason. Owner words never start with it: a
// merge quote is the owner's whole message and mergeMessageRe allows no parenthesis.
const bossMergePrefix = "(boss) "

// bossApproval starts the boss's answer to a held question it settles with `hivemill merge T --reason` (approves).
const bossApproval = "approved (boss decision): "

// bossMergeReason is the boss's reason of a boss merge (ok false for any other run).
func bossMergeReason(run *Run) (string, bool) {
	return strings.CutPrefix(run.OwnerMerge, bossMergePrefix)
}

const limitHoldPrefix = "T3 hard limits: "

// limitHeld reports a T3 hard-limit hold (holdLimits), whoever may settle it.
func limitHeld(x *Run) bool { return strings.HasPrefix(x.MergeHold, "T3 hard limits") }

var limitRuleRe = regexp.MustCompile(`^([a-z])\) `)

// t3LimitRules reads the rule letters of a T3 hard-limit hold, "T3 hard limits: a) FILE: why; e) why" (Limit.String
// joined by "; "). Every limit starts its own piece, so a "; " inside a why only adds a piece that names no rule (it is
// skipped) or a letter too many: a letter is never hidden. ok is false when the text is not such a hold or its first
// piece names no rule.
func t3LimitRules(hold string) (rules []string, ok bool) {
	rest, found := strings.CutPrefix(hold, limitHoldPrefix)
	if !found {
		return nil, false
	}
	for i, piece := range strings.Split(rest, "; ") {
		m := limitRuleRe.FindStringSubmatch(piece)
		if m == nil {
			if i == 0 {
				return nil, false
			}
			continue
		}
		rules = append(rules, m[1])
	}
	return rules, len(rules) > 0
}

// t3OwnerOnly reports a T3 hard-limit hold only the owner settles: one of its limits is of rule a, b, c or d (or any
// rule but e, f and g), or its rules cannot be read (fail closed). Rules a-d are a removed or loosened protection (a
// deny rule or hook entry, a guard test case, a workflow, merge rights); the boss settles e (PR state), f (the
// t3_auto_merge default, the merge guard's, tier and boss-authority rule files) and g (Go guard source that leaves every one of those untouched: a guard change that edits no
// existing test case cannot silently loosen pinned behaviour, and one that does carries rule b as well).
func t3OwnerOnly(hold string) bool {
	rules, ok := t3LimitRules(hold)
	if !ok {
		return true
	}
	for _, x := range rules {
		if x != "e" && x != "f" && x != "g" {
			return true
		}
	}
	return false
}

// mayApproveHold reports whether an approving answer by `by` settles run's hold: the owner's always; the planner's and
// the boss's a judge HOLD and a tier hold; of a T3 hard limit, the boss's when it is not owner-only (rules e, f and g).
func mayApproveHold(by string, run *Run) bool {
	switch {
	case by == "owner":
		return true
	case !limitHeld(run):
		return actsForOwner(by)
	}
	return by == BossName && !ownerOnlyHold(run)
}

// isBoss reports whether the command runs in the boss session.
func (r *Runner) isBoss() bool {
	a := r.Env.Actor
	return a != "" && a != "owner" && r.Store.AgentRole(a) == BossName
}

// bossDecision records a decision the boss took on its own (event boss.decision, by=boss, with its reason) and tells
// the owner in one alert line.
func (r *Runner) bossDecision(run *Run, command, reason, alert string, data map[string]any) {
	if data == nil {
		data = map[string]any{}
	}
	data["command"], data["reason"], data["by"] = command, reason, BossName
	e := Event{Role: BossName, Data: data}
	ref := ""
	if t, ok := data["task"].(string); ok {
		e.TaskID, ref = t, t
	} else if p, ok := data["project"].(string); ok {
		e.Project, ref = p, p
	} else if k, ok := data["key"].(string); ok {
		ref = k
	}
	_ = r.Log.Emit("boss.decision", run, e)
	_ = r.Store.Event(BossName, "boss", or(ref, command), "boss-decision", alert)
	r.ownerAlert("hivemill-boss-decision", alert)
}

// BossMergeTask is the boss's `hivemill merge T --reason WHY` without the owner's words: the boss approves a held run on
// its own and the runner merges it with its normal checks, as OwnerMergeTask does for the owner's words (mergeReady),
// without the owner-message checks. It refuses a T3 hard limit of rules a-d (or unreadable rules) and a judge HOLD:
// those stay the owner's. The held question is answered by the boss, "approved (boss decision): WHY".
func (r *Runner) BossMergeTask(task, reason string) (*Run, error) {
	refuse := func(format string, a ...any) (*Run, error) {
		return nil, fmt.Errorf("%w: %s: "+format, append([]any{ErrRefused, task}, a...)...)
	}
	reason = strings.TrimSpace(ScrubSecrets(reason))
	if !r.isBoss() {
		return refuse("a merge without the owner's words is the boss's own decision; ask the owner")
	}
	if reason == "" {
		return refuse("a boss merge needs --reason 'WHY': the owner is told it")
	}
	one := r.lock("owner-merge", false) // one merge command at a time, as OwnerMergeTask
	if one == nil {
		return refuse("another merge command is running; run it again")
	}
	defer one.Close()
	l := r.lock(task, false)
	if l == nil {
		return refuse("another step of the task is running")
	}
	defer l.Close()
	if why := r.reservedWork(task); why != "" {
		return refuse("%s; unreserve before a runner-assisted merge", why)
	}
	run, err := r.Store.Run(task)
	if err != nil || run == nil {
		return nil, fmt.Errorf("no run for %s", task)
	}
	if run.Eval {
		return refuse("an eval run is never merged")
	}
	if run.State == Cancelled && stoppedOwnerHold(run) { // run stop ended the hold: it is held again first
		if err := r.restoreStoppedHold(run); err != nil {
			return nil, err
		}
	}
	if run.State == Failed && heldForOwner(run) { // an older runner failed such a run instead of holding it
		run.State, run.Outcome, run.MergeHold, run.FailReason = Held, "held for owner", strings.TrimPrefix(run.FailReason, "merge blocked: "), ""
	}
	if run.State != Held {
		return refuse("is %s, not held: the boss merges only a held run", run.State)
	}
	if ownerOnlyHold(run) {
		return refuse("its T3 hard limits include deny/hooks, guard tests, workflows or merge rights (rules a-d), or cannot be read: only the owner settles them (%s)",
			truncate(run.MergeHold, 300))
	}
	ref := heldRef(run)
	in, _, err := r.gatherMerge(run)
	if err != nil {
		return nil, err
	}
	if in.PRState == "OPEN" && (in.Mergeable == "CONFLICTING" || (in.Behind && !in.MergeClean)) {
		return refuse("the PR conflicts with the base branch (DIRTY) and is not merged; answer its held question with what to do (`hivemill ask list`)")
	}
	head, verdict, err := r.mergeReady(run, in)
	if err != nil {
		return nil, err
	}
	if verdict == "fail" {
		return refuse("the judge held head %.12s (HOLD): only the owner merges over a judge HOLD", run.JudgeHead)
	}
	if err := r.approveByCommand(run, head, verdict, ref, bossApproval+reason, BossName, viaBossDecision, BossName); err != nil {
		return nil, err
	}
	run.OwnerMerge = bossMergePrefix + reason
	r.Merge(run)
	if run.State != Merging && run.State != Merged {
		run.OwnerMerge = ""
	}
	if run.State == Held {
		r.printf("%s: not merged, now held: %s\n", task, run.MergeHold)
	}
	if run.State != Merging && run.Flow != nil {
		r.enterFlow(run, "", "")
	}
	what := "merged"
	if run.State != Merged {
		what = "approved the merge of"
	}
	alert := fmt.Sprintf("boss %s %s (#%s at %.7s, now %s): %s", what, task, path.Base(run.PRURL), head, run.State, reason)
	r.bossDecision(run, "merge", reason, alert, map[string]any{"task": task, "pr": run.PRURL, "head": head, "state": string(run.State)})
	return run, r.Store.PutRun(run)
}

// restoreStoppedHold puts a run that `run stop` ended while it was held for the owner (stoppedOwnerHold) back on its
// hold: state held, the same hold, judged head and PR, no new session and no new round, once its PR is still open. The
// hold's question is filed again when the stop withdrew it, so an approval given before the stop still settles it on
// the next pass and a new one can be given.
func (r *Runner) restoreStoppedHold(run *Run) error {
	refuse := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s was held for the owner when run stop ended it; "+format, append([]any{ErrRefused, run.Task}, a...)...)
	}
	hold, legacy := run.MergeHold, false
	if hold == "" && strings.HasPrefix(run.FailReason, "merge blocked: ") && OwnerMerges(run.FailReason) {
		hold, legacy = strings.TrimPrefix(run.FailReason, "merge blocked: "), true
	}
	if run.Eval {
		return refuse("it is an eval run, which is never merged")
	}
	if hold == "" || run.PRURL == "" || run.JudgeHead == "" {
		return refuse("it records no hold, PR or judged head to restore: ask the owner")
	}
	pr, err := PRView(r.Tools, run.PRURL)
	if err != nil {
		return refuse("cannot read its PR to restore the hold (%v): try again", err)
	}
	if pr.State != "OPEN" {
		return refuse("its PR is %s: ask the owner", strings.ToLower(pr.State))
	}
	run.State, run.Outcome, run.MergeHold, run.HeldStop, run.Ended = Held, "held for owner", hold, false, ""
	if legacy {
		run.FailReason = ""
	}
	if run.HeldAt == "" {
		run.HeldAt = time.Now().UTC().Format(time.RFC3339)
	}
	if err := r.Store.PutRun(run); err != nil {
		return err
	}
	_ = r.Store.TaskStatus(run.Task, "blocked", "owner")
	if s, err := r.sq(); err == nil {
		// a question the stop withdrew keeps the ref, which AddAsk dedupes on: free it so the hold is asked again
		if _, err := s.db.Exec(`UPDATE hm_asks SET ref='superseded:' || id || ':' || ref WHERE ref=? AND status='withdrawn'`, heldRef(run)); err != nil {
			r.printf("%s: cannot free the hold question: %v\n", run.Task, err)
		}
		r.fileHeldAsk(s, run, truncate(run.MergeHold, 1500))
	}
	_ = r.Store.Event(r.actor(), "task", run.Task, "run-hold-restored", "the stopped hold is held again: "+truncate(hold, 300))
	_ = r.Log.Emit("run.hold_restored", run, Event{Data: map[string]any{"by": r.actor(), "head": run.JudgeHead, "pr": run.PRURL, "hold": truncate(hold, 300)}})
	return nil
}

// mayRestoreHold: the owner, the boss and the planner bring a stopped hold back (task retry).
func (r *Runner) mayRestoreHold() bool {
	a := r.Env.Actor
	if a == "" || a == "owner" {
		return !r.Env.AgentSession
	}
	role := r.Store.AgentRole(a)
	return role == BossName || role == PlannerName
}

// retryRestoreHold is `task retry T` of a run stop ended while it was held for the owner: the run is held again.
func (r *Runner) retryRestoreHold(old *Run, note string) (string, error) {
	if err := r.restoreStoppedHold(old); err != nil {
		return "", err
	}
	note = strings.TrimSpace(ScrubSecrets(note))
	if r.isBoss() {
		if note == "" {
			note = "restore the stopped hold"
		}
		alert := fmt.Sprintf("boss restored the stopped hold of %s (#%s at %.7s): %s", old.Task, path.Base(old.PRURL), old.JudgeHead, note)
		r.bossDecision(old, "task retry", note, alert, map[string]any{"task": old.Task, "pr": old.PRURL, "head": old.JudgeHead})
	}
	return fmt.Sprintf("%s is held again (%s): run stop had ended its hold; an approval of its held question merges it on the next pass\n",
		old.Task, truncate(old.MergeHold, 200)), nil
}

// bossBudgetWhy says why the boss may not set a cost limit to usd on its own ("" = it may): a positive amount, either
// at most the current limit (cur, on = the limit is set) or at most boss_budget_max_usd.
func (r *Runner) bossBudgetWhy(usd, cur float64, on bool) string {
	if math.IsNaN(usd) || math.IsInf(usd, 0) || usd <= 0 {
		return "the boss sets only a positive amount: off or 0 removes the limit, which is the owner's"
	}
	if !on || usd <= cur {
		return "" // lowering is always allowed, and a limit where there was none (off) lowers it
	}
	ceiling, ok := cfgFloat(r.Store, "boss_budget_max_usd")
	if !ok {
		return "boss_budget_max_usd is off: every raise is the owner's"
	}
	if usd > ceiling {
		return fmt.Sprintf("$%.2f is above boss_budget_max_usd ($%.2f): a higher budget is the owner's", usd, ceiling)
	}
	return ""
}

// BossBudgetWhy says why the boss may not run a budget command on its own: `config task_budget_usd VALUE` (key
// task_budget_usd) or `task budget T VALUE` (key "" for a task). "" = it may (with a --reason).
func (r *Runner) BossBudgetWhy(key, value string) string {
	usd, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil {
		return fmt.Sprintf("%q is not an amount", value)
	}
	if key == "task_budget_usd" {
		cur, on := cfgFloat(r.Store, "task_budget_usd")
		return r.bossBudgetWhy(usd, cur, on)
	}
	return r.bossBudgetWhy(usd, 0, true) // a task budget only raises (TaskBudgetRaise): the ceiling decides
}

// BossSetTaskBudgetUSD is the boss's `hivemill config task_budget_usd VALUE --reason WHY` without the owner's words:
// up to boss_budget_max_usd, or lower than it is now.
func (r *Runner) BossSetTaskBudgetUSD(value, reason string) error {
	if !r.isBoss() {
		return fmt.Errorf("%w: task_budget_usd is the owner's", ErrRefused)
	}
	reason = strings.TrimSpace(ScrubSecrets(reason))
	if reason == "" {
		return fmt.Errorf("%w: config task_budget_usd: the boss sets it on its own only with --reason 'WHY' (the owner is told it)", ErrRefused)
	}
	if why := r.BossBudgetWhy("task_budget_usd", value); why != "" {
		return fmt.Errorf("%w: config task_budget_usd: %s", ErrRefused, why)
	}
	value = strings.TrimSpace(value)
	old := r.Store.Cfg("task_budget_usd")
	if err := r.Store.SetCfg("task_budget_usd", value); err != nil {
		return err
	}
	r.bossDecision(nil, "config task_budget_usd", reason, fmt.Sprintf("boss set task_budget_usd %s -> %s: %s", old, value, reason),
		map[string]any{"key": "task_budget_usd", "old": old, "new": value})
	return nil
}

// bossTaskBudget is the boss's `hivemill task budget T VALUE --reason WHY` without the owner's words: one task's budget
// up to boss_budget_max_usd, recorded by=boss with the reason.
func (r *Runner) bossTaskBudget(task string, usd float64) error {
	reason := strings.TrimSpace(ScrubSecrets(r.BossReason))
	if reason == "" {
		return fmt.Errorf("%w: a task budget is the owner's: the boss sets one on its own only up to boss_budget_max_usd, with --reason 'WHY'", ErrRefused)
	}
	if why := r.bossBudgetWhy(usd, 0, true); why != "" {
		return fmt.Errorf("%w: task budget %s: %s", ErrRefused, task, why)
	}
	if err := r.TaskBudgetRaise(task, usd); err != nil {
		return err
	}
	old, _, _ := r.taskLimit(task)
	global, _ := cfgFloat(r.Store, "task_budget_usd")
	s, err := r.sq()
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(`INSERT INTO hm_task_budget(task,usd,owner_words,recorded_by,recorded) VALUES(?,?,?,?,?)
		ON CONFLICT(task) DO UPDATE SET usd=excluded.usd, owner_words=excluded.owner_words, recorded_by=excluded.recorded_by,
		recorded=excluded.recorded`, task, usd, reason, BossName, time.Now().Format(time.RFC3339)); err != nil {
		return err
	}
	text := fmt.Sprintf("%s budget set to $%.2f (task_budget_usd stays $%.2f) by boss, reason: %q", task, usd, global, reason)
	s.Event(r.actor(), "task", task, "budget", text)
	_ = r.Log.Emit("task.budget", nil, Event{TaskID: task, Data: map[string]any{"usd": usd, "task_budget_usd": global, "by": BossName, "reason": reason}})
	r.bossDecision(nil, "task budget", reason, fmt.Sprintf("boss set the budget of %s $%.2f -> $%.2f: %s", task, old, usd, reason),
		map[string]any{"task": task, "old": old, "new": usd})
	return nil
}

package hm

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Budget guards (owner 2026-12-09): budget failures were 35% of spend. The session is warned before the cut
// (budget_warn_pct), a budget failure keeps its PR as a draft (keepBudgetPR), a retry needs headroom
// (retry_min_headroom_pct), and the judge's sessions have their own limit (judge_budget_usd) instead of eating the
// task's coding limit.

// reasonBudget is the reason_kind of a run that failed on the task's budget (taskBudgetReason).
const reasonBudget = "budget"

const (
	prKeptKey      = "pr_budget_kept:"  // + task: the Dispatched of the budget-failed run whose PR was kept as a draft
	budgetDraftKey = "pr_budget_draft:" // + PR url: the runner made this PR a draft on a budget failure; the next run undoes it
)

// offCfg: the key is set to off.
func offCfg(s Store, key string) bool { return strings.EqualFold(strings.TrimSpace(s.Cfg(key)), "off") }

// pctCfg is a percentage key (0 = off): off is 0, and a value that does not parse is the default.
func pctCfg(s Store, key string) float64 {
	if offCfg(s, key) {
		return 0
	}
	f, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(s.Cfg(key)), "%"), 64)
	if err != nil {
		f, _ = strconv.ParseFloat(Defaults[key], 64)
	}
	return max(f, 0)
}

// budgetWarnPcts are the parts of the task's limit, in percent, at which the task session is warned (budget_warn_pct,
// ascending; none when off). A value that does not parse is the default.
func budgetWarnPcts(s Store) []int {
	if offCfg(s, "budget_warn_pct") {
		return nil
	}
	parse := func(v string) (out []int) {
		for _, x := range csv(v) {
			n, err := strconv.Atoi(strings.TrimSuffix(x, "%"))
			if err != nil || n <= 0 || n >= 100 {
				return nil
			}
			out = append(out, n)
		}
		return out
	}
	out := parse(s.Cfg("budget_warn_pct"))
	if len(out) == 0 {
		out = parse(Defaults["budget_warn_pct"])
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// budgetWarnText is the warning at the i-th threshold: the first asks for a pushed, open PR; a later one to wrap up.
func budgetWarnText(i, pct int, spent, limit float64) string {
	head := fmt.Sprintf("Budget check: this task's coding sessions have used an estimated $%.2f of its $%.2f limit (%d%%). ",
		spent, limit, pct)
	if i == 0 {
		return head + "Commit and push your work now and open or update the PR, so nothing is lost if the budget stops " +
			"the session. Keep the scope tight: do only what the acceptance criteria need."
	}
	return head + "Wrap up now: finish the remaining acceptance criteria if they are small; otherwise commit, push, " +
		"update the PR and stop with a short report of what is left. At 100% the session is stopped."
}

// budgetWarn tells a working task session once per threshold (budget_warn_pct) how much of the task's limit its coding
// sessions have used. The highest threshold sent is saved on the run (BudgetWarnPct), so a runner restart does not send
// it again, and a run that is already past several thresholds gets only the highest. A failed send is tried again on
// the next pass.
func (r *Runner) budgetWarn(run *Run, spent, limit float64) {
	if run.State != Working || run.Agent == "" || run.Eval || limit <= 0 {
		return
	}
	pcts := budgetWarnPcts(r.Store)
	due, at := 0, -1
	for i, p := range pcts {
		if p > run.BudgetWarnPct && spent >= limit*float64(p)/100 {
			due, at = p, i
		}
	}
	if due == 0 {
		return
	}
	if run.Machine != "" && machineDown(r.Tools, run.Machine) {
		return // nothing can be sent to a disconnected worker
	}
	text := budgetWarnText(at, due, spent, limit)
	if err := r.Prompt(run.Agent, text); err != nil {
		r.printf("%s: budget warning: %v\n", run.Task, err)
		return
	}
	run.BudgetWarnPct = due
	// the message is new work: a quick answer must not read as idle, nor an earlier idle nudge fail it as stalled
	run.IdleSince, run.IdleNudges = "", 0
	if err := r.Store.PutRun(run); err != nil { // saved now: a restart before the pass ends must not send it again
		r.printf("%s: %v\n", run.Task, err)
	}
	r.recordPrompt(run, "task", "budget", text)
	_ = r.Store.Event(r.actor(), "task", run.Task, "run-budget-warn", text)
	_ = r.Log.Emit("run.budget_warn", run, Event{Data: map[string]any{"pct": due, "usd": round2(spent), "limit": limit}})
}

// retryHeadroomReason says why a retry would start with too little of the task's limit left ("" = enough): its coding
// spend leaves less than retry_min_headroom_pct of the limit, so the retry would stop on budget again. A raise of the
// task's budget restores the headroom.
func (r *Runner) retryHeadroomReason(task string) string {
	pct := pctCfg(r.Store, "retry_min_headroom_pct")
	if pct <= 0 {
		return ""
	}
	limit, own, ok := r.taskLimit(task)
	if !ok {
		return ""
	}
	sp := r.taskSpendOf(task)
	if sp.err != nil {
		return "budget: cannot read the task's session history: " + sp.err.Error()
	}
	left := limit - sp.Coding
	if left >= limit*pct/100 {
		return ""
	}
	source := "task_budget_usd"
	if own != nil {
		source = "the task's own budget"
	}
	return fmt.Sprintf("budget: %s has an estimated $%.2f of its $%.2f limit (%s) left, under retry_min_headroom_pct %g%%: "+
		"a retry would stop on budget again. Raise the task's budget first (`hivemill task budget %s USD --owner-words ...`, "+
		"the owner's decision), then retry", task, max(left, 0), limit, source, pct, task)
}

// judgeBudgetReason says why the task gets no further judge session ("" = it may): its judge sessions across attempts
// cost judge_budget_usd or more.
func (r *Runner) judgeBudgetReason(task string) string {
	limit, ok := cfgFloat(r.Store, "judge_budget_usd")
	if !ok {
		return ""
	}
	sp := r.taskSpendOf(task)
	if sp.err != nil {
		return "judge budget: cannot read the task's session history: " + sp.err.Error()
	}
	if sp.Judge < limit {
		return ""
	}
	return fmt.Sprintf("judge budget: the task's judge sessions cost an estimated $%.2f, at or over judge_budget_usd $%.2f",
		sp.Judge, limit)
}

// judgeBudgetHold holds a run whose task spent its judge budget, instead of starting another judge. As gateHold: the
// held state is saved before the sessions are ended and closed (the gate hook may run inside the task session). No
// judge read the head, so there is nothing for an approval to merge (JudgeHead is cleared).
func (r *Runner) judgeBudgetHold(run *Run, why string) {
	run.JudgeHead = ""
	agent, judges := run.Agent, run.Judges
	run.Agent, run.Judges = "", nil // hold closes no session here: closeSessions does, and logs it
	r.hold(run, why)
	run.Agent, run.Judges, run.HookStarted = agent, judges, ""
	if err := r.Store.PutRun(run); err != nil {
		r.printf("%s: cannot save the judge budget hold: %v\n", run.Task, err)
		return
	}
	if s, err := r.sq(); err == nil {
		r.judgeBudgetAsk(s, run, why)
	}
	r.ownerAlert("hivemill-judge-budget", fmt.Sprintf("%s is held for you: %s. PR %s", run.Task, why, or(run.PRURL, "-")))
	r.endSessions(run)
	r.closeSessions(run)
}

func (r *Runner) judgeBudgetAsk(s *SQLite, x *Run, why string) {
	if err := s.retireOldHoldQuestion(heldRef(x), x.Dispatched); err != nil {
		r.printf("%s: cannot retire old hold question: %v\n", x.Task, err)
		return
	}
	pr := "PR " + x.PRURL + ". Review and merge it by hand, or close it"
	if x.PRURL == "" {
		pr = "It has no open PR"
	}
	q := fmt.Sprintf("%s is held for you: %s. %s. Its head passed the gate, but the factory starts no further judge "+
		"session for this task. To have it judged again, raise judge_budget_usd first (it is not per task), then answer "+
		"with what to do.", x.Task, why, pr)
	id, created, err := s.AddAsk(Ask{Ref: heldRef(x), Project: x.Project, Goal: x.Goal, Task: x.Task, Question: q, AskedBy: "runner", To: AskToOwner, OwnerItem: 5}) // judge_budget_usd is a reserved key
	switch {
	case err != nil:
		r.printf("%s: cannot file the judge budget question: %v\n", x.Task, err)
	case created:
		_ = r.Log.Emit("ask.added", nil, Event{Project: x.Project, Data: map[string]any{"id": id, "by": "runner", "task": x.Task}})
	default:
		if _, err := s.db.Exec(`UPDATE hm_asks SET question=? WHERE id=? AND status='open' AND asked_by='runner'`, q, id); err != nil {
			r.printf("%s: cannot reword the held question: %v\n", x.Task, err)
		}
	}
}

// budgetFailed: the run failed on the task's budget (reasonBudget, or the reason of a run failed before the kind
// existed).
func budgetFailed(run *Run) bool {
	return run != nil && run.State == Failed && (run.FailKind == reasonBudget || strings.HasPrefix(run.FailReason, "budget: "))
}

// keepBudgetPR is the failed-run sweep for a budget failure: its PR stays open, as a draft, with one comment naming the
// spend and the limit, so the work and its review history stay for a retry after a budget raise. It is done once per
// run (prKeptKey); a later cancel of the task still closes the PR. It reports whether it called gh, which the sweep's
// cap counts. A gh error is tried again after prDropGrace.
func (r *Runner) keepBudgetPR(run *Run) (called bool) {
	if r.Store.Meta(prKeptKey+run.Task) == run.Dispatched {
		return false
	}
	own := r.lock(run.Task, false)
	if own == nil {
		return false
	}
	defer own.Close()
	if cur, err := r.Store.Run(run.Task); err != nil || cur == nil || Active(cur.State) || cur.Dispatched != run.Dispatched {
		return false
	} else {
		run = cur
	}
	done := func() { _ = r.Store.SetMeta(prKeptKey+run.Task, run.Dispatched) }
	failed := func(format string, a ...any) {
		r.printf("%s: keep its PR: %s\n", run.Task, fmt.Sprintf(format, a...))
		_ = r.Store.SetMeta(prTriedKey+run.Task, nowISO())
	}
	url := run.PRURL
	if t, err := r.Store.Task(run.Task); err == nil && url == "" {
		url = t.PRURL
	}
	if url == "" {
		called = true
		rc, out, errs := r.listOpenPR(run.Repo, run.Branch)
		if rc != 0 {
			failed("find its PR: %s", firstLine(errs))
			return
		}
		if url = strings.TrimSpace(out); url == "" {
			done()
			return
		}
	}
	called = true
	pr, err := PRView(r.Tools, url)
	if err != nil {
		failed("%v", err)
		return
	}
	if pr.State != "OPEN" || (pr.HeadRefName != "" && pr.HeadRefName != run.Branch) {
		done()
		return
	}
	if !pr.IsDraft {
		if err := r.Store.SetMeta(budgetDraftKey+url, run.Dispatched); err != nil {
			failed("%v", err)
			return
		}
		if rc, _, errs := r.Tools.GH("", "pr", "ready", url, "--undo"); rc != 0 {
			failed("draft %s: %s", url, firstLine(errs))
			return
		}
	}
	spend := "an estimated cost over its limit"
	if limit, own, ok := r.taskLimit(run.Task); ok {
		source := "task_budget_usd"
		if own != nil {
			source = "the task's own budget"
		}
		spend = fmt.Sprintf("an estimated $%.2f in coding sessions, over its limit of $%.2f (%s)", r.taskSpendOf(run.Task).Coding,
			limit, source)
	}
	comment := fmt.Sprintf("hivemill kept this PR open as a draft: the run of %s stopped on its budget, %s.\n\n"+
		"The branch `%s`, the work and the review history stay. To continue here, raise the task's budget "+
		"(`hivemill task budget %s USD`) and retry it (`hivemill task retry %s`); the retry marks this PR ready again.",
		run.Task, spend, run.Branch, run.Task, run.Task)
	if strings.HasPrefix(run.FailReason, totalStopPrefix) {
		comment = fmt.Sprintf("HiveMill kept this PR as a draft. The combined coding and review budget stopped %s. "+
			"The owner can check the session transcripts and %s before retrying.", run.Task, totalBudgetKey)
	}
	if rc, _, errs := r.Tools.GH(ScrubSecrets(comment), "pr", "comment", url, "--body-file", "-"); rc != 0 {
		failed("comment on %s: %s", url, firstLine(errs))
		return
	}
	done()
	r.printf("%s: kept %s open as a draft (budget failure)\n", run.Task, url)
	_ = r.Log.Emit("pr.kept", run, Event{Data: map[string]any{"pr": url, "why": "budget"}})
	return
}

// undoBudgetDraft marks ready again the PR that keepBudgetPR made a draft, when a new run of the task starts on it: a
// draft the new run did not open would hold its merge for the owner.
func (r *Runner) undoBudgetDraft(run *Run, t *Task) error {
	url := run.PRURL
	if url == "" {
		url = t.PRURL
	}
	if url == "" || r.Store.Meta(budgetDraftKey+url) == "" {
		return nil
	}
	pr, err := PRView(r.Tools, url)
	if err != nil {
		return err
	}
	if pr.State == "OPEN" && pr.IsDraft {
		if rc, _, errs := r.Tools.GH("", "pr", "ready", url); rc != 0 {
			return fmt.Errorf("%s: mark %s ready: %s", t.ID, url, firstLine(errs))
		}
	}
	return r.Store.SetMeta(budgetDraftKey+url, "")
}

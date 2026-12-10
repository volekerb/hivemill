package hm

import (
	"fmt"
	"strings"
	"time"
)

// Automatic budget extension: a run that stops on its task budget with its work saved in an open PR gets that task's
// budget raised once by budget_auto_extend_pct, and is retried in place on the same PR, with no question, boss turn or
// owner. The owner's weekly envelope (budget_auto_week_usd, default 0 = off) bounds the dollars granted in a rolling
// 7 days and budget_auto_ceiling_usd bounds one task's budget. The three keys are owner-reserved (bossReservedCfg;
// the planner may set no key outside plannerConfigAllowed).

const (
	autoExtendKey   = "budget_auto:"         // + task: set once the task had its automatic extension
	autoRetryKey    = "budget_auto_pending:" // + task: the extension is recorded and the retry is still to run
	autoExtendEvent = "task.budget_auto"
	autoByRunner    = "runner" // TaskBudget.By and the event's "by" of an automatic extension
	autoEnvelopeWin = 7 * 24 * time.Hour
)

func init() {
	Defaults["budget_auto_week_usd"] = "0"     // dollars of automatic budget extensions per rolling 7 days; 0 or off = none
	Defaults["budget_auto_extend_pct"] = "50"  // an automatic extension raises the task's limit by this %
	Defaults["budget_auto_ceiling_usd"] = "25" // no automatic extension takes a task's limit above this; off = no ceiling
}

// autoExtendUsed is the dollars of automatic extensions granted since from (events task.budget_auto).
func (r *Runner) autoExtendUsed(from time.Time) (float64, error) {
	evs, err := eventsSince(r.Log.Path, from)
	if err != nil {
		return 0, err
	}
	var sum float64
	for _, e := range evs {
		if at, err := time.Parse(time.RFC3339, e.TS); err == nil && e.Event == autoExtendEvent && !at.Before(from) {
			add, _ := e.Data["added"].(float64)
			sum += add
		}
	}
	return sum, nil
}

// autoExtension decides the new limit of a run that stopped on limit with the work in an open PR: (new, "") when the
// task may have its one extension, else (0, why). why is "" while the feature is off (the stop is as it always was).
func (r *Runner) autoExtension(run *Run, limit float64) (newLimit float64, why string) {
	week, on := cfgFloat(r.Store, "budget_auto_week_usd")
	if !on || run.Eval {
		return 0, ""
	}
	if r.Store.Meta(autoExtendKey+run.Task) != "" {
		return 0, "the task already had its one automatic extension"
	}
	url := run.PRURL
	if t, err := r.Store.Task(run.Task); err == nil && url == "" {
		url = t.PRURL
	}
	if url == "" {
		rc, out, _ := r.listOpenPR(run.Repo, run.Branch)
		if url = strings.TrimSpace(out); rc != 0 || url == "" {
			return 0, "no open PR holds its work, so it is not extended: split the task into smaller tasks or re-plan it"
		}
	}
	newLimit = limit * (1 + pctCfg(r.Store, "budget_auto_extend_pct")/100)
	if ceiling, ok := cfgFloat(r.Store, "budget_auto_ceiling_usd"); ok {
		newLimit = min(newLimit, ceiling)
	}
	newLimit = round2(newLimit)
	added := newLimit - limit
	if added <= 0 {
		return 0, fmt.Sprintf("no automatic extension fits under budget_auto_ceiling_usd $%s", r.Store.Cfg("budget_auto_ceiling_usd"))
	}
	used, err := r.autoExtendUsed(time.Now().Add(-autoEnvelopeWin))
	if err != nil {
		return 0, "the automatic extensions of the week cannot be read: " + err.Error()
	}
	if used+added > week {
		return 0, fmt.Sprintf("the weekly envelope budget_auto_week_usd $%.2f has $%.2f left, under the $%.2f this needs", week, max(week-used, 0), added)
	}
	return newLimit, ""
}

// autoExtendBudget records the extension of the run just failed on its budget: the task's own budget (by runner), the
// one-time mark, the event the digest lists and the pending retry, which the pass runs once the run's lock is free
// (autoExtendRetry).
func (r *Runner) autoExtendBudget(run *Run, from, to float64) error {
	s, err := r.sq()
	if err != nil {
		return err
	}
	reason := fmt.Sprintf("the run stopped on its budget with its work in an open PR: limit $%.2f -> $%.2f (%s%%, once per task)", from, to,
		strings.TrimSpace(r.Store.Cfg("budget_auto_extend_pct")))
	if err := r.Store.SetMeta(autoExtendKey+run.Task, nowISO()); err != nil {
		return err
	}
	if _, err := s.db.Exec(`INSERT INTO hm_task_budget(task,usd,owner_words,recorded_by,recorded) VALUES(?,?,?,?,?)
		ON CONFLICT(task) DO UPDATE SET usd=excluded.usd, owner_words=excluded.owner_words, recorded_by=excluded.recorded_by,
		recorded=excluded.recorded`, run.Task, to, reason, autoByRunner, nowISO()); err != nil {
		return err
	}
	_ = r.Store.SetMeta(autoRetryKey+run.Task, nowISO())
	_ = s.Event(r.actor(), "task", run.Task, "budget", fmt.Sprintf("%s budget raised automatically to $%.2f: %s", run.Task, to, reason))
	return r.Log.Emit(autoExtendEvent, run, Event{Data: map[string]any{"usd": to, "from": round2(from), "added": round2(to - from),
		"by": autoByRunner, "reason": reason}})
}

// autoExtendRetry retries a task whose budget was just extended, in place on its branch and PR. The extension paid for
// the retry, so the headroom rule (retry_min_headroom_pct) does not apply to it: a stop lands a few percent over the old
// limit, which a 50% raise leaves under a third of the new one.
func (r *Runner) autoExtendRetry(task string) {
	if r.Store.Meta(autoRetryKey+task) == "" {
		return
	}
	_ = r.Store.SetMeta(autoRetryKey+task, "")
	note := "The run stopped on its task budget with its work in this PR. The runner raised the budget once, automatically; " +
		"there is no further extension. Continue the branch and PR, finish only what the criteria still need and push early."
	if out, err := r.retryTaskH(task, note, false, true); err != nil {
		r.printf("%s: automatic budget extension: no retry: %v\n", task, err)
	} else {
		r.printf("%s: automatic budget extension: %s", task, out)
	}
}

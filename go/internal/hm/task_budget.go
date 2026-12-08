package hm

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A task budget is the owner's own cost limit for one task (table hm_task_budget, which `hivemill config` cannot
// write). It only raises that task's limit above task_budget_usd; the spend it is compared with stays cumulative.
type TaskBudget struct {
	USD        float64
	OwnerWords string
	By         string // "owner" or "owner (via boss)"
	At         string
}

// taskBudgetWordsRe is the whole owner message a boss-recorded task budget accepts: "raise T-1234's budget to $25" or
// "set the budget of T-1234 to 25". Nothing else is allowed in it, so no question, condition or refusal reads as one.
var taskBudgetWordsRe = regexp.MustCompile(`(?i)^\s*(?:(?:yes|ok)[,.!]?\s+)?(?:please\s+)?(?:raise|set|increase|lift|bump)\s+` +
	`(?:(?:the\s+)?budget\s+(?:of|for)\s+(T-\d+)|(T-\d+)(?:['’]s)?\s+budget)\s+to\s+\$?\s*(\d+(?:\.\d+)?)(?:\s*(?:usd|dollars))?\s*[.!]?\s*$`)

// TaskBudgetWords says why a boss may not set task's budget to usd on its quoted owner words ("" = it may): the quote is
// the owner's whole latest message, and that message asks for exactly this task and amount.
func (r *Runner) TaskBudgetWords(task string, usd float64) string {
	m := taskBudgetWordsRe.FindStringSubmatch(r.OwnerWords)
	switch {
	case m == nil:
		return "the words are not just a request to raise this task's budget"
	case !strings.EqualFold(m[1]+m[2], task):
		return "the words name " + m[1] + m[2] + ", not " + task
	}
	if said, err := strconv.ParseFloat(m[3], 64); err != nil || said != usd {
		return "the words name $" + m[3] + ", not this amount"
	}
	if normWords(r.latestOwnerPrompt()) != normWords(ScrubSecrets(r.OwnerWords)) {
		return "the quote is not the owner's whole latest message"
	}
	return ""
}

// TaskBudgetOf is the task's own budget (nil = none recorded, or it cannot be read: the global limit then applies).
func (r *Runner) TaskBudgetOf(task string) *TaskBudget {
	s, err := r.sq()
	if err != nil {
		return nil
	}
	var b TaskBudget
	if s.db.QueryRow(`SELECT usd, owner_words, recorded_by, recorded FROM hm_task_budget WHERE task=?`, task).
		Scan(&b.USD, &b.OwnerWords, &b.By, &b.At) != nil {
		return nil
	}
	return &b
}

// taskLimit is the cost limit that applies to task, and the task's own budget when that is where it comes from. ok is
// false when task_budget_usd is off.
func (r *Runner) taskLimit(task string) (limit float64, own *TaskBudget, ok bool) {
	limit, ok = cfgFloat(r.Store, "task_budget_usd")
	if !ok {
		return 0, nil, false
	}
	if b := r.TaskBudgetOf(task); b != nil && b.USD > limit {
		return b.USD, b, true
	}
	return limit, nil, true
}

// TaskBudgetLine is the effective limit of task and its source, for `task show` and `run status`.
func (r *Runner) TaskBudgetLine(task string) string {
	limit, own, ok := r.taskLimit(task)
	switch {
	case !ok:
		return "budget: off (task_budget_usd)"
	case own != nil:
		return fmt.Sprintf("budget: $%.2f per-task, set by %s, owner words: %q", limit, own.By, truncate(own.OwnerWords, 200))
	}
	return fmt.Sprintf("budget: $%.2f global (task_budget_usd)", limit)
}

// SetTaskBudget records the owner's budget for one task. Only the owner sets it, or the boss on the owner's quoted words;
// both give the words (r.OwnerWords).
func (r *Runner) SetTaskBudget(task string, usd float64) error {
	by := "owner"
	if actor := r.Env.Actor; actor != "" && actor != "owner" && r.Store.AgentRole(actor) == BossName {
		by = "owner (via boss)"
	} else if (actor != "" && actor != "owner") || r.Env.AgentSession {
		return fmt.Errorf("%w: a task budget is the owner's: only the owner sets it, or the boss with --owner-words", ErrRefused)
	}
	words := strings.TrimSpace(r.OwnerWords)
	if words == "" {
		return fmt.Errorf("%w: a task budget needs --owner-words 'EXACT WORDS' of the owner's decision", ErrRefused)
	}
	if by != "owner" {
		if why := r.TaskBudgetWords(task, usd); why != "" {
			return fmt.Errorf("%w: task budget %s: %s", ErrRefused, task, why)
		}
	}
	if _, err := r.Store.Task(task); err != nil {
		return err
	}
	global, ok := cfgFloat(r.Store, "task_budget_usd")
	if !ok {
		return fmt.Errorf("task_budget_usd is off: %s has no limit to raise", task)
	}
	if !(usd > global) || math.IsInf(usd, 0) {
		return fmt.Errorf("a task budget only raises the limit: give an amount over task_budget_usd $%.2f", global)
	}
	s, err := r.sq()
	if err != nil {
		return err
	}
	words = ScrubSecrets(words)
	if _, err := s.db.Exec(`INSERT INTO hm_task_budget(task,usd,owner_words,recorded_by,recorded) VALUES(?,?,?,?,?)
		ON CONFLICT(task) DO UPDATE SET usd=excluded.usd, owner_words=excluded.owner_words, recorded_by=excluded.recorded_by,
		recorded=excluded.recorded`, task, usd, words, by, time.Now().Format(time.RFC3339)); err != nil {
		return err
	}
	text := fmt.Sprintf("%s budget set to $%.2f (task_budget_usd stays $%.2f) by %s, owner words: %q", task, usd, global, by, words)
	s.Event(r.actor(), "task", task, "budget", text)
	data := map[string]any{"usd": usd, "task_budget_usd": global, "by": by}
	if by != "owner" {
		data["sha256"] = r.OwnerWordsSHA
	}
	_ = r.Log.Emit("task.budget", nil, Event{TaskID: task, Data: data})
	r.ownerAlert("hivemill-task-budget", text)
	return nil
}

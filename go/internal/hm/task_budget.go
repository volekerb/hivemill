package hm

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// A task budget is the owner's own cost limit for one task (table hm_task_budget, which `hivemill config` cannot
// write). It only raises that task's limit above task_budget_usd; the spend it is compared with stays cumulative.
type TaskBudget struct {
	USD        float64
	OwnerWords string
	By         string // "owner", "owner (via boss)" or "boss" (the boss's own decision: OwnerWords holds its reason)
	At         string
}

// taskBudgetWordsRe is the whole owner message a boss-recorded task budget accepts: "raise T-1234's budget to $25" or
// "set the budget of T-1234 to 25". Nothing else is allowed in it, so no question, condition or refusal reads as one.
var taskBudgetWordsRe = regexp.MustCompile(`(?i)^\s*(?:(?:yes|ok)[,.!]?\s+)?(?:please\s+)?(?:raise|set|increase|lift|bump)\s+` +
	`(?:(?:the\s+)?budget\s+(?:of|for)\s+(T-\d+)|(T-\d+)(?:['’]s)?\s+budget)\s+to\s+\$?\s*(\d+(?:\.\d+)?)(?:\s*(?:usd|dollars))?\s*[.!]?\s*$`)

// TaskBudgetWords says why a boss may not set task's budget to usd on its quoted owner words ("" = it may), and gives
// the id of the owner message, to spend once: the quote is the owner's whole latest message, and that message asks for
// exactly this task and amount. The request may follow a lead-in that cannot turn it around (ownerRequestTail).
func (r *Runner) TaskBudgetWords(task string, usd float64) (said, why string) {
	sid := r.Store.Meta("boss_sid")
	var last *ownerSaid
	all := r.ownerSaid() // read once: the id spent and the text checked are of one message
	for i := len(all) - 1; i >= 0; i-- {
		if sid != "" && all[i].SID == sid {
			last = &all[i]
			break
		}
	}
	if last == nil {
		return "", "the quote is not the owner's latest message"
	}
	if utf8.RuneCountInString(last.Text) >= ownerSaidMax {
		return "", "the message is too long to be read whole"
	}
	// the request may follow a lead-in ("I typed this already raise T-1's budget to $25"); the lead-in may not turn it
	// around, and every task id and dollar amount in the whole message must be this task's and this amount
	req, ok := ownerRequestTail(last.Text, taskBudgetWordsRe)
	m := taskBudgetWordsRe.FindStringSubmatch(req)
	switch {
	case !quotesRequest(r.OwnerWords, last.Text, req):
		return "", "the quote is not the owner's whole latest message or the whole request in it"
	case !ok || m == nil:
		return "", "the owner's latest message is not just a request to raise this task's budget (a lead-in before it may not turn it around)"
	case !strings.EqualFold(m[1]+m[2], task):
		return "", "the words name " + m[1] + m[2] + ", not " + task
	}
	for _, n := range taskNameRe.FindAllString(last.Text, -1) {
		if !strings.EqualFold(n, task) {
			return "", "the message names " + n + ", not only " + task
		}
	}
	if n, err := strconv.ParseFloat(m[3], 64); err != nil || n != usd {
		return "", "the words name $" + m[3] + ", not this amount"
	}
	for _, a := range dollarRe.FindAllStringSubmatch(last.Text, -1) {
		if n, err := strconv.ParseFloat(a[1], 64); err != nil || n != usd {
			return "", "the message names $" + a[1] + ", not only this amount"
		}
	}
	if r.ownerMessageUsed(last.TS + " " + last.SHA256) {
		return "", "that owner message was already used; the owner must say it again"
	}
	return last.TS + " " + last.SHA256, ""
}

// dollarRe is a dollar amount in an owner message.
var dollarRe = regexp.MustCompile(`\$\s*(\d+(?:\.\d+)?)`)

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
	line := r.codingBudgetLine(task)
	if cap := r.Store.Cfg(totalBudgetKey); cap != "off" {
		line += fmt.Sprintf(", combined cap $%s (%s)", cap, totalBudgetKey)
	}
	return line
}

func (r *Runner) codingBudgetLine(task string) string {
	limit, own, ok := r.taskLimit(task)
	switch {
	case !ok:
		return "budget: off (task_budget_usd)"
	case own != nil && own.By == BossName: // the boss's own decision (bossTaskBudget): the column holds its reason
		return fmt.Sprintf("budget: $%.2f per-task, set by boss, reason: %q", limit, truncate(own.OwnerWords, 200))
	case own != nil && own.By == autoByRunner: // the one automatic extension (autoExtendBudget)
		return fmt.Sprintf("budget: $%.2f per-task, raised automatically by the runner, reason: %q", limit, truncate(own.OwnerWords, 200))
	case own != nil:
		return fmt.Sprintf("budget: $%.2f per-task, set by %s, owner words: %q", limit, own.By, truncate(own.OwnerWords, 200))
	}
	return fmt.Sprintf("budget: $%.2f global (task_budget_usd)", limit)
}

// TaskBudgetRaise says why usd cannot be task's budget: the task must exist and usd must be above its current limit.
func (r *Runner) TaskBudgetRaise(task string, usd float64) error {
	if _, err := r.Store.Task(task); err != nil {
		return err
	}
	limit, _, ok := r.taskLimit(task)
	if !ok {
		return fmt.Errorf("task_budget_usd is off: %s has no limit to raise", task)
	}
	if !(usd > limit) || math.IsInf(usd, 0) {
		return fmt.Errorf("a task budget only raises the limit: give an amount over %s's current $%.2f", task, limit)
	}
	return nil
}

// SetTaskBudget records the owner's budget for one task. Only the owner sets it, or the boss on the owner's quoted words;
// both give the words (r.OwnerWords). Without words the boss sets one on its own up to boss_budget_max_usd, with a
// reason (bossTaskBudget).
func (r *Runner) SetTaskBudget(task string, usd float64) error {
	by := "owner"
	if actor := r.Env.Actor; actor != "" && actor != "owner" && r.Store.AgentRole(actor) == BossName {
		by = "owner (via boss)"
	} else if (actor != "" && actor != "owner") || r.Env.AgentSession {
		return fmt.Errorf("%w: a task budget is the owner's: only the owner sets it, or the boss with --owner-words", ErrRefused)
	}
	words := strings.TrimSpace(r.OwnerWords)
	if words == "" && by != "owner" {
		return r.bossTaskBudget(task, usd)
	}
	if words == "" {
		return fmt.Errorf("%w: a task budget needs --owner-words 'EXACT WORDS' of the owner's decision", ErrRefused)
	}
	said := ""
	if by != "owner" && r.OwnerApproved == nil { // a plain approval of the proposal was bound and is spent by its answer
		var why string
		if said, why = r.TaskBudgetWords(task, usd); why != "" {
			return fmt.Errorf("%w: task budget %s: %s", ErrRefused, task, why)
		}
	}
	if err := r.TaskBudgetRaise(task, usd); err != nil {
		return err
	}
	global, _ := cfgFloat(r.Store, "task_budget_usd")
	s, err := r.sq()
	if err != nil {
		return err
	}
	if err := r.useOwnerMessage(said); err != nil {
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

// kickoffBudgetNote tells a task session its cost limit in dollars (the one budgetWarn uses) and asks for a pushed branch
// and an open PR before half of it is spent. "" when task_budget_usd is off. It reads the limit and never changes it.
func (r *Runner) kickoffBudgetNote(task string) string {
	limit, _, ok := r.taskLimit(task)
	if !ok || limit <= 0 {
		return ""
	}
	if sp := r.taskSpendOf(task); sp.err == nil && sp.Coding >= limit/2 {
		// an earlier round already spent half: the rule cannot be met, so ask for the push now
		return fmt.Sprintf("\nTask limit: $%.2f, of which an estimated $%.2f is already spent by earlier rounds. Push your branch and open the PR now; later rounds continue that branch.\n",
			limit, sp.Coding)
	}
	return fmt.Sprintf("\nTask limit: $%.2f. Push your branch and open the PR before half of it ($%.2f) is spent; later rounds continue that branch.\n",
		limit, limit/2)
}

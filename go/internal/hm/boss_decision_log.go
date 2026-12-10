package hm

import (
	"fmt"
	"time"
)

// BossDecision is one decision the boss took under its own authority (by=boss), with no owner words behind it: a gate
// retry (event ci_gate.boss_retry) or a task budget raise (event task.budget). The owner reads them in the digest and
// the boss brief, to audit and reverse them.
type BossDecision struct {
	Task   string    `json:"task"`
	Kind   string    `json:"kind"`           // "gate retry" or "budget"
	Head   string    `json:"head,omitempty"` // a gate retry: the head it retried
	USD    float64   `json:"usd,omitempty"`  // a budget: the task's new budget
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

const (
	bossKindGateRetry = "gate retry"
	bossKindBudget    = "budget"
)

// bossDecisionOf reads e as a boss decision; ok is false for any other event, and for a decision on the owner's words
// (by "owner" or "owner (via boss)").
func bossDecisionOf(e Event) (BossDecision, bool) {
	if by, _ := e.Data["by"].(string); by != BossName {
		return BossDecision{}, false
	}
	at, err := time.Parse(time.RFC3339, e.TS)
	if err != nil {
		return BossDecision{}, false
	}
	reason, _ := e.Data["reason"].(string)
	d := BossDecision{Task: e.TaskID, Reason: oneLine(reason, 200), At: at}
	switch e.Event {
	case "ci_gate.boss_retry":
		d.Kind = bossKindGateRetry
		d.Head, _ = e.Data["head"].(string)
	case "task.budget":
		d.Kind = bossKindBudget
		d.USD, _ = e.Data["usd"].(float64)
	default:
		return BossDecision{}, false
	}
	return d, true
}

// BossDecisions are the boss's own gate retries and budget raises since a time, oldest first.
func (r *Runner) BossDecisions(since time.Time) ([]BossDecision, error) {
	evs, err := r.Log.Read()
	if err != nil {
		return nil, err
	}
	var out []BossDecision
	for _, e := range evs {
		if d, ok := bossDecisionOf(e); ok && !d.At.Before(since) {
			out = append(out, d)
		}
	}
	return out, nil
}

// Line is the decision in one line, with how the owner reverses it.
func (d BossDecision) Line() string {
	at := d.At.Format("2006-01-02 15:04") // the event's own clock, as the other digest lines show it
	switch d.Kind {
	case bossKindGateRetry:
		return fmt.Sprintf("%s boss gate retry %s at %.7s: %s; to reverse: the owner closes the PR or holds the run",
			at, d.Task, d.Head, d.Reason)
	default:
		return fmt.Sprintf("%s boss budget %s $%.2f: %s; to reverse: the owner sets the task budget (`hivemill task budget %s USD`)",
			at, d.Task, d.USD, d.Reason, d.Task)
	}
}

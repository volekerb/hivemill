package hm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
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
	bossKindGateRetry  = "gate retry"
	bossKindBudget     = "budget"
	bossKindAutoBudget = "auto budget" // the runner's one automatic extension (budget_extend.go), listed next to the boss's raises
)

// bossDecisionOf reads e as a boss decision; ok is false for any other event, and for a decision on the owner's words
// (by "owner" or "owner (via boss)").
func bossDecisionOf(e Event) (BossDecision, bool) {
	by, _ := e.Data["by"].(string)
	if by != BossName && !(by == autoByRunner && e.Event == autoExtendEvent) {
		return BossDecision{}, false
	}
	at, err := time.Parse(time.RFC3339, e.TS)
	if err != nil {
		return BossDecision{}, false
	}
	reason, _ := e.Data["reason"].(string)
	d := BossDecision{Task: e.TaskID, Reason: oneLine(reason, 120), At: at}
	switch e.Event {
	case "ci_gate.boss_retry":
		d.Kind = bossKindGateRetry
		d.Head, _ = e.Data["head"].(string)
	case "task.budget":
		d.Kind = bossKindBudget
		d.USD, _ = e.Data["usd"].(float64)
	case autoExtendEvent:
		d.Kind = bossKindAutoBudget
		d.USD, _ = e.Data["usd"].(float64)
	default:
		return BossDecision{}, false
	}
	return d, true
}

// BossDecisions are the boss's own gate retries and budget raises since a time, oldest first. The boss brief calls it
// on every owner prompt, so it reads only the end of the event log that reaches back to since.
func (r *Runner) BossDecisions(since time.Time) ([]BossDecision, error) {
	evs, err := eventsSince(r.Log.Path, since)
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

// eventsSince reads the parseable events of the log at path from its end back to a line stamped an hour before since:
// a window that doubles from 1 MiB until it starts there or holds the file.
func eventsSince(path string, since time.Time) ([]Event, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := st.Size()
	var buf []byte
	for window := int64(1 << 20); ; window *= 2 {
		start := max(0, size-window)
		buf = make([]byte, size-start)
		if _, err := f.ReadAt(buf, start); err != nil && err != io.EOF {
			return nil, err
		}
		if start == 0 {
			break
		}
		if i := bytes.IndexByte(buf, '\n'); i >= 0 { // the window's first line may be cut: drop it
			buf = buf[i+1:]
		} else {
			continue
		}
		if windowOlder(buf, since.Add(-time.Hour)) {
			break
		}
	}
	var out []Event
	for _, line := range bytes.Split(buf, []byte{'\n'}) {
		var e Event
		if len(line) > 0 && json.Unmarshal(line, &e) == nil {
			out = append(out, e)
		}
	}
	return out, nil
}

// windowOlder says whether the window buf starts far enough back: its first lines, up to 32, are all stamped before
// cutoff. One line is not enough: writers stamp a line before they take the log's lock, and machines' clocks differ.
func windowOlder(buf []byte, cutoff time.Time) bool {
	seen := 0
	for n := 0; n < 32 && len(buf) > 0; n++ {
		var line []byte
		line, buf, _ = bytes.Cut(buf, []byte{'\n'})
		var e Event
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		at, err := time.Parse(time.RFC3339, e.TS)
		if err != nil || !at.Before(cutoff) {
			return false
		}
		seen++
	}
	return seen > 0
}

// bossReverse is how the owner undoes a boss decision on task before it merges: a stopped run alone restarts on the
// next pass, and a cancel or a reservation is refused while a run works, so the run is stopped first.
func bossReverse(task string) string {
	return fmt.Sprintf("`hivemill run stop %[1]s`, then `hivemill task cancel %[1]s` (closes its PR) or "+
		"`hivemill task update %[1]s --reserve 'WHY'`", task)
}

// Line is the decision in one line, with how the owner reverses it.
func (d BossDecision) Line() string {
	at := d.At.Format("2006-01-02 15:04") // the event's own clock, as the other digest lines show it
	switch d.Kind {
	case bossKindGateRetry:
		return fmt.Sprintf("%s boss gate retry %s at %.7s: %s; to reverse before it merges: %s", at, d.Task, d.Head, d.Reason, bossReverse(d.Task))
	case bossKindAutoBudget:
		return fmt.Sprintf("%s runner auto budget extension %s $%.2f: %s; to reverse before it merges: %s", at, d.Task, d.USD, d.Reason,
			bossReverse(d.Task))
	default:
		return fmt.Sprintf("%s boss budget %s $%.2f: %s; to reverse before it merges (a budget only rises): %s", at, d.Task, d.USD, d.Reason,
			bossReverse(d.Task))
	}
}

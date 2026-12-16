package hm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path/filepath"
	"strconv"
	"time"

	"factory/go/internal/kit/spend"
)

const totalBudgetKey = "task_total_budget_usd"
const totalStopPrefix = "budget: " + totalBudgetKey

// A late refusal (e.g. a resumed session) must retain its budget failure
// classification, including on eval where a generic launch error deletes work.
type totalBudgetStop string

func (e totalBudgetStop) Error() string { return string(e) }
func (e totalBudgetStop) Unwrap() error { return ErrRefused }

func parseTotalBudget(v string) (float64, error) {
	if v == "off" {
		return 0, nil
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil || n <= 0 || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, fmt.Errorf("%s must be off or a positive finite amount in USD", totalBudgetKey)
	}
	return n, nil
}

// totalBudgetReason applies to every attempt and role, including eval. Never
// let an unreadable cap, history or transcript turn into an extra allowance.
func (r *Runner) totalBudgetReason(task string) string {
	why, _ := r.totalBudgetCheck(task, nil)
	return why
}

var errFirstTranscript = errors.New("waiting for first transcript")

// Only active supervision passes a run here. Waiting skips the entire pass,
// including lost-session recovery. Admission and Stop hooks never wait.
func (r *Runner) totalBudgetCheck(task string, watching *Run) (reason string, waiting bool) {
	value, err := r.Store.CfgErr(totalBudgetKey)
	limit, parseErr := parseTotalBudget(value)
	if err != nil || parseErr != nil {
		return totalStopPrefix + " is unreadable or invalid", false
	}
	if limit == 0 {
		if watching != nil { // legacy caps still need the latest clone transcripts
			r.syncActiveTranscripts(watching)
		}
		return "", false
	}
	total, err := r.totalTaskCost(task, watching, true)
	if errors.Is(err, errFirstTranscript) {
		return "", true
	}
	if err != nil {
		return fmt.Sprintf("%s $%g cannot verify spend: %v", totalStopPrefix, limit, err), false
	}
	if total >= limit {
		return fmt.Sprintf("%s $%g reached (estimated $%.4f across all coding and review sessions)", totalStopPrefix, limit, total), false
	}
	return "", false
}

func firstTranscriptPending(err error, run *Run, sessions []Session, peak map[string]float64) bool {
	if run == nil || len(sessions) != len(peak)+1 || (run.State != Working && run.State != Judging) {
		return false
	}
	var missing spend.MissingTranscript
	if !errors.As(err, &missing) && !(len(sessions) == 1 && errors.Is(err, fs.ErrNotExist)) {
		return false
	}
	name := run.Agent
	if run.State == Judging {
		name = last(run.Judges)
	}
	for _, s := range sessions {
		if _, ok := peak[s.SID]; ok {
			continue
		}
		started, parseErr := time.Parse(time.RFC3339, s.Started)
		age := time.Since(started)
		return parseErr == nil && age >= 0 && age < 90*time.Second && s.Agent == name && name != "" && (missing == "" || s.SID == string(missing))
	}
	return false
}

// Session transcripts and session.ended records are cumulative snapshots.
// Read the transcripts for all registered IDs together to deduplicate requests.
// Keep the highest observed cost of each ID across retries and restarts, so
// rotating a transcript or receiving a smaller copy never refunds a task.
func (r *Runner) totalTaskCost(task string, watching *Run, refreshRemote bool) (float64, error) {
	if !sessionIDRe.MatchString(task) {
		return 0, fmt.Errorf("invalid task ID")
	}
	// Launch, Stop hook and supervisor checks can race and some already hold
	// the run lock. Serialize this read/modify/write under its own lock.
	lock, err := r.lockErr("total-"+task, true)
	if err != nil {
		return 0, fmt.Errorf("cannot lock task accounting")
	}
	defer lock.Close()
	sessions, err := r.Store.Sessions(task)
	if err != nil {
		return 0, fmt.Errorf("cannot read session history")
	}
	if refreshRemote {
		run, err := r.Store.Run(task)
		if err != nil {
			return 0, fmt.Errorf("cannot read run history")
		}
		if run.cloned() && r.syncActiveTranscripts(run) != nil {
			return 0, fmt.Errorf("cannot refresh remote transcripts")
		}
	}
	key := "task_total_spend:" + task
	raw, err := r.Store.CfgErr("meta:" + key)
	peak := make(map[string]float64)
	if err != nil || raw != "" && (json.Unmarshal([]byte(raw), &peak) != nil || peak == nil) {
		return 0, fmt.Errorf("cannot read previous spend")
	}
	ids := make([]string, 0, len(sessions))
	for _, s := range sessions {
		ids = append(ids, s.SID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	costs, err := spend.SessionCostsComplete(ctx, filepath.Join(r.Env.UserHome, ".claude", "projects"), ids)
	if err != nil {
		if firstTranscriptPending(err, watching, sessions, peak) {
			return 0, errFirstTranscript
		}
		return 0, fmt.Errorf("session transcript missing or unreadable")
	}
	var total float64
	var changed bool
	for _, sid := range ids {
		b := costs[sid]
		if b.Unpriced != 0 || b.Input < 0 || b.Output < 0 || b.CacheRead < 0 || b.CacheWrite < 0 || b.Cost < 0 {
			return 0, fmt.Errorf("unpriced or invalid usage in session %s", sid)
		}
		if prev, ok := peak[sid]; !ok || b.Cost > prev {
			peak[sid], changed = b.Cost, true
		}
		total += peak[sid]
	}
	if len(peak) != len(ids) {
		return 0, fmt.Errorf("incomplete session history")
	}
	if changed {
		data, err := json.Marshal(peak)
		if err != nil || r.Store.SetMeta(key, string(data)) != nil {
			return 0, fmt.Errorf("cannot save task spend")
		}
	}
	// Round only the sum to avoid floating-point noise at the exact limit.
	return math.Round(total*1e9) / 1e9, nil
}

// A failed setting read at registration must also require tracking.
func (r *Runner) totalBudgetOn() bool {
	v, err := r.Store.CfgErr(totalBudgetKey)
	return err != nil || v != "off"
}

// AddSession is idempotent. Confirm ownership as well as
// the insert result before allowing the first prompt of a capped session.
func (r *Runner) recordBudgetSession(s Session) error {
	if r.Store.AddSession(s) == nil {
		if sessions, err := r.Store.Sessions(s.Task); err == nil {
			for _, known := range sessions {
				if known.SID == s.SID && known.Role == s.Role && known.Agent == s.Agent {
					return nil
				}
			}
		}
	}
	return totalBudgetStop(totalStopPrefix + " cannot register session")
}

// Use the budget failure path to preserve the PR. Only the owner can change
// the combined limit. Coding overrides and auto-extensions never apply here.
func (r *Runner) stopTotalBudget(run *Run) bool {
	return r.failTotalBudget(run, r.totalBudgetReason(run.Task))
}

func (r *Runner) failTotalBudget(run *Run, why string) bool {
	if why == "" {
		return false
	}
	if run.State == Working && !run.Eval && run.Worktree != "" {
		why = stopReason(why, r.pushRunBranch(run))
	}
	r.fail(run, why)
	return true
}

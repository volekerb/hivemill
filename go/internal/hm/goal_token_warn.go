package hm

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const goalBudgetAlert = "hivemill-goal-budget"

// WarnGoalTokens uses cached counts only. Each goal/limit pair is delivered once;
// failed deliveries remain retryable. Like other owner alerts, this is advisory.
func (r *Runner) WarnGoalTokens(now time.Time) (err error) {
	l := r.lock("goal-token-warnings", false)
	if l == nil {
		return nil
	}
	defer l.Close()
	s, err := r.sq()
	if err != nil {
		return err
	}
	defer func() {
		if err == nil {
			return
		}
		last, _ := time.Parse(time.RFC3339Nano, s.Meta("goal_token_warn_failure"))
		if last.IsZero() || now.Sub(last) >= time.Hour {
			if e := s.Event("hivemill", "goal", "", "goal-token-warn-failed", "budget warning delivery incomplete; retry pending"); e == nil {
				_ = s.SetMeta("goal_token_warn_failure", now.Format(time.RFC3339Nano))
			}
		}
	}()
	snap, err := s.CachedGoalTokens()
	if err != nil || snap == nil {
		return err
	}
	rows, err := s.db.Query("SELECT id,token_limit FROM goals WHERE token_limit>0 AND status NOT IN ('done','closed','cancelled') ORDER BY id")
	if err != nil {
		return err
	}
	type warning struct {
		id    string
		limit int64
	}
	var warnings []warning
	for rows.Next() {
		var w warning
		if err = rows.Scan(&w.id, &w.limit); err != nil {
			rows.Close()
			return err
		}
		warnings = append(warnings, w)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, w := range warnings {
		org, e := s.GoalTokenOrg(w.id)
		if e != nil {
			return e
		}
		if org == "cursor" {
			continue
		}
		tally, ok := snap.Goals[w.id]
		if !ok {
			continue
		}
		used := tally.Tally()
		// ceil(4*limit/5), without overflowing multiplication for int64 limits.
		threshold := w.limit - w.limit/5
		if used < threshold {
			continue
		}
		ref := fmt.Sprintf("%s:%d", w.id, w.limit)
		key := "meta:goal_token_warn:" + ref
		var sent string
		e = s.db.QueryRow("SELECT value FROM hm_config WHERE key=?", key).Scan(&sent)
		if e == nil {
			continue
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if e = s.AlertFeed(goalBudgetAlert, ref, ""); e != nil {
			return e
		}
		message := fmt.Sprintf("%s: tally %d tokens of limit %d (%.0f%%). Cached local transcripts at %s; cache reads excluded. Advisory; dispatch is unchanged.", w.id, used, w.limit, 100*float64(used)/float64(w.limit), snap.ComputedAt.Format(time.RFC3339))
		if _, e = r.Alert(goalBudgetAlert, message); e != nil {
			return e
		}
		// A crash between delivery and this write may redeliver; never mark before
		// sending, which would lose the warning after a failed external command.
		if e = s.SetMeta("goal_token_warn:"+ref, now.Format(time.RFC3339Nano)); e != nil {
			return e
		}
	}
	return nil
}

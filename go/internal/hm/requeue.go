package hm

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

func (r *Runner) requeuePR(t *Task) (string, error) {
	rc, out, errs := r.Tools.GH("", "pr", "list", "-R", t.GHRepo, "--head", taskBranch(t), "--state", "all", "--json", "state", "-q", ".[0].state")
	if rc != 0 {
		return "", fmt.Errorf("%w: cannot read task PR: %s", ErrRefused, firstLine(errs))
	}
	state := strings.TrimSpace(out)
	if state != "" && state != "OPEN" {
		return "", fmt.Errorf("%w: task PR is %s; requeue does not reopen or duplicate closed or merged PRs", ErrRefused, state)
	}
	return state, nil
}

// saveRetryState commits the retry marker, original run snapshot, task status and
// audit event together. The current run and its PR remain available until dispatch.
func (r *Runner) saveRetryState(t *Task, old *Run, m *retryMark) error {
	s, err := r.sq()
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if old != nil {
		b, err := json.Marshal(old)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT OR IGNORE INTO hm_run_history(task,dispatched,data) VALUES(?,?,?)", t.ID, old.Dispatched, string(b)); err != nil {
			return err
		}
		if old.RepairPending {
			retried := *old
			retried.RepairPending = false
			b, err := json.Marshal(&retried)
			if err != nil {
				return err
			}
			if _, err = tx.Exec("UPDATE hm_runs SET data=?,updated=? WHERE task=?", string(b), s.now(), t.ID); err != nil {
				return err
			}
		}
	}
	if m != nil {
		b, err := json.Marshal(m)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT INTO hm_config(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", "meta:"+retryKey(t.ID), string(b)); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(`UPDATE hm_asks SET ref='used:' || id || ':' || ref,
 status=CASE WHEN status='open' THEN 'withdrawn' ELSE status END, answered=CASE WHEN status='open' THEN ? ELSE answered END
 WHERE ref=? OR ref LIKE ?`, s.now(), "held:"+t.ID, "held:"+t.ID+":%"); err != nil {
		return err
	}
	result, err := tx.Exec("UPDATE tasks SET status='todo',waits='',updated=? WHERE id=? AND status=?", s.now(), t.ID, t.Status)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("%w: task changed while requeueing", ErrRefused)
	}
	if _, err = tx.Exec("INSERT INTO events(ts,actor,entity,entity_id,action,detail) VALUES(?,?,'task',?,'run-requeued','history and retry limits preserved')", s.now(), r.actor(), t.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// PrintRunHistory exposes preserved attempts without duplicating scoreboard costs.
func (r *Runner) PrintRunHistory(task string, w io.Writer) error {
	s, err := r.sq()
	if err != nil {
		return err
	}
	rows, err := s.db.Query("SELECT data FROM hm_run_history WHERE task=? ORDER BY dispatched", task)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return err
		}
		var run Run
		if err := json.Unmarshal([]byte(data), &run); err != nil {
			return err
		}
		fmt.Fprintf(w, "previous attempt %s: %s, round %d, %s %s\n", run.Dispatched, run.State, run.Round, run.PRURL, run.FailReason)
	}
	return rows.Err()
}

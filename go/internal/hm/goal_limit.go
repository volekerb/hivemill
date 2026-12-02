package hm

import (
	"database/sql"
	"fmt"
	"strings"
)

// GoalTokenLimit reads the existing historical limit. Zero means no limit.
// This is an advisory token limit, separate from the native USD dispatch caps.
func (s *SQLite) GoalTokenLimit(id string) (int64, error) {
	var limit int64
	err := s.db.QueryRow("SELECT coalesce(token_limit,0) FROM goals WHERE id=?", id).Scan(&limit)
	return limit, err
}

func (r *Runner) SetGoalTokenLimit(id string, limit int64) error {
	if limit < 0 {
		return fmt.Errorf("%w: token limit must be nonnegative", ErrRefused)
	}
	actor := r.Env.Actor
	if actor == "" && !r.Env.AgentSession {
		actor = "owner"
	}
	role := r.Store.AgentRole(actor)
	if (actor == "owner" && r.Env.AgentSession) || (actor != "owner" && role != "boss" && role != "director") {
		return fmt.Errorf("%w: only owner, boss or director may edit goal token limits", ErrRefused)
	}
	s, err := r.sq()
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec("UPDATE goals SET token_limit=NULLIF(?,0),updated=? WHERE id=?", limit, s.now(), id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("%w: no goal %s", ErrRefused, id)
	}
	if _, err = tx.Exec("INSERT INTO events(ts,actor,entity,entity_id,action,detail) VALUES(?,?,'goal',?,'token-limit',?)", s.now(), actor, id, fmt.Sprintf("token_limit=%d", limit)); err != nil {
		return err
	}
	return tx.Commit()
}

func addGoalTokenLimit(db *sql.DB) error {
	var cols, have int
	if err := db.QueryRow("SELECT COUNT(*),coalesce(SUM(name='token_limit'),0) FROM pragma_table_info('goals')").Scan(&cols, &have); err != nil || cols == 0 || have > 0 {
		return err
	}
	_, err := db.Exec("ALTER TABLE goals ADD COLUMN token_limit INTEGER")
	if err != nil && strings.Contains(err.Error(), "duplicate column") {
		return nil
	}
	return err
}

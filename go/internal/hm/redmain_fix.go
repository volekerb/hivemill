package hm

import (
	"encoding/json"
	"fmt"
	"strings"
)

// NameRedMainFix designates one task without clearing the freeze or bypassing other merge checks.
func (r *Runner) NameRedMainFix(slug, task string) error {
	slug = strings.ToLower(slug)
	if !slugRe.MatchString(slug) {
		return fmt.Errorf("%w: expected OWNER/NAME", ErrRefused)
	}
	actor := r.Env.Actor
	if actor == "" && !r.Env.AgentSession {
		actor = "owner"
	}
	role := r.Store.AgentRole(actor)
	if (actor == "owner" && r.Env.AgentSession) || (actor != "owner" && role != "director" && role != "boss") {
		return fmt.Errorf("%w: only owner, boss or director may designate a red-main fix", ErrRefused)
	}
	return r.nameRedMainFix(slug, task, actor)
}

// nameRedMainFix is the audited write of `hivemill redmain fix`, after the caller has settled who may designate. The
// build cop (buildcop.go) names the task it files through it, so there is one path to the red-main record.
func (r *Runner) nameRedMainFix(slug, task, actor string) error {
	s, err := r.sq()
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw, status, repo string
	if err = tx.QueryRow("SELECT value FROM config WHERE key=?", "red_main:"+slug).Scan(&raw); err != nil {
		return fmt.Errorf("%w: no readable red-main record for %s: %v", ErrRefused, slug, err)
	}
	var record map[string]any
	if err = json.Unmarshal([]byte(raw), &record); err != nil || len(record) == 0 {
		return fmt.Errorf("%w: invalid red-main record for %s", ErrRefused, slug)
	}
	if err = tx.QueryRow(`SELECT t.status,coalesce(p.gh_repo,'') FROM tasks t JOIN goals g ON g.id=t.goal_id
 LEFT JOIN projects p ON p.id=g.project_id WHERE t.id=?`, task).Scan(&status, &repo); err != nil {
		return fmt.Errorf("%w: cannot read task %s: %v", ErrRefused, task, err)
	}
	if !strings.EqualFold(repo, slug) || status == "done" || status == "cancelled" {
		return fmt.Errorf("%w: fix task must be unfinished and belong to %s", ErrRefused, slug)
	}
	old, _ := record["task"].(string)
	record["task"] = task
	b, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE config SET value=? WHERE key=?", string(b), "red_main:"+slug); err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO events(ts,actor,entity,entity_id,action,detail) VALUES(?,?,'redmain',?,'red-main-fix-task',?)`, s.now(), actor, slug, old+" -> "+task); err != nil {
		return err
	}
	return tx.Commit()
}

package hm

import (
	"database/sql"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const lessonSchema = `CREATE TABLE IF NOT EXISTS lessons (
 id TEXT PRIMARY KEY,title TEXT NOT NULL,roles TEXT NOT NULL,what TEXT,rule TEXT NOT NULL,
 sources TEXT NOT NULL DEFAULT '',status TEXT NOT NULL DEFAULT 'open',recurrences INTEGER NOT NULL DEFAULT 0,
 author TEXT,created TEXT NOT NULL,updated TEXT NOT NULL,applied_at TEXT,verified_at TEXT,verified_by TEXT,evidence TEXT);
 CREATE TABLE IF NOT EXISTS lesson_links (
 id INTEGER PRIMARY KEY AUTOINCREMENT,lesson_id TEXT NOT NULL REFERENCES lessons(id),task_id TEXT,pr_url TEXT,
 via TEXT,merged_at TEXT,author TEXT,created TEXT NOT NULL);
 CREATE INDEX IF NOT EXISTS idx_lesson_links ON lesson_links(lesson_id);`

// LessonChange preserves absent versus explicitly empty fields for editing.
type LessonChange struct {
	Task, PR, Via, Note              string
	Action, ID                       string
	Title, Roles, What, Rule, Source *string
	Evidence, Reason                 string
}

var lessonSource = regexp.MustCompile(`^(M\d+|T-\d{4,}|G-\d{3,}|#\d+|https://github\.com/[^/\s]+/[^/\s]+/pull/\d+)$`)

func lessonCSV(s string, valid func(string) bool) (string, error) {
	values := []string{}
	for _, v := range strings.Split(s, ",") {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if !valid(v) {
			return "", fmt.Errorf("invalid lesson value %q", v)
		}
		if !slices.Contains(values, v) {
			values = append(values, v)
		}
	}
	return strings.Join(values, ","), nil
}

const lessonRoles = "all,boss,director,lead,pm,coder,qa,reviewer,judge,cleaner,staff-engineer,researcher,scout,retro,evaluator,task,planner"

// ChangeLesson permits only owner and retained HQ identities; planner/task sessions
// remain readers. Session context without an agent identity never becomes owner.
func (r *Runner) ChangeLesson(c LessonChange) (string, error) {
	actor := r.Env.Actor
	if actor == "" {
		if r.Env.AgentSession {
			return "", fmt.Errorf("lesson changes require a known privileged identity")
		}
		actor = "owner"
	}
	role := r.Store.AgentRole(actor)
	if actor == "owner" && r.Env.AgentSession {
		return "", fmt.Errorf("agent sessions may not claim owner for lesson changes")
	}
	allowed := actor == "owner" || role == "boss" || role == "director" || (role == "lead" && c.Action != "verify")
	if !allowed {
		return "", fmt.Errorf("lesson %s is not permitted for %s", c.Action, actor)
	}
	s, ok := r.Store.(*SQLite)
	if !ok {
		return "", fmt.Errorf("lesson changes require SQLite")
	}
	if c.Action == "link" {
		return r.linkLesson(s, actor, c)
	}
	if c.Action == "apply" {
		return r.applyLesson(s, actor, c)
	}
	return s.changeLesson(actor, c)
}

func (s *SQLite) changeLesson(actor string, c LessonChange) (string, error) {
	if !slices.Contains([]string{"add", "edit", "verify", "reopen"}, c.Action) {
		return "", fmt.Errorf("unsupported lesson action %q", c.Action)
	}
	fields := map[string]string{}
	for _, v := range []struct {
		name string
		p    *string
	}{{"title", c.Title}, {"roles", c.Roles}, {"what", c.What}, {"rule", c.Rule}, {"sources", c.Source}} {
		if v.p == nil {
			continue
		}
		text := strings.TrimSpace(*v.p)
		var err error
		switch v.name {
		case "roles":
			text, err = lessonCSV(text, func(role string) bool { return slices.Contains(strings.Split(lessonRoles, ","), role) })
		case "sources":
			text, err = lessonCSV(text, lessonSource.MatchString)
		}
		if err != nil {
			return "", err
		}
		if (v.name == "title" || v.name == "roles" || v.name == "rule") && text == "" {
			return "", fmt.Errorf("--%s must not be empty", v.name)
		}
		fields[v.name] = text
	}
	if c.Action == "add" {
		if c.ID != "" {
			return "", fmt.Errorf("add assigns its own ID")
		}
		for _, k := range []string{"title", "roles", "rule"} {
			if fields[k] == "" {
				return "", fmt.Errorf("--%s is required", k)
			}
		}
	} else if !regexp.MustCompile(`^L-\d{3,}$`).MatchString(c.ID) {
		return "", fmt.Errorf("a lesson ID such as L-001 is required")
	}
	evidence, reason := strings.TrimSpace(c.Evidence), strings.TrimSpace(c.Reason)
	if c.Action == "verify" && evidence == "" {
		return "", fmt.Errorf("--evidence is required")
	}
	if c.Action == "reopen" && reason == "" {
		return "", fmt.Errorf("--reason is required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	// Only an authorized, valid add creates missing tables. Other actions cannot
	// silently initialize or replace historical state.
	if c.Action == "add" {
		if _, err = tx.Exec(lessonSchema); err != nil {
			return "", err
		}
	}
	now := s.now()
	action, detail := c.Action, ""
	if c.Action == "add" {
		var n int
		if err = tx.QueryRow("SELECT coalesce(max(cast(substr(id,3) AS INTEGER)),0)+1 FROM lessons WHERE id GLOB 'L-[0-9]*'").Scan(&n); err != nil {
			return "", err
		}
		c.ID = fmt.Sprintf("L-%03d", n)
		_, err = tx.Exec("INSERT INTO lessons(id,title,roles,what,rule,sources,status,author,created,updated) VALUES(?,?,?,?,?,?,'open',?,?,?)", c.ID, fields["title"], fields["roles"], nullLesson(fields["what"]), fields["rule"], fields["sources"], actor, now, now)
		detail = fields["title"]
	} else {
		old, e := scanLesson(tx.QueryRow("SELECT "+lessonColumns+" FROM lessons WHERE id=?", c.ID))
		if e == sql.ErrNoRows {
			return "", fmt.Errorf("no lesson %s", c.ID)
		}
		if e != nil {
			return "", e
		}
		switch c.Action {
		case "edit":
			before := map[string]string{"title": old.Title, "roles": old.Roles, "what": old.What, "rule": old.Rule, "sources": old.Sources}
			if fields["sources"] != "" {
				fields["sources"], _ = lessonCSV(old.Sources+","+fields["sources"], func(string) bool { return true })
			} else {
				delete(fields, "sources")
			}
			columns := []string{}
			values := []any{}
			changed := []string{}
			for _, k := range []string{"title", "roles", "what", "rule", "sources"} {
				v, ok := fields[k]
				if !ok || v == before[k] {
					continue
				}
				columns = append(columns, k+"=?")
				changed = append(changed, k)
				if k == "what" {
					values = append(values, nullLesson(v))
				} else {
					values = append(values, v)
				}
			}
			if len(columns) == 0 {
				return "", fmt.Errorf("nothing to change")
			}
			values = append(values, now, c.ID)
			_, err = tx.Exec("UPDATE lessons SET "+strings.Join(columns, ",")+",updated=? WHERE id=?", values...)
			detail = strings.Join(changed, ",")
		case "verify":
			if old.Status != "applied" {
				return "", fmt.Errorf("%s is %s; only applied lessons can be verified", c.ID, old.Status)
			}
			_, err = tx.Exec("UPDATE lessons SET status='verified',verified_at=?,verified_by=?,evidence=?,updated=? WHERE id=?", now, actor, evidence, now, c.ID)
			action, detail = "verified", evidence
		case "reopen":
			if old.Status != "applied" && old.Status != "verified" {
				return "", fmt.Errorf("%s is %s; only applied or verified lessons can reopen", c.ID, old.Status)
			}
			sources, _ := lessonCSV(old.Sources+","+fields["sources"], func(string) bool { return true })
			_, err = tx.Exec("UPDATE lessons SET status='open',recurrences=recurrences+1,verified_at=NULL,verified_by=NULL,evidence=NULL,sources=?,updated=? WHERE id=?", sources, now, c.ID)
			action, detail = "recurrence", reason
		}
	}
	if err != nil {
		return "", err
	}
	if _, err = tx.Exec("INSERT INTO events(ts,actor,entity,entity_id,action,detail) VALUES(?,?,'lesson',?,?,?)", now, actor, c.ID, action, detail); err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return c.ID, nil
}
func nullLesson(s string) any {
	if s == "" {
		return nil
	}
	return s
}

package hm

import (
	"database/sql"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"time"
)

var lessonPR = regexp.MustCompile(`^https://github\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/pull/[1-9][0-9]*$`)

func validLessonMerge(at string) bool { _, err := time.Parse(time.RFC3339Nano, at); return err == nil }

// A task's done flag alone is never merge proof. Prefer the native run; only
// tasks without native runs can use a historical judge merge verdict.
func (s *SQLite) lessonTaskProof(task, expected string) (string, string, error) {
	var stored sql.NullString
	if err := s.db.QueryRow("SELECT pr_url FROM tasks WHERE id=?", task).Scan(&stored); err != nil {
		return "", "", fmt.Errorf("cannot read task %s: %w", task, err)
	}
	run, err := s.Run(task)
	if err != nil {
		return "", "", err
	}
	if run != nil {
		pr := run.PRURL
		if expected != "" && pr != expected {
			return expected, "", nil
		}
		if run.State == Merged && !run.Eval && lessonPR.MatchString(pr) && validLessonMerge(run.Merged) {
			return pr, run.Merged, nil
		}
		return pr, "", nil
	}
	var pr, at sql.NullString
	err = s.db.QueryRow("SELECT pr_url,created FROM verdicts WHERE task_id=? AND role='judge' AND verdict='merge' ORDER BY id DESC LIMIT 1", task).Scan(&pr, &at)
	if err == sql.ErrNoRows {
		return stored.String, "", nil
	}
	if err != nil {
		return "", "", err
	}
	if !pr.Valid {
		pr = stored
	}
	if expected != "" && pr.String != expected {
		return expected, "", nil
	}
	if lessonPR.MatchString(pr.String) && validLessonMerge(at.String) {
		return pr.String, at.String, nil
	}
	return pr.String, "", nil
}
func (r *Runner) lessonPRProof(url string) (string, error) {
	if !lessonPR.MatchString(url) {
		return "", fmt.Errorf("a canonical GitHub PR URL is required")
	}
	p, err := PRView(r.Tools, url)
	if err != nil {
		return "", err
	}
	if p.URL != url {
		return "", fmt.Errorf("PR response does not match %s", url)
	}
	if p.State != "MERGED" {
		return "", nil
	}
	if !validLessonMerge(p.MergedAt) {
		return "", fmt.Errorf("merged PR has no valid merge timestamp")
	}
	return p.MergedAt, nil
}
func (r *Runner) linkLesson(s *SQLite, actor string, c LessonChange) (string, error) {
	if (c.Task == "") == (c.PR == "") {
		return "", fmt.Errorf("give exactly one of --task and --pr")
	}
	if !slices.Contains([]string{"", "prompt", "settings", "hook", "skill", "cli", "other"}, c.Via) {
		return "", fmt.Errorf("invalid lesson link method %q", c.Via)
	}
	var at string
	var err error
	if c.Task != "" {
		c.PR, at, err = s.lessonTaskProof(c.Task, "")
	} else {
		at, err = r.lessonPRProof(c.PR)
	}
	if err != nil {
		return "", err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var status string
	if err = tx.QueryRow("SELECT status FROM lessons WHERE id=?", c.ID).Scan(&status); err != nil {
		return "", err
	}
	// New work on a previously verified lesson starts with an explicit reopen.
	if status != "open" {
		return "", fmt.Errorf("reopen %s before adding links", c.ID)
	}
	var duplicate int
	if err = tx.QueryRow("SELECT count(*) FROM lesson_links WHERE lesson_id=? AND ((?<>'' AND task_id=?) OR (?<>'' AND pr_url=?))", c.ID, c.Task, c.Task, c.PR, c.PR).Scan(&duplicate); err != nil {
		return "", err
	}
	if duplicate != 0 {
		return "", fmt.Errorf("lesson link already exists")
	}
	_, err = tx.Exec("INSERT INTO lesson_links(lesson_id,task_id,pr_url,via,merged_at,author,created) VALUES(?,?,?,?,?,?,?)", c.ID, nullLesson(c.Task), nullLesson(c.PR), nullLesson(c.Via), nullLesson(at), actor, s.now())
	if err != nil {
		return "", err
	}
	detail := c.Task
	if detail == "" {
		detail = c.PR
	}
	if _, err = tx.Exec("INSERT INTO events(ts,actor,entity,entity_id,action,detail) VALUES(?,?,'lesson',?,'link',?)", s.now(), actor, c.ID, detail); err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return c.ID, nil
}
func (r *Runner) applyLesson(s *SQLite, actor string, c LessonChange) (string, error) {
	d, err := s.Lesson(c.ID)
	if err != nil {
		return "", err
	}
	if d.Status != "open" {
		return "", fmt.Errorf("only an open lesson can be applied")
	}
	if len(d.Links) == 0 {
		return "", fmt.Errorf("lesson has no links")
	}
	proofs := append([]LessonLink(nil), d.Links...)
	for i := range proofs {
		p := &proofs[i]
		if validLessonMerge(p.MergedAt) {
			continue
		}
		if p.Task != "" {
			p.PR, p.MergedAt, err = s.lessonTaskProof(p.Task, p.PR)
		} else {
			p.MergedAt, err = r.lessonPRProof(p.PR)
		}
		if err != nil {
			return "", err
		}
		if p.MergedAt == "" {
			return "", fmt.Errorf("lesson has an unmerged link: %s %s", p.Task, p.PR)
		}
	}
	// Network reads happen before the transaction. Recheck all stored links and
	// state inside it so concurrent edits cannot inherit unrelated merge evidence.
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	currentLesson, err := scanLesson(tx.QueryRow("SELECT "+lessonColumns+" FROM lessons WHERE id=?", c.ID))
	if err != nil {
		return "", err
	}
	currentLesson.LinkCount = d.LinkCount
	if !reflect.DeepEqual(currentLesson, d.Lesson) {
		return "", fmt.Errorf("lesson changed; retry")
	}
	current, err := lessonLinksIn(tx, c.ID)
	if err != nil {
		return "", err
	}
	if !reflect.DeepEqual(current, d.Links) {
		return "", fmt.Errorf("lesson links changed; retry")
	}
	for _, p := range proofs {
		if _, err = tx.Exec("UPDATE lesson_links SET pr_url=?,merged_at=? WHERE id=? AND lesson_id=?", nullLesson(p.PR), p.MergedAt, p.ID, c.ID); err != nil {
			return "", err
		}
	}
	now := s.now()
	if _, err = tx.Exec("UPDATE lessons SET status='applied',applied_at=?,updated=? WHERE id=?", now, now, c.ID); err != nil {
		return "", err
	}
	if _, err = tx.Exec("INSERT INTO events(ts,actor,entity,entity_id,action,detail) VALUES(?,?,'lesson',?,'applied',?)", now, actor, c.ID, c.Note); err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return c.ID, nil
}
func lessonLinksIn(tx *sql.Tx, id string) ([]LessonLink, error) {
	rows, err := tx.Query("SELECT id,coalesce(task_id,''),coalesce(pr_url,''),coalesce(via,''),coalesce(merged_at,''),coalesce(author,''),created FROM lesson_links WHERE lesson_id=? ORDER BY id", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LessonLink{}
	for rows.Next() {
		var l LessonLink
		if err = rows.Scan(&l.ID, &l.Task, &l.PR, &l.Via, &l.MergedAt, &l.Author, &l.Created); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

package hm

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// Lesson retains the historical record, including verification and recurrence evidence.
type Lesson struct {
	LinkCount   int    `json:"link_count"`
	ID          string `json:"id"`
	Title       string `json:"title"`
	Roles       string `json:"roles"`
	What        string `json:"what"`
	Rule        string `json:"rule"`
	Sources     string `json:"sources"`
	Status      string `json:"status"`
	Recurrences int    `json:"recurrences"`
	Author      string `json:"author"`
	Created     string `json:"created"`
	Updated     string `json:"updated"`
	AppliedAt   string `json:"applied_at"`
	VerifiedAt  string `json:"verified_at"`
	VerifiedBy  string `json:"verified_by"`
	Evidence    string `json:"evidence"`
}
type LessonLink struct {
	ID       int64  `json:"id"`
	Task     string `json:"task_id"`
	PR       string `json:"pr_url"`
	Via      string `json:"via"`
	MergedAt string `json:"merged_at"`
	Author   string `json:"author"`
	Created  string `json:"created"`
}
type LessonEvent struct {
	At     string `json:"ts"`
	Actor  string `json:"actor"`
	Action string `json:"action"`
	Detail string `json:"detail"`
}
type LessonDetail struct {
	Lesson
	Links   []LessonLink  `json:"links"`
	History []LessonEvent `json:"history"`
}

const lessonColumns = `id,title,roles,coalesce(what,''),rule,sources,status,recurrences,coalesce(author,''),created,updated,coalesce(applied_at,''),coalesce(verified_at,''),coalesce(verified_by,''),coalesce(evidence,'')`

func scanLesson(row interface{ Scan(...any) error }, extra ...any) (Lesson, error) {
	var l Lesson
	fields := []any{&l.ID, &l.Title, &l.Roles, &l.What, &l.Rule, &l.Sources, &l.Status, &l.Recurrences, &l.Author, &l.Created, &l.Updated, &l.AppliedAt, &l.VerifiedAt, &l.VerifiedBy, &l.Evidence}
	err := row.Scan(append(fields, extra...)...)
	return l, err
}
func (s *SQLite) hasLessons() (bool, error) {
	var n int
	err := s.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='lessons'").Scan(&n)
	return n != 0, err
}

// Lessons reads existing records without creating a legacy schema or changing state.
func (s *SQLite) Lessons(status, role string) ([]Lesson, error) {
	out := []Lesson{}
	if status != "" && status != "open" && status != "applied" && status != "verified" {
		return nil, fmt.Errorf("invalid lesson status %q", status)
	}
	if role != "" && !slices.Contains(strings.Split("all,boss,director,lead,pm,coder,qa,reviewer,judge,cleaner,staff-engineer,researcher,scout,retro,evaluator,task,planner", ","), role) {
		return nil, fmt.Errorf("invalid lesson role %q", role)
	}
	exists, err := s.hasLessons()
	if err != nil || !exists {
		return out, err
	}
	rows, err := s.db.Query("SELECT "+lessonColumns+",(SELECT count(*) FROM lesson_links k WHERE k.lesson_id=lessons.id) FROM lessons WHERE (?='' OR status=?) ORDER BY id", status, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var count int
		l, err := scanLesson(rows, &count)
		l.LinkCount = count
		if err != nil {
			return nil, err
		}
		if role != "" {
			match := false
			for _, r := range strings.Split(l.Roles, ",") {
				if r == role || r == "all" {
					match = true
				}
			}
			if !match {
				continue
			}
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *SQLite) Lesson(id string) (*LessonDetail, error) {
	exists, err := s.hasLessons()
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("no lesson %s", id)
	}
	l, err := scanLesson(s.db.QueryRow("SELECT "+lessonColumns+" FROM lessons WHERE id=?", id))
	if err == sql.ErrNoRows {
		return nil, fmt.Errorf("no lesson %s", id)
	}
	if err != nil {
		return nil, err
	}
	d := &LessonDetail{Lesson: l, Links: []LessonLink{}, History: []LessonEvent{}}
	rows, err := s.db.Query("SELECT id,coalesce(task_id,''),coalesce(pr_url,''),coalesce(via,''),coalesce(merged_at,''),coalesce(author,''),created FROM lesson_links WHERE lesson_id=? ORDER BY id", id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var link LessonLink
		if err = rows.Scan(&link.ID, &link.Task, &link.PR, &link.Via, &link.MergedAt, &link.Author, &link.Created); err != nil {
			rows.Close()
			return nil, err
		}
		d.Links = append(d.Links, link)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	rows, err = s.db.Query("SELECT ts,coalesce(actor,''),action,coalesce(detail,'') FROM events WHERE entity='lesson' AND entity_id=? ORDER BY id", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var event LessonEvent
		if err = rows.Scan(&event.At, &event.Actor, &event.Action, &event.Detail); err != nil {
			return nil, err
		}
		d.History = append(d.History, event)
	}
	d.LinkCount = len(d.Links)
	return d, rows.Err()
}

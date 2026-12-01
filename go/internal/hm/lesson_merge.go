package hm

import "fmt"

// recordLessonMerge is idempotent. Only links newly stamped by this confirmed
// merge can trigger auto-application, so replay cannot reapply a reopened lesson.
func (s *SQLite) recordLessonMerge(run *Run) ([]string, error) {
	exists, err := s.hasLessons()
	if err != nil || !exists {
		return nil, err
	}
	if run.State != Merged || run.Eval || !lessonPR.MatchString(run.PRURL) || !validLessonMerge(run.Merged) {
		return nil, fmt.Errorf("invalid merge evidence for lesson reconciliation")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT id,lesson_id FROM lesson_links WHERE (merged_at IS NULL OR merged_at='') AND
 ((task_id=? AND (pr_url IS NULL OR pr_url='' OR pr_url=?)) OR ((task_id IS NULL OR task_id='') AND pr_url=?)) ORDER BY id`, run.Task, run.PRURL, run.PRURL)
	if err != nil {
		return nil, err
	}
	type link struct {
		id     int64
		lesson string
	}
	links := []link{}
	for rows.Next() {
		var l link
		if err = rows.Scan(&l.id, &l.lesson); err != nil {
			rows.Close()
			return nil, err
		}
		links = append(links, l)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	lessons := []string{}
	seen := map[string]bool{}
	for _, l := range links {
		if _, err = tx.Exec("UPDATE lesson_links SET pr_url=?,merged_at=? WHERE id=?", run.PRURL, run.Merged, l.id); err != nil {
			return nil, err
		}
		if !seen[l.lesson] {
			seen[l.lesson] = true
			lessons = append(lessons, l.lesson)
		}
	}
	applied := []string{}
	for _, id := range lessons {
		var status string
		if err = tx.QueryRow("SELECT status FROM lessons WHERE id=?", id).Scan(&status); err != nil {
			return nil, err
		}
		if status != "open" {
			continue
		}
		all, err := lessonLinksIn(tx, id)
		if err != nil {
			return nil, err
		}
		ready := len(all) > 0
		for _, l := range all {
			if !validLessonMerge(l.MergedAt) {
				ready = false
				break
			}
		}
		if !ready {
			continue
		}
		now := s.now()
		if _, err = tx.Exec("UPDATE lessons SET status='applied',applied_at=?,updated=? WHERE id=? AND status='open'", now, now, id); err != nil {
			return nil, err
		}
		detail := fmt.Sprintf("auto: %s %s", run.Task, run.PRURL)
		if _, err = tx.Exec("INSERT INTO events(ts,actor,entity,entity_id,action,detail) VALUES(?,'hivemill','lesson',?,'applied',?)", now, id, detail); err != nil {
			return nil, err
		}
		applied = append(applied, id)
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return applied, nil
}

func (r *Runner) lessonsAfterMerge(run *Run) {
	s, ok := r.Store.(*SQLite)
	if !ok || run.Eval {
		return
	}
	applied, err := s.recordLessonMerge(run)
	if err != nil {
		// The PR already merged. Report the follow-up failure without modifying its
		// state; unstamped links and the persisted merged run drive the next retry.
		r.printf("lesson update after %s: %v (will retry on a runner pass)\n", run.Task, err)
		_ = r.Log.Emit("lesson.merge_failed", run, Event{Data: map[string]any{"reason": err.Error()}})
		return
	}
	for _, id := range applied {
		_ = r.Log.Emit("lesson.applied", run, Event{Data: map[string]any{"lesson": id}})
	}
}

// Retry only links still missing merge stamps. No GitHub calls, agents, or
// reprocessing of completed links are needed on the idle path.
func (r *Runner) reconcileLessonMerges(runs []Run) {
	s, ok := r.Store.(*SQLite)
	if !ok {
		return
	}
	exists, err := s.hasLessons()
	if err != nil {
		r.printf("lesson reconciliation: %v\n", err)
		return
	}
	if !exists {
		return
	}
	rows, err := s.db.Query("SELECT coalesce(task_id,''),coalesce(pr_url,'') FROM lesson_links WHERE merged_at IS NULL OR merged_at=''")
	if err != nil {
		r.printf("lesson reconciliation: %v\n", err)
		return
	}
	tasks, prs := map[string]bool{}, map[string]bool{}
	for rows.Next() {
		var task, pr string
		if err = rows.Scan(&task, &pr); err != nil {
			break
		}
		if task != "" {
			tasks[task] = true
		} else if pr != "" {
			prs[pr] = true
		}
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		r.printf("lesson reconciliation: %v\n", err)
		return
	}
	for i := range runs {
		run := &runs[i]
		if run.State == Merged && !run.Eval && (tasks[run.Task] || prs[run.PRURL]) {
			// Serialize against owner retry/refile of this task and use its current state.
			lock := r.lock(run.Task, false)
			if lock == nil {
				continue
			}
			current, e := r.Store.Run(run.Task)
			if e != nil {
				r.printf("lesson reconciliation: %v\n", e)
			} else if current != nil && current.State == Merged && !current.Eval {
				r.lessonsAfterMerge(current)
			}
			lock.Close()
		}
	}
}

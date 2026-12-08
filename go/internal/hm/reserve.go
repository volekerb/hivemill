package hm

import (
	"fmt"
	"strings"
)

// A reserved task is finished by an outside owner (a person or another agent): the factory keeps its PR open and its
// worktree in place, and starts, retries and resumes nothing for it until the task is unreserved.

const reservePrefix = "reserve:"

// Reservation is why task id is reserved for an outside owner; "" = it is not.
func (r *Runner) Reservation(id string) string { return r.Store.Meta(reservePrefix + id) }

// Reserve reserves task id for an outside owner. A task with an active run is refused: its session is still at work.
func (r *Runner) Reserve(id, reason string) error {
	reason = truncate(strings.Join(strings.Fields(reason), " "), 300)
	if reason == "" {
		return fmt.Errorf("%w: --reserve needs a reason", ErrRefused)
	}
	l := r.lock(id, false)
	if l == nil {
		return fmt.Errorf("%w: %s is locked by another hivemill process; try again", ErrRefused, id)
	}
	defer l.Close()
	t, err := r.Store.Task(id)
	if err != nil {
		return err
	}
	if t.Status == "done" || t.Status == "cancelled" {
		return fmt.Errorf("%w: %s is %s", ErrRefused, id, t.Status)
	}
	run, err := r.Store.Run(id)
	if err != nil {
		return err
	}
	if run != nil && Active(run.State) {
		return fmt.Errorf("%w: %s has an active run (%s); `hivemill run stop %s` first", ErrRefused, id, run.State, id)
	}
	if err := r.Store.SetMeta(reservePrefix+id, reason); err != nil {
		return err
	}
	return r.Store.Event(r.actor(), "task", id, "reserve", reason)
}

// Unreserve gives task id back to the factory.
func (r *Runner) Unreserve(id string) error {
	if r.Reservation(id) == "" {
		return fmt.Errorf("%w: %s is not reserved", ErrRefused, id)
	}
	if err := r.Store.SetMeta(reservePrefix+id, ""); err != nil {
		return err
	}
	return r.Store.Event(r.actor(), "task", id, "unreserve", "")
}

// reservedWork says why nothing may be started for task id ("" = it may): it, or a task it files again, is reserved.
func (r *Runner) reservedWork(id string) string {
	if why := r.Reservation(id); why != "" {
		return "reserved for an outside owner: " + why
	}
	for _, o := range r.refileChain(id) {
		if why := r.Reservation(o); why != "" {
			return "re-files " + o + ", which is reserved for an outside owner: " + why
		}
	}
	return ""
}

// reservedPR is the reserved task that keeps the PR url of task id ("" = none): id itself, or one with the same PR or
// the same branch, as a re-file and its origin have. A list that cannot be read keeps the PR.
func (r *Runner) reservedPR(id, repo, branch, url string) (string, error) {
	if r.Reservation(id) != "" {
		return id, nil
	}
	s, err := r.sq()
	if err != nil {
		return "", err
	}
	rows, err := s.db.Query(`SELECT key FROM hm_config WHERE key LIKE ? AND value!=''`, "meta:"+reservePrefix+"%")
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return "", err
		}
		ids = append(ids, strings.TrimPrefix(key, "meta:"+reservePrefix))
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	rows.Close()
	for _, other := range ids {
		t, err := r.Store.Task(other)
		if err != nil {
			return "", err
		}
		run, err := r.Store.Run(other)
		if err != nil {
			return "", err
		}
		if url != "" && t.PRURL == url {
			return other, nil
		}
		if run != nil && ((url != "" && run.PRURL == url) || (branch != "" && run.Repo == repo && run.Branch == branch)) {
			return other, nil
		}
	}
	return "", nil
}

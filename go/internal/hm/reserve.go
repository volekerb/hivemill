package hm

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// A reserved task is finished by an outside owner (a person or another agent): the factory keeps its PR open and its
// worktree in place, and starts, retries and resumes nothing for it until the task is unreserved.

const reservePrefix = "reserve:"

// A task, the tasks it files again and the tasks that file it again share one reservation: they share the branch and
// the PR.

// Reservation is why task id is reserved for an outside owner; "" = it is not.
func (r *Runner) Reservation(id string) string { return r.Store.Meta(reservePrefix + id) }

// ReservationReason includes reservations inherited through a re-file, with their source task.
func (r *Runner) ReservationReason(id string) string { return r.reservedWork(id) }

// Reserve reserves task id for an outside owner. It is refused while a run works on the same work: a session of the
// task, of a re-file or on its branch or PR.
func (r *Runner) Reserve(id, reason string) error {
	reason = truncate(strings.Join(strings.Fields(reason), " "), 300)
	if reason == "" {
		return fmt.Errorf("%w: --reserve needs a reason", ErrRefused)
	}
	why, boss, err := r.bossOwnReason("a reservation") // the boss's own finish-by-hand call (boss_decisions.go)
	if err != nil {
		return err
	}
	l := r.lock(id, false)
	if l == nil {
		return fmt.Errorf("%w: %s is locked by another hivemill process; try again", ErrRefused, id)
	}
	defer l.Close()
	// a start saves its run and the sweep closes a PR under this lock, so neither crosses the reservation
	prs := r.lock(prLock, true)
	if prs == nil {
		return fmt.Errorf("%w: cannot acquire PR coordination lock; %s not reserved", ErrRefused, id)
	}
	defer prs.Close()
	t, err := r.Store.Task(id)
	if err != nil {
		return err
	}
	if t.Status == "done" || t.Status == "cancelled" {
		return fmt.Errorf("%w: %s is %s", ErrRefused, id, t.Status)
	}
	runs, err := r.Store.Runs()
	if err != nil {
		return err
	}
	origin, err := r.refileMap()
	if err != nil {
		return err
	}
	s, err := r.sq()
	if err != nil {
		return err
	}
	live, err := s.LiveReleases()
	if err != nil {
		return err
	}
	for _, other := range live {
		if sameWork(origin, id, other) {
			return fmt.Errorf("%w: %s has a live release; wait until it ends before reserving", ErrRefused, other)
		}
	}
	repo, branch, url := t.GHRepo, taskBranch(t), t.PRURL
	for _, x := range runs {
		if x.Task == id {
			repo, branch, url = x.Repo, x.Branch, cmp.Or(x.PRURL, url)
		}
	}
	for _, x := range runs {
		if Active(x.State) && (sameWork(origin, id, x.Task) || (x.Repo == repo && (x.Branch == branch || (url != "" && x.PRURL == url)))) {
			return fmt.Errorf("%w: %s has an active run (%s); `hivemill run stop %s` first", ErrRefused, x.Task, x.State, x.Task)
		}
	}
	if err := r.Store.SetMeta(reservePrefix+id, reason); err != nil {
		return err
	}
	r.setReserveHead(id, runs)
	if err := r.Store.Event(r.actor(), "task", id, "reserve", reason); err != nil {
		return err
	}
	if boss {
		r.bossReserved(id, why, reason, "")
	}
	return nil
}

// Unreserve gives task id back to the factory.
func (r *Runner) Unreserve(id string) error {
	was := r.Reservation(id)
	if was == "" {
		return fmt.Errorf("%w: %s is not reserved", ErrRefused, id)
	}
	why, boss, err := r.bossOwnReason("giving a reserved task back")
	if err != nil {
		return err
	}
	if err := r.Store.SetMeta(reservePrefix+id, ""); err != nil {
		return err
	}
	_ = r.Store.SetMeta(reserveHeadPrefix+id, "")
	if err := r.Store.Event(r.actor(), "task", id, "unreserve", ""); err != nil {
		return err
	}
	if boss {
		r.bossReserved(id, why, "", was)
	}
	// cancelled while reserved and never run: no sweep reads it, so close its PR now
	t, err := r.Store.Task(id)
	if err != nil {
		return err
	}
	run, err := r.Store.Run(id)
	if err != nil {
		return err
	}
	if t.Status == "cancelled" && run == nil && r.MayHavePR(t) {
		if pr, err := r.CloseTaskPR(t); err != nil {
			r.printf("%s: close its PR: %v\n", id, err)
		} else if pr != "" {
			r.printf("%s closed (branch kept)\n", pr)
		}
	}
	return nil
}

func (r *Runner) refileMap() (map[string]string, error) {
	s, err := r.sq()
	if err != nil {
		return nil, err
	}
	rows, err := s.refileRows()
	if err != nil {
		return nil, err
	}
	return refileOrigins(rows), nil
}

// refiles reports whether task later files task earlier again, directly or through other re-files.
func refiles(origin map[string]string, later, earlier string) bool {
	for o := origin[later]; o != ""; o = origin[o] {
		if o == earlier {
			return true
		}
	}
	return false
}

func sameWork(origin map[string]string, a, b string) bool {
	ancestors := map[string]bool{}
	for at := a; at != "" && !ancestors[at]; at = origin[at] {
		ancestors[at] = true
	}
	seen := map[string]bool{}
	for at := b; at != "" && !seen[at]; at = origin[at] {
		if ancestors[at] {
			return true
		}
		seen[at] = true
	}
	return false
}

// reservedIDs lists the reserved tasks.
func (r *Runner) reservedIDs() ([]string, error) {
	s, err := r.sq()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT key FROM hm_config WHERE key LIKE ? AND value!='' ORDER BY key`, "meta:"+reservePrefix+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		ids = append(ids, strings.TrimPrefix(key, "meta:"+reservePrefix))
	}
	return ids, rows.Err()
}

// reservedWork says why task id is left to an outside owner ("" = it is not): it, a task it files again or a re-file of
// it is reserved. Reservations that cannot be read count as one.
func (r *Runner) reservedWork(id string) string {
	if why := r.Reservation(id); why != "" {
		return "reserved for an outside owner: " + why
	}
	ids, err := r.reservedIDs()
	if err == nil && len(ids) == 0 {
		return ""
	}
	var origin map[string]string
	if err == nil {
		origin, err = r.refileMap()
	}
	if err != nil {
		return "cannot check reservations: " + err.Error()
	}
	for _, o := range ids {
		switch {
		case refiles(origin, id, o):
			return "re-files " + o + ", which is reserved for an outside owner: " + r.Reservation(o)
		case refiles(origin, o, id):
			return "re-filed as " + o + ", which is reserved for an outside owner: " + r.Reservation(o)
		case sameWork(origin, id, o):
			return "shares a re-file origin with " + o + ", which is reserved for an outside owner: " + r.Reservation(o)
		}
	}
	return ""
}

// reservedPR is the reserved task that keeps the PR url of task id ("" = none): id itself, a re-file or origin of it, or
// one with the same PR or branch. A list that cannot be read keeps the PR.
func (r *Runner) reservedPR(id, repo, branch, url string) (string, error) {
	ids, err := r.reservedIDs()
	if err != nil || len(ids) == 0 {
		return "", err
	}
	origin, err := r.refileMap()
	if err != nil {
		return "", err
	}
	for _, other := range ids {
		if sameWork(origin, id, other) {
			return other, nil
		}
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
		if branch != "" && t.GHRepo == repo && taskBranch(t) == branch {
			return other, nil
		}
		if run != nil && ((url != "" && run.PRURL == url) || (branch != "" && run.Repo == repo && run.Branch == branch)) {
			return other, nil
		}
	}
	return "", nil
}

const reserveHeadPrefix = "reserve_head:"

// reserveHead is what the hand-back check remembers of a reservation's PR: the head when it was set, the head last
// seen with the unix time it was first seen, and the head already alerted.
type reserveHead struct {
	Base    string `json:"base,omitempty"`
	Seen    string `json:"seen,omitempty"`
	At      int64  `json:"at,omitempty"`
	Alerted string `json:"alerted,omitempty"`
}

// setReserveHead records the head of the task's run PR at the time of the reservation, when a run knows one.
func (r *Runner) setReserveHead(id string, runs []Run) {
	st := reserveHead{}
	for _, x := range runs {
		if x.Task == id && x.Head != "" {
			st.Base = x.Head
		}
	}
	b, _ := json.Marshal(st)
	_ = r.Store.SetMeta(reserveHeadPrefix+id, string(b))
}

// RaiseHandbackAlerts raises one owner alert per PR head (alert_cmd forwards it to the boss) for each reserved task whose open PR head moved since
// the reservation was set and then stayed unchanged for reservation_quiet_h. The task stays reserved: only
// `hivemill task update ID --unreserve` gives it back. It returns the alerted tasks.
func (r *Runner) RaiseHandbackAlerts(now time.Time) ([]string, error) {
	ids, err := r.reservedIDs()
	if err != nil {
		return nil, err
	}
	quiet := time.Duration(cfgInt(r.Store, "reservation_quiet_h")) * time.Hour
	var sent []string
	for _, id := range ids {
		t, err := r.Store.Task(id)
		if err != nil || t.Status == "done" || t.Status == "cancelled" {
			continue
		}
		url := t.PRURL
		if run, _ := r.Store.Run(id); run != nil && run.PRURL != "" {
			url = run.PRURL
		}
		if url == "" {
			continue
		}
		pr, err := PRView(r.Tools, url)
		if err != nil || pr.State != "OPEN" || pr.HeadRefOid == "" {
			continue
		}
		var st reserveHead
		_ = json.Unmarshal([]byte(r.Store.Meta(reserveHeadPrefix+id)), &st)
		before := st
		if st.Base == "" {
			st.Base = pr.HeadRefOid // no head was known at the reservation: the first one seen is the baseline
		}
		if st.Seen != pr.HeadRefOid {
			st.Seen, st.At = pr.HeadRefOid, now.Unix()
		}
		due := st.Seen != st.Base && st.Alerted != st.Seen && now.Sub(time.Unix(st.At, 0)) >= quiet
		save := func() error {
			if st == before {
				return nil
			}
			b, _ := json.Marshal(st)
			return r.Store.SetMeta(reserveHeadPrefix+id, string(b))
		}
		if !due {
			if err := save(); err != nil {
				return sent, err
			}
			continue
		}
		text := fmt.Sprintf("%s reserved for an outside owner: PR head moved to %.12s %s ago; hand it back with hivemill task update %s --unreserve",
			id, st.Seen, now.Sub(time.Unix(st.At, 0)).Round(time.Minute), id)
		_ = r.Log.Emit("owner.alert", nil, Event{Data: map[string]any{"kind": "hivemill-handback", "task": id, "head": st.Seen, "text": truncate(text, 500)}})
		r.ownerAlert("hivemill-handback", text)
		st.Alerted = st.Seen // marked after the send, so a crash before it alerts again rather than never
		if err := save(); err != nil {
			return sent, err
		}
		sent = append(sent, id)
	}
	return sent, nil
}

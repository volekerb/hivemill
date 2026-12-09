package hm

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// A standing approval is the owner's one approval of a planned chain of T3 tasks of a goal (owner 2026-12-07: "I don't
// want to merge any prs manually"). The owner stays the decider: they approve the chain once instead of each PR.
//
// A record (table hm_standing_approvals) holds who recorded it, when, the owner's words verbatim, the goal and the exact
// task ids. Only the owner records one, or the boss carrying the owner's quoted words (--owner-words, checked by
// AcceptOwnerWords) under the rules of an owner-only ask answer. The planner, the director and every task session are
// refused. A record is never changed: nobody widens or renews it except by a new owner-recorded one.
type StandingApproval struct {
	ID         int64
	Goal       string   // G-NNN
	Tasks      []string // T-NNNN, upper case, in the order given
	OwnerWords string   // the owner's words verbatim
	By         string   // "owner" or "owner (via boss)"
	At         string   // when it was recorded
}

var standingTaskRe = regexp.MustCompile(`^T-\d+$`)

// standingApproveRe is the whole owner message a boss-recorded standing approval accepts: "approve G-NNN T-1 T-2"
// (ids split by spaces or commas), after at most a "yes" or "ok", ending in at most a "." or "!". Nothing else is
// allowed in it, so no question, condition, exclusion, retraction or quote of someone else ever reads as an approval.
var standingApproveRe = regexp.MustCompile(`(?i)^\s*(?:(?:yes|ok)[,.!]?\s+)?approve\s+G-\d+(?:[\s,]+T-\d+)+\s*[.!]?\s*$`)

// latestOwnerPrompt is the owner's latest prompt in the boss's current session ("" when there is none).
func (r *Runner) latestOwnerPrompt() string {
	sid := r.Store.Meta("boss_sid")
	said := r.ownerSaid()
	for i := len(said) - 1; i >= 0; i-- {
		if sid != "" && said[i].SID == sid {
			return said[i].Text
		}
	}
	return ""
}

// standingRecorder says who records a standing approval for the runner's actor: "owner", "owner (via boss)", or an
// error that refuses everyone else.
func (r *Runner) standingRecorder() (string, error) {
	actor := r.Env.Actor
	if (actor == "" || actor == "owner") && !r.Env.AgentSession {
		return "owner", nil
	}
	if actor != "" && actor != "owner" && r.Store.AgentRole(actor) == BossName {
		if r.OwnerWords == "" {
			return "", fmt.Errorf("%w: a standing approval is the owner's: the boss records one only with --owner-words 'EXACT WORDS' quoted from the owner", ErrRefused)
		}
		return "owner (via boss)", nil
	}
	who := actor
	if who == "" || who == "owner" {
		who = "this agent session"
	} else if role := r.Store.AgentRole(actor); role != "" {
		who = "the " + role + " (" + actor + ")"
	}
	return "", fmt.Errorf("%w: a standing approval is the owner's alone: %s may read one (hivemill goal show), never record, widen or renew one; ask the owner", ErrRefused, who)
}

// RecordStandingApproval stores the owner's standing approval of goal's tasks with the owner's words, and posts it to
// the owner. The tasks must be tasks of goal. A boss's record keeps the quoted owner words (--owner-words), which must
// match words, approve, name the goal and every task, and neither refuse nor defer.
func (r *Runner) RecordStandingApproval(goal string, tasks []string, words string) (StandingApproval, error) {
	by, err := r.standingRecorder()
	if err != nil {
		return StandingApproval{}, err
	}
	s, err := r.sq()
	if err != nil {
		return StandingApproval{}, err
	}
	goal = strings.ToUpper(strings.TrimSpace(goal))
	// the owner's words are stored, logged and alerted: scrubbed like every recorded owner prompt
	words = strings.TrimSpace(ScrubSecrets(words))
	if words == "" {
		return StandingApproval{}, fmt.Errorf("%w: a standing approval needs the owner's words verbatim (--words)", ErrRefused)
	}
	var status string
	if err := s.db.QueryRow(`SELECT COALESCE(status,'') FROM goals WHERE id=?`, goal).Scan(&status); errors.Is(err, sql.ErrNoRows) {
		return StandingApproval{}, fmt.Errorf("%w: no goal %s", ErrRefused, goal)
	} else if err != nil {
		return StandingApproval{}, err
	}
	if status == "done" || status == "cancelled" {
		return StandingApproval{}, fmt.Errorf("%w: %s is %s", ErrRefused, goal, status)
	}
	var ids []string
	snaps := map[string]string{} // task id: standingDigest of the task the owner approves
	for _, id := range tasks {
		id = strings.ToUpper(strings.TrimSpace(id))
		if id == "" || slices.Contains(ids, id) {
			continue
		}
		if !standingTaskRe.MatchString(id) {
			return StandingApproval{}, fmt.Errorf("%w: %q is not a task id", ErrRefused, id)
		}
		var taskGoal, taskStatus string
		err := s.db.QueryRow(`SELECT goal_id, status FROM tasks WHERE id=?`, id).Scan(&taskGoal, &taskStatus)
		if errors.Is(err, sql.ErrNoRows) {
			return StandingApproval{}, fmt.Errorf("%w: no task %s", ErrRefused, id)
		} else if err != nil {
			return StandingApproval{}, err
		}
		if !strings.EqualFold(taskGoal, goal) {
			return StandingApproval{}, fmt.Errorf("%w: %s is a task of %s, not %s", ErrRefused, id, taskGoal, goal)
		}
		if taskStatus == "done" || taskStatus == "cancelled" {
			return StandingApproval{}, fmt.Errorf("%w: %s is %s: a standing approval covers planned work", ErrRefused, id, taskStatus)
		}
		t, err := s.Task(id)
		if err != nil {
			return StandingApproval{}, err
		}
		snaps[id] = standingDigest(t)
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return StandingApproval{}, fmt.Errorf("%w: a standing approval lists the exact task ids (--tasks T-1,T-2)", ErrRefused)
	}
	if by != "owner" && r.OwnerApproved != nil {
		// the owner approved the boss's proposal of exactly this record in plain words (BindOwnerApproval): the record
		// keeps the owner's whole message
		words = strings.TrimSpace(ScrubSecrets(r.OwnerApproved.Message))
	} else if by != "owner" {
		// the boss never adds what the owner did not say: the quote approves, names the goal and every task
		if normWords(words) != normWords(ScrubSecrets(r.OwnerWords)) {
			return StandingApproval{}, fmt.Errorf("%w: --words must be the owner's quoted words (--owner-words)", ErrRefused)
		}
		// the whole of the owner's latest prompt, never a piece that leaves a "do not" behind or one the owner has
		// since taken back
		latest := r.latestOwnerPrompt()
		// The prompt recorder caps text by runes. At that boundary we cannot
		// prove the retained text includes every condition the owner wrote.
		if latest == "" || utf8.RuneCountInString(latest) >= ownerSaidMax || normWords(latest) != normWords(words) {
			return StandingApproval{}, fmt.Errorf("%w: a standing approval quotes the owner's latest message whole: ask the owner to say it in one message (\"approve G-NNN T-1,T-2\"), then quote all of it; or propose it (`hivemill ask add --action '...'`) and record the owner's plain answer", ErrRefused)
		}
		words = strings.TrimSpace(latest) // the record keeps what the owner typed, never the boss's copy
		if !standingApproveRe.MatchString(words) {
			return StandingApproval{}, fmt.Errorf("%w: the owner's words do not approve the chain plainly: the owner's message must be just \"approve G-NNN T-1 T-2\" (after at most \"yes\" or \"ok\"); or propose it (`hivemill ask add --action '...'`) and record the owner's plain answer", ErrRefused)
		}
		for _, id := range append([]string{goal}, ids...) {
			if !regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(id) + `\b`).MatchString(words) {
				return StandingApproval{}, fmt.Errorf("%w: the owner's words do not name %s", ErrRefused, id)
			}
		}
	}
	sa := StandingApproval{Goal: goal, Tasks: ids, OwnerWords: words, By: by, At: s.now()}
	tx, err := s.db.Begin()
	if err != nil {
		return StandingApproval{}, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO hm_standing_approvals(goal,tasks,owner_words,recorded_by,actor,recorded) VALUES(?,?,?,?,?,?)`,
		sa.Goal, strings.Join(sa.Tasks, ","), sa.OwnerWords, sa.By, r.actor(), sa.At)
	if err != nil {
		return StandingApproval{}, err
	}
	if sa.ID, err = res.LastInsertId(); err != nil {
		return StandingApproval{}, err
	}
	if _, err := tx.Exec(standingSnapshotSchema); err != nil {
		return StandingApproval{}, err
	}
	for _, id := range sa.Tasks {
		if _, err := tx.Exec(`INSERT INTO hm_standing_snapshots(approval,task,digest) VALUES(?,?,?)`, sa.ID, id, snaps[id]); err != nil {
			return StandingApproval{}, err
		}
	}
	detail := fmt.Sprintf("standing approval #%d %s by %s: %q", sa.ID, strings.Join(sa.Tasks, ","), sa.By, sa.OwnerWords)
	if _, err := tx.Exec("INSERT INTO events(ts,actor,entity,entity_id,action,detail) VALUES(?,?,'goal',?,'standing-approval',?)",
		sa.At, r.actor(), sa.Goal, detail); err != nil {
		return StandingApproval{}, err
	}
	if err := tx.Commit(); err != nil {
		return StandingApproval{}, err
	}
	e := Event{Data: map[string]any{"id": sa.ID, "goal": sa.Goal, "tasks": sa.Tasks, "by": sa.By, "owner_words": sa.OwnerWords}}
	if by != "owner" {
		e.Data["sha256"] = r.OwnerWordsSHA
	}
	_ = r.Log.Emit("goal.standing_approval", nil, e)
	// the owner sees every approval recorded in their name, as with other approvals
	r.ownerAlert("hivemill-standing-approval", fmt.Sprintf("standing approval #%d recorded for %s (%s) by %s: %q",
		sa.ID, sa.Goal, strings.Join(sa.Tasks, ","), sa.By, sa.OwnerWords))
	return sa, nil
}

const standingCols = `id, goal, tasks, owner_words, recorded_by, recorded`

func scanStanding(sc interface{ Scan(...any) error }) (StandingApproval, error) {
	var sa StandingApproval
	var tasks string
	if err := sc.Scan(&sa.ID, &sa.Goal, &tasks, &sa.OwnerWords, &sa.By, &sa.At); err != nil {
		return sa, err
	}
	sa.Tasks = strings.Split(tasks, ",")
	return sa, nil
}

// StandingApprovals lists the standing approvals of goal, oldest first.
func (s *SQLite) StandingApprovals(goal string) ([]StandingApproval, error) {
	rows, err := s.db.Query(`SELECT `+standingCols+` FROM hm_standing_approvals WHERE goal=? ORDER BY id`, strings.ToUpper(goal))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StandingApproval
	for rows.Next() {
		sa, err := scanStanding(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sa)
	}
	return out, rows.Err()
}

// StandingApprovalFor returns the newest standing approval that lists taskID while the task is still in the record's
// goal and that goal is open; nil when none does.
func (s *SQLite) StandingApprovalFor(taskID string) (*StandingApproval, error) {
	id := strings.ToUpper(strings.TrimSpace(taskID))
	if !standingTaskRe.MatchString(id) {
		return nil, nil
	}
	// the comma-wrapped list matches the exact id only: T-12 never matches T-123
	// a record applies only while the task is still a task of the record's goal and that goal is open
	row := s.db.QueryRow(`SELECT `+standingCols+` FROM hm_standing_approvals a WHERE ','||a.tasks||',' LIKE ?
		AND EXISTS (SELECT 1 FROM tasks t JOIN goals g ON g.id=t.goal_id WHERE t.id=? AND t.goal_id=a.goal
			AND COALESCE(g.status,'') NOT IN ('done','cancelled'))
		ORDER BY a.id DESC LIMIT 1`, "%,"+id+",%", id)
	sa, err := scanStanding(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &sa, nil
}

// standingCovers returns the standing approval that lets a T3 tier hold of task t merge, or nil when none does. It
// covers the tier hold only, never a T3 hard limit (Check still runs) and never a release: the task is on the owner's
// list, the judge said MERGE on head (verdict "pass"), the task's spec has a FILES: line, every file of the PR's own
// diff against its merge base (files, non-empty) is named on it and inside the spec's whole declared scope, and the
// task does not ask for a release ("release build N" stays the owner's own words).
func (r *Runner) standingCovers(t *Task, verdict string, files []string) *StandingApproval {
	if t == nil || verdict != "pass" || len(files) == 0 {
		return nil
	}
	if t.Kind == KindRelease || releaseOf(t.Title) != "" || releaseOf(t.Spec) != "" || releaseOf(t.Acceptance) != "" {
		return nil
	}
	sc := DeclaredScope(t)
	if len(sc.Files) == 0 || len(sc.Bad) > 0 || len(sc.OutOfScope(files)) > 0 {
		return nil
	}
	for _, f := range files {
		if !slices.ContainsFunc(sc.Files, func(e string) bool { return standingFileMatch(f, e) }) {
			return nil
		}
	}
	s, err := r.sq()
	if err != nil {
		return nil
	}
	sa, err := s.StandingApprovalFor(t.ID)
	if err != nil || sa == nil {
		return nil // an unreadable record holds the run for the owner
	}
	// the owner approved the task as it read then: a title, spec, acceptance or kind changed since (hivemill task
	// update), or a record without a snapshot, is the owner's to look at again
	var digest string
	if err := s.db.QueryRow(`SELECT digest FROM hm_standing_snapshots WHERE approval=? AND task=?`, sa.ID, t.ID).Scan(&digest); err != nil || digest != standingDigest(t) {
		return nil
	}
	return sa
}

// standingSnapshotSchema holds what each task of a standing approval read when the owner approved it.
const standingSnapshotSchema = `CREATE TABLE IF NOT EXISTS hm_standing_snapshots (approval INTEGER NOT NULL, task TEXT NOT NULL,
  digest TEXT NOT NULL, PRIMARY KEY(approval, task))`

// standingDigest is the hash of what the owner approves of a task: its title, spec, acceptance and kind.
func standingDigest(t *Task) string {
	h := sha256.New()
	for _, f := range []string{t.Title, t.Spec, t.Acceptance, t.Kind} {
		fmt.Fprintf(h, "%d:%s\x00", len(f), f)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// standingFileMatch is the strict FILES: match a standing approval needs: the entry is the path, or a glob whose `*`, `?`
// and `[...]` never cross a `/` (path.Match). A bare directory entry covers nothing, so the owner's approval never
// reaches further than the files and single-level globs the spec names.
func standingFileMatch(file, entry string) bool {
	if file == entry {
		return true
	}
	ok, err := path.Match(entry, file)
	return ok && err == nil
}

// standingApproved records that a standing approval lets the T3 run merge at head: the task event and run.approved
// name the record and quote the owner's words, and the owner is told it is cleared to merge, like other approvals.
// Once per head. The alert says "cleared", not "merged": the merge itself may fail or be confirmed on a later pass.
func (r *Runner) standingApproved(run *Run, head string, sa *StandingApproval) {
	detail := fmt.Sprintf("T3 tier hold approved by standing approval #%d (%s, %s) at %.12s: %q", sa.ID, sa.Goal, sa.By, head, sa.OwnerWords)
	if r.Store.LastEvent(run.Task, "run-approved") == detail {
		return
	}
	_ = r.Store.Event(r.actor(), "task", run.Task, "run-approved", detail)
	_ = r.Log.Emit("run.approved", run, Event{Data: map[string]any{"head": head, "pr": run.PRURL, "standing_approval": sa.ID,
		"goal": sa.Goal, "by": sa.By, "owner_words": sa.OwnerWords, "why": "standing approval: judge MERGE, diff inside FILES"}})
	r.ownerAlert("hivemill-standing-approval", fmt.Sprintf("%s is cleared to merge under your standing approval #%d of %s (%q): judge MERGE at %.12s, diff inside FILES; merging now. PR %s",
		run.Task, sa.ID, sa.Goal, sa.OwnerWords, head, run.PRURL))
}

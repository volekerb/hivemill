package hm

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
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

// standingNoRe finds owner words that refuse, defer, ask or set a condition: they never approve a chain, whatever else
// they say. Curly apostrophes are folded first (standingWords).
var standingNoRe = regexp.MustCompile(`(?i)\b(not|no|never|don'?t|do not|won'?t|wait|hold|stop|revoke[sd]?|cancel(?:led)?|reject(?:s|ed)?|decline[sd]?|deny|denied|later|until|unless|if|maybe|after|once i|before|but|except|excluding|exclude[sd]?|skip(?:ping)?|without|other than|apart from|leave out|leaving out)\b|n't\b|\?`)

// standingApproveRe is the explicit approval a boss-recorded standing approval needs: the owner's message opens with
// "approve" (after at most a "yes" or "ok"), so a question ("should I approve ...") or reported speech ("the planner
// wants me to approve ...") never counts; "merge" or "ship" alone may be a question about merging.
var standingApproveRe = regexp.MustCompile(`(?i)^\W*(?:(?:yes|ok|okay|sure)\b\W*)?approved?\b`)

// standingWords folds curly apostrophes and quotes, so "don’t" is read as "don't".
func standingWords(w string) string {
	return strings.NewReplacer("\u2019", "'", "\u2018", "'", "\u02bc", "'", "\uff07", "'").Replace(w)
}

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
	for _, id := range tasks {
		id = strings.ToUpper(strings.TrimSpace(id))
		if id == "" || slices.Contains(ids, id) {
			continue
		}
		if !standingTaskRe.MatchString(id) {
			return StandingApproval{}, fmt.Errorf("%w: %q is not a task id", ErrRefused, id)
		}
		var n int
		if err := s.db.QueryRow(`SELECT count(*) FROM tasks WHERE id=?`, id).Scan(&n); err != nil {
			return StandingApproval{}, err
		}
		if n == 0 {
			return StandingApproval{}, fmt.Errorf("%w: no task %s", ErrRefused, id)
		}
		t, err := s.Task(id)
		if err != nil {
			return StandingApproval{}, err
		}
		if !strings.EqualFold(t.Goal, goal) {
			return StandingApproval{}, fmt.Errorf("%w: %s is a task of %s, not %s", ErrRefused, id, t.Goal, goal)
		}
		if t.Status == "done" || t.Status == "cancelled" {
			return StandingApproval{}, fmt.Errorf("%w: %s is %s: a standing approval covers planned work", ErrRefused, id, t.Status)
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return StandingApproval{}, fmt.Errorf("%w: a standing approval lists the exact task ids (--tasks T-1,T-2)", ErrRefused)
	}
	if by != "owner" {
		// the boss never adds what the owner did not say: the quote approves, names the goal and every task
		if normWords(words) != normWords(ScrubSecrets(r.OwnerWords)) {
			return StandingApproval{}, fmt.Errorf("%w: --words must be the owner's quoted words (--owner-words)", ErrRefused)
		}
		// the whole of the owner's latest prompt, never a piece that leaves a "do not" behind or one the owner has
		// since taken back
		if latest := r.latestOwnerPrompt(); latest == "" || normWords(latest) != normWords(words) {
			return StandingApproval{}, fmt.Errorf("%w: a standing approval quotes the owner's latest message whole: ask the owner to say it in one message (\"approve G-NNN T-1,T-2\"), then quote all of it", ErrRefused)
		}
		if w := standingWords(words); !standingApproveRe.MatchString(w) || standingNoRe.MatchString(w) {
			return StandingApproval{}, fmt.Errorf("%w: the owner's words do not approve the chain plainly (an \"approve\" with no question, condition, refusal or delay)", ErrRefused)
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

// StandingApprovalFor returns the newest standing approval that lists taskID, nil when none does.
func (s *SQLite) StandingApprovalFor(taskID string) (*StandingApproval, error) {
	id := strings.ToUpper(strings.TrimSpace(taskID))
	if !standingTaskRe.MatchString(id) {
		return nil, nil
	}
	// the comma-wrapped list matches the exact id only: T-12 never matches T-123
	row := s.db.QueryRow(`SELECT `+standingCols+` FROM hm_standing_approvals WHERE ','||tasks||',' LIKE ? ORDER BY id DESC LIMIT 1`,
		"%,"+id+",%")
	sa, err := scanStanding(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &sa, nil
}

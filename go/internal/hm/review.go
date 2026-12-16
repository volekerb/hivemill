package hm

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"factory/go/internal/shlex"
)

// A project's review stage (`hivemill project review`): an optional command, such as a headless second reviewer, that
// the runner runs after the gate passed and before the judge starts, on the gated head, on the run's machine, in a
// fresh detached checkout of that head. It is one of the local CI jobs (localjob.go): detached, never inside a daemon
// pass, found again by a later pass or a restarted daemon, and killed at review_timeout_s. The command's environment holds HIVEMILL_PR (the PR number), HIVEMILL_PR_URL, HIVEMILL_HEAD,
// HIVEMILL_BASE and HIVEMILL_TASK. Its exit code decides:
//
//	0                    pass: the judge starts.
//	reviewChangesExit    changes requested: the output tail goes back to the worker as a judge REJECT does, and counts
//	                     against the same round limit (judge_rounds_max).
//	anything else        an infrastructure failure, and so is a run past review_timeout_s (the job ends with exit 124):
//	                     retried once with a new job, then the run is held with the gate-infrastructure reason.
//
// The result is recorded per head (Run.Review). A head that only merged the base branch in since a passing review
// carries it (mainMergeOnly, as an owner approval does); any other new head is reviewed anew. A project without a
// review command has no stage.

// reviewChangesExit is the exit code of a review command that asks for changes.
const reviewChangesExit = 10

// States of ReviewState.
const (
	reviewRunning = "running" // the job is queued or runs (the run shows as waiting on review)
	reviewPass    = "pass"
	reviewChanges = "changes"
	reviewInfra   = "infra" // two infrastructure failures: the run is held
)

// ReviewState is the review stage's record on one head (Run.Review).
type ReviewState struct {
	Head  string
	State string
	Since string // RFC 3339: when the command started
	Tries int    // infrastructure failures on this head
	Note  string `json:",omitempty"`
}

func (v *ReviewState) String() string {
	if v == nil {
		return ""
	}
	s := fmt.Sprintf("review %s on head %.12s", v.State, v.Head)
	if v.Since != "" {
		s += " since " + v.Since
	}
	return s
}

// hasReviewCmd reports whether the projects table has the review_cmd column.
func hasReviewCmd(db *sql.DB) (bool, error) {
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('projects') WHERE name='review_cmd'`).Scan(&n)
	return n > 0, err
}

// addReviewCmd adds projects.review_cmd (empty = no review stage) when it is missing.
func addReviewCmd(db *sql.DB) error {
	if ok, err := hasReviewCmd(db); err != nil || ok {
		return err
	}
	_, err := db.Exec(`ALTER TABLE projects ADD COLUMN review_cmd TEXT NOT NULL DEFAULT ''`)
	if err != nil && strings.Contains(err.Error(), "duplicate column") {
		return nil
	}
	return err
}

// readReviewCmd is the project's review command ("" when it has none, or the DB has no column for it yet).
func (r *Runner) readReviewCmd(project string) (string, error) {
	s, ok := r.Store.(*SQLite)
	if !ok || project == "" {
		return "", nil
	}
	if have, err := hasReviewCmd(s.db); err != nil || !have {
		return "", err
	}
	var cmd string
	if err := s.db.QueryRow(`SELECT review_cmd FROM projects WHERE id=?`, project).Scan(&cmd); errors.Is(err, sql.ErrNoRows) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return strings.TrimSpace(cmd), nil
}

// SetProjectReview sets the review command of an existing project (`hivemill project review`); an empty command
// removes the stage. Like the gate it is owner-reserved: an agent needs the owner's words. It emits
// project.review_changed with the old and new command.
func (r *Runner) SetProjectReview(project, cmd string) error {
	if r.OwnerWords == "" && (r.Env.AgentSession || (r.Env.Actor != "" && r.Env.Actor != "owner")) {
		return fmt.Errorf("%w: project review is the owner's: run it from the owner's shell, or from the boss with --owner-words 'EXACT WORDS'", ErrRefused)
	}
	cmd = strings.TrimSpace(cmd)
	if strings.Contains(cmd, "\n") {
		return fmt.Errorf("%w: the review command is one line", ErrRefused)
	}
	s, err := r.sq()
	if err != nil {
		return err
	}
	if err := addReviewCmd(s.db); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// write first, as SetProjectGate does: a read-then-write transaction fails at once when the daemon commits between
	if _, err := tx.Exec(`UPDATE projects SET review_cmd=review_cmd WHERE id=?`, project); err != nil {
		return err
	}
	var old string
	if err := tx.QueryRow(`SELECT review_cmd FROM projects WHERE id=?`, project).Scan(&old); errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: no project %s (`hivemill project add`)", ErrRefused, project)
	} else if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE projects SET review_cmd=? WHERE id=?`, cmd, project); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := r.Log.Emit("project.review_changed", nil, Event{Project: project, Data: map[string]any{"old": old, "new": cmd}}); err != nil {
		return fmt.Errorf("the review command of %s changed, but its event was not written: %w", project, err)
	}
	return nil
}

var prNumberRe = regexp.MustCompile(`/pull/(\d+)`)

// reviewStage makes sure run.Head has a passing review when the project has a review command. It reports whether the
// judge must not start now: the review job runs, failed, asked for changes or the run is held. It never waits.
func (r *Runner) reviewStage(run *Run) bool {
	if run.Eval {
		return false
	}
	cmd, err := r.readReviewCmd(run.Project)
	if err != nil {
		run.MergeHold = "the judge waits: cannot read the project's review command: " + firstLine(err.Error())
		return true
	}
	if cmd == "" {
		return false
	}
	head, rv := run.Head, run.Review
	if rv != nil && rv.State == reviewPass {
		if rv.Head == head {
			return false
		}
		// a head that only merged the base in carries the review, as it carries an owner approval (mainMergeOnly)
		if ok, _ := r.mainMergeOnly(run, rv.Head, head); ok {
			_ = r.Log.Emit("review.carried", run, Event{Data: map[string]any{"from": rv.Head, "head": head}})
			rv.Head = head
			return false
		}
	}
	if rv == nil || rv.Head != head || rv.State != reviewRunning {
		rv = &ReviewState{Head: head, State: reviewRunning, Since: nowISO()}
		run.Review = rv
	}
	if run.Flow == nil || run.Flow.State != FlowReview || run.Flow.Head != head {
		r.enterFlow(run, FlowReview, head) // shown by `run status` and the task list while the job runs
	}
	limit := time.Duration(cfgInt(r.Store, "review_timeout_s")) * time.Second
	pr := ""
	if m := prNumberRe.FindStringSubmatch(run.PRURL); m != nil {
		pr = m[1]
	}
	env := fmt.Sprintf("export HIVEMILL_PR=%s HIVEMILL_PR_URL=%s HIVEMILL_HEAD=%s HIVEMILL_BASE=%s HIVEMILL_TASK=%s; ",
		shlex.Quote(pr), shlex.Quote(run.PRURL), shlex.Quote(head), shlex.Quote(or(run.Base, "main")), shlex.Quote(run.Task))
	for {
		if r.stopTotalBudget(run) {
			return true
		}
		rc, text, done, err := r.reviewJob(run, head, env+cmd, limit)
		if !done {
			why := "waiting on review since " + rv.Since
			if err != nil { // the job's machine does not answer: nothing is known, so it is not counted
				why += " (" + firstLine(err.Error()) + ")"
			}
			run.MergeHold = why
			return true
		}
		if err == nil && rc == 0 {
			r.enterFlow(run, "", "")
			_ = r.Log.Emit("review.ran", run, Event{Data: map[string]any{"head": head, "rc": rc}})
			run.Review = &ReviewState{Head: head, State: reviewPass, Since: rv.Since}
			run.MergeHold = ""
			return false
		}
		r.enterFlow(run, "", "")
		_ = r.Log.Emit("review.ran", run, Event{Data: map[string]any{"head": head, "rc": rc}})
		if err == nil && rc == reviewChangesExit {
			return r.reviewChanges(run, head, text)
		}
		why := fmt.Sprintf("the review command exited %d (limit %ds): %s", rc, int(limit.Seconds()), firstLine(lastLines(text, 3)))
		if err != nil {
			why = "the review job failed: " + firstLine(err.Error())
		}
		rv.Tries++
		run.History = append(run.History, fmt.Sprintf("round %d: review infrastructure failure %d: %s", run.Round, rv.Tries, truncate(why, 300)))
		rv.Note = truncate(why, 300)
		if rv.Tries >= 2 {
			rv.State = reviewInfra
			r.gateHold(run, fmt.Sprintf("%s: the review command failed twice on head %.12s: %s", gateInfraFailure, head, firstLine(why)))
			return true
		}
		rv.Since = nowISO() // the one retry: a new job
		r.enterFlow(run, FlowReview, head)
	}
}

// reviewJob is one look at the review job of (run, head): it is made and queued when there is none, then every look
// moves the scheduler on. done is false while the job waits or runs (err then says a machine did not answer). With
// done, rc and the combined stdout and stderr of the command are its result, or err says why it gave none.
func (r *Runner) reviewJob(run *Run, head, cmd string, limit time.Duration) (rc int, text string, done bool, err error) {
	l := r.lock("localci", true)
	if l == nil {
		return 0, "", true, errors.New("cannot lock the local CI jobs")
	}
	defer l.Close()
	var job *ciJob
	for _, j := range r.ciJobs() {
		switch {
		case j.Task != run.Task || !j.Review:
		case j.unresolvedStart():
			return 0, "", false, j.startPending()
		case j.Head != head || j.Dropped || j.StartFailed:
			r.dropCIJob(j) // another head's job has no use any more
		default:
			job = j
		}
	}
	if job == nil {
		logdir := r.logDir(run)
		_ = os.MkdirAll(logdir, 0o700)
		job = r.newCIJob(run, head, cmd, limit, logdir)
		job.Review = true
		job.Dir = filepath.Join(logdir, "review-"+fmt.Sprintf("%.12s", head))
		if run.cloned() {
			job.Checkout = path.Join(remoteBase(job.RemoteHome), "gate", job.key())
			job.RDir = job.Checkout + ".job"
		}
		r.jobPlace(job, nil).git(job.Clone, "fetch", "-q", "origin", run.Branch)
		if err := r.saveCIJob(job); err != nil {
			return 0, "", true, err
		}
	}
	if err := r.scheduleCIJobs()[job.key()]; err != nil {
		if errors.Is(err, errLocalCIMachine) {
			return 0, "", false, err
		}
		r.forgetCIJob(job) // its owner has read why
		return 0, "", true, err
	}
	for _, j := range r.ciJobs() {
		if j.key() != job.key() {
			continue
		}
		st, code, err := r.ciJobState(j)
		switch {
		case err != nil:
			return 0, "", false, err
		case st == jobFailed:
			r.forgetCIJob(j)
			return 0, "", true, errors.New(j.Failed)
		case st != jobDone:
			return 0, "", false, nil
		}
		var b []byte
		if j.Machine == "" {
			b, err = os.ReadFile(filepath.Join(j.Dir, "gate-cmd.log"))
		} else if b, err = r.jobPlace(j, nil).read(path.Join(j.RDir, "log")); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return 0, "", false, fmt.Errorf("%w: %w", errLocalCIMachine, err)
		}
		text = strings.ReplaceAll(string(b), j.Checkout, "<checkout>")
		_ = writeScrubbedLog(filepath.Join(r.logDir(run), "review.log"), []byte(text))
		r.dropCIJob(j)
		return code, ScrubSecrets(text), true, nil
	}
	return 0, "", true, errors.New("the review job record is gone")
}

// reviewChanges sends the review's output tail back to the worker, as a judge REJECT does, and counts the round
// against judge_rounds_max.
func (r *Runner) reviewChanges(run *Run, head, text string) bool {
	tail := truncate(strings.TrimSpace(lastLines(text, 60)), 6000)
	run.Review = &ReviewState{Head: head, State: reviewChanges, Since: run.Review.Since, Note: truncate(tail, 300)}
	run.JudgeRounds++
	run.History = append(run.History, fmt.Sprintf("round %d: review changes requested: %s", run.Round, truncate(tail, 300)))
	if run.JudgeRounds >= cfgInt(r.Store, "judge_rounds_max") {
		r.fail(run, fmt.Sprintf("review changes requested x%d: %s", run.JudgeRounds, truncate(tail, 300)))
		return true
	}
	r.resumeAs(run, "judge", "The outside review asked for changes. Fix these, then "+pushAndStop+". Its output:\n"+tail)
	run.IdleNudges = 0
	return true
}

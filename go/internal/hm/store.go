// Package hm is the Option B core: one Claude Code session per task, a Stop-hook gate, a fresh judge and a
// mechanical merge (docs/option-b-runner.md). Every SQL statement lives in this file, behind Store.
package hm

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // CGO-free driver, the same one the rest of go/ uses
)

// Task is the part of a factory task row the runner reads.
type Task struct {
	ID, Goal, Team, Title, Spec, Acceptance, Role, Status, DependsOn, Branch, Worktree, PRURL, Tier string
	Project, RepoPath, GHRepo, Base                                                                 string
	Priority                                                                                        sql.NullInt64
	Kind                                                                                            string // KindRelease, or "" for a coding task
}

// Run is the runner's record of one task. It is stored as JSON in hm_runs so new fields need no migration.
type Run struct {
	LastGuardText                                             string        `json:",omitempty"` // normalized denial hash for fallback-to-transcript reconciliation
	LastGuardBlock                                            string        `json:",omitempty"` // identity of the last handled guard denial
	GuardBlocks                                               int           `json:",omitempty"` // distinct denials, separate from judge rounds
	TierApproved                                              string        `json:",omitempty"` // head whose tier hold the owner approved
	TierApproval                                              *HeldApproval `json:",omitempty"` // the approval behind TierApproved
	JudgeApproval                                             *HeldApproval `json:",omitempty"` // the newest approval of a judge HOLD
	HeldAnswer                                                int64         `json:",omitempty"` // last durably claimed corrective answer
	HeldApproval                                              *HeldApproval `json:",omitempty"` // the owner's approval of a T3 hard-limit hold
	OwnerMerge                                                string        `json:",omitempty"` // the owner's words of `hivemill merge T --owner-words`, or bossMergePrefix and the boss's reason of a boss merge
	HeldAt                                                    string        `json:",omitempty"` // when the current hold began
	Handoff                                                   string        `json:",omitempty"` // head a held keep-draft run waits to have released
	Released                                                  string        `json:",omitempty"` // head `run handoff` released
	ReleasedTaskDigest                                        string        `json:",omitempty"` // task contract checked by the outside reviewer
	Task, Goal, Project, Repo, Base, Worktree, Branch, Agent  string
	Continues                                                 string // lower-case id of the re-filed task whose branch it pushes
	Judges                                                    []string
	State                                                     string // working | gated | judging | judged | merging | merged | failed | reverted | cancelled
	Round, GateBlocks, GateBlocksTotal, JudgeRounds, CIRounds int
	JudgeBlocks, Refreshes, RerunFailures, NotRunReturns      int
	Risky                                                     bool
	RiskWhy, Model, Effort, Tier                              string
	Head, JudgeHead, PRURL, MergeSHA, MergeHold               string
	Dispatched, Gated, Merged, Ended                          string
	Outcome, FailReason, Kind, RevertedBy, GoalCheck          string
	Criteria, Proven, Manual, FindingsTotal, FindingsFixed    int
	IdleSince                                                 string
	Resumes                                                   int
	RoundStart                                                string // when the current round began (review evidence must be newer)
	IdleNudges                                                int
	Verdicts                                                  []Verdict
	HoldReasons                                               []string `json:",omitempty"` // every reason of the judge HOLD in MergeHold, whole (JudgeHoldReasons)
	History                                                   []string
	LastGate                                                  *GateRecord
	// Eval runs (eval.go) measure the review layers on a prepared branch and are never merged.
	Eval             bool
	EvalMode, CINote string
	SpecDefectHead   string `json:",omitempty"` // commit for the diagnostic, checked before classifying a later failure
	SpecDefect       string `json:",omitempty"` // trusted classification from the latest decided gate, not proof output
	FailKind         string `json:",omitempty"` // reason_kind of the last fail (spec_defect), set only by fail
	LastBlock        string // the problems of the last gate block, to tell progress from a repeated block
	BlockStops       int    // gate stops blocked in this round, progress or not (hard limit 3x gate_max_blocks)
	WorkflowAgents   int    `json:",omitempty"` // agent cap of the workflow request in the first prompt; 0 = no request
	Machine          string `json:",omitempty"` // hc machine of the task session ("" = the local core); resumes go there too
	// Projects with ci_gate none (cigate.go): the mode at dispatch, the last gate_cmd result and the one commented.
	CINone   bool     `json:",omitempty"`
	LocalCI  *LocalCI `json:",omitempty"`
	CIPosted string   `json:",omitempty"`
	CI       *CIWait  `json:",omitempty"` // the wait for the gated head's checks (ciwait.go)
	// the PR flow controller (prflow.go): the flow state, what it re-ran, and a merge that rode the train
	Flow       *FlowState   `json:",omitempty"`
	Review     *ReviewState `json:",omitempty"` // the project's review stage on the gated head (review.go)
	Rerun      *RerunState  `json:",omitempty"`
	Rode       bool         `json:",omitempty"`
	Car        *trainCar    `json:",omitempty"` // a merge asked of gh and not yet on the train
	mergeStage string       // set by Merge for the flow state of this step
	prRead     bool         // PR read attempted this pass, including failures
	pr         *PR          // the PR as read in this pass, for status.json
	// T3 auto-merge (merge.go)
	Guarded    string `json:",omitempty"` // head and limits of the last merge.guarded event
	Noted      string `json:",omitempty"` // head and notes of the last merge.note events (merge_note.go)
	Unattended bool   `json:",omitempty"` // the runner merges this T3 run without the owner
	// clone mode (clonemachine.go): Worktree is then a path on Machine, and Mirror this machine's clone of the task
	Mirror, RemoteHome string `json:",omitempty"`
	RemoteDone         bool   `json:",omitempty"` // the remote worktree was removed, or kept for the clean's attic
	RemoteGone         bool   `json:",omitempty"` // the remote worktree is known to be off the machine
	// working time limit (worktime.go), per round: the highest run.long_working percent sent, the one resume, and the
	// last time the worker was seen disconnected past the limit (it moves the deadline)
	LongPct           int    `json:",omitempty"`
	LongResumed       string `json:",omitempty"`
	LongOutage        string `json:",omitempty"`
	HookStarted       string `json:",omitempty"` // when the gate hook that has not returned yet began (idleWatch)
	RescuedHead       string `json:",omitempty"` // the PR head last taken to evaluation without a gate pass
	BlockHead         string `json:",omitempty"` // the head the gate last blocked: followPushedHead leaves it
	Diverged          string `json:",omitempty"` // why a working run's worktree does not hold its new PR head
	RejectedHead      string `json:",omitempty"` // the head of the judge REJECT the session works on (rejudge.go)
	RejectedText      string `json:",omitempty"` // digest of the PR title and body at that REJECT
	RejectedTree      string `json:",omitempty"` // digest of the worktree status at that REJECT (untracked files it already had)
	BackgroundUnknown string `json:",omitempty"` // first incomplete background activity observation
	HeldStop          bool   `json:",omitempty"` // run stop ended a run held for the owner: task retry holds it again (restoreStoppedHold), never starts a session
	RepairPending     bool   `json:",omitempty"` // a salvaged run waits for an explicit owner retry, never automatic dispatch
	NotStarted        string `json:",omitempty"` // why no session started (a failed credential check): the run is requeued
	PriorFail         string `json:",omitempty"` // the failure this run retries, kept for the brief if it does not start
	Unsent            string `json:",omitempty"` // a resume message no session got: the brief of the run after a NotStarted one carries it
	BudgetWarnPct     int    `json:",omitempty"` // the highest budget_warn_pct the task session was told of in this run (budgetWarn)
}

// Session is one Claude session of a run (task, judge).
type Session struct {
	SID, Task, Role, Agent, Model, Effort, Started string
}

// Store is everything the runner keeps or reads. The SQLite implementation shares the factory DB; a Postgres one
// would implement the same methods (every timestamp is ISO-8601 with an offset, every id is a string).
type Store interface {
	Task(id string) (*Task, error)
	ReadyTasks(projects []string) ([]Task, error)
	TaskStatus(id, status, waits string) error
	TaskState(id string) (status, updated string, err error)
	TaskPR(id, prURL, tier string) error
	TaskClone(id, worktree, branch string) error
	NewTask(goal, title, spec, acceptance string) (string, error)
	TaskByTitle(goal, title string) (string, error)
	GoalOpenTasks(goal string) (int, string, error)
	DoneTasks() (map[string]bool, error)
	Goal(id string) (*Goal, error)
	FactoryCfg(key string) string
	FactoryCfgErr(key string) (string, error)
	Cfg(key string) string
	CfgErr(key string) (string, error)
	SetCfg(key, value string) error
	Meta(key string) string
	SetMeta(key, value string) error
	AlertFeed(kind, ref, link string) error
	CloseAlert(kind, ref string) error
	AgentLive(name, role, task, goal, team, model, sid, cwd, args string) error
	AgentEnded(name string) error
	AgentSession(name, sid string) error
	AgentRole(name string) string
	OldPipelineLive(task string) ([]string, error)
	Verdict(task, prURL, head, verdict, summary, author string) error
	LaneVerdict(task, head string) (string, bool, error)
	Event(actor, entity, entityID, action string, detail any) error
	LastEvent(task, action string) string
	Run(task string) (*Run, error)
	PutRun(r *Run) error
	Runs() ([]Run, error)
	AddSession(s Session) error
	Sessions(task string) ([]Session, error)
	ProjectIDs() ([]string, error)
	RedMain(slug string) (map[string]any, bool)
	SetRedMain(slug string, st map[string]any) error
	SetRedMainFix(slug, task string) error
	Close() error
}

// SQLite is the Store on the factory DB (WAL), plus the hm_* tables this package owns.
type SQLite struct {
	db  *sql.DB
	Now func() time.Time

	refileMu  sync.Mutex // refiled's last answer (obs_summary.go)
	refileSet map[string]bool
	refileFP  [4]int64
	refileAt  time.Time
}

const schema = `
CREATE TABLE IF NOT EXISTS hm_config (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS hm_run_history (task TEXT NOT NULL, dispatched TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY(task,dispatched));
CREATE TABLE IF NOT EXISTS hm_runs (task TEXT PRIMARY KEY, state TEXT NOT NULL, data TEXT NOT NULL, updated TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS hm_sessions (sid TEXT PRIMARY KEY, task TEXT NOT NULL, role TEXT NOT NULL, agent TEXT, model TEXT,
  effort TEXT, started TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS hm_sessions_task ON hm_sessions(task);
CREATE TABLE IF NOT EXISTS hm_project (id TEXT PRIMARY KEY, sensitive_paths TEXT NOT NULL DEFAULT '',
  tier_rules TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS hm_asks (id INTEGER PRIMARY KEY AUTOINCREMENT, ref TEXT NOT NULL DEFAULT '', project TEXT NOT NULL DEFAULT '',
  goal TEXT NOT NULL DEFAULT '', task TEXT NOT NULL DEFAULT '', question TEXT NOT NULL, asked_by TEXT NOT NULL, asked TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'open', answer TEXT NOT NULL DEFAULT '', answered_by TEXT NOT NULL DEFAULT '', answered TEXT NOT NULL DEFAULT '',
  approved_head TEXT NOT NULL DEFAULT '', action TEXT NOT NULL DEFAULT '', to_role TEXT NOT NULL DEFAULT 'owner', owner_item INTEGER NOT NULL DEFAULT 0,
  action_ran TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS hm_asks_status ON hm_asks(status);
CREATE INDEX IF NOT EXISTS hm_asks_task ON hm_asks(task, status);
CREATE TABLE IF NOT EXISTS planner_work (id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL, ref TEXT NOT NULL,
  opened TEXT NOT NULL, delivered TEXT, attempts INTEGER NOT NULL DEFAULT 0, closed TEXT, close_reason TEXT);
CREATE UNIQUE INDEX IF NOT EXISTS planner_work_open ON planner_work(kind, ref) WHERE closed IS NULL;
CREATE TABLE IF NOT EXISTS hm_refile (task TEXT PRIMARY KEY, refile_of TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS hm_release (task TEXT PRIMARY KEY, state TEXT NOT NULL DEFAULT '', result TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS hm_release_project (project TEXT PRIMARY KEY, cmd TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS hm_standing_approvals (id INTEGER PRIMARY KEY AUTOINCREMENT, goal TEXT NOT NULL, tasks TEXT NOT NULL,
  owner_words TEXT NOT NULL, recorded_by TEXT NOT NULL, actor TEXT NOT NULL, recorded TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS hm_standing_approvals_goal ON hm_standing_approvals(goal);
CREATE TABLE IF NOT EXISTS hm_task_budget (task TEXT PRIMARY KEY, usd REAL NOT NULL, owner_words TEXT NOT NULL,
  recorded_by TEXT NOT NULL, recorded TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS hm_boss_work (id INTEGER PRIMARY KEY AUTOINCREMENT, ref TEXT NOT NULL, opened TEXT NOT NULL,
  wake TEXT NOT NULL DEFAULT '', delivered TEXT, attempts INTEGER NOT NULL DEFAULT 0, acked TEXT, closed TEXT);
CREATE UNIQUE INDEX IF NOT EXISTS hm_boss_work_open ON hm_boss_work(ref) WHERE closed IS NULL;
CREATE TABLE IF NOT EXISTS hm_boss_gate_retry (task TEXT NOT NULL, head TEXT NOT NULL, reason TEXT NOT NULL,
  recorded TEXT NOT NULL, PRIMARY KEY(task,head));
`

// sqliteTestPragmas are extra pragmas for every connection OpenSQLite and CreateSQLite open. Production leaves it
// empty; the package tests set synchronous(OFF) so that a DB fixture under a disk TMPDIR costs no fsync.
var sqliteTestPragmas []string

// OpenSQLite opens an existing factory DB read-write (never creates one) and makes sure the hm_* tables exist.
func OpenSQLite(path string) (*SQLite, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("cannot open database %s: %w", path, err)
	}
	q := url.Values{}
	q.Set("mode", "rw")
	q.Add("_pragma", "busy_timeout(30000)")
	q.Add("_pragma", "journal_mode(WAL)")
	for _, p := range sqliteTestPragmas {
		q.Add("_pragma", p)
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}).String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("cannot create the hm tables in %s: %w", path, err)
	}
	if err := addCIGate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("cannot add projects.ci_gate in %s: %w", path, err)
	}
	if err := addPRGateCmd(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("cannot add projects.pr_gate_cmd in %s: %w", path, err)
	}
	if err := addAskApprovedHead(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("cannot add hm_asks.approved_head in %s: %w", path, err)
	}
	if err := addAskAction(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("cannot add hm_asks.action in %s: %w", path, err)
	}
	if err := addAskRoute(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("cannot add hm_asks.to_role in %s: %w", path, err)
	}
	if err := addAskActionRan(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("cannot add hm_asks.action_ran in %s: %w", path, err)
	}
	if err := addGoalTokenLimit(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("cannot add goals.token_limit in %s: %w", path, err)
	}
	if err := closeSentPlannerWork(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("cannot close the sent planner work in %s: %w", path, err)
	}
	return &SQLite{db: db, Now: time.Now}, nil
}

// closeSentPlannerWork closes, once per DB, the open event rows of code that did not record delivery. That code opened an
// event row only after typing it, so the planner has them already. Level rows stay: the next pass sends or clears them.
func closeSentPlannerWork(db *sql.DB) error {
	const mark = "meta:planner_sent_closed"
	var done int
	if err := db.QueryRow(`SELECT COUNT(*) FROM hm_config WHERE key=?`, mark).Scan(&done); err != nil || done > 0 {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT OR IGNORE INTO hm_config(key,value) VALUES(?,'1')`, mark)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err // another process did it first
	}
	args := []any{time.Now().Format("2006-01-02T15:04:05-07:00")}
	for kind := range plannerLevelKinds {
		args = append(args, kind)
	}
	if _, err := tx.Exec(`UPDATE planner_work SET closed=?, close_reason='sent_before_upgrade'
		WHERE closed IS NULL AND delivered IS NULL AND attempts=0 AND kind NOT IN (?`+
		strings.Repeat(",?", len(plannerLevelKinds)-1)+`)`, args...); err != nil {
		return err
	}
	return tx.Commit()
}

// addCIGate adds projects.ci_gate (” = the factory's judge_ci_gate) to a factory DB that has the table without it.
func addCIGate(db *sql.DB) error {
	var cols, have int
	const q = `SELECT COUNT(*), COALESCE(SUM(name='ci_gate'),0) FROM pragma_table_info('projects')`
	if err := db.QueryRow(q).Scan(&cols, &have); err != nil || cols == 0 || have > 0 {
		return err
	}
	_, err := db.Exec(`ALTER TABLE projects ADD COLUMN ci_gate TEXT NOT NULL DEFAULT ''`)
	if err != nil && strings.Contains(err.Error(), "duplicate column") {
		return nil // another process added it first
	}
	return err
}

// addAskApprovedHead adds hm_asks.approved_head to a DB that has the table without it. Answers recorded before have
// none, so they approve no held run: the hold waits for the owner again.
func addAskApprovedHead(db *sql.DB) error {
	var cols, have int
	const q = `SELECT COUNT(*), COALESCE(SUM(name='approved_head'),0) FROM pragma_table_info('hm_asks')`
	if err := db.QueryRow(q).Scan(&cols, &have); err != nil || cols == 0 || have > 0 {
		return err
	}
	_, err := db.Exec(`ALTER TABLE hm_asks ADD COLUMN approved_head TEXT NOT NULL DEFAULT ''`)
	if err != nil && strings.Contains(err.Error(), "duplicate column") {
		return nil
	}
	return err
}

// addAskAction adds hm_asks.action to a DB that has the table without it: questions asked before carry no action.
func addAskAction(db *sql.DB) error {
	var cols, have int
	const q = `SELECT COUNT(*), COALESCE(SUM(name='action'),0) FROM pragma_table_info('hm_asks')`
	if err := db.QueryRow(q).Scan(&cols, &have); err != nil || cols == 0 || have > 0 {
		return err
	}
	_, err := db.Exec(`ALTER TABLE hm_asks ADD COLUMN action TEXT NOT NULL DEFAULT ''`)
	if err != nil && strings.Contains(err.Error(), "duplicate column") {
		return nil
	}
	return err
}

// addAskActionRan adds hm_asks.action_ran to a DB that has the table without it: no answer before it has the marker.
func addAskActionRan(db *sql.DB) error {
	var cols, have int
	const q = `SELECT COUNT(*), COALESCE(SUM(name='action_ran'),0) FROM pragma_table_info('hm_asks')`
	if err := db.QueryRow(q).Scan(&cols, &have); err != nil || cols == 0 || have > 0 {
		return err
	}
	_, err := db.Exec(`ALTER TABLE hm_asks ADD COLUMN action_ran TEXT NOT NULL DEFAULT ''`)
	if err != nil && strings.Contains(err.Error(), "duplicate column") {
		return nil
	}
	return err
}

// addAskRoute adds hm_asks.to_role and owner_item to a DB that has the table without them: questions asked before are
// addressed to the owner, as they were.
func addAskRoute(db *sql.DB) error {
	var cols, have int
	const q = `SELECT COUNT(*), COALESCE(SUM(name='to_role'),0) FROM pragma_table_info('hm_asks')`
	if err := db.QueryRow(q).Scan(&cols, &have); err != nil || cols == 0 || have > 0 {
		return err
	}
	for _, stmt := range []string{`ALTER TABLE hm_asks ADD COLUMN to_role TEXT NOT NULL DEFAULT 'owner'`,
		`ALTER TABLE hm_asks ADD COLUMN owner_item INTEGER NOT NULL DEFAULT 0`} {
		if _, err := db.Exec(stmt); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return err
		}
	}
	return nil
}

// addPRGateCmd adds projects.pr_gate_cmd (empty = PR heads run gate_cmd) to a factory DB that has the table without it.
func addPRGateCmd(db *sql.DB) error {
	var cols, have int
	const q = `SELECT COUNT(*), COALESCE(SUM(name='pr_gate_cmd'),0) FROM pragma_table_info('projects')`
	if err := db.QueryRow(q).Scan(&cols, &have); err != nil || cols == 0 || have > 0 {
		return err
	}
	_, err := db.Exec(`ALTER TABLE projects ADD COLUMN pr_gate_cmd TEXT NOT NULL DEFAULT ''`)
	if err != nil && strings.Contains(err.Error(), "duplicate column") {
		return nil
	}
	return err
}

func (s *SQLite) Close() error { return s.db.Close() }

func (s *SQLite) now() string { return s.Now().Format("2006-01-02T15:04:05-07:00") }

const taskCols = `t.id, t.goal_id, COALESCE(t.team_id,''), t.title, COALESCE(t.spec,''), COALESCE(t.acceptance,''), t.role, t.status,
 t.depends_on, COALESCE(t.branch,''), COALESCE(t.worktree,''), COALESCE(t.pr_url,''), COALESCE(t.tier,''), COALESCE(g.project_id,''),
 COALESCE(p.repo_path,''), COALESCE(p.gh_repo,''), COALESCE(p.base_branch,'main'), t.priority,
 COALESCE((SELECT 'release' FROM hm_release hr WHERE hr.task=t.id),'')`

func scanTask(sc interface{ Scan(...any) error }) (*Task, error) {
	var t Task
	err := sc.Scan(&t.ID, &t.Goal, &t.Team, &t.Title, &t.Spec, &t.Acceptance, &t.Role, &t.Status, &t.DependsOn, &t.Branch,
		&t.Worktree, &t.PRURL, &t.Tier, &t.Project, &t.RepoPath, &t.GHRepo, &t.Base, &t.Priority, &t.Kind)
	return &t, err
}

func (s *SQLite) Task(id string) (*Task, error) {
	t, err := scanTask(s.db.QueryRow(`SELECT `+taskCols+` FROM tasks t JOIN goals g ON g.id=t.goal_id
		LEFT JOIN projects p ON p.id=g.project_id WHERE t.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("no task %s", id)
	}
	return t, err
}

// ReadyTasks lists todo coder tasks of active goals in the given projects, in lead-less dispatch order.
func (s *SQLite) ReadyTasks(projects []string) ([]Task, error) {
	if len(projects) == 0 {
		return nil, nil
	}
	args := make([]any, len(projects))
	for i, p := range projects {
		args[i] = p
	}
	rows, err := s.db.Query(`SELECT `+taskCols+` FROM tasks t JOIN goals g ON g.id=t.goal_id LEFT JOIN projects p ON p.id=g.project_id
		WHERE t.status='todo' AND t.role='coder' AND g.status='active' AND g.project_id IN (?`+strings.Repeat(",?", len(projects)-1)+`)
		ORDER BY COALESCE(g.priority, 2), t.priority IS NULL, t.priority, t.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

func (s *SQLite) DoneTasks() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT id FROM tasks WHERE status='done'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

func (s *SQLite) TaskStatus(id, status, waits string) error {
	if waits != "" {
		_, err := s.db.Exec(`UPDATE tasks SET status=?, waits=?, updated=? WHERE id=?`, status, waits, s.now(), id)
		return err
	}
	_, err := s.db.Exec(`UPDATE tasks SET status=?, updated=? WHERE id=?`, status, s.now(), id)
	return err
}

// TaskState is a task's status and the time of its last change.
func (s *SQLite) TaskState(id string) (status, updated string, err error) {
	err = s.db.QueryRow(`SELECT status, updated FROM tasks WHERE id=?`, id).Scan(&status, &updated)
	return status, updated, err
}

func (s *SQLite) TaskPR(id, prURL, tier string) error {
	_, err := s.db.Exec(`UPDATE tasks SET pr_url=?, tier=CASE WHEN ?='' THEN tier ELSE ? END, updated=? WHERE id=?`,
		prURL, tier, tier, s.now(), id)
	return err
}

func (s *SQLite) TaskClone(id, worktree, branch string) error {
	_, err := s.db.Exec(`UPDATE tasks SET worktree=?, branch=?, updated=? WHERE id=?`, worktree, branch, s.now(), id)
	return err
}

// NewTask files a coder task in `goal` with the next free T-NNNN id.
func (s *SQLite) NewTask(goal, title, spec, acceptance string) (string, error) {
	var max sql.NullInt64
	if err := s.db.QueryRow(`SELECT MAX(CAST(substr(id, 3) AS INTEGER)) FROM tasks WHERE id LIKE 'T-%'`).Scan(&max); err != nil {
		return "", err
	}
	id := fmt.Sprintf("T-%04d", max.Int64+1)
	_, err := s.db.Exec(`INSERT INTO tasks(id,goal_id,title,spec,acceptance,role,depends_on,created,updated,priority)
		VALUES(?,?,?,?,?,'coder','[]',?,?,1)`, id, goal, title, spec, acceptance, s.now(), s.now())
	return id, err
}

func (s *SQLite) GoalOpenTasks(goal string) (int, string, error) {
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM tasks WHERE goal_id=? AND status NOT IN ('done','cancelled')`, goal).Scan(&n); err != nil {
		return 0, "", err
	}
	var crit sql.NullString
	_ = s.db.QueryRow(`SELECT success_criteria FROM goals WHERE id=?`, goal).Scan(&crit)
	return n, crit.String, nil
}

// FactoryCfg reads a key of the factory's own config table ("" when unset).
func (s *SQLite) FactoryCfg(key string) string {
	v, _ := s.FactoryCfgErr(key)
	return v
}

// FactoryCfgErr is FactoryCfg for a caller that must not take a failed read for an unset key.
func (s *SQLite) FactoryCfgErr(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM config WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// Cfg reads an hm_config key, falling back to Defaults.
func (s *SQLite) Cfg(key string) string {
	var v string
	if err := s.db.QueryRow(`SELECT value FROM hm_config WHERE key=?`, key).Scan(&v); err == nil {
		return v
	}
	return Defaults[key]
}

// CfgStored is the value set for key, without the default.
func (s *SQLite) CfgStored(key string) (string, bool) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM hm_config WHERE key=?`, key).Scan(&v)
	return v, err == nil
}

// CfgErr is Cfg for a gate that must fail closed: only a missing row falls back to Defaults, a read error is returned.
func (s *SQLite) CfgErr(key string) (string, error) {
	var v string
	switch err := s.db.QueryRow(`SELECT value FROM hm_config WHERE key=?`, key).Scan(&v); {
	case errors.Is(err, sql.ErrNoRows):
		return Defaults[key], nil
	case err != nil:
		return "", err
	}
	return v, nil
}

func (s *SQLite) SetCfg(key, value string) error {
	if modeKey(key) { // machine_<name>_mode: one key per session machine (docs/machines.md)
		if value != modeShared && value != modeClone {
			return fmt.Errorf("%s must be %s or %s", key, modeShared, modeClone)
		}
	} else if id, ok := channelKey(key); ok { // project.<id>.channel: one key per project
		if value != ChannelEdge && value != ChannelStable {
			return fmt.Errorf("%s must be %s or %s", key, ChannelEdge, ChannelStable)
		}
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM projects WHERE id=?`, id).Scan(&n); err != nil {
			return err
		} else if n == 0 {
			return fmt.Errorf("%s: no project %q", key, id)
		}
	} else if _, ok := Defaults[key]; !ok && !machineLabelCfg(key) {
		return fmt.Errorf("unknown key %s; known: %s", key, strings.Join(DefaultKeys(), ", "))
	}
	if key == "model" || key == "risk_model" || key == "planner_model" || key == "boss_model" {
		if err := CheckModel(value); err != nil {
			return err
		}
	}
	if key == totalBudgetKey {
		if _, err := parseTotalBudget(value); err != nil {
			return err
		}
	}
	if err := checkDailyUsageCfg(key, value); err != nil {
		return err
	}
	if err := checkRiskTierCfg(key, value); err != nil {
		return err
	}
	if err := checkWorkflowCfg(key, value); err != nil {
		return err
	}
	if err := checkGoalCfg(key, value); err != nil {
		return err
	}
	if err := checkHerdrCfg(key, value); err != nil {
		return err
	}
	if err := checkBossWakeCfg(key, value); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO hm_config(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// AgentLive writes the agents row of a runner session (role task or task-judge) with its session id.
func (s *SQLite) AgentLive(name, role, task, goal, team, model, sid, cwd, args string) error {
	_, err := s.db.Exec(`INSERT INTO agents(name,role,goal_id,team_id,task_id,status,pane_id,model,session_id,cwd,spawn_args,started,org)
		VALUES(?,?,?,NULLIF(?,''),?,'live',?,?,?,?,?,?,'claude') ON CONFLICT(name) DO UPDATE SET role=excluded.role, status='live',
		pane_id=excluded.pane_id, model=excluded.model, session_id=excluded.session_id, cwd=excluded.cwd, spawn_args=excluded.spawn_args,
		started=excluded.started, ended=NULL, summary=NULL`, name, role, goal, team, task, name, model, sid, cwd, args, s.now())
	return err
}

func (s *SQLite) AgentEnded(name string) error {
	_, err := s.db.Exec(`UPDATE agents SET status='exited', ended=? WHERE name=? AND status='live'`, s.now(), name)
	return err
}

func (s *SQLite) AgentSession(name, sid string) error {
	_, err := s.db.Exec(`UPDATE agents SET session_id=? WHERE name=?`, sid, name)
	return err
}

func (s *SQLite) AgentRole(name string) string {
	var r string
	_ = s.db.QueryRow(`SELECT role FROM agents WHERE name=?`, name).Scan(&r)
	return r
}

// OldPipelineLive names live agents of the old pipeline on a task (the runner refuses to start next to them).
func (s *SQLite) OldPipelineLive(task string) ([]string, error) {
	rows, err := s.db.Query(`SELECT name FROM agents WHERE task_id=? AND status IN ('live','starting','queued')
		AND role NOT IN ('task','task-judge')`, task)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// Verdict records a task-judge verdict ("pass" = MERGE, "fail" = REJECT) in the factory's verdicts table.
func (s *SQLite) Verdict(task, prURL, head, verdict, summary, author string) error {
	_, err := s.db.Exec(`INSERT INTO verdicts(task_id,pr_url,head_sha,role,verdict,summary,author,created) VALUES(?,?,?,?,?,?,?,?)`,
		task, prURL, head, "task-judge", verdict, summary, author, s.now())
	return err
}

// laneVerdict is one task-judge verdict of a task, whatever its head.
type laneVerdict struct{ Head, Verdict, Summary, Author string }

// laneVerdicts lists the task-judge verdicts of a task, newest first.
func (s *SQLite) laneVerdicts(task string) ([]laneVerdict, error) {
	rows, err := s.db.Query(`SELECT COALESCE(head_sha,''), verdict, COALESCE(summary,''), COALESCE(author,'') FROM verdicts WHERE task_id=? AND role='task-judge' ORDER BY id DESC`, task)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []laneVerdict
	for rows.Next() {
		var v laneVerdict
		if err := rows.Scan(&v.Head, &v.Verdict, &v.Summary, &v.Author); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// LaneVerdict is the newest task-judge verdict on this exact head.
func (s *SQLite) LaneVerdict(task, head string) (string, bool, error) {
	var v string
	err := s.db.QueryRow(`SELECT verdict FROM verdicts WHERE task_id=? AND role='task-judge' AND head_sha=? ORDER BY id DESC LIMIT 1`,
		task, head).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return v, err == nil, err
}

func (s *SQLite) Event(actor, entity, entityID, action string, detail any) error {
	var d any
	switch x := detail.(type) {
	case nil:
	case string:
		d = x
	default:
		b, _ := json.Marshal(x)
		d = string(b)
	}
	_, err := s.db.Exec(`INSERT INTO events(ts,actor,entity,entity_id,action,detail) VALUES(?,?,?,?,?,?)`, s.now(), actor, entity, entityID, action, d)
	return err
}

func (s *SQLite) LastEvent(task, action string) string {
	var d sql.NullString
	_ = s.db.QueryRow(`SELECT detail FROM events WHERE entity='task' AND entity_id=? AND action=? ORDER BY id DESC LIMIT 1`, task, action).Scan(&d)
	return d.String
}

func (s *SQLite) Run(task string) (*Run, error) {
	var data string
	err := s.db.QueryRow(`SELECT data FROM hm_runs WHERE task=?`, task).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeRun(task, data)
}

// decodeRun never returns a partial record or includes stored payloads in errors.
func decodeRun(task, data string) (*Run, error) {
	var r *Run
	if err := json.Unmarshal([]byte(data), &r); err != nil || r == nil {
		return nil, fmt.Errorf("run %q: invalid saved JSON", task)
	}
	return r, nil
}

func (s *SQLite) PutRun(r *Run) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO hm_runs(task,state,data,updated) VALUES(?,?,?,?) ON CONFLICT(task) DO UPDATE SET state=excluded.state,
		data=excluded.data, updated=excluded.updated`, r.Task, r.State, string(b), s.now())
	return err
}

func (s *SQLite) Runs() ([]Run, error) {
	return s.queryRuns(`SELECT task,data FROM hm_runs ORDER BY task`)
}

const openRunWhere = `state IN ('` + Working + `','` + Gated + `','` + Judging + `','` + Judged +
	`','` + Merging + `','` + Held + `') OR (state='` + Failed + `' AND json_extract(data,'$.FailReason') LIKE 'merge blocked: %')`

// OpenRuns is Runs without the finished ones: every run that is Active or heldForOwner (a held run, and a failed one
// whose merge waits for the owner), in task order. Only those rows' JSON is decoded; the state column is the one PutRun
// writes with the record.
func (s *SQLite) OpenRuns() ([]Run, error) {
	runs, err := s.queryRuns(`SELECT task,data FROM hm_runs WHERE ` + openRunWhere + ` ORDER BY task`)
	if err != nil {
		return nil, err
	}
	out := runs[:0]
	for _, x := range runs {
		if Active(x.State) || heldForOwner(&x) {
			out = append(out, x)
		}
	}
	return out, nil
}

func (s *SQLite) queryRuns(query string, args ...any) ([]Run, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		var task, data string
		if err := rows.Scan(&task, &data); err != nil {
			return nil, err
		}
		r, err := decodeRun(task, data)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

func (s *SQLite) AddSession(x Session) error {
	// SessionStart can win the race with launch registration. Only its
	// original owner can fill missing routing fields. Keep its start time.
	_, err := s.db.Exec(`INSERT INTO hm_sessions(sid,task,role,agent,model,effort,started) VALUES(?,?,?,?,?,?,?)
        ON CONFLICT(sid) DO UPDATE SET
          model=COALESCE(NULLIF(hm_sessions.model,''),excluded.model),
          effort=COALESCE(NULLIF(hm_sessions.effort,''),excluded.effort)
        WHERE hm_sessions.task=excluded.task AND hm_sessions.role=excluded.role AND hm_sessions.agent=excluded.agent
          AND ((COALESCE(hm_sessions.model,'')='' AND excluded.model<>'')
            OR (COALESCE(hm_sessions.effort,'')='' AND excluded.effort<>''))`,
		x.SID, x.Task, x.Role, x.Agent, x.Model, x.Effort, x.Started)
	return err
}

func (s *SQLite) Sessions(task string) ([]Session, error) {
	rows, err := s.db.Query(`SELECT sid,task,role,COALESCE(agent,''),COALESCE(model,''),COALESCE(effort,''),started FROM hm_sessions
		WHERE task=? ORDER BY started`, task)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var x Session
		if err := rows.Scan(&x.SID, &x.Task, &x.Role, &x.Agent, &x.Model, &x.Effort, &x.Started); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// RedMain is the red-main record the factory's monitor keeps for a repo (config red_main:<slug>), if any.
func (s *SQLite) RedMain(slug string) (map[string]any, bool) {
	v := s.FactoryCfg("red_main:" + slug)
	if v == "" {
		return nil, false
	}
	m := map[string]any{}
	if json.Unmarshal([]byte(v), &m) != nil {
		return map[string]any{"run": "?"}, true // unreadable keeps the freeze (fail closed)
	}
	return m, true
}

// SetRedMain stores the repo's red-main record; nil clears it.
func (s *SQLite) SetRedMain(slug string, st map[string]any) error {
	if st == nil {
		_, err := s.db.Exec(`DELETE FROM config WHERE key=?`, "red_main:"+slug)
		return err
	}
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO config(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		"red_main:"+slug, string(b))
	return err
}

// SetRedMainFix names the task that may merge while the repo's main is red (what `factory redmain fix` does).
func (s *SQLite) SetRedMainFix(slug, task string) error {
	m, ok := s.RedMain(slug)
	if !ok {
		return fmt.Errorf("%s is not red", slug)
	}
	m["task"] = task
	b, _ := json.Marshal(m)
	_, err := s.db.Exec(`UPDATE config SET value=? WHERE key=?`, string(b), "red_main:"+slug)
	return err
}

// Meta reads a runner state value (heartbeat, drain, alert marks) kept in hm_config under "meta:<key>".
func (s *SQLite) Meta(key string) string {
	var v string
	_ = s.db.QueryRow(`SELECT value FROM hm_config WHERE key=?`, "meta:"+key).Scan(&v)
	return v
}

func (s *SQLite) SetMeta(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO hm_config(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, "meta:"+key, value)
	return err
}

// AlertFeed opens one row in the factory's owner alert feed (deduped by kind and ref while open).
func (s *SQLite) AlertFeed(kind, ref, link string) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO owner_alert_feed(org,kind,ref,since,link,first_seen) VALUES('claude',?,?,?,?,?)`,
		kind, ref, s.now(), link, s.now())
	return err
}

// PlannerWork is one row of the planner's work queue: something the planner was woken for and has not closed yet.
type PlannerWork struct {
	ID                int64
	Kind, Ref         string
	Opened, Delivered string
	Attempts          int
}

// EnqueuePlannerWork opens a work row for (kind, ref) unless one is already open, so a producer may repeat itself.
func (s *SQLite) EnqueuePlannerWork(kind, ref string) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO planner_work(kind,ref,opened) VALUES(?,?,?)`, kind, ref, s.now())
	return err
}

// RedeliverPlannerWork marks the open row of (kind, ref) as not delivered, so the next wake carries it again.
func (s *SQLite) RedeliverPlannerWork(kind, ref string) error {
	_, err := s.db.Exec(`UPDATE planner_work SET delivered=NULL WHERE kind=? AND ref=? AND closed IS NULL`, kind, ref)
	return err
}

// OpenPlannerWork lists the open rows, oldest first.
func (s *SQLite) OpenPlannerWork() ([]PlannerWork, error) {
	rows, err := s.db.Query(`SELECT id,kind,ref,opened,COALESCE(delivered,''),attempts FROM planner_work WHERE closed IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PlannerWork
	for rows.Next() {
		var w PlannerWork
		if err := rows.Scan(&w.ID, &w.Kind, &w.Ref, &w.Opened, &w.Delivered, &w.Attempts); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// DeliverPlannerWork records that the open rows ids were typed to the planner at `at`.
func (s *SQLite) DeliverPlannerWork(ids []int64, at time.Time) error {
	for _, id := range ids {
		if _, err := s.db.Exec(`UPDATE planner_work SET delivered=?, attempts=attempts+1 WHERE id=? AND closed IS NULL`,
			at.Format(time.RFC3339), id); err != nil {
			return err
		}
	}
	return nil
}

// ClosePlannerWork closes the open rows ids with a reason. It changes nothing and fails when any id is unknown or already closed.
func (s *SQLite) ClosePlannerWork(ids []int64, reason string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		res, err := tx.Exec(`UPDATE planner_work SET closed=?, close_reason=? WHERE id=? AND closed IS NULL`, s.now(), reason, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("planner work %d is unknown or already closed", id)
		}
	}
	return tx.Commit()
}

// TaskByTitle is the id of a task of `goal` with exactly this title ("" when none).
func (s *SQLite) TaskByTitle(goal, title string) (string, error) {
	var id string
	err := s.db.QueryRow(`SELECT id FROM tasks WHERE goal_id=? AND title=? ORDER BY id LIMIT 1`, goal, title).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// FactorySchema is the part of the factory DB the runner reads and writes, with the columns of the existing factory
// schema (same names and order). `hivemill init` runs it on a new home. Every statement is IF NOT EXISTS and none
// alters a table, so on an existing factory DB it changes nothing (OpenSQLite adds the one newer column, ci_gate).
const FactorySchema = `
CREATE TABLE IF NOT EXISTS config (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS projects (
  id TEXT PRIMARY KEY, name TEXT NOT NULL, repo_path TEXT, gh_repo TEXT,
  base_branch TEXT NOT NULL DEFAULT 'main', auto_merge INTEGER NOT NULL DEFAULT 1,
  notes TEXT, created TEXT NOT NULL, required_checks TEXT NOT NULL DEFAULT '', gate_cmd TEXT NOT NULL DEFAULT '',
  gate_count_cmd TEXT NOT NULL DEFAULT '', gate_timeout_s INTEGER NOT NULL DEFAULT 3600, ci_gate TEXT NOT NULL DEFAULT '',
  pr_gate_cmd TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS goals (
  id TEXT PRIMARY KEY, project_id TEXT REFERENCES projects(id), title TEXT NOT NULL,
  intent TEXT, success_criteria TEXT, status TEXT NOT NULL DEFAULT 'proposed',
  priority INTEGER NOT NULL DEFAULT 2, requested_by TEXT, workspace_id TEXT,
  created TEXT NOT NULL, updated TEXT NOT NULL, org TEXT NOT NULL DEFAULT 'claude', token_limit INTEGER);
CREATE TABLE IF NOT EXISTS tasks (
  id TEXT PRIMARY KEY, goal_id TEXT NOT NULL REFERENCES goals(id), team_id TEXT,
  title TEXT NOT NULL, spec TEXT, acceptance TEXT, role TEXT NOT NULL DEFAULT 'coder',
  status TEXT NOT NULL DEFAULT 'todo', assignee TEXT, depends_on TEXT NOT NULL DEFAULT '[]',
  branch TEXT, worktree TEXT, pr_url TEXT, attempts INTEGER NOT NULL DEFAULT 0,
  created TEXT NOT NULL, updated TEXT NOT NULL, follow_up_of TEXT, priority INTEGER, waits TEXT NOT NULL DEFAULT 'internal',
  sandbox_required INTEGER NOT NULL DEFAULT 0, tier TEXT, judge_hold_reason TEXT, block_on TEXT);
CREATE INDEX IF NOT EXISTS idx_tasks_goal ON tasks(goal_id, status);
CREATE TABLE IF NOT EXISTS agents (
  name TEXT PRIMARY KEY, role TEXT NOT NULL, goal_id TEXT, team_id TEXT, task_id TEXT,
  status TEXT NOT NULL,
  pane_id TEXT, workspace_id TEXT, tab_id TEXT, model TEXT, session_id TEXT, cwd TEXT,
  spawn_args TEXT, summary TEXT, last_nudge REAL, blocked_since REAL, blocked_alerted INTEGER DEFAULT 0,
  queued_at TEXT, started TEXT, ended TEXT, flagless INTEGER NOT NULL DEFAULT 0, flagless_since TEXT,
  stop_requested_at TEXT, stop_attempt_at TEXT, stop_failed_kind TEXT, relaunch_requested_at TEXT,
  relaunch_requested_by TEXT, relaunch_fresh INTEGER NOT NULL DEFAULT 0, start_pending REAL, start_pending_info TEXT, org TEXT);
CREATE TABLE IF NOT EXISTS verdicts (
  id INTEGER PRIMARY KEY AUTOINCREMENT, task_id TEXT NOT NULL, pr_url TEXT, head_sha TEXT,
  role TEXT NOT NULL, verdict TEXT NOT NULL, summary TEXT, author TEXT, created TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS events (
  id INTEGER PRIMARY KEY AUTOINCREMENT, ts TEXT NOT NULL, actor TEXT, entity TEXT,
  entity_id TEXT, action TEXT NOT NULL, detail TEXT);
CREATE TABLE IF NOT EXISTS owner_alert_feed (
  id INTEGER PRIMARY KEY AUTOINCREMENT, org TEXT NOT NULL, kind TEXT NOT NULL, ref TEXT NOT NULL, since TEXT NOT NULL,
  link TEXT NOT NULL, first_seen TEXT NOT NULL, closed TEXT, sent TEXT);
CREATE UNIQUE INDEX IF NOT EXISTS idx_owner_alert_open ON owner_alert_feed(kind, ref) WHERE closed IS NULL;
`

// CreateSQLite creates the factory DB at path when it is missing and runs FactorySchema and the hm schema on it. It
// never sets PRAGMA user_version: the factory CLI must not mistake this subset for its full schema.
func CreateSQLite(path string) (*SQLite, error) {
	_, statErr := os.Stat(path)
	q := url.Values{}
	q.Set("mode", "rwc")
	q.Add("_pragma", "busy_timeout(30000)")
	q.Add("_pragma", "journal_mode(WAL)")
	for _, p := range sqliteTestPragmas {
		q.Add("_pragma", p)
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}).String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(FactorySchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("cannot create the factory tables in %s: %w", path, err)
	}
	db.Close()
	if statErr != nil {
		_ = os.Chmod(path, 0o600) // a new DB only: an existing one keeps its mode
	}
	return OpenSQLite(path)
}

// SetFactoryCfg writes a key of the factory's config table (noreply_email, scrub_terms_file, required_checks, ...).
func (s *SQLite) SetFactoryCfg(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO config(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// Project is a factory project row (the columns the runner and `hivemill project` use).
type Project struct {
	ID, Name, RepoPath, GHRepo, Base, GateCmd, Created string
}

// AddProject files a project; an existing id is refused.
func (s *SQLite) AddProject(p Project) error {
	if p.Base == "" {
		p.Base = "main"
	}
	if p.Name == "" {
		p.Name = p.ID
	}
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM projects WHERE id=?`, p.ID).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("%w: project %s exists", ErrRefused, p.ID)
	}
	_, err := s.db.Exec(`INSERT INTO projects(id,name,repo_path,gh_repo,base_branch,gate_cmd,created) VALUES(?,?,?,?,?,?,?)`,
		p.ID, p.Name, p.RepoPath, p.GHRepo, p.Base, p.GateCmd, s.now())
	return err
}

// Projects lists the projects by id.
func (s *SQLite) Projects() ([]Project, error) {
	rows, err := s.db.Query(`SELECT id,name,COALESCE(repo_path,''),COALESCE(gh_repo,''),base_branch,gate_cmd,created FROM projects ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.ID, &p.Name, &p.RepoPath, &p.GHRepo, &p.Base, &p.GateCmd, &p.Created); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// IsGoalDep reports whether an entry of a depends list names a goal: it is met once the goal's status is done.
func IsGoalDep(id string) bool { return strings.HasPrefix(id, "G-") }

var (
	taskDepRe = regexp.MustCompile(`^T-\d+$`)
	goalDepRe = regexp.MustCompile(`^G-\d+$`)
)

// ParseDepends reads a --depends value: comma-separated task ids and ids of existing goals, upper-cased, blanks
// dropped. An unknown goal is refused, like an id that names neither a task nor a goal, and so are a cancelled goal and a
// project's open recurring release bucket (see isReleaseBucket), which are never done.
func ParseDepends(s *SQLite, v string) ([]string, error) {
	deps := []string{}
	for _, d := range strings.Split(v, ",") {
		if d = strings.ToUpper(strings.TrimSpace(d)); d == "" {
			continue
		}
		switch {
		case goalDepRe.MatchString(d):
			g, err := s.Goal(d)
			if err != nil && strings.HasPrefix(err.Error(), "no goal ") {
				return nil, fmt.Errorf("%w: --depends: %v", ErrRefused, err)
			} else if err != nil {
				return nil, err
			}
			if g.Status == "cancelled" {
				return nil, fmt.Errorf("%w: --depends: goal %s is cancelled, so it is never done", ErrRefused, d)
			}
			ts, err := s.Tasks(d, "")
			if err != nil {
				return nil, err
			}
			if g.Status != "done" && isReleaseBucket(*g, ts) {
				return nil, fmt.Errorf("%w: --depends: %s is the recurring release goal of %s, which is never done", ErrRefused, d, g.Project)
			}
		case !taskDepRe.MatchString(d):
			return nil, fmt.Errorf("--depends: %q is not a task or goal id", d)
		}
		deps = append(deps, d)
	}
	return deps, nil
}

// GoalDepLines are the lines `task show` and `task lint` print for the goals in a depends list, with each goal's status.
func GoalDepLines(s Store, depends string) []string {
	var deps, out []string
	_ = json.Unmarshal([]byte(depends), &deps)
	for _, d := range deps {
		if !IsGoalDep(d) {
			continue
		}
		if g, err := s.Goal(d); err != nil {
			out = append(out, fmt.Sprintf("depends on goal %s (missing)", d))
		} else {
			out = append(out, fmt.Sprintf("depends on goal %s (%s): %s", d, g.Status, g.Title))
		}
	}
	return out
}

// Goal is a factory goal row.
type Goal struct {
	ID, Project, Title, Intent, Criteria, Status, Created, Updated string
	Priority                                                       int
}

// GoalStatuses are the factory's goal states.
var GoalStatuses = []string{"proposed", "planning", "active", "blocked", "done", "cancelled"}

// NewGoal files an active goal in an existing project with the next free G-NNN id.
func (s *SQLite) NewGoal(project, title, intent, criteria string, priority int) (string, error) {
	return s.newGoal(s.db, project, title, intent, criteria, priority)
}

type goalWriter interface {
	QueryRow(string, ...any) *sql.Row
	Exec(string, ...any) (sql.Result, error)
}

func (s *SQLite) newGoal(q goalWriter, project, title, intent, criteria string, priority int) (string, error) {
	var n int
	if err := q.QueryRow(`SELECT count(*) FROM projects WHERE id=?`, project).Scan(&n); err != nil {
		return "", err
	}
	if n == 0 {
		return "", fmt.Errorf("%w: no project %s (`hivemill project add`)", ErrRefused, project)
	}
	var max sql.NullInt64
	if err := q.QueryRow(`SELECT MAX(CAST(substr(id, 3) AS INTEGER)) FROM goals WHERE id LIKE 'G-%'`).Scan(&max); err != nil {
		return "", err
	}
	id := fmt.Sprintf("G-%03d", max.Int64+1)
	_, err := q.Exec(`INSERT INTO goals(id,project_id,title,intent,success_criteria,status,priority,requested_by,created,updated)
		VALUES(?,?,?,NULLIF(?,''),NULLIF(?,''),'active',?,'owner',?,?)`, id, project, title, intent, criteria, priority, s.now(), s.now())
	return id, err
}

const goalCols = `id, COALESCE(project_id,''), title, COALESCE(intent,''), COALESCE(success_criteria,''), status, priority, created, updated`

func scanGoal(sc interface{ Scan(...any) error }) (*Goal, error) {
	var g Goal
	err := sc.Scan(&g.ID, &g.Project, &g.Title, &g.Intent, &g.Criteria, &g.Status, &g.Priority, &g.Created, &g.Updated)
	return &g, err
}

// Goal reads one goal.
func (s *SQLite) Goal(id string) (*Goal, error) {
	g, err := scanGoal(s.db.QueryRow(`SELECT `+goalCols+` FROM goals WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("no goal %s", id)
	}
	return g, err
}

// Goals lists goals, optionally of one status ("" = all), by id.
func (s *SQLite) Goals(status string) ([]Goal, error) {
	rows, err := s.db.Query(`SELECT `+goalCols+` FROM goals WHERE ?='' OR status=? ORDER BY id`, status, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Goal
	for rows.Next() {
		g, err := scanGoal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *g)
	}
	return out, rows.Err()
}

// SetGoalStatus moves a goal to one of GoalStatuses.
func (s *SQLite) SetGoalStatus(id, status string) error {
	res, err := s.db.Exec(`UPDATE goals SET status=?, updated=? WHERE id=?`, status, s.now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("no goal %s", id)
	}
	return nil
}

// AddTask files a coder task in an existing goal with the next free T-NNNN id. status is todo or draft. refileOf, when
// given and not empty, is the task this one files again.
func (s *SQLite) AddTask(goal, title, spec, acceptance, status, dependsOn string, priority int, refileOf ...string) (string, error) {
	of := ""
	if len(refileOf) > 0 {
		of = refileOf[0]
	}
	return s.addTask(goal, title, spec, acceptance, status, dependsOn, priority, of, false)
}

// AddRefileTask is AddTask for a re-file that must start on a fresh branch: the request is saved with the task, so no
// pass can start it before the request exists.
func (s *SQLite) AddRefileTask(goal, title, spec, acceptance, status, dependsOn string, priority int, refileOf string) (string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	id, err := s.addTaskTx(tx, goal, title, spec, acceptance, status, dependsOn, priority, refileOf, false)
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(`INSERT INTO hm_config(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		"meta:"+FreshBranchKey+id, "1"); err != nil {
		return "", err
	}
	return id, tx.Commit()
}

// AddReleaseTask files a task of kind release.
func (s *SQLite) AddReleaseTask(goal, title, spec, status, dependsOn string, priority int) (string, error) {
	return s.addTask(goal, title, spec, "", status, dependsOn, priority, "", true)
}

func (s *SQLite) addTask(goal, title, spec, acceptance, status, dependsOn string, priority int, refileOf string, release bool) (string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	id, err := s.addTaskTx(tx, goal, title, spec, acceptance, status, dependsOn, priority, refileOf, release)
	if err != nil {
		return "", err
	}
	return id, tx.Commit()
}

func (s *SQLite) addTaskTx(tx *sql.Tx, goal, title, spec, acceptance, status, dependsOn string, priority int, refileOf string, release bool) (string, error) {
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM goals WHERE id=?`, goal).Scan(&n); err != nil {
		return "", err
	}
	if n == 0 {
		return "", fmt.Errorf("%w: no goal %s (`hivemill goal new`)", ErrRefused, goal)
	}
	if dependsOn == "" {
		dependsOn = "[]"
	}
	var deps []string
	_ = json.Unmarshal([]byte(dependsOn), &deps)
	for _, d := range deps {
		if !IsGoalDep(d) {
			continue
		}
		if err := tx.QueryRow(`SELECT count(*) FROM goals WHERE id=?`, d).Scan(&n); err != nil {
			return "", err
		}
		if n == 0 {
			return "", fmt.Errorf("%w: --depends: no goal %s", ErrRefused, d)
		}
	}
	var max sql.NullInt64
	if err := tx.QueryRow(`SELECT MAX(CAST(substr(id, 3) AS INTEGER)) FROM tasks WHERE id LIKE 'T-%'`).Scan(&max); err != nil {
		return "", err
	}
	id := fmt.Sprintf("T-%04d", max.Int64+1)
	if _, err := tx.Exec(`INSERT INTO tasks(id,goal_id,title,spec,acceptance,role,status,depends_on,created,updated,priority)
		VALUES(?,?,?,?,?,'coder',?,?,?,?,?)`, id, goal, title, spec, acceptance, status, dependsOn, s.now(), s.now(), priority); err != nil {
		return "", err
	}
	if release {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO hm_release(task) VALUES(?)`, id); err != nil {
			return "", err
		}
	}
	if refileOf != "" {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO hm_refile(task,refile_of) VALUES(?,?)`, id, refileOf); err != nil {
			return "", err
		}
	}
	return id, nil
}

// Tasks lists tasks of one goal and/or one status ("" = any), by id.
func (s *SQLite) Tasks(goal, status string) ([]Task, error) {
	rows, err := s.db.Query(`SELECT `+taskCols+` FROM tasks t JOIN goals g ON g.id=t.goal_id LEFT JOIN projects p ON p.id=g.project_id
		WHERE (?='' OR t.goal_id=?) AND (?='' OR t.status=?) ORDER BY t.id`, goal, goal, status, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// TaskFields are the task columns `hivemill task update` may change.
var TaskFields = map[string]bool{"title": true, "spec": true, "acceptance": true, "status": true, "priority": true, "depends_on": true}

// UpdateTask sets the given TaskFields of a task.
func (s *SQLite) UpdateTask(id string, set map[string]any) error {
	if len(set) == 0 {
		return nil
	}
	keys := make([]string, 0, len(set))
	for k := range set {
		if !TaskFields[k] {
			return fmt.Errorf("task field %s cannot be set", k)
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var cols []string
	var args []any
	for _, k := range keys {
		cols = append(cols, k+"=?")
		args = append(args, set[k])
	}
	args = append(args, s.now(), id)
	res, err := s.db.Exec(`UPDATE tasks SET `+strings.Join(cols, ", ")+`, updated=? WHERE id=?`, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("no task %s", id)
	}
	return nil
}

// Ask is one owner question (table hm_asks): the one queue where the planner and the runner put what only the owner can
// decide, so nothing waits on the owner silently.
type Ask struct {
	ID                                 int64
	Ref, Project, Goal, Task, Question string
	AskedBy, Asked, Status             string // status: open | answered | withdrawn
	Answer, AnsweredBy, Answered       string
	// ApprovedHead is the held run's judged head when an answer approving its hold was recorded: approveHeld lifts the
	// hold only at that head, so an approval never carries to a head nobody approved.
	ApprovedHead string
	// Action is the command the boss proposes with the question (owner_approval.go): an owner-only hivemill command, as
	// a JSON array of its arguments, that the owner's plain approval runs ("" = a plain question).
	Action string
	// To is who the question is addressed to: owner, boss or planner ("" = owner, as every question before the field
	// was). OwnerItem names the owner-list item (OwnerList, ask_route.go) an owner-addressed question is about, 0 when
	// the filer did not name one.
	To        string
	OwnerItem int
	// ActionRan is the marker that Action ran: the answer AnswerAction records for it, which only that code stores.
	ActionRan string
}

const askCols = `id, ref, project, goal, task, question, asked_by, asked, status, answer, answered_by, answered, approved_head, action, to_role, owner_item, action_ran`

func scanAsk(sc interface{ Scan(...any) error }) (*Ask, error) {
	var a Ask
	err := sc.Scan(&a.ID, &a.Ref, &a.Project, &a.Goal, &a.Task, &a.Question, &a.AskedBy, &a.Asked, &a.Status, &a.Answer, &a.AnsweredBy,
		&a.Answered, &a.ApprovedHead, &a.Action, &a.To, &a.OwnerItem, &a.ActionRan)
	return &a, err
}

// AddAsk files an open owner question. A non-empty ref is a dedupe key: when any question with that ref exists (open,
// answered or withdrawn), nothing is filed and that question's id is returned with created=false.
func (s *SQLite) AddAsk(a Ask) (int64, bool, error) {
	if a.Ref != "" {
		var id int64
		err := s.db.QueryRow(`SELECT id FROM hm_asks WHERE ref=? ORDER BY id LIMIT 1`, a.Ref).Scan(&id)
		if err == nil {
			return id, false, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, false, err
		}
	}
	res, err := s.db.Exec(`INSERT INTO hm_asks(ref,project,goal,task,question,asked_by,asked,action,to_role,owner_item) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		a.Ref, a.Project, a.Goal, a.Task, a.Question, a.AskedBy, s.now(), a.Action, or(a.To, AskToOwner), a.OwnerItem)
	if err != nil {
		return 0, false, err
	}
	id, err := res.LastInsertId()
	return id, true, err
}

// Ask reads one owner question.
func (s *SQLite) Ask(id int64) (*Ask, error) {
	a, err := scanAsk(s.db.QueryRow(`SELECT `+askCols+` FROM hm_asks WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("no question #%d", id)
	}
	return a, err
}

// Asks lists owner questions of one status ("" = all), oldest first.
func (s *SQLite) Asks(status string) ([]Ask, error) {
	return s.asksWhere(`?='' OR status=?`, status, status)
}

// AnsweredAsks lists the answered questions of one task, oldest first.
func (s *SQLite) AnsweredAsks(task string) ([]Ask, error) {
	return s.asksWhere(`task=? AND status='answered'`, task)
}

func (s *SQLite) asksWhere(where string, args ...any) ([]Ask, error) {
	rows, err := s.db.Query(`SELECT `+askCols+` FROM hm_asks WHERE `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Ask
	for rows.Next() {
		a, err := scanAsk(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// MarkActionRan records that the command an open question proposed ran and that answer is its answer.
func (s *SQLite) MarkActionRan(id int64, answer string) error {
	_, err := s.db.Exec(`UPDATE hm_asks SET action_ran=? WHERE id=? AND status='open'`, strings.TrimSpace(answer), id)
	return err
}

// CloseAsk answers (status answered) or withdraws (status withdrawn) an open question.
func (s *SQLite) CloseAsk(id int64, status, answer, by string) error {
	return s.CloseAskAt(id, status, answer, by, "")
}

// CloseAskAt is CloseAsk for an answerer who saw judged head seen. An answer that approves a held run's question
// records the run's judged head at this moment with it; with seen set, it is refused when that head is another.
func (s *SQLite) CloseAskAt(id int64, status, answer, by, seen string) error {
	head := ""
	if status == "answered" && approves(answer) {
		if a, err := s.Ask(id); err == nil && strings.HasPrefix(a.Ref, "held:") && a.Task != "" {
			if run, err := s.Run(a.Task); err == nil && run != nil {
				head = run.JudgeHead
			}
		}
		if seen != "" && head != seen {
			return fmt.Errorf("%w: the judged head is %.12s now, not %.12s: review the hold again", ErrRefused, or(head, "-"), seen)
		}
	}
	res, err := s.db.Exec(`UPDATE hm_asks SET status=?, answer=?, answered_by=?, answered=?, approved_head=? WHERE id=? AND status='open'`,
		status, answer, by, s.now(), head, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.Ask(id); err != nil {
			return err
		}
		return fmt.Errorf("%w: question #%d is not open", ErrRefused, id)
	}
	return nil
}

// CarryApproval moves an answered approval from the head it was given for to a head it carried over to (approveHeld: a
// main merge only). It changes nothing when the answer's head is no longer from.
func (s *SQLite) CarryApproval(id int64, from, to string) error {
	res, err := s.db.Exec(`UPDATE hm_asks SET approved_head=? WHERE id=? AND status='answered' AND approved_head=?`, to, id, from)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("question #%d is no longer an approval of %.12s", id, from)
	}
	return nil
}

// SessionsBetween lists every hm_sessions row started in [from, to) (planner sessions included).
func (s *SQLite) SessionsBetween(from, to time.Time) ([]Session, error) {
	rows, err := s.db.Query(`SELECT sid,task,role,COALESCE(agent,''),COALESCE(model,''),COALESCE(effort,''),started FROM hm_sessions ORDER BY started`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var x Session
		if err := rows.Scan(&x.SID, &x.Task, &x.Role, &x.Agent, &x.Model, &x.Effort, &x.Started); err != nil {
			return nil, err
		}
		if at, err := time.Parse(time.RFC3339, x.Started); err == nil && !at.Before(from) && at.Before(to) {
			out = append(out, x)
		}
	}
	return out, rows.Err()
}

// ReplaceAlert keeps one open owner alert feed row of a kind: when no open row has this ref, the open rows of the kind
// are closed and one row is opened. It reports whether a row was opened.
func (s *SQLite) ReplaceAlert(kind, ref, link string) (bool, error) {
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM owner_alert_feed WHERE kind=? AND ref=? AND closed IS NULL`, kind, ref).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}
	if _, err := s.db.Exec(`UPDATE owner_alert_feed SET closed=? WHERE kind=? AND closed IS NULL`, s.now(), kind); err != nil {
		return false, err
	}
	return true, s.AlertFeed(kind, ref, link)
}

// CloseAlert closes the open owner alert feed rows of one kind and ref.
func (s *SQLite) CloseAlert(kind, ref string) error {
	_, err := s.db.Exec(`UPDATE owner_alert_feed SET closed=? WHERE kind=? AND ref=? AND closed IS NULL`, s.now(), kind, ref)
	return err
}

// CloseAlertKind closes the open owner alert feed rows of a kind (its condition cleared).
func (s *SQLite) CloseAlertKind(kind string) error {
	_, err := s.db.Exec(`UPDATE owner_alert_feed SET closed=? WHERE kind=? AND closed IS NULL`, s.now(), kind)
	return err
}

// ReleaseCmd is the project's release_cmd ("" = none).
func (s *SQLite) ReleaseCmd(project string) (string, error) {
	var cmd string
	err := s.db.QueryRow(`SELECT cmd FROM hm_release_project WHERE project=?`, project).Scan(&cmd)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return cmd, err
}

// SetReleaseCmd sets the project's release_cmd; "" drops it.
func (s *SQLite) SetReleaseCmd(project, cmd string) error {
	if cmd == "" {
		_, err := s.db.Exec(`DELETE FROM hm_release_project WHERE project=?`, project)
		return err
	}
	_, err := s.db.Exec(`INSERT OR REPLACE INTO hm_release_project(project,cmd) VALUES(?,?)`, project, cmd)
	return err
}

// Release is the state and the summary JSON of a release task.
func (s *SQLite) Release(task string) (state, result string, err error) {
	err = s.db.QueryRow(`SELECT state, result FROM hm_release WHERE task=?`, task).Scan(&state, &result)
	return state, result, err
}

// SetRelease writes the state and the summary JSON of a release task.
func (s *SQLite) SetRelease(task, state, result string) error {
	_, err := s.db.Exec(`UPDATE hm_release SET state=?, result=? WHERE task=?`, state, result, task)
	return err
}

// ClaimRelease moves a queued release to running; false when it was not queued.
func (s *SQLite) ClaimRelease(task string) (bool, error) {
	res, err := s.db.Exec(`UPDATE hm_release SET state=? WHERE task=? AND state=?`, releaseRunning, task, releaseQueued)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// LiveReleases are the release tasks that are queued or running.
func (s *SQLite) LiveReleases() ([]string, error) {
	rows, err := s.db.Query(`SELECT task FROM hm_release WHERE state IN (?,?) ORDER BY task`, releaseQueued, releaseRunning)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// AddReleaseBucketTask creates the recurring goal and its task atomically.
// A refused task cannot leave an empty active goal for the planner to refill.
func (s *SQLite) AddReleaseBucketTask(project, title, spec, status, depends string, priority int) (string, string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()
	var goal string
	err = tx.QueryRow(`SELECT id FROM goals WHERE project_id=? AND title='Releases' AND intent='release builds' AND status='active' ORDER BY id LIMIT 1`, project).Scan(&goal)
	if errors.Is(err, sql.ErrNoRows) {
		goal, err = s.newGoal(tx, project, "Releases", "release builds", "", 2)
	}
	if err != nil {
		return "", "", err
	}
	id, err := s.addTaskTx(tx, goal, title, spec, "", status, depends, priority, "", true)
	if err != nil {
		return "", "", err
	}
	if err := tx.Commit(); err != nil {
		return "", "", err
	}
	return id, goal, nil
}

// AddBuildCopTask files a todo coding task, at the top priority, in the project's standing build cop goal (created on
// first use), atomically.
func (s *SQLite) AddBuildCopTask(project, title, spec, acceptance string) (string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var goal string
	err = tx.QueryRow(`SELECT id FROM goals WHERE project_id=? AND title=? AND intent=? AND status='active' ORDER BY id LIMIT 1`,
		project, buildCopGoal, buildCopIntent).Scan(&goal)
	if errors.Is(err, sql.ErrNoRows) {
		goal, err = s.newGoal(tx, project, buildCopGoal, buildCopIntent, "", 0)
	}
	if err != nil {
		return "", err
	}
	id, err := s.addTaskTx(tx, goal, title, spec, acceptance, "todo", "[]", 0, "", false)
	if err != nil {
		return "", err
	}
	return id, tx.Commit()
}

// ProjectIDs are the ids of the projects, in order; it needs no column an older factory DB may lack.
func (s *SQLite) ProjectIDs() ([]string, error) {
	rows, err := s.db.Query(`SELECT id FROM projects ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

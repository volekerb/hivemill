package hm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"factory/go/internal/guard"
)

// Run states.
const (
	Working   = "working"
	Gated     = "gated"
	Judging   = "judging"
	Judged    = "judged"
	Merging   = "merging"
	Merged    = "merged"
	Failed    = "failed"
	Reverted  = "reverted"
	Cancelled = "cancelled"
	Held      = "held" // the owner decides (a hard limit, judge HOLD, a tier the runner does not merge); not a failure, counts against max_waiting (but see waiting)
)

// Active reports whether a run is unfinished and each pass advances it; busy and waiting say which cap it counts against.
func Active(state string) bool {
	switch state {
	case Working, Gated, Judging, Judged, Merging:
		return true
	}
	return false
}

// Runner ties the store, the tools and the event log together.
type Runner struct {
	reviewGate func(*Run) *GateRecord // test seam of TaskReview; nil = EvalGate
	Env        Env
	Store      Store
	Tools      Tools
	Log        Log
	Out        io.Writer
	Warn       io.Writer // warnings that must stay off Out (nil: dropped)
	Poll       time.Duration
	// ReadyWait bounds the wait for a new session's TUI (0 = 90 s).
	ReadyWait time.Duration
	// AnswerWait bounds how long recording an answer waits for a running merge call of its task (0 = 2 min).
	AnswerWait time.Duration
	// OwnerWords is the owner's quote a boss command carries (--owner-words), checked by AcceptOwnerWords: with it the
	// command acts with the owner's authority. OwnerWordsSHA is the sha256 of the prompt it was found in.
	OwnerWords, OwnerWordsSHA string
	// BossReason is the boss's --reason of a decision the boss takes on its own, without the owner's words: a merge of a
	// hold the boss may settle and a task budget up to boss_budget_max_usd (boss_authority.go).
	BossReason string
	// OwnerApproved is the owner's plain approval of a proposal (an ask with an action) that BindOwnerApproval bound to
	// this one command: the command runs with the owner's authority without the command-shaped message checks of the
	// direct --owner-words path (owner_approval.go). Only AnswerAction sets it, never a flag.
	OwnerApproved *OwnerApproval
	// RemoteUsage reads the usage file of a session machine (nil = the local reading only).
	RemoteUsage func(machine string) ([]byte, error)
	// SSH runs command on a clone-mode session machine, with stdin (clonemachine.go).
	SSH func(machine, stdin string, timeout time.Duration, command string) (int, string, string)
	// ObsDial dials the dashboard's address for ObsDown (nil = a TCP connect).
	ObsDial       func(addr string) error
	usageFiles    [][]byte               // the remote usage files of this pass
	usageRead     bool                   // usageFiles has been read in this pass
	inDaemon      bool                   // this process runs the daemon's passes
	stepErrs      int                    // run steps of the last pass that failed
	passSkipped   bool                   // the last pass did not run: another one held the lock
	outMu         sync.Mutex             // guards Out
	stableRunning sync.Map               // projects whose stable pass runs
	stableWG      sync.WaitGroup         // the stable passes
	reapWG        sync.WaitGroup         // the daemon's reaps waiting out their grace (reap.go)
	reaping       sync.Map               // tasks whose reap runs in this process
	autoUpdate    autoUpdateState        // the daemon's own update runs (selfupdate.go)
	TakeOver      bool                   // the daemon starts over another host's fresh daemon lock (daemonlock.go)
	standby       chan standbyResult     // the standby check running beside the passes (standby.go)
	takenOver     atomic.Pointer[string] // the host that took the daemon lock over; set once, ends this daemon
	loads         map[string]loadReading // CPU load per machine, see load.go
	poll          *prPoll                // the pass's one read of the open PRs; nil outside a pass
	queueSlow     bool                   // a PR is queued for CI over its budget: no refresh
	// DiskFree is (total, available) bytes of a path's filesystem; nil = statfs. Tests replace it.
	DiskFree func(path string) (uint64, uint64, error)
	// TmpRoots are the temp directories clean looks into; nil = os.TempDir, /tmp and /var/tmp (and /private/tmp on darwin). Tests replace them.
	TmpRoots   []string
	scratchEnv func() ([]string, string) // override the process environment scan in cleanup tests
	SysTmp     []string                  // the system temp directories, used when TmpRoots is nil; nil = systemTmp. Tests replace them.
}

// NewRunner opens the factory DB of the environment.
func NewRunner(e Env, out io.Writer) (*Runner, error) {
	s, err := OpenSQLite(e.DBPath())
	if err != nil {
		return nil, err
	}
	return &Runner{Env: e, Store: s, Tools: RealTools(e), Out: out, Poll: 2 * time.Second, RemoteUsage: readRemoteUsage, SSH: sshTransport,
		Log: Log{Path: filepath.Join(e.StateDir(), "events.jsonl"), Machine: s.Cfg("machine_name")}}, nil
}

func (r *Runner) actor() string {
	if r.Env.Actor != "" {
		return r.Env.Actor
	}
	return "owner"
}

func (r *Runner) printf(f string, a ...any) {
	r.outMu.Lock() // stable passes print beside the pass
	defer r.outMu.Unlock()
	fmt.Fprintf(r.Out, f, a...)
}

// runnerLock belongs to this runner call, not to child processes. A child
// forked while it is held may retain the file description until exec, so closing
// only our descriptor can leave the lock briefly held after the call returns.
// Background-job locks deliberately inherited by children use a separate path.
type runnerLock struct {
	*os.File
	once sync.Once
	err  error
}

func (l *runnerLock) Close() error {
	l.once.Do(func() {
		unlockErr := syscall.Flock(int(l.File.Fd()), syscall.LOCK_UN)
		l.err = errors.Join(unlockErr, l.File.Close())
	})
	return l.err
}

// lock takes the per-task lock file; wait=false returns nil while another process (a gate hook) holds it.
func (r *Runner) lock(task string, wait bool) *runnerLock {
	f, _ := r.lockErr(task, wait)
	return f
}

// lockErr is lock with the reason: errLockBusy when another holder has it, else the open or flock error.
func (r *Runner) lockErr(task string, wait bool) (*runnerLock, error) {
	dir := filepath.Join(r.Env.StateDir(), "locks")
	_ = os.MkdirAll(dir, 0o700)
	f, err := os.OpenFile(filepath.Join(dir, task+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	how := syscall.LOCK_EX
	if !wait {
		how |= syscall.LOCK_NB
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errLockBusy
		}
		return nil, err
	}
	return &runnerLock{File: f}, nil
}

var errLockBusy = errors.New("lock held by another process")

// ModelFor picks the session model: model_task / model_task-judge override, else risk_model or model. Fable is refused.
func (r *Runner) ModelFor(risky bool) (string, string, error) {
	m := r.Store.Cfg("model")
	if risky {
		m = r.Store.Cfg("risk_model")
	}
	if !strings.HasPrefix(m, "claude-") || strings.Contains(m, "fable") {
		return "", "", fmt.Errorf("model %q refused: use a claude-sonnet-* or claude-opus-* id (never Fable)", m)
	}
	eff := r.Store.Cfg("effort")
	switch eff {
	case "low", "medium", "high", "xhigh", "max":
	default:
		return "", "", fmt.Errorf("effort %q must be low, medium, high, xhigh or max", eff)
	}
	return m, eff, nil
}

// busy reports whether a run does work: its session writes or judges, or the runner runs its proofs or gate_cmd (the
// gate and the eval gate run while the run is still working). Only these runs count against max_concurrent.
func busy(state string) bool { return state == Working || state == Judging }

// waiting reports whether an unfinished run does no work: it waits for CI (gated), for the merge (judged, merging) or
// for the owner (held). These runs count against max_waiting, except one held only for a gate infrastructure failure:
// it waits on the machines, and counting it would let broken gate hosts stop dispatch.
func waiting(x *Run) bool {
	return (Active(x.State) && !busy(x.State)) || (heldForOwner(x) && !x.Eval && !infraHeld(x))
}

// runCounts is the number of busy and of waiting runs.
func (r *Runner) runCounts() (working, waits int, err error) {
	runs, err := r.Store.Runs()
	if err != nil {
		return 0, 0, fmt.Errorf("run state unreadable: %w", err)
	}
	for i := range runs {
		switch {
		case busy(runs[i].State):
			working++
		case waiting(&runs[i]):
			waits++
		}
	}
	return working, waits, nil
}

// runCapBlock says why the run caps hold a new run now ("" = they do not).
func (r *Runner) runCapBlock() string {
	if why := r.waitingBlock(); why != "" {
		return why
	}
	working, _, err := r.runCounts()
	if err != nil {
		return err.Error()
	}
	if limit := cfgInt(r.Store, "max_concurrent"); working >= limit {
		return fmt.Sprintf("max_concurrent=%d runs are working", limit)
	}
	return ""
}

// redMainFix reports whether t is the task named to fix its repo's red main.
func (r *Runner) redMainFix(t *Task) bool {
	if t.GHRepo == "" {
		return false
	}
	st, red := r.Store.RedMain(strings.ToLower(t.GHRepo))
	return red && fmt.Sprint(st["task"]) == t.ID
}

// capBypass says whether t may start past max_concurrent and max_waiting: it is its red main's fix task and the repo's
// last bypass run is over, so a renamed fix task cannot add a second one. Drain and budget limits still hold it.
func (r *Runner) capBypass(t *Task) bool {
	if !r.redMainFix(t) {
		return false
	}
	if prev := r.Store.Meta("redmain_bypass:" + strings.ToLower(t.GHRepo)); prev != "" {
		if x, _ := r.Store.Run(prev); x != nil && (Active(x.State) || waiting(x)) {
			return false
		}
	}
	return true
}

// waitingBlock is the max_waiting part of runCapBlock. Reaching the cap emits one dispatch.paused_waiting event; the
// next one comes only after the count has been seen below the cap again.
func (r *Runner) waitingBlock() string {
	_, waits, err := r.runCounts()
	if err != nil {
		return err.Error()
	}
	if limit := cfgInt(r.Store, "max_waiting"); waits >= limit {
		why := fmt.Sprintf("max_waiting=%d: %d runs wait for CI, a merge or the owner", limit, waits)
		if r.Store.Meta("waiting_paused") == "" {
			_ = r.Log.Emit("dispatch.paused_waiting", nil, Event{Data: map[string]any{"why": why, "waiting": waits, "max_waiting": limit}})
			_ = r.Store.SetMeta("waiting_paused", nowISO())
		}
		return why
	}
	if r.Store.Meta("waiting_paused") != "" {
		_ = r.Store.SetMeta("waiting_paused", "")
	}
	return ""
}

// Candidates are ready tasks a plain pass may start (config projects): deps done, spec set, spec gate passing.
func (r *Runner) Candidates() ([]Task, error) { return r.ReadyIn(csv(r.Store.Cfg("projects"))) }

// ErrRefused is a start the runner refuses (exit 3).
var ErrRefused = errors.New("refused")

// Start creates the clone and launches the task session for one task.
func (r *Runner) Start(id string) error {
	if _, err := r.Store.Runs(); err != nil {
		return fmt.Errorf("run state unreadable: %w", err)
	}
	t, err := r.Store.Task(id)
	if err != nil {
		return err
	}
	if why := r.reservedWork(id); why != "" {
		return fmt.Errorf("%w: %s is %s", ErrRefused, id, why)
	}
	if old, err := r.Store.Run(id); err != nil {
		return err
	} else if old != nil && old.RepairPending {
		return fmt.Errorf("%w: %s was repaired; the owner must use hivemill task retry %s", ErrRefused, id, id)
	}
	if t.Status != "todo" && t.Status != "in_progress" {
		return fmt.Errorf("%w: %s is %s; the runner starts todo or in_progress tasks", ErrRefused, id, t.Status)
	}
	if r.ProjectDraining(t.Project) {
		return fmt.Errorf("%w: project %s is in drain mode (`hivemill resume --project %s` lifts it)", ErrRefused, t.Project, t.Project)
	}
	if t.Kind == KindRelease { // no session: no spec gate, run cap or model usage applies
		return r.startRelease(t)
	}
	if probs := DispatchProblems(t.Acceptance); len(probs) > 0 {
		return fmt.Errorf("%w: %s fails the spec gate (`hivemill task lint %s`):\n  - %s", ErrRefused, id, id, strings.Join(probs, "\n  - "))
	}
	if why := r.taskBudgetReason(id); why != "" {
		return fmt.Errorf("%w: %s", ErrRefused, why)
	}
	ciNone, err := r.ciMode(t.Project)
	if err != nil {
		return err
	}
	if cmd, _ := r.projectGate(t.Project); ciNone && strings.TrimSpace(cmd) == "" {
		return fmt.Errorf("%w: %s: project %s has ci_gate none and no gate_cmd, so nothing would test it; set a gate_cmd or ci_gate pr",
			ErrRefused, id, t.Project)
	}
	// one dispatch at a time across processes (the edge pass, a stable pass, a start by hand): the checks below hold
	// until the run is saved
	dl, lockErr := r.lockErr("dispatch", false) // no wait: another channel may be preparing a start
	if errors.Is(lockErr, errLockBusy) {
		return fmt.Errorf("%w: another start is in progress; try again", ErrRefused)
	}
	if lockErr != nil {
		return fmt.Errorf("dispatch lock: %w", lockErr)
	}
	dispatching := true
	release := func() {
		if dispatching {
			dispatching = false
			dl.Close()
		}
	}
	defer release()
	old, _ := r.Store.Run(id)
	if old != nil && Active(old.State) {
		return fmt.Errorf("%w: %s already has an active run (%s)", ErrRefused, id, old.State)
	}
	if err := r.recordDailyUsage(time.Now()); err != nil {
		return fmt.Errorf("%w: %s", ErrRefused, err)
	}
	retry := r.retryPending(id, old)
	bypass := r.runCapBlock()
	if bypass != "" && !r.capBypass(t) {
		return fmt.Errorf("%w: %s", ErrRefused, bypass)
	}
	if r.Draining() {
		return fmt.Errorf("%w: drain mode is on (`hivemill resume` lifts it)", ErrRefused)
	}
	if r.ProjectDraining(t.Project) {
		return fmt.Errorf("%w: project %s is in drain mode (`hivemill resume --project %s` lifts it)", ErrRefused, t.Project, t.Project)
	}
	caps := r.ReadCaps(time.Now())
	if why := caps.DispatchBlock(r.Store, t.Project); why != "" {
		r.budgetEvent(why)
		r.usageAlert(caps, why)
		return fmt.Errorf("%w: %s", ErrRefused, why)
	}
	if caps.Probe {
		_ = r.Log.Emit("usage.probe", nil, Event{TaskID: id, Data: map[string]any{"why": caps.UsageUnknown(r.Store),
			"note": "one run starts to refresh the stale usage reading; no second run until it is fresh"}})
	} else {
		_ = r.Store.SetMeta("usage_alerted", "")
	}
	if live, _ := r.Store.OldPipelineLive(id); len(live) > 0 {
		return fmt.Errorf("%w: %s has live agents of the old pipeline (%s); stop them first", ErrRefused, id, strings.Join(live, ", "))
	}
	if t.RepoPath == "" || t.GHRepo == "" {
		return fmt.Errorf("%w: %s: its project has no repo_path or gh_repo", ErrRefused, id)
	}
	risky, why := r.CoderRisk(t, nil)
	model, effort, err := r.ModelFor(risky)
	if err != nil {
		return err
	}
	branch, err := r.startBranch(t)
	if err != nil {
		return err
	}
	if branch != t.Branch && t.PRURL != "" {
		// a switch to a fresh branch drops the old PR link in the store; keep the copy in step
		x, err := r.Store.Task(t.ID)
		if err != nil {
			return err
		}
		t.PRURL = x.PRURL
	}
	// a retry stays with the previous attempt's commits: while another run is on that branch, it waits
	if retry && old.Branch != "" && old.Branch != branch {
		user, err := r.branchUser(id, t.GHRepo, old.Branch, "")
		if err != nil {
			return err
		}
		if user != "" {
			return fmt.Errorf("%w: %s: its retry waits: the run of %s works on %s", ErrRefused, id, user, old.Branch)
		}
	}
	// held until the run is saved: the removal of an ended run's remote worktree takes it too
	l := r.lock(id, false)
	if l == nil {
		return fmt.Errorf("%w: %s is busy; try again", ErrRefused, id)
	}
	locked := true
	unlock := func() {
		if locked {
			locked = false
			l.Close()
		}
	}
	defer unlock()
	if why := r.reservedWork(id); why != "" { // reserved since the check above: Reserve takes this lock
		return fmt.Errorf("%w: %s: %s", ErrRefused, id, why)
	}
	// the old attempt's processes go before the new attempt, whose rounds start at 1 again, checks out its branch in
	// the same worktree or starts anything; a reap that is not over refuses the start, and the next pass tries again
	if !r.reapAttempt(old) {
		return fmt.Errorf("%w: %s: the processes of its earlier attempt are still being stopped; try again", ErrRefused, id)
	}
	var pl Placement
	if caps.Probe { // the probe refreshes the local reading, which needs no remote read to be seen
		pl.Skipped = []string{"the usage probe runs only on the local core"}
	} else {
		pl = r.PickMachine()
	}
	// Even when no listed machine qualifies, the local fallback must be usable.
	if why := r.failedClaudeAuth(pl.Machine); why != "" {
		return fmt.Errorf("%w: %s", ErrRefused, why)
	}
	wt, err := r.Clone(t, branch)
	if err != nil {
		return err
	}
	mirror, remoteHome := "", ""
	if pl.Machine != "" && r.cloneMode(pl.Machine) { // its own clone there; the one here stays as the mirror
		rhome, err := r.remoteHomeOf(pl.Machine)
		remote := ""
		if err == nil {
			remote, err = r.remoteWorktree(pl.Machine, rhome, t, branch)
		}
		if err != nil {
			pl.Skipped, pl.Machine = append(pl.Skipped, pl.Machine+": "+err.Error()), ""
		} else {
			mirror, remoteHome, wt = wt, rhome, remote
		}
	} else if pl.Machine != "" {
		if why := r.cloneOn(pl.Machine, wt); why != "" {
			pl.Skipped, pl.Machine = append(pl.Skipped, pl.Machine+": "+why), ""
		}
	}
	if pl.Machine == "" && placementOn(r.Store) && caps.MemMB >= 0 && caps.MemMB < caps.MemMin {
		// DispatchBlock leaves the local floor to here when placement is on: no worker took it, so it runs here
		return fmt.Errorf("%w: memory: %d MB available, floor %d MB, and no session machine took it (%s)", ErrRefused, caps.MemMB,
			caps.MemMin, strings.Join(pl.Skipped, "; "))
	}
	// The worker guard (unchanged) lets a pane push only HEAD:factory/<task> for FACTORY_AGENT
	// claude-coder-t-NNNN(-aN); the lane's own suffix -a7 keeps the name apart from old-pipeline coders.
	name := "claude-coder-" + strings.ToLower(id) + "-a7"
	run := &Run{Task: id, Goal: t.Goal, Project: t.Project, Repo: t.GHRepo, Base: t.Base, Worktree: wt, Branch: branch, Agent: name,
		Continues: r.continuesFrom(id, branch),
		State:     Working, Round: 1, Risky: risky, RiskWhy: why, Model: model, Effort: effort, Dispatched: nowISO(), RoundStart: nowISO(),
		Criteria: len(Criteria(t.Acceptance)), CINone: ciNone, Machine: pl.Machine, WorkflowAgents: workflowAgents(r.Store, t),
		Mirror: mirror, RemoteHome: remoteHome}
	if retry {
		run.PriorFail = priorFail(old)
		if old.NotStarted != "" {
			run.Unsent = old.Unsent
			// Moving after an infrastructure failure is the same attempt, not a
			// fresh allowance of gate, judge, CI, or guard rounds.
			run.Round, run.GateBlocks, run.GateBlocksTotal = old.Round, old.GateBlocks, old.GateBlocksTotal
			run.JudgeRounds, run.CIRounds, run.JudgeBlocks = old.JudgeRounds, old.CIRounds, old.JudgeBlocks
			run.Refreshes, run.RerunFailures, run.BlockStops = old.Refreshes, old.RerunFailures, old.BlockStops
			run.NotRunReturns = old.NotRunReturns
			run.GuardBlocks, run.LastBlock, run.Resumes = old.GuardBlocks, old.LastBlock, old.Resumes
			run.LastGuardText, run.LastGuardBlock = old.LastGuardText, old.LastGuardBlock
		}
	}
	// Check the final placement, including the local fallback after a clone
	// failure. A login refusal leaves the task and any retry mark untouched.
	checked, err := r.prepareLaunch(run, r.taskLaunch(run))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRefused, err)
	}
	// A reused clone may hold the review files of an earlier run of this task: they would make the gate treat the new
	// session's first mid-work stop as a gate attempt, and they describe another head. An old blocked.md would end its /goal.
	for _, f := range []string{"findings.json", "evidence.json", "blocked.md", "status.json"} {
		if mirror == "" { // remoteWorktree removed them in a remote worktree
			_ = os.Remove(filepath.Join(wt, ".hivemill", f))
		}
	}
	if err := r.saveStarted(run, t); err != nil {
		return err
	}
	if bypass != "" { // marked under the dispatch lock: the next start of the repo sees this run
		_ = r.Store.SetMeta("redmain_bypass:"+strings.ToLower(t.GHRepo), id)
		_ = r.Log.Emit("dispatch.redmain_bypass", run, Event{Data: map[string]any{"task": id, "repo": strings.ToLower(t.GHRepo), "cap": bypass}})
	}
	unlock()
	release()
	_ = r.Log.Emit("task.dispatched", run, Event{Model: model, Effort: effort, Data: map[string]any{"risky": risky, "why": why,
		"machine": machineLabel(pl.Machine), "skipped": pl.Skipped, "workflow": run.WorkflowAgents > 0}})
	_ = r.Store.TaskStatus(id, "in_progress", "")
	_ = r.Store.Event(r.actor(), "task", id, "run-dispatch", map[string]any{"agent": name, "model": model, "risky": risky})
	kick := Kickoff(run, t) + r.kickoffBudgetNote(id)
	if of := r.continuedTask(run); of != "" {
		kick += continuedNote(run, of)
	} else if o, b := r.freshSource(run); o != "" {
		kick += freshNote(o, b)
	}
	if old == nil {
		if m := r.retryMark(id); m.Of == "initial" && m.Note != "" {
			kick += "\nThe task was requeued before its first attempt. Note: " + m.Note
		}
	}
	if retry {
		m := r.retryMark(id)
		pr := run.PRURL // adopted above; else the open one of the branch: a recorded one may be closed
		if pr == "" {
			pr = r.openPR(run)
		}
		if o, _ := r.freshSource(run); o != "" && old != nil && old.Branch != branch {
			kick = freshRetryBrief(m.N+1, old, branch, m.Note) + kick
		} else {
			kick = retryBrief(m.N+1, old, branch, pr, m.Note) + kick
		}
	}
	if err := r.launchCheckedTask(run, checked, r.goalPrompt(Harness, run, t, kick)); err != nil {
		return err
	}
	r.printf("RUN %s: %s (%s, effort %s%s) in %s on %s\n", id, name, model, effort, riskNote(risky, why), run.Worktree,
		machineLabel(pl.Machine))
	return nil
}

// saveStarted adopts the PR the new run continues and saves the run, under one lock: the sweep must not close that PR
// in between, and of two starts on one branch only the first is saved.
func (r *Runner) saveStarted(run *Run, t *Task) error {
	l := r.lock(prLock, true)
	if l == nil {
		return fmt.Errorf("%w: cannot acquire PR coordination lock; run not started", ErrRefused)
	}
	defer l.Close()
	if why := r.reservedWork(run.Task); why != "" { // a re-file or origin may have been reserved during this start
		return fmt.Errorf("%w: %s: %s", ErrRefused, run.Task, why)
	}
	user, err := r.branchUser(run.Task, run.Repo, run.Branch, "")
	if err != nil {
		return err
	}
	if user != "" {
		return fmt.Errorf("%w: %s: the run of %s works on %s", ErrRefused, run.Task, user, run.Branch)
	}
	if err := r.adoptPR(run, t); err != nil { // before the save: a pass must not see the run without its PR
		return err
	}
	if err := r.undoBudgetDraft(run, t); err != nil {
		return err
	}
	return r.Store.PutRun(run)
}

// taskEnv is the environment of a task session, started or relaunched: the noreply identity, the scrub terms and,
// for a run that continues the branch of an older task, that task for the guard's push pin.
func (r *Runner) taskEnv(run *Run) map[string]string {
	env := map[string]string{runMarkerVar: runMarker(run)} // reap.go: what the session starts carries its run
	if old := r.continuedTask(run); old != "" {
		env[guard.PushTaskVar] = old
	}
	if email := r.Store.FactoryCfg("noreply_email"); email != "" {
		env["GIT_AUTHOR_EMAIL"], env["GIT_COMMITTER_EMAIL"] = email, email
		env["GIT_AUTHOR_NAME"], env["GIT_COMMITTER_NAME"] = nameOf(email), nameOf(email)
	}
	if terms := r.Store.FactoryCfg("scrub_terms_file"); terms != "" {
		env["SCRUB_TERMS_FILE"] = terms
	}
	return env
}

func (r *Runner) taskLaunch(run *Run) Launch {
	return Launch{Role: "task", Name: run.Agent, Cwd: run.Worktree, Model: run.Model, Effort: run.Effort,
		PromptFile: filepath.Join(r.Env.Home, "roles", "hivemill", "task.md"), Env: r.taskEnv(run), Machine: run.Machine}
}

// launchTask starts a task whose run is already recorded, such as an evaluation.
func (r *Runner) launchTask(run *Run, kickoff string) error {
	checked, err := r.prepareLaunch(run, r.taskLaunch(run))
	if err != nil {
		return r.taskLaunchFailed(run, err)
	}
	return r.launchCheckedTask(run, checked, kickoff)
}

func (r *Runner) launchCheckedTask(run *Run, checked *checkedLaunch, kickoff string) error {
	name := run.Agent
	if list, ok := Terminals(r.Tools); ok && alive(list, true, name) {
		r.Close(name) // a session left open by an earlier FAIL; its transcript stays resumable by session id
	}
	if os.MkdirAll(r.procDir(), 0o700) == nil { // the run's end scans its worktree (reap.go)
		file := r.procFile(run.Task)
		if run.Machine != "" {
			file += machineExt
		}
		_ = touchGroups(file) // never truncated: groups of an earlier round not reaped yet stay
	}
	checked.Kickoff = kickoff
	if _, err := r.startSession(run, checked); err != nil {
		return r.taskLaunchFailed(run, err)
	}
	return nil
}

func (r *Runner) taskLaunchFailed(run *Run, err error) error {
	if stop, ok := err.(totalBudgetStop); ok {
		r.fail(run, string(stop))
		return err
	}
	if !r.requeueUnchecked(run, err, "") {
		r.fail(run, "the session did not start: "+err.Error())
		_ = r.Store.PutRun(run)
	}
	return err
}

// kickoffEnd is the last line of a kickoff.
func kickoffEnd(run *Run) string {
	return fmt.Sprintf("\nBranch %s, base %s. Follow your role steps: push, open the PR and stop; the runner watches CI.", run.Branch, run.Base)
}

const runnerProofNote = "\nThe factory gate owns all [runner] proofs. Do not run these commands or claim results. In the PR acceptance walk write 'Criterion N: runner proof pending' with its number. Omit those IDs from .hivemill/evidence.json. If all are [runner], no evidence file is needed. The gate runs them on the pushed head.\n"

// Kickoff is the first message of a task session: the task itself, so the session needs no lookup.
func Kickoff(run *Run, t *Task) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are `%s`, the factory task. Your task is %s: %s.\n\nSpec:\n%s\n\nAcceptance criteria (number. criterion, then its proof):\n",
		run.Agent, t.ID, t.Title, strings.TrimSpace(t.Spec))
	hasRunner := false
	for _, c := range Criteria(t.Acceptance) {
		hasRunner = hasRunner || c.RunnerOnly
		// The whole criterion text, not only its proof: the text says what the proof must show (fixtures, exact strings).
		fmt.Fprintf(&b, "%d. %s\n", c.ID, c.Text)
	}
	if hasRunner {
		b.WriteString(runnerProofNote)
	}
	b.WriteString(uiSkillNote(t))
	if run.WorkflowAgents > 0 {
		fmt.Fprintf(&b, "\n%s\n", workflowRequest(run.WorkflowAgents))
	}
	if run.CINone {
		b.WriteString("\nThis project has no PR checks (ci_gate none): the factory runs the project's gate command as the CI.\n")
	}
	b.WriteString(kickoffEnd(run))
	return b.String()
}

// Clone makes (or reuses) the task's own clone under <home>/worktrees: objects shared with the project checkout,
// origin set to the project's own origin, branch from origin/<base>, the public-text pre-push hook installed and
// .hivemill/ ignored through the clone's .git/info/exclude.
func (r *Runner) Clone(t *Task, branch string) (string, error) {
	g := r.Tools.Git
	wt := filepath.Join(r.Env.Home, "worktrees", t.Goal+"-"+t.ID)
	if fi, err := os.Stat(filepath.Join(wt, ".git")); err == nil && fi.IsDir() {
		rc, expected, _ := g(t.RepoPath, "remote", "get-url", "--all", "origin")
		expected = strings.TrimSpace(expected)
		if rc != 0 || expected == "" || strings.ContainsAny(expected, "\r\n") {
			return "", fmt.Errorf("%w: project checkout must have one readable origin URL", ErrRefused)
		}
		for _, args := range [][]string{{"remote", "get-url", "--all", "origin"}, {"remote", "get-url", "--push", "--all", "origin"}} {
			rc, actual, _ := g(wt, args...)
			if rc != 0 || strings.TrimSpace(actual) != expected {
				return "", fmt.Errorf("%w: task clone origin differs from project checkout; restore its origin before retrying", ErrRefused)
			}
		}
		g(wt, "fetch", "-q", "origin") // another run may have pushed to the branch; offline, the local one serves
		if rc, _, errs := g(wt, "checkout", "-q", branch); rc != 0 {
			if rc, _, errs2 := g(wt, "checkout", "-q", "-B", branch, "origin/"+t.Base); rc != 0 {
				return "", fmt.Errorf("clone %s: cannot check out %s: %s %s", wt, branch, errs, errs2)
			}
		}
		g(wt, "merge", "-q", "--ff-only", "origin/"+branch) // best effort: unpushed local commits stay
	} else {
		if _, err := os.Stat(wt); err == nil {
			return "", fmt.Errorf("%w: %s exists but is not a clone; remove it", ErrRefused, wt)
		}
		rc, url, errs := g(t.RepoPath, "remote", "get-url", "origin")
		if rc != 0 || url == "" {
			return "", fmt.Errorf("%s has no origin URL: %s", t.RepoPath, errs)
		}
		cow := false
		if GOOS == "darwin" {
			if err := r.cowClone(t, wt, url); err != nil {
				r.printf("%s: copy-on-write clone: %v (full clone instead)\n", t.ID, err)
			} else {
				cow = true
			}
		}
		steps := [][]string{
			{t.RepoPath, "-c", "protocol.file.allow=always", "clone", "-q", "--shared", "--no-checkout", t.RepoPath, wt},
			{wt, "remote", "set-url", "origin", url},
			{wt, "fetch", "-q", "origin"},
		}
		for _, s := range steps {
			if cow {
				break
			}
			if rc, _, errs := g(s[0], s[1:]...); rc != 0 {
				_ = os.RemoveAll(wt)
				return "", fmt.Errorf("clone %s: git %s: %s", wt, s[1], firstLine(errs))
			}
		}
		start := "origin/" + t.Base // a recreated clone continues the pushed branch, never restarts it
		if rc, _, _ := g(wt, "rev-parse", "--verify", "-q", "refs/remotes/origin/"+branch); rc == 0 {
			start = "origin/" + branch
		}
		if rc, _, errs := g(wt, "checkout", "-q", "-f", "-B", branch, start); rc != 0 {
			_ = os.RemoveAll(wt)
			return "", fmt.Errorf("clone %s: git checkout: %s", wt, firstLine(errs))
		}
	}
	if err := r.prepareClone(wt); err != nil {
		return "", err
	}
	if err := TrustClone(r.Env, wt); err != nil {
		fmt.Fprintf(os.Stderr, "hivemill: trust %s: %v (the trust dialog may show)\n", wt, err)
	}
	return wt, r.Store.TaskClone(t.ID, wt, branch)
}

// cloneTree copies a directory tree copy-on-write (APFS clonefile through cp -c): unchanged files share disk blocks.
var cloneTree = func(src, dst string) error {
	if out, err := exec.Command("cp", "-c", "-R", src, dst).CombinedOutput(); err != nil {
		return fmt.Errorf("cp -c: %v: %s", err, firstLine(string(out)))
	}
	return nil
}

// cowClone makes a task clone on macOS as a copy-on-write copy of one base checkout per project and base branch
// (<state>/base/<project>-<base>, kept at origin/<base>), so a task costs only the files it changes, not the whole
// tree (2026-11-27: 25 clones of one app repo took 49 GB, about 2 GB of tracked files each). The caller checks out the task
// branch; on an error the caller makes a full clone.
func (r *Runner) cowClone(t *Task, wt, url string) error {
	g := r.Tools.Git
	base := filepath.Join(r.Env.StateDir(), "base", t.Project+"-"+t.Base)
	if l := r.lock("base-"+t.Project+"-"+t.Base, true); l != nil {
		defer l.Close()
	}
	if fi, err := os.Stat(filepath.Join(base, ".git")); err != nil || !fi.IsDir() {
		_ = os.RemoveAll(base)
		_ = os.MkdirAll(filepath.Dir(base), 0o755)
		for _, s := range [][]string{
			{t.RepoPath, "-c", "protocol.file.allow=always", "clone", "-q", "--shared", "--no-checkout", t.RepoPath, base},
			{base, "remote", "set-url", "origin", url},
		} {
			if rc, _, errs := g(s[0], s[1:]...); rc != 0 {
				_ = os.RemoveAll(base)
				return fmt.Errorf("base %s: git %s: %s", base, s[1], firstLine(errs))
			}
		}
	}
	for _, s := range [][]string{{"fetch", "-q", "origin"}, {"checkout", "-q", "-f", "--detach", "origin/" + t.Base}} {
		if rc, _, errs := g(base, s...); rc != 0 {
			return fmt.Errorf("base %s: git %s: %s", base, s[0], firstLine(errs))
		}
	}
	if err := cloneTree(base, wt); err != nil {
		_ = os.RemoveAll(wt)
		return err
	}
	// the copy has new inodes, so every index entry looks changed: refresh it from content, which rewrites no file
	_, _, _ = g(wt, "update-index", "-q", "--refresh")
	return nil
}

func (r *Runner) prepareClone(wt string) error {
	gitDir := filepath.Join(wt, ".git")
	ex := filepath.Join(gitDir, "info", "exclude")
	_ = os.MkdirAll(filepath.Dir(ex), 0o755)
	b, _ := os.ReadFile(ex)
	if !strings.Contains(string(b), "/.hivemill/") {
		if err := os.WriteFile(ex, append(b, []byte("\n/.hivemill/\n")...), 0o644); err != nil {
			return err
		}
	}
	_ = os.MkdirAll(filepath.Join(wt, ".hivemill"), 0o755)
	hook, err := PrePushHook(r.Env.Home)
	if err != nil {
		return err
	}
	_ = os.MkdirAll(filepath.Join(gitDir, "hooks"), 0o755)
	return os.WriteFile(filepath.Join(gitDir, "hooks", "pre-push"), []byte(hook), 0o755)
}

func (r *Runner) fail(run *Run, reason string) {
	// A task that ends on its gate (the block cap, or idle after a block) with a proof that cannot pass is the planner's
	// to re-file. Budget, a closed PR and other failures are not about the proof, whatever the last block said.
	defect := ""
	if strings.HasPrefix(reason, "gate blocked ") || strings.HasPrefix(reason, "stalled: ") {
		if run.SpecDefect != "" && commitRe.MatchString(run.SpecDefectHead) {
			if rc, head, _ := r.at(run).git(run.Worktree, "rev-parse", "HEAD"); rc == 0 && strings.TrimSpace(head) == run.SpecDefectHead {
				defect = run.SpecDefect
			}
		}
	}
	if defect == "" { // every failure that is not a confirmed spec defect drops the classification, so nothing reads it later
		run.SpecDefect, run.SpecDefectHead = "", ""
	}
	if defect != "" && !strings.Contains(reason, specDefect) {
		reason += "; " + defect // a stall's reason does not quote the block
	}
	run.State, run.Outcome, run.FailReason, run.Ended = Failed, "failed", reason, nowISO()
	run.FailKind = ""
	if defect != "" {
		run.FailKind = reasonSpecDefect
	} else if strings.HasPrefix(reason, "budget: ") {
		run.FailKind = reasonBudget // the PR sweep keeps its PR (keepBudgetPR)
	}
	run.HookStarted, run.OwnerMerge = "", ""
	_ = r.Store.TaskStatus(run.Task, "blocked", "owner")
	_ = r.Store.Event(r.actor(), "task", run.Task, "run-fail", truncate(reason, 900))
	if !run.Eval {
		r.endSessions(run) // the $ and tokens of a failed run reach the event log too (evalFinish writes its own)
	}
	data := map[string]any{"reason": truncate(reason, 900), "attempt": run.Dispatched}
	if defect != "" {
		data["reason_kind"] = reasonSpecDefect
	}
	_ = r.Log.Emit("task.failed", run, Event{Data: data})
	if run.Eval {
		r.evalFinish(run, Failed, "failed: "+truncate(reason, 300))
		if saved, err := r.Store.Run(run.Task); err == nil && saved != nil && !Active(saved.State) {
			r.reapRun(run, "failed") // an unsaved fail leaves the run active for the next pass: its processes stay
		}
		return
	}
	err := r.Store.PutRun(run) // before the close: an unsaved state would be resumed by the next pass
	r.repointRefiles()         // after the save: it reads the run state
	r.closeSessions(run)
	if err == nil { // an unsaved fail leaves the run active for the next pass: its processes stay
		r.reapRun(run, "failed") // a run failed from its own gate hook may end with the hook here: the next pass reaps it
	}
}

// resume sends text to the same task session and starts a new round. A session whose pane has closed is relaunched by
// its session id with text as its first message.
func (r *Runner) resume(run *Run, text string) { r.resumeAs(run, "resume", text) }

// resumeAs is resume with the kind a prompt to the warm session is recorded under (a relaunch records its own).
func (r *Runner) resumeAs(run *Run, kind, text string) {
	if r.mergedNoRound(run) {
		return
	}
	if r.stopTotalBudget(run) {
		return
	}
	// The last round's findings describe an older head: keep them as findings-rN.json, so the new round's mid-work stops
	// are deferred until the session writes fresh findings.
	if run.Worktree != "" {
		dir := filepath.Join(run.Worktree, ".hivemill")
		old := fmt.Sprintf("findings-r%d.json", run.Round)
		if err := r.at(run).rename(filepath.Join(dir, "findings.json"), filepath.Join(dir, old)); err != nil {
			r.printf("%s: %v\n", run.Task, err)
			text = "First move .hivemill/findings.json to .hivemill/" + old + " (the factory could not). " + text
		}
	}
	run.State, run.Round, run.GateBlocks, run.BlockStops, run.LastBlock = Working, run.Round+1, 0, 0, ""
	run.SpecDefect, run.SpecDefectHead = "", ""
	run.Diverged = "" // BlockHead stays: a head the gate blocked is not followed in a later round either
	run.Handoff = ""  // the wait is over; the next gate pass parks again
	run.RoundStart = nowISO()
	run.LongPct, run.LongResumed, run.LongOutage = 0, "", ""
	run.HookStarted, run.RejectedHead, run.RejectedText, run.RejectedTree = "", "", "", ""
	if run.Head != "" { // sent back for more work: this head must not go to evaluation unchanged (rescueOpenPR)
		run.RescuedHead = run.Head
	}
	_ = r.Store.TaskStatus(run.Task, "in_progress", "")
	if t, err := r.Store.Task(run.Task); err == nil {
		for _, c := range Criteria(t.Acceptance) {
			if c.RunnerOnly {
				text += runnerProofNote
				break
			}
		}
	}
	text += r.writeStatus(run, "", nil)
	send := r.Prompt
	list, listed := Terminals(r.Tools)
	relaunch := listed && !alive(list, true, run.Agent) && !(run.Machine != "" && machineDown(r.Tools, run.Machine)) &&
		r.sessionID(run.Task, run.Agent) != ""
	if relaunch {
		send = func(name, text string) error { return r.resumeSession(run, name, text) }
	}
	if err := send(run.Agent, text); err != nil {
		if stop, ok := err.(totalBudgetStop); ok {
			r.fail(run, string(stop))
			return
		}
		if !r.requeueUnchecked(run, err, text) {
			r.fail(run, "cannot reach the task session: "+err.Error())
		}
		return
	}
	if !relaunch {
		r.recordPrompt(run, "task", kind, text)
	}
	_ = r.Store.Event(r.actor(), "task", run.Task, "run-resume", truncate(text, 300))
}

// mergedNoRound ends a run whose PR is MERGED as done, the way a runner merge does, and reports whether it did: no new
// round starts on work that is already on main. An unreadable PR or a PR in another state starts the round as before.
func (r *Runner) mergedNoRound(run *Run) bool {
	if run.PRURL == "" || run.Eval {
		return false
	}
	pr, err := r.prView(run)
	if err != nil || pr.State != "MERGED" || run.Worktree == "" {
		return false
	}
	// a local head the PR does not hold is not on main: it needs its round (an unreadable head ends nothing)
	if rc, head, _ := r.at(run).git(run.Worktree, "rev-parse", "HEAD"); rc != 0 || strings.TrimSpace(head) != pr.HeadRefOid {
		return false
	}
	run.Unattended = false
	_ = r.Log.Emit("run.reconciled", run, Event{Data: map[string]any{"repaired": []string{"PR merged before a new round"}}})
	r.finish(run, pr)
	return true // an unsaved merge leaves the run as it was with a hold: the next pass reconciles it, no round starts
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// holdStatusCmd is the command that prints a held run's judge reasons whole (hivemill run status).
func holdStatusCmd(task string) string { return "hivemill run status " + task }

// cutNamingStatus is truncate that, when it cuts, names the command that prints the whole text.
func cutNamingStatus(task, s string, n int) string {
	if len(s) <= n {
		return s
	}
	return truncate(s, n) + " ... (full reasons: " + holdStatusCmd(task) + ")"
}

// judgeHoldText is the hold text judged writes for a judge HOLD with these reasons.
func judgeHoldText(reasons []string) string {
	return "judge HOLD: " + truncate(strings.Join(reasons, "; "), 500)
}

// JudgeHoldReasons returns every reason of the judge HOLD the run is held on, whole: the ones saved with the hold, or
// for a run held before they were saved, the reasons of its newest HOLD verdict. Only reasons that wrote the run's
// current hold text count (an overrule note after it aside): a hold of another round or kind shows none. Nil when the
// run is not held on such a judge HOLD or no reasons were kept.
func JudgeHoldReasons(run *Run) []string {
	hold := baseHold(run.MergeHold)
	if !strings.HasPrefix(hold, "judge HOLD: ") {
		return nil
	}
	if len(run.HoldReasons) > 0 && judgeHoldText(run.HoldReasons) == hold {
		return run.HoldReasons
	}
	for i := len(run.Verdicts) - 1; i >= 0; i-- {
		if v := run.Verdicts[i]; v.Verdict == VerdictHold && len(v.Reasons) > 0 && judgeHoldText(v.Reasons) == hold {
			return v.Reasons
		}
	}
	return nil
}

// holdCut reports whether hold, a judge HOLD text, shows less than the run's judge reasons.
func holdCut(run *Run, hold string) bool {
	const p = "judge HOLD: "
	reasons := JudgeHoldReasons(run)
	return strings.HasPrefix(hold, p) && len(reasons) > 0 && baseHold(hold) != p+strings.Join(reasons, "; ")
}

// Pass reads every open PR with one query (prpoll.go), advances every active run once, checks for a revert, then starts
// ready tasks. A project on the stable channel is not run here: the pass starts the stable binary for it (PassProject).
func (r *Runner) Pass(startNew bool) error {
	if r.runningStable() {
		return fmt.Errorf("%w: stable passes require run --project ID", ErrRefused)
	}
	return r.pass("", startNew)
}

// PassProject is the pass of one project, whatever its channel (`hivemill run --project ID`).
func (r *Runner) PassProject(project string, startNew bool) error {
	if err := r.checkProject(project); err != nil {
		return err
	}
	if err := r.pass(project, startNew); err != nil {
		return err
	}
	switch {
	case r.passSkipped:
		return ErrPassSkipped
	case r.stepErrs > 0:
		return fmt.Errorf("project %s: %d steps of the pass failed", project, r.stepErrs)
	}
	return nil
}

// pass runs the projects of this process, or only the project `only`, which has its own pass lock.
func (r *Runner) pass(only string, startNew bool) error {
	r.stepErrs, r.passSkipped = 0, false
	// Resolve each project's routing once per pass, not once per run row.
	owned := map[string]bool{}
	lockName, mine := "pass", func(p string) bool {
		if yes, seen := owned[p]; seen {
			return yes
		}
		yes := r.Delegate(p) == ""
		owned[p] = yes
		return yes
	}
	if only != "" && r.stableFor(only) == "" { // an edge project: never beside the full pass
		mine = func(p string) bool { return p == only }
	} else if only != "" {
		lockName, mine = "pass-"+only, func(p string) bool { return p == only }
	}
	// the daemon reuses the Runner: each pass, a skipped one too, reads the machines again
	r.usageFiles, r.usageRead = nil, false
	if only == "" && !r.inDaemon {
		defer r.waitStable() // registered first, so it runs after the pass lock is released
	}
	l, lerr := r.lockErr(lockName, false) // one pass at a time: a timer tick that finds a pass running exits at once
	if lerr != nil && !errors.Is(lerr, errLockBusy) {
		return fmt.Errorf("pass lock %s: %w", lockName, lerr) // not a skip: a broken lock dir must fail the pass
	}
	if l == nil {
		r.passSkipped = true
		r.printf("another pass is running; skipped\n")
		return nil
	}
	defer l.Close()
	if err := r.recordDailyUsage(time.Now()); err != nil {
		r.printf("daily usage accounting: %s\n", err)
	}
	if only == "" {
		r.stablePasses(startNew) // first: nothing that fails below holds a stable project back
	}
	if only == "" {
		// The coordinator owns shared maintenance. A project child must not
		// rewrite another binary's export or clean another project's jobs.
		if err := r.WriteGuardExport(time.Now()); err != nil {
			r.printf("hivemill: %v\n", err)
		}
		r.pushGuardExports(time.Now())
		r.reapEnded("ended")            // a run ended by a path that did not reap it
		defer r.removeRemoteWorktrees() // after the runs advanced: an ended one gives its worktree back
	}
	list, ok := Terminals(r.Tools)
	runs, err := r.Store.Runs()
	if err != nil {
		return err
	}
	defer r.countGH()() // the gh calls of this pass, for the digest
	if only == "" {
		r.sweepLocalCI() // shared queue and orphan recovery belong to the coordinator
		r.sweepReleases()
	}
	if runs, err = r.Store.Runs(); err != nil {
		return err
	}
	runs = slices.DeleteFunc(runs, func(x Run) bool { return !mine(x.Project) })
	r.poll = r.pollPRs(runs)
	defer func() { r.poll, r.queueSlow = nil, false }()
	r.queueSlow = r.queuedTooLong(runs)
	fifo(runs)
	for _, x := range runs {
		if !mine(x.Project) {
			continue
		}
		if heldForOwner(&x) && !x.Eval {
			if l := r.lock(x.Task, false); l != nil {
				if run, _ := r.Store.Run(x.Task); run != nil && heldForOwner(run) {
					r.checkHeld(run)
					r.answerHeld(run, list, ok)
					r.trackFlow(run)
					_ = r.Store.PutRun(run)
				}
				l.Close()
			}
		}
		if Active(x.State) {
			st, err := r.Advance(x.Task, list, ok)
			if err != nil {
				st = "error: " + firstLine(err.Error())
				r.stepErrs++
			}
			r.printf("%s: %s\n", x.Task, st)
			r.autoExtendRetry(x.Task) // after Advance released the run's lock
		}
	}
	r.reconcileLessonMerges(runs)
	if only == "" {
		if err := r.RefreshGoalTokens(context.Background(), time.Now()); err != nil {
			r.printf("goal token tally incomplete; cached totals retained\n")
		}
		if err := r.WarnGoalTokens(time.Now()); err != nil {
			r.printf("goal token warning delivery incomplete; retry pending\n")
		}
	}
	if err := r.revertCheck(mine); err != nil {
		r.stepErrs++
		r.printf("revert check: %v\n", err)
	}
	r.buildCop(mine)
	if only == "" {
		r.sweepPRs()
		r.repointRefiles() // a cancel by another tool, or a new dependency on an old id
		if err := r.reportUnstartable(); err != nil {
			r.stepErrs++
			r.printf("unstartable tasks: %v\n", err)
		}
	}
	paused := ""
	if only == "" {
		if err := r.blockerAlert(time.Now()); err != nil {
			r.printf("blocker alert: %v\n", err)
		}
		paused = r.waitingBlock()
	} else {
		_, waits, err := r.runCounts()
		if err != nil {
			return err
		}
		if limit := cfgInt(r.Store, "max_waiting"); waits >= limit {
			paused = fmt.Sprintf("max_waiting=%d", limit)
		}
	}
	if !startNew || r.Draining() {
		return nil
	}
	r.startReleasesFor(mine)
	pre := r.ReadCaps(time.Now())
	if why := pre.DispatchBlock(r.Store, ""); why != "" {
		r.budgetEvent(why)
		r.usageAlert(pre, why)
		r.printf("dispatch held: %s\n", why)
		return nil
	}
	if paused != "" {
		r.printf("dispatch held: %s\n", paused)
	}
	cands, err := r.Candidates()
	if err != nil {
		return err
	}
	capped := paused != ""
	for _, t := range cands {
		if t.Kind == KindRelease || r.ProjectDraining(t.Project) {
			continue
		}
		// past the caps only a red main's fix task starts; Start checks the caps again and decides
		if capped = capped || r.runCapBlock() != ""; capped && !r.redMainFix(&t) {
			continue
		}
		if !mine(t.Project) || r.ProjectDraining(t.Project) {
			continue
		}
		if err := r.Start(t.ID); err != nil {
			if !errors.Is(err, ErrRefused) {
				r.stepErrs++
			}
			r.printf("%s: %v\n", t.ID, err)
		}
	}
	return nil
}

// Advance runs one step of one run. It returns the state after the step.
func (r *Runner) Advance(task string, list []Terminal, listed bool) (string, error) {
	l := r.lock(task, false)
	if l == nil {
		return "busy (a gate is running)", nil
	}
	defer l.Close()
	run, err := r.Store.Run(task)
	if err != nil || run == nil {
		return "", err
	}
	defer func() {
		if r.poll != nil {
			r.trackFlow(run)
		}
		if run.State != Gated && (run.State != Merging || !r.ciNone(run.Project)) {
			r.endCIWait(run) // the run left the CI wait, however it did
		}
		_ = r.Store.PutRun(run)
	}()
	if run.State == Merging { // no budget stop here, still refresh for day and week caps
		r.syncActiveTranscripts(run)
	}
	if Active(run.State) && run.State != Merging && r.overBudget(run) {
		return run.State, nil
	}
	// before reconcile: a run past its working deadline is failed, not resumed (T-2223 was resumed 13 hours late)
	if listed && r.workingExpired(run, time.Now()) {
		return run.State, nil
	}
	if r.reconcile(run, list, listed) {
		return run.State, nil
	}
	if r.poll != nil && (run.State == Gated || run.State == Merging) {
		r.rerunPending(run)
	}
	if r.invalidateStaleGate(run) {
		return run.State, nil
	}
	switch run.State {
	case Working:
		if r.followPushedHead(run, list) {
			break
		}
		if !listed || !r.workingLimit(run, time.Now()) { // sessions that cannot be listed are never failed on time
			r.idleWatch(run, list)
		}
	case Gated:
		r.gated(run)
	case Judging:
	case Judged:
		r.judged(run)
	}
	if run.State == Merging {
		r.Merge(run)
	}
	return run.State, nil
}

func last(xs []string) string {
	if len(xs) == 0 {
		return ""
	}
	return xs[len(xs)-1]
}

func (r *Runner) gated(run *Run) {
	now := time.Now()
	if !r.ciPollDue(run, now) {
		return
	}
	pr, err := r.prView(run)
	if err != nil {
		r.ciPolled(run, now)
		run.MergeHold = err.Error()
		r.ciOverdue(run, now) // an unreadable PR is a pending one
		return
	}
	if r.poll != nil && pr.HeadRefOid != run.Head && run.Gated >= r.poll.at {
		return // pushed and gated after the poll: the next pass reads the new head
	}
	run.pr, run.prRead = pr, true
	run.MergeHold = "" // set again below by what still holds the run
	switch {
	case pr.State == "MERGED" && run.Eval:
		r.fail(run, "eval PR was merged outside the runner: eval runs are never merged")
	case pr.State == "MERGED":
		run.State = Merging
	case pr.State == "CLOSED":
		r.fail(run, "the PR was closed")
	case run.LocalCI.blocked(pr.HeadRefOid) && r.ciNone(run.Project): // before the conflict resume: no session is sent back to this head
		run.Head = pr.HeadRefOid
		r.holdGateTimeout(run)
	case pr.Mergeable == "CONFLICTING" && !judgeOnly(run): // a judge-only eval has no session: CI is read below
		run.History = append(run.History, fmt.Sprintf("round %d: the PR conflicts with %s", run.Round, run.Base))
		r.resume(run, fmt.Sprintf("Your PR conflicts with %s. Run `git fetch origin && git merge origin/%s`, resolve, re-run the "+
			"affected tests, %s.", run.Base, run.Base, pushAndStop))
	default:
		if judgeOnly(run) && r.evalHeadMoved(run, pr.HeadRefOid) {
			return
		}
		run.Head, run.MergeHold = pr.HeadRefOid, ""
		r.ciPolled(run, now)
		// only a judge-only eval gets here with a conflict; an UNKNOWN read while GitHub recomputes keeps the conflict
		// wait's start but waits for a current read: only a current CONFLICTING starts the conflict path
		conflict := pr.Mergeable == "CONFLICTING"
		switch {
		case pr.Mergeable == "MERGEABLE":
			run.CI.Conflict = 0
		case conflict && run.CI.Conflict == 0:
			run.CI.Conflict = now.Unix()
		}
		if r.regateMovedHead(run, pr.HeadRefOid, now) {
			return
		}
		// a head pushed after the handoff waits for its own, before CI or the judge sees it
		if wait, err := r.needsHandoff(run, pr.HeadRefOid); err != nil {
			run.MergeHold = "cannot check the handoff: " + err.Error()
			r.ciOverdue(run, now)
			return
		} else if wait {
			r.parkHandoff(run, pr.HeadRefOid)
			return
		}
		var verdict string
		var failed []string       // ci_gate none: what failed in gate_cmd
		var rows []map[string]any // PR checks: the failed rows, for their logs
		unsettled := false        // PR checks: green, held as pending until it settles
		none, err := r.ciMode(run.Project)
		if err != nil {
			run.MergeHold = err.Error()
			r.ciOverdue(run, now)
			return
		}
		// a conflicting head may never get its CI result: past ci_timeout_s the judge reads it as it stands
		limit := int64(cfgInt(r.Store, "ci_timeout_s"))
		conflictDue := conflict && now.Unix()-run.CI.Conflict >= limit
		if v, _ := run.LocalCI.verdict(pr.HeadRefOid); none && conflictDue && v == "pending" && r.localJobOf(run.Task, pr.HeadRefOid, true) == nil {
			r.evalJudgeConflict(run, fmt.Sprintf("local CI not started after %d s (ci_timeout_s)", limit)) // none is started now
			return
		}
		if none {
			if err := r.localCI(run, pr.HeadRefOid); err != nil {
				if conflictDue { // no gate_cmd result yet: the judge reads the conflict, and the job ends once it starts
					state := fmt.Sprintf("local CI pending after %d s (ci_timeout_s)", limit)
					if !errors.Is(err, errLocalCIRunning) {
						state = fmt.Sprintf("local CI has no result after %d s (ci_timeout_s): %s", limit, err)
					}
					r.evalJudgeConflict(run, state)
					if run.State != Gated {
						r.dropLocalCIJob(run.Task, pr.HeadRefOid)
					}
					return
				}
				run.MergeHold = err.Error()
				r.ciOverdue(run, now)
				return
			}
			r.postLocalCI(run)
			if run.LocalCI.blocked(pr.HeadRefOid) {
				r.holdGateTimeout(run)
				return
			}
			verdict, failed = run.LocalCI.verdict(pr.HeadRefOid)
		} else {
			verdict, rows = ciRows(pr.Checks)
			switch {
			case verdict != "green":
				run.CI.Green = 0
			case run.CI.Green == 0:
				run.CI.Green = now.Unix()
			}
			if verdict == "green" && !r.ciSettled(run, pr.Checks, now) {
				verdict, unsettled = "pending", true
			}
		}
		if judgeOnly(run) && !conflict && pr.Mergeable != "MERGEABLE" && verdict != "pending" {
			run.MergeHold = "the judge waits for GitHub to compute whether the PR can merge (mergeable " + or(pr.Mergeable, "empty") + ")"
			r.ciOverdue(run, now)
			return
		}
		switch verdict {
		case "red":
			if !none && r.flakyRerun(run, pr.HeadRefOid, rows) {
				run.MergeHold = "re-running failed jobs that passed on " + run.Base + " in the last 24 h"
				return
			}
			if judgeOnly(run) { // no session to send back: the judge reads the red CI
				r.evalJudgeRedCI(run, none, failed, rows, conflict)
				return
			}
			if run.Machine != "" && machineDown(r.Tools, run.Machine) {
				run.MergeHold = "CI is red; waiting for machine " + run.Machine + " to resume the session"
				r.ciOverdue(run, now)
				return
			}
			if none {
				r.redCI(run, failed)
			} else {
				r.ciRed(run, rows)
			}
		case "green":
			if conflict { // evalJudgeConflict replaces any red note and dedups on it
				r.evalJudgeConflict(run, "green")
				return
			}
			run.CINote = "" // a red or conflict note from a held judge start no longer holds
			r.startJudge(run)
		case "pending":
			if conflictDue {
				state := "pending"
				if unsettled {
					state = "green so far, not settled (a required check may be missing)"
				}
				state = fmt.Sprintf("%s after %d s (ci_timeout_s)", state, limit)
				if failed := finishedFailed(pr.Checks); !none && len(failed) > 0 {
					names := make([]string, len(failed))
					for i, c := range failed {
						names[i] = checkName(c)
					}
					state += "; failed checks: " + strings.Join(names, ", ")
				}
				r.evalJudgeConflict(run, state)
				return
			}
			fallthrough
		default:
			// in a pass, running Actions checks over budget are re-run (trackFlow); the rest alert the owner, and so does
			// a wait of twice the budget, which a series of short jobs can reach without one job running over it
			capped := now.Unix()-run.CI.Since >= 2*int64(cfgInt(r.Store, "ci_timeout_s"))
			if rows, actions := unfinishedActions(pr.Checks); capped || r.poll == nil || run.Eval || none || !actions || !slices.ContainsFunc(rows, onRunner) {
				r.ciOverdue(run, now)
			}
		}
	}
}

func (r *Runner) judged(run *Run) {
	v := run.Verdicts[len(run.Verdicts)-1]
	for _, j := range run.Judges {
		r.Close(j)
	}
	if run.Eval {
		r.evalFinish(run, Evaluated, "judge "+v.Verdict)
		return
	}
	if v.Verdict == VerdictMerge {
		run.HoldReasons = nil
		run.State = Merging
		return
	}
	if v.Verdict == VerdictHold {
		run.History = append(run.History, fmt.Sprintf("round %d: judge HOLD: %s", run.Round, cutNamingStatus(run.Task, strings.Join(v.Reasons, "; "), 300)))
		ha := run.HeldApproval
		// the hold keeps its short text (MergeHold is compared by approvals and the repeat-question check); the
		// reasons are kept whole beside it for run status
		run.HoldReasons = slices.Clone(v.Reasons)
		r.hold(run, judgeHoldText(v.Reasons))
		r.afterApproval(run, run.Head, ha, run.MergeHold, true, false)
		return
	}
	run.HoldReasons = nil // no judge HOLD stands any more
	reasons := strings.Join(v.Reasons, "; ")
	if v.Invalid && invalidVerdicts(run, v.Head) < 2 {
		// the judge's output was malformed (a misquoted criterion, no fenced JSON) twice in one session: that says
		// nothing about the PR. A fresh judge looks at the same head once before the task fails (2026-12-08: T-2391's
		// passing work was failed for a judge quote that ended in "(...)").
		run.History = append(run.History, fmt.Sprintf("round %d: judge gave no valid verdict; a fresh judge reads the same head", run.Round))
		_ = r.Log.Emit("judge.rejudge", run, Event{Data: map[string]any{"head": v.Head, "why": truncate(reasons, 300)}})
		r.startJudge(run)
		return
	}
	run.JudgeRounds++
	run.History = append(run.History, fmt.Sprintf("round %d: judge REJECT: %s", run.Round, truncate(reasons, 300)))
	if run.JudgeRounds >= cfgInt(r.Store, "judge_rounds_max") || v.Invalid {
		r.fail(run, fmt.Sprintf("judge REJECT x%d: %s", run.JudgeRounds, reasons))
		return
	}
	pr, err := PRView(r.Tools, run.PRURL) // before the prompt: the session cannot have edited the text yet
	head := run.JudgeHead
	again := err == nil && pr.HeadRefOid == head && rejudgeable(run, head)
	tree := ""
	if again { // the files the body-only path compares against: untracked ones the gate passed with stay allowed
		tree, again = r.at(run).treeDigest(run.Worktree)
		again = again && tree == run.LastGate.WorktreeDigest
	}
	textOnly := ""
	if again { // promised only when the runner can do it
		textOnly = " If only the PR title or body has to change, edit it and stop: make no commit, leave no new file (put a body file under " +
			".hivemill/ or outside the worktree) and write no new .hivemill/findings.json, and the same head goes to the judge again."
	}
	r.resumeAs(run, "judge", "The judge rejected the PR. Fix these, then "+pushAndStop+"."+textOnly+" The reasons:\n- "+
		strings.Join(v.Reasons, "\n- "))
	run.IdleNudges = 0 // a new round: a nudge of an earlier one must not fail this one at its first idle
	switch {
	case again && run.State == Working:
		run.RejectedHead, run.RejectedText, run.RejectedTree = head, prTextDigest(pr), tree
	case textOnly != "" && strings.Contains(run.Unsent, textOnly):
		// requeued unsent: the retried run has no rejected head, so it must not get the promise
		run.Unsent = strings.Replace(run.Unsent, textOnly, "", 1)
		_ = r.Store.PutRun(run)
	}
}

// invalidVerdicts counts the judge verdicts at head that were no valid verdict.
func invalidVerdicts(run *Run, head string) int {
	n := 0
	for _, x := range run.Verdicts {
		if x.Invalid && x.Head == head {
			n++
		}
	}
	return n
}

// Stop cancels a run: its terminals close and the task goes back to todo.
func (r *Runner) Stop(task string) error {
	// a gate of this task holds the lock and saves the run when it ends: cancel after it, or the cancel is lost
	l := r.lock(task, false)
	if l == nil {
		r.printf("%s: waiting for a running step of the task (a gate) to end\n", task)
		l = r.lock(task, true)
	}
	if l != nil {
		defer l.Close()
	}
	if t, err := r.Store.Task(task); err == nil && t.Kind == KindRelease {
		return r.stopRelease(task)
	}
	run, err := r.Store.Run(task)
	if err != nil || run == nil {
		return fmt.Errorf("no run for %s", task)
	}
	if run.State == Merged { // the step waited for has merged it
		return fmt.Errorf("%w: %s is merged already", ErrRefused, task)
	}
	// a stop must not lift an owner hold, and it revokes a retry that has not started yet
	run.HeldStop = stoppedOwnerHold(run) || heldForOwner(run)
	if m := r.retryMark(task); m.Of != "" {
		if m.Of == run.Dispatched && (run.State == Failed || (run.State == Cancelled && !stoppedRun(run))) && m.N > 0 {
			m.N-- // no session ran for the revoked retry
		}
		m.Of = ""
		if err := r.saveRetry(task, m); err != nil {
			return err
		}
	}
	r.closeSessions(run)
	r.endCIWait(run)
	if run.Flow != nil {
		r.enterFlow(run, "", "")
	}
	run.State, run.Outcome, run.Ended = Cancelled, "cancelled", nowISO()
	r.endSessions(run)
	_ = r.Log.Emit("task.cancelled", run, Event{})
	_ = r.Store.TaskStatus(task, "todo", "")
	if err = r.Store.PutRun(run); err == nil { // an unsaved cancel leaves the run active: its processes stay
		r.reapRun(run, "cancelled")
	}
	return err
}

// Status prints one line per run.
func (r *Runner) Status() error {
	runs, err := r.Store.Runs()
	if err != nil {
		return err
	}
	for _, x := range runs {
		hold := ""
		if (x.State == Merging || x.State == Gated || (x.State == Held && x.Handoff != "")) && x.MergeHold != "" {
			hold = " hold: " + truncate(x.MergeHold, 100)
		}
		if x.State == Working && x.Diverged != "" {
			hold = " " + x.Diverged
		}
		flow := ""
		if x.Flow != nil && (Active(x.State) || heldForOwner(&x)) {
			flow = " " + x.Flow.String()
		}
		r.printf("%s %-9s round %d blocks %d judge %d ci %d on %s %s%s%s\n", x.Task, x.State, x.Round, x.GateBlocksTotal, len(x.Verdicts),
			x.CIRounds, machineLabel(x.Machine), x.PRURL, flow, hold)
		if _, own, _ := r.taskLimit(x.Task); own != nil { // the global limit is not repeated on every row
			r.printf("  %s\n", r.TaskBudgetLine(x.Task))
		}
		if why := r.reservedWork(x.Task); why != "" {
			r.printf("  %s\n", why)
		}
	}
	return nil
}

// budgetEvent emits budget.reached once per reason and day.
func (r *Runner) budgetEvent(why string) {
	kind := "budget.reached"
	switch {
	case strings.HasPrefix(why, "budget:"):
	case strings.HasPrefix(why, "usage unknown:"):
		kind = "usage.unknown"
	default:
		return
	}
	dir := filepath.Join(r.Env.StateDir(), "locks")
	_ = os.MkdirAll(dir, 0o700)
	mark := filepath.Join(dir, "budget-"+time.Now().Format("2006-01-02"))
	if b, _ := os.ReadFile(mark); strings.Contains(string(b), why[:min(len(why), 32)]) {
		return
	}
	f, err := os.OpenFile(mark, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		fmt.Fprintln(f, why)
		f.Close()
	}
	_ = r.Log.Emit(kind, nil, Event{Data: map[string]any{"why": why}})
}

// failUnlessRescued fails a stalled or timed out run, unless an open PR takes it to evaluation (rescueOpenPR). The
// task session of a rescued run is closed, so that it does not change the worktree under the judge; a later round
// relaunches it.
func (r *Runner) failUnlessRescued(run *Run, reason string) {
	if !r.rescueOpenPR(run, reason) {
		r.fail(run, reason)
		return
	}
	r.Close(run.Agent)
}

// idleWatch nudges a task session that sits idle with no PR for 15 minutes (it stopped mid-work, e.g. while a
// background review was running); after a second idle spell the run is FAIL "stalled". A session with a running
// workflow or background job, or a fresh transcript, is busy. A running gate hook is not idleness: a session whose hook
// passed its timeout without a result fails as "gate hook timed out" instead.
func (r *Runner) idleWatch(run *Run, list []Terminal) {
	idle := false
	for _, t := range list {
		if t.Name == run.Agent {
			idle = t.Status == "idle" || t.Status == "done"
		}
	}
	if idle && r.failBlocked(run) {
		return
	}
	if !idle { // a session that works on has left its hook behind; its next stop records a new start
		run.HookStarted = ""
	}
	started, err := time.Parse(time.RFC3339, run.HookStarted)
	if err == nil && time.Since(started) < gateHookTimeout {
		run.IdleSince = ""
		return
	}
	quiet := time.Now().Add(-15 * time.Minute)
	if !idle || r.workflowBusy(run, quiet) || err != nil && r.backgroundBusy(run, quiet) { // err == nil: a hung gate hook
		run.IdleSince = ""
		return
	}
	if err == nil { // the hook passed its timeout without a result
		run.HookStarted, run.IdleSince = "", ""
		r.failUnlessRescued(run, fmt.Sprintf("gate hook timed out: no result after %d seconds", int(gateHookTimeout/time.Second)))
		return
	}
	if run.IdleSince == "" {
		run.IdleSince = nowISO()
		return
	}
	since, err := time.Parse(time.RFC3339, run.IdleSince)
	if err != nil || time.Since(since) < 15*time.Minute {
		return
	}
	run.IdleSince = ""
	// its head timed out twice and it has stopped: nothing for it to fix. Not before: a session at work is not closed
	if c := run.LocalCI; c != nil && c.blocked(c.Head) && r.atHead(run, c.Head) {
		r.holdGateTimeout(run)
		return
	}
	// sent back for red CI, and the CI of its head is still out: the session has nothing to do but wait. Once the result
	// is there it is nudged again before it can count as stalled
	if run.CIRounds > 0 && r.localCIPending(run) {
		run.IdleNudges = 0
		return
	}
	if text := r.guardShimBlock(run); text != "" {
		r.buildCopGuard(run, text)
	}
	if block, identity := r.guardBlock(run); block != "" && !r.guardAlreadyHandled(run, block, identity) {
		if prompt := r.onGuardBlock(run, block, identity); prompt != "" {
			if r.Prompt(run.Agent, prompt) == nil {
				r.recordGuardBlock(run, block, identity)
				r.recordPrompt(run, "task", "nudge", prompt)
			}
		}
		return
	}
	moved, undecided, textProblems := r.rejudgeFinished(run)
	if moved {
		return
	}
	failed := ""
	switch {
	case len(textProblems) > 0:
		failed = "the new PR title or body still fails: " + strings.Join(textProblems, "; ")
	}
	if run.IdleNudges >= 1 {
		why := "stalled: the task session stayed idle without a passing gate after a nudge"
		if run.Diverged != "" {
			why += "; " + run.Diverged
		}
		if failed != "" {
			why += "; " + failed
		} else if undecided {
			why += "; the runner could not decide on a PR-text-only fix (a read of the worktree, the task, the PR or its " +
				"mirror failed, or the public-text check of the commits did; see the runner log)"
		}
		r.failUnlessRescued(run, why)
		return
	}
	run.IdleNudges++
	nudge := "You stopped before your task was finished. Continue your role steps from where you are: finish the " +
		"review, write the .hivemill files, push, open the PR and stop; the runner watches CI."
	switch {
	case failed == "" && !undecided && firstBlockItem(run.LastBlock) != "":
		nudge += " The gate last blocked this round; fix its first missing item first: " + firstBlockItem(run.LastBlock)
	case failed != "":
		nudge = "You stopped, but " + failed + ". Edit it if it fails, and stop: make no commit."
	case undecided: // it may be a code fix in progress: nothing here tells it to hold a commit back
		nudge = "You stopped, but the runner could not yet decide whether only the PR title or body changed. If that " +
			"was your whole fix, stop again; otherwise continue your role steps: commit, write the .hivemill files, push and stop."
	}
	if run.Diverged != "" {
		nudge += " Note: " + run.Diverged + ". First run `git fetch origin && git merge --ff-only origin/" + run.Branch +
			"`. If that fails, do not merge or push over the branch: say so in .hivemill/blocked.md and stop."
	}
	if r.Prompt(run.Agent, nudge) == nil {
		r.recordPrompt(run, "task", "nudge", nudge)
	}
	_ = r.Log.Emit("session.nudged", run, Event{Role: "task"})
}

// firstBlockItem is the first problem of the run's last gate block (this round's: a new round clears it), scrubbed, on
// one line and capped at 300 bytes; "" when the run has no recorded block.
func firstBlockItem(block string) string {
	for _, l := range strings.Split(block, "\n") {
		if l = oneLine(ScrubSecrets(l), 300); l != "" {
			return l
		}
	}
	return ""
}

// usageAlert tells the owner once (until the gate opens again) that dispatch is held on usage and no probe can help:
// no reading has ever existed, or the last reading was over a cap.
func (r *Runner) usageAlert(c Caps, why string) {
	if !c.UsageHopeless(r.Store) || r.Store.Meta("usage_alerted") != "" {
		return
	}
	_ = r.Store.AlertFeed("hivemill-usage", "dispatch-held", "hivemill report")
	_ = r.Log.Emit("usage.alert", nil, Event{Data: map[string]any{"why": why}})
	_ = r.Store.SetMeta("usage_alerted", truncate(why, 200))
}

package hm

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// A project's required checks are commands that must pass on every head before it may merge (a root build, a second
// build of a bot ...). The project config holds them in projects.required_cmds (`hivemill project checks`, owner-
// reserved like `project gate`); without that, a committed .hivemill/required-checks on the project's base branch
// does, one command per line. The config wins when both exist. The gate runs each one itself on the run head, like the
// cmd: proof reruns, and records one RequiredRun per check; a head without a passing record for every check never
// passes the gate and never reaches the judge. A project with neither has no required checks.
//
// projects.required_checks is another thing: the GitHub CI check names a PR needs (merge.go).

// requiredChecksFile is the repo file of required checks, read from the base branch so a task cannot drop its own.
const requiredChecksFile = ".hivemill/required-checks"

// RequiredRun is the gate's own run of one required check on one head.
type RequiredRun struct {
	Cmd  string `json:"cmd"`
	Head string `json:"head"`
	OK   *bool  `json:"ok"` // nil = not run
	RC   int    `json:"rc"`
	Note string `json:"note"`
	Log  string `json:"log,omitempty"`
}

// errRequiredChecks starts the refusal of a judge whose head lacks a passing required-check record; errRequiredRead
// when the list itself could not be read.
var (
	errRequiredChecks = errors.New("required checks")
	errRequiredRead   = errors.New("required checks unreadable")
)

// requiredSh runs a check under timeout(1) where it exists, so a check cut at its limit ends on a clone-mode worker
// too, not only its ssh client. A check's own exit 255 becomes 254, so it is never taken for a lost ssh connection.
// $3 is the build-slot wrapper (config build_slot_wrapper, empty when none): the check runs as its argument, so the
// wrapper's exit is the check's own exit. Keep it a bare command name found on every machine's PATH; it is word-split. The timeout stays outside, so the cap covers the wait for a slot too.
const requiredSh = `if [ -n "$3" ] && ! command -v "$3" >/dev/null 2>&1; then echo "build_slot_wrapper $3 not found on this machine" >&2; exit 127; fi
if command -v timeout >/dev/null 2>&1; then timeout -k 10 "$1" $3 bash -o pipefail -c "$2"; else $3 bash -o pipefail -c "$2"; fi
rc=$?; if [ "$rc" -eq 255 ]; then echo "the check exited 255 (reported as 254)" >&2; exit 254; fi; exit "$rc"`

// buildSlotWrapper is the configured build-slot wrapper command ("heavy" on a worker), or "" when none is set.
func (r *Runner) buildSlotWrapper() string {
	if r.Store == nil {
		return ""
	}
	return strings.TrimSpace(r.Store.Cfg("build_slot_wrapper"))
}

// parseRequiredChecks reads one command per line; blank lines and lines starting with # are skipped.
func parseRequiredChecks(text string) []string {
	var out []string
	for _, ln := range strings.Split(text, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" || strings.HasPrefix(ln, "#") {
			continue
		}
		out = append(out, ln)
	}
	return out
}

// hasRequiredCmds reports whether the projects table has the required_cmds column.
func hasRequiredCmds(db *sql.DB) (bool, error) {
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('projects') WHERE name='required_cmds'`).Scan(&n)
	return n > 0, err
}

// addRequiredCmds adds projects.required_cmds (newline-separated commands, empty = none) when it is missing.
func addRequiredCmds(db *sql.DB) error {
	if ok, err := hasRequiredCmds(db); err != nil || ok {
		return err
	}
	_, err := db.Exec(`ALTER TABLE projects ADD COLUMN required_cmds TEXT NOT NULL DEFAULT ''`)
	if err != nil && strings.Contains(err.Error(), "duplicate column") {
		return nil
	}
	return err
}

// configRequiredChecks is the project config's list (nil when it sets none, or the DB has no column for it yet).
func (r *Runner) configRequiredChecks(project string) ([]string, error) {
	s, ok := r.Store.(*SQLite)
	if !ok || project == "" {
		return nil, nil
	}
	if have, err := hasRequiredCmds(s.db); err != nil || !have {
		return nil, err
	}
	var text string
	if err := s.db.QueryRow(`SELECT required_cmds FROM projects WHERE id=?`, project).Scan(&text); errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return parseRequiredChecks(text), nil
}

// RequiredChecks is the list of required checks of run's project and where it comes from ("config", "repo file" or
// "" for none). An error means the list could not be read: the callers fail closed on it.
func (r *Runner) RequiredChecks(run *Run) ([]string, string, error) {
	return r.requiredChecksAt(r.at(run), run)
}

// requiredChecksAt is RequiredChecks read through at: the gate passes its own place, so an ssh failure marks it lost.
func (r *Runner) requiredChecksAt(at place, run *Run) ([]string, string, error) {
	checks, err := r.configRequiredChecks(run.Project)
	if err != nil {
		return nil, "", fmt.Errorf("cannot read the project's required checks: %w", err)
	}
	if len(checks) > 0 {
		return checks, "config", nil
	}
	if run.Worktree == "" || run.Base == "" {
		return nil, "", nil
	}
	// ls-tree tells "no such file" (exit 0, no output) from a failed read without reading git's localized messages
	rc, listed, errs := at.git(run.Worktree, "ls-tree", "--name-only", "origin/"+run.Base, "--", requiredChecksFile)
	if rc != 0 {
		return nil, "", fmt.Errorf("cannot list %s on origin/%s: %s", requiredChecksFile, run.Base, firstLine(errs))
	}
	if strings.TrimSpace(listed) == "" {
		return nil, "", nil
	}
	rc, text, errs := at.git(run.Worktree, "show", "origin/"+run.Base+":"+requiredChecksFile)
	if rc != 0 {
		return nil, "", fmt.Errorf("cannot read %s on origin/%s: %s", requiredChecksFile, run.Base, firstLine(errs))
	}
	if checks = parseRequiredChecks(text); len(checks) > 0 {
		return checks, "repo file", nil
	}
	return nil, "", nil
}

// requiredMinRun is the least time a required check is started with: with less left before the deadline it is not run.
var requiredMinRun = 30 * time.Second

// runRequiredChecks runs every check with bash in the run's worktree at head (the environment without Claude or
// GitHub tokens), each with the proof time limit cut to the deadline, and logs its output to required-N.log. A check
// with a passing record on the same head in prior (the last gate's records) is not run again. A check that no longer
// fits before the deadline is not run (OK nil), and one the deadline cut short is not finished (OK nil), so the Stop
// hook still gets its block in time and the next stop runs it again. A tree with uncommitted tracked changes is not
// the head, so nothing is run on it (clean false). Tracked files are reset to head before and after each check, so
// none runs on what the project gate or an earlier check wrote.
func (r *Runner) runRequiredChecks(at place, run *Run, checks []string, head, logdir string, deadline time.Time, clean bool, prior []RequiredRun) []RequiredRun {
	var out []RequiredRun
	for i, cmd := range checks {
		if x := requiredRecord(prior, cmd, head); x != nil && x.OK != nil && *x.OK {
			out = append(out, *x)
			continue
		}
		if !clean {
			out = append(out, RequiredRun{Cmd: cmd, Head: head, Note: "waits for the next stop: the tree has uncommitted changes"})
			continue
		}
		limit := min(proofTimeout, time.Until(deadline))
		if limit < requiredMinRun {
			out = append(out, RequiredRun{Cmd: cmd, Head: head, Note: "waits for the next stop: the gate's time in the Stop hook is used up"})
			continue
		}
		// the project gate or an earlier check may have rewritten tracked files; a tree that cannot be put back is not the head
		if !resetTracked(at, run.Worktree, head) {
			out = append(out, RequiredRun{Cmd: cmd, Head: head, Note: "waits for the next stop: the tree could not be reset to the head"})
			continue
		}
		began := time.Now()
		secs := fmt.Sprintf("%d", max(1, int(limit.Seconds()))) // timeout 0 would mean no limit
		// The native worker helper owns the process deadline on clone machines too,
		// including macOS workers without GNU timeout. The local executor uses the same limit.
		rc, text := r.boundedProofAt(at, run, run.Worktree, limit, "bash", "-c", requiredSh, "required", secs, cmd, r.buildSlotWrapper())
		x := RequiredRun{Cmd: cmd, Head: head, RC: rc, Note: fmt.Sprintf("exit %d", rc)}
		x.Log = filepath.Join(logdir, fmt.Sprintf("required-%d.log", i+1))
		_ = os.WriteFile(x.Log, []byte(text), 0o600)
		ok := rc == 0
		// timeout(1) exits 124, or 137 when it had to kill a check that ignored TERM; either only counts as a cut
		// when the limit was reached
		cut := (rc == 124 || rc == 137) && time.Since(began) >= limit-time.Second
		_ = resetTracked(at, run.Worktree, head)
		switch {
		case cut && limit < proofTimeout:
			x.Note = fmt.Sprintf("cut short, runs again at the next stop: the gate's time in the Stop hook ran out after %ds", int(limit.Seconds()))
			out = append(out, x)
			continue
		case cut:
			x.Note = timeoutNote(limit)
		case !ok:
			x.Note = fmt.Sprintf("exit %d (log %s):\n%s", rc, x.Log, lastLines(text, 8))
		}
		x.OK = &ok
		out = append(out, x)
	}
	return out
}

// resetTracked puts tracked files a command rewrote (build output, codegen) back to head, so each required check runs
// on the head and leaves it as it found it.
// It says whether the tree is the head afterwards.
func resetTracked(at place, wt, head string) bool {
	// a check that committed or checked out moved HEAD: a later check would run on another commit than head
	if rc, got, _ := at.git(wt, "rev-parse", "HEAD"); rc != 0 || strings.TrimSpace(got) != head {
		return false
	}
	rc, dirty, _ := at.git(wt, "status", "--porcelain", "--untracked-files=no")
	if rc != 0 {
		return false
	}
	if dirty == "" {
		return true
	}
	if rc, _, _ := at.git(wt, "reset", "-q", "--hard", "HEAD"); rc != 0 {
		return false
	}
	rc, dirty, _ = at.git(wt, "status", "--porcelain", "--untracked-files=no")
	return rc == 0 && dirty == ""
}

// priorRequired is the factory's earlier runs of the required checks of run: the last gate.json it wrote (a blocked
// gate's too) and the last passed gate. Only a pass on the same head is reused.
func priorRequired(run *Run, logdir string) []RequiredRun {
	var out []RequiredRun
	if b, err := os.ReadFile(filepath.Join(logdir, "gate.json")); err == nil {
		var g GateRecord
		if json.Unmarshal(b, &g) == nil {
			out = append(out, g.Required...)
		}
	}
	if run.LastGate != nil {
		out = append(out, run.LastGate.Required...)
	}
	return out
}

// requiredRecord is the passing record of cmd on head, else the last record of cmd on head, else nil.
func requiredRecord(runs []RequiredRun, cmd, head string) *RequiredRun {
	var found *RequiredRun
	for i := range runs {
		x := &runs[i]
		if x.Cmd != cmd || head == "" || x.Head != head {
			continue
		}
		if x.OK != nil && *x.OK {
			return x
		}
		found = x
	}
	return found
}

// requiredProblems names each check without a passing record on head: failed, not run or missing.
func requiredProblems(checks []string, runs []RequiredRun, head string) []string {
	var out []string
	for _, cmd := range checks {
		x := requiredRecord(runs, cmd, head)
		switch {
		case x == nil:
			out = append(out, fmt.Sprintf("required check `%s`: no passing record on head %.12s (missing: the factory has no run of it there)", cmd, head))
		case x.OK == nil:
			out = append(out, fmt.Sprintf("required check `%s`: no passing record on head %.12s (%s)", cmd, head, x.Note))
		case !*x.OK:
			out = append(out, fmt.Sprintf("required check `%s`: the factory ran it on head %.12s and it failed: %s", cmd, head, x.Note))
		}
	}
	return out
}

// judgeRequiredChecks refuses a judge for run unless its gate record holds a passing record of every required check on
// the run head. Nothing is ever proven by construction: a check the gate did not run is missing.
func (r *Runner) judgeRequiredChecks(run *Run) error {
	checks, _, err := r.RequiredChecks(run)
	if err != nil {
		return fmt.Errorf("%w: %w: %v", errRequiredChecks, errRequiredRead, err)
	}
	var runs []RequiredRun
	if run.LastGate != nil {
		runs = run.LastGate.Required
	}
	if probs := requiredProblems(checks, runs, run.Head); len(probs) > 0 {
		return fmt.Errorf("%w: %s", errRequiredChecks, strings.Join(probs, "; "))
	}
	return nil
}

// blockMissingRequiredChecks protects the final merge as well as the initial judge.
// A clean base refresh may carry a verdict, but cannot carry required-command results
// to a different head. Configuration changes after judging also need fresh evidence.
func (r *Runner) blockMissingRequiredChecks(run *Run, head string) bool {
	checks, _, err := r.RequiredChecks(run)
	if err != nil {
		run.MergeHold = "required checks unreadable: " + err.Error()
		return true
	}
	var records []RequiredRun
	if run.LastGate != nil {
		records = run.LastGate.Required
	}
	problems := requiredProblems(checks, records, head)
	if len(problems) > 0 {
		ran, wait := r.runForBaseOnlyHead(run, checks, head)
		if wait != "" {
			run.MergeHold = wait
			return true
		}
		if ran {
			records = run.LastGate.Required
			problems = requiredProblems(checks, records, head)
		}
	}
	if len(problems) == 0 {
		return false
	}
	why := "required checks before merge: " + strings.Join(problems, "; ")
	if approval := run.HeldApproval; approval != nil {
		r.reholdApproved(run, head, approval, why)
		return true
	}
	if run.OwnerMerge != "" || run.TierApproved != "" || run.Agent == "" {
		r.gateHold(run, why)
		return true
	}
	run.Head, run.JudgeHead, run.LastGate = head, "", nil
	run.History = append(run.History, fmt.Sprintf("round %d: %s", run.Round, why))
	r.resume(run, "The current PR head needs passing required-command records before merge. Fetch and fast-forward your branch to its remote head; do not make an empty code change to force a retry. "+
		"This is a new gate round: run /code-review on the current head, resolve any findings, and write .hivemill/findings.json for that head and .hivemill/evidence.json with the actual acceptance results. "+
		"Then stop so the gate runs the required commands and records their results itself. Running the builds by hand alone does not create those records, and stopping without findings.json defers the gate. "+
		"In your final summary, say of a criterion the gate will run \"the gate runs criterion N on this head\"; say \"not run\" only of a check that nothing will run. "+why+". "+pushAndStop)
	return true
}

// runForBaseOnlyHead makes the record the final merge requires for a head the runner itself produced: run is approved
// (an owner approval of a held run, or of its tier hold) at an earlier head, or the runner refreshed the gated and
// judged head itself (refresh carried the judge's MERGE to head), and head differs from that earlier head only by
// merges of the base branch with the same own diff (mainMergeOnly). The runner runs every required check on head in
// the run's clone and adds the records to the run's gate record; the caller then merges or holds with the failing
// check named. A head whose own diff changed, or one nothing shows to be a base-only merge, is left alone: the old
// rule (no merge under the old approval or verdict) stays. It reports whether it ran the checks; a wait is the hold of
// a compare that failed in passing (git), which is tried once more on the next pass before the old rule applies.
func (r *Runner) runForBaseOnlyHead(run *Run, checks []string, head string) (ran bool, wait string) {
	approved := run.TierApproved
	if ha := run.HeldApproval; ha != nil {
		approved = ha.Head
	}
	if approved == "" && run.Refreshes > 0 && run.JudgeHead == head && run.LastGate != nil {
		approved = run.LastGate.Head // a head the runner refreshed: the gate's records are on the head it refreshed from
	}
	if approved == "" || approved == head || run.LastGate == nil || run.Worktree == "" {
		return false, ""
	}
	const compareWait = "cannot compare the head with the approved one for its required checks: "
	prev := run.MergeHold
	ok, err := r.mainMergeOnly(run, approved, head)
	if err != nil {
		r.printf("%s: %s%v\n", run.Task, compareWait, err)
		if !strings.HasPrefix(prev, compareWait) {
			return false, compareWait + err.Error()
		}
		return false, ""
	}
	if !ok {
		return false, ""
	}
	// the checks run on the head: a clone that is not at it keeps the old rule instead of recording a wait nothing resolves
	at := r.at(run)
	if rc, got, _ := at.git(run.Worktree, "rev-parse", "HEAD"); rc != 0 || strings.TrimSpace(got) != head {
		return false, ""
	}
	rc, dirty, _ := at.git(run.Worktree, "status", "--porcelain", "--untracked-files=no")
	if rc != 0 || strings.TrimSpace(dirty) != "" { // a dirty tree would only record a wait no stop resolves
		return false, ""
	}
	logdir := filepath.Join(r.Env.StateDir(), "runs", run.Task)
	_ = os.MkdirAll(logdir, 0o700)
	deadline := time.Now().Add(time.Duration(len(checks)) * proofTimeout)
	var results []map[string]any
	for _, x := range r.runRequiredChecks(at, run, checks, head, logdir, deadline, dirty == "", run.LastGate.Required) {
		// a passing record already on the head stays; a failed or unfinished one is replaced by this run's result
		if prior := requiredRecord(run.LastGate.Required, x.Cmd, head); prior == nil || prior.OK == nil || !*prior.OK {
			kept := run.LastGate.Required[:0:0]
			for _, y := range run.LastGate.Required {
				if y.Cmd != x.Cmd || y.Head != head {
					kept = append(kept, y)
				}
			}
			run.LastGate.Required = append(kept, x)
		}
		results = append(results, map[string]any{"cmd": x.Cmd, "ok": x.OK != nil && *x.OK, "rc": x.RC})
	}
	_ = r.Log.Emit("required.ran_on_refresh", run, Event{Data: map[string]any{"head": head, "approved_head": approved, "checks": results}})
	return true, ""
}

// requiredSection is the judge packet's list of the required checks and the factory's run of each on the head.
func (r *Runner) requiredSection(run *Run, g *GateRecord) string {
	var b strings.Builder
	b.WriteString("\n## Required checks (the factory's own run on the head)\n")
	checks, src, err := r.RequiredChecks(run)
	if err != nil {
		fmt.Fprintf(&b, "- UNPROVEN: %s\n", err)
		return b.String()
	}
	if len(checks) == 0 {
		b.WriteString("- none: the project declares no required checks\n")
		return b.String()
	}
	fmt.Fprintf(&b, "- declared in the project's %s\n", src)
	for _, cmd := range checks {
		x := requiredRecord(g.Required, cmd, run.Head)
		switch {
		case x == nil || x.OK == nil:
			fmt.Fprintf(&b, "- `%s`: UNPROVEN: no record of the factory's run on head %.12s\n", cmd, run.Head)
		case *x.OK:
			fmt.Fprintf(&b, "- `%s`: PASS (%s on head %.12s)\n", cmd, x.Note, x.Head)
		default:
			fmt.Fprintf(&b, "- `%s`: FAIL (%s on head %.12s)\n", cmd, firstLine(x.Note), x.Head)
		}
	}
	return b.String()
}

// SetProjectChecks replaces the required checks of an existing project in its config (`hivemill project checks`) and
// emits project.checks_changed with the old and new list. Like the gate it is a merge key: an agent needs the owner's
// words. An empty list clears the config; the repo file, if any, then applies.
//
// Without the owner's words the boss may only add checks, as its own decision with --reason (bossAddsChecks): the new
// list keeps every current one. Removing or replacing a check stays the owner's.
func (r *Runner) SetProjectChecks(project string, checks []string) error {
	reason := ""
	if r.OwnerWords == "" && r.isBoss() && strings.TrimSpace(r.BossReason) != "" {
		reason = strings.TrimSpace(ScrubSecrets(r.BossReason))
	}
	if r.OwnerWords == "" && reason == "" && (r.Env.AgentSession || (r.Env.Actor != "" && r.Env.Actor != "owner")) {
		return fmt.Errorf("%w: project checks are the owner's: run it from the owner's shell, or from the boss with --owner-words 'EXACT WORDS' (the boss adds checks on its own with --reason 'WHY')", ErrRefused)
	}
	clean := make([]string, 0, len(checks))
	for _, c := range checks {
		c = strings.TrimSpace(c)
		if c == "" || strings.Contains(c, "\n") || strings.HasPrefix(c, "#") {
			return fmt.Errorf("%w: a required check is one nonempty line that does not start with #", ErrRefused)
		}
		clean = append(clean, c)
	}
	checks = clean
	var repoFile bool
	var repoErr error
	if reason != "" { // a config list replaces a committed file's: read it before the write lock
		repoFile, repoErr = r.repoChecksFile(project)
	}
	s, err := r.sq()
	if err != nil {
		return err
	}
	if err := addRequiredCmds(s.db); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// write first, as SetProjectGate does: a read-then-write transaction fails at once when the daemon commits between
	if _, err := tx.Exec(`UPDATE projects SET required_cmds=required_cmds WHERE id=?`, project); err != nil {
		return err
	}
	var old string
	if err := tx.QueryRow(`SELECT required_cmds FROM projects WHERE id=?`, project).Scan(&old); errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: no project %s (`hivemill project add`)", ErrRefused, project)
	} else if err != nil {
		return err
	}
	if reason != "" {
		if why := bossAddsChecks(parseRequiredChecks(old), checks, repoFile, repoErr); why != "" {
			return fmt.Errorf("%w: project checks %s: the boss only adds required checks on its own: %s; anything else needs the owner's words", ErrRefused, project, why)
		}
	}
	next := strings.Join(checks, "\n")
	if _, err := tx.Exec(`UPDATE projects SET required_cmds=? WHERE id=?`, next, project); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := r.Log.Emit("project.checks_changed", nil, Event{Project: project, Data: map[string]any{"old": parseRequiredChecks(old), "new": checks}}); err != nil {
		return fmt.Errorf("the required checks of %s changed, but their event was not written: %w", project, err)
	}
	if reason != "" {
		var added []string
		for _, c := range checks {
			if !slices.Contains(parseRequiredChecks(old), c) {
				added = append(added, c)
			}
		}
		r.bossDecision(nil, "project checks", reason, fmt.Sprintf("boss added required checks to %s: %q: %s", project, added, reason),
			map[string]any{"project": project, "old": parseRequiredChecks(old), "new": checks})
	}
	return nil
}

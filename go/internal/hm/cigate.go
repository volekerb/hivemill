package hm

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"factory/go/internal/guard"
)

// The Go port of judge_ci_gate=none (docs/judge-ci-gate.md, "Go runner"): the project has no PR checks to read, so its
// gate_cmd on the current PR head is the CI result.

// LocalCI is the last gate_cmd result of a run on a project with ci_gate none. It counts only for its own head.
type LocalCI struct {
	Cmd    string `json:"cmd,omitempty"`
	LimitS int64  `json:"limit_s,omitempty"`
	Head   string `json:"head"`
	RC     int    `json:"rc"`
	Tail   string `json:"tail"`
	// Private: no part of the tail goes on the PR, not even with refused lines withheld (see publicTail).
	Private bool `json:"private,omitempty"`
	// TimedOut: gate_cmd ended at the runner's time limit twice on this head. The owner decides; no session fixes it.
	TimedOut bool   `json:"timed_out,omitempty"`
	Blocked  string `json:"blocked,omitempty"`
}

func (c *LocalCI) timedOut(head string) bool { return c != nil && c.TimedOut && c.Head == head }
func (c *LocalCI) blocked(head string) bool {
	return c != nil && c.Head == head && (c.TimedOut || c.Blocked != "")
}

// baselineFails starts LocalCI.Blocked for a head whose failing tests fail on main too (gate_cmd exit 76).
const baselineFails = "main baseline fails the same tests"

// baselineWayOut is how a baseline hold ends: main is fixed elsewhere, and the gate of this same head runs again.
const baselineWayOut = "main fails the same tests: fix main in its own task, then gate retry once (the gate fetches the new main)"

// failedTestRe finds a failing test's name in go test output; only a test name's own characters are taken.
var failedTestRe = regexp.MustCompile(`--- FAIL: ((?:Test|Example|Fuzz)[\w/.+=-]*)`)

// baselineMark starts the main run in the gate log (ci-go-baseline): failures before it are the head's.
const baselineMark = "gate: checking failing packages on main"

func failedTests(log string) []string {
	var names []string
	seen := map[string]bool{}
	for _, m := range failedTestRe.FindAllStringSubmatch(log, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			names = append(names, m[1])
		}
	}
	return names
}

// baselineBlocked is the Blocked text of a baseline failure: it names the tests that fail on the head and on main alike
// (at most 10), read from the scrubbed gate log.
func baselineBlocked(log string) string {
	names := failedTests(log)
	if head, main, ok := strings.Cut(log, baselineMark); ok {
		onMain := map[string]bool{}
		for _, n := range failedTests(main) {
			onMain[n] = true
		}
		names = nil
		for _, n := range failedTests(head) {
			if onMain[n] {
				names = append(names, n)
			}
		}
	}
	if len(names) == 0 {
		return baselineFails
	}
	if len(names) > 10 {
		names = append(names[:10], fmt.Sprintf("and %d more", len(names)-10))
	}
	return baselineFails + ": " + strings.Join(names, ", ")
}

func (c *LocalCI) baseline() bool { return c != nil && strings.HasPrefix(c.Blocked, baselineFails) }

// gateHoldReason is holdGateTimeout's hold reason for a blocked result.
func (c *LocalCI) gateHoldReason() string {
	if c.Blocked != "" {
		return fmt.Sprintf("%s on head %.12s", c.Blocked, c.Head)
	}
	return fmt.Sprintf("the local gate timed out twice on head %.12s", c.Head)
}

// infraHeld: the run is held for nothing but a gate infrastructure failure (exit 75) at its gate's head. Such a hold
// waits on the machines, not on a merge or a review, so max_waiting does not count it.
func infraHeld(x *Run) bool {
	if rv := x.Review; rv != nil && x.State == Held && rv.State == reviewInfra && strings.HasPrefix(x.MergeHold, gateInfraFailure) {
		return true // the review command could not run (review.go)
	}
	c := x.LocalCI
	return x.State == Held && c != nil && c.blocked(c.Head) && !c.TimedOut && c.RC == 75 && strings.HasPrefix(c.Blocked, gateInfraFailure) &&
		x.MergeHold == c.gateHoldReason()
}

// holdGateTimeout parks a run whose head timed out twice: one owner question with the end of the log, and no resume.
func (r *Runner) holdGateTimeout(run *Run) {
	why := run.LocalCI.gateHoldReason()
	if run.LocalCI.baseline() {
		why += "; " + baselineWayOut
	}
	if run.Eval {
		r.fail(run, why)
		return
	}
	if run.PRURL == "" {
		run.PRURL = r.openPR(run) // checkHeld follows the PR
	}
	r.postLocalCI(run)
	ha := run.HeldApproval
	r.hold(run, why)
	r.afterApproval(run, run.LocalCI.Head, ha, why, false, false)
	if s, err := r.sq(); err == nil {
		r.fileHeldAsk(s, run, why)
	}
	r.ownerAlert("hivemill-gate-timeout", fmt.Sprintf("%s is held for you: %s. PR %s", run.Task, why, or(run.PRURL, "-")))
}

// atHead reports whether the run's worktree is at head.
func (r *Runner) atHead(run *Run, head string) bool {
	rc, at, _ := r.at(run).git(run.Worktree, "rev-parse", "HEAD")
	return rc == 0 && at == head
}

// localCIPending reports whether a local CI job for the run's head (the one it was sent back with, or the one in its
// worktree now) is queued or running. A job that cannot be looked at counts: nothing says it ended.
func (r *Runner) localCIPending(run *Run) bool {
	for _, j := range r.ciJobs() {
		if j.Task != run.Task || j.Review || j.Dropped || (j.Head != run.Head && !r.atHead(run, j.Head)) {
			continue
		}
		if st, _, err := r.ciJobState(j); err != nil || (st != jobDone && st != jobFailed) {
			return true
		}
	}
	return false
}

// ciPending is Decide's hold reason for a head without a CI result.
const ciPending = "CI is pending on the head"

// ciRed is Decide's resume reason for a head with a red CI result.
const ciRed = "CI is red on the head"

// ciMode: the project's ci_gate, else the factory's judge_ci_gate, is "none". Any other value keeps the PR checks. An
// error means the project's override could not be read: whoever decides on CI or a merge holds then.
func (r *Runner) ciMode(project string) (bool, error) {
	v := ""
	if s, ok := r.Store.(*SQLite); ok {
		err := s.db.QueryRow(`SELECT ci_gate FROM projects WHERE id=?`, project).Scan(&v)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, fmt.Errorf("cannot read ci_gate of project %s: %w", project, err)
		}
	}
	if strings.TrimSpace(v) == "" {
		v = r.Store.FactoryCfg("judge_ci_gate")
	}
	return strings.EqualFold(strings.TrimSpace(v), "none"), nil
}

// ciNone is ciMode for wording and extras, where an unreadable override reads as pr.
func (r *Runner) ciNone(project string) bool {
	none, _ := r.ciMode(project)
	return none
}

// verdict is the CI verdict of one head in the words of CIVerdict.
func (c *LocalCI) verdict(head string) (string, []string) {
	switch {
	case c == nil || c.Head != head:
		return "pending", nil
	case c.RC == 0:
		return "green", nil
	}
	return "red", []string{fmt.Sprintf("gate_cmd exit %d", c.RC)}
}

// localCI makes sure gate_cmd has a result on head: it keeps the recorded one, else it looks at the background job of
// (run, head), starting it when there is none. It never waits: without a result the error says since when it runs.
func (r *Runner) localCI(run *Run, head string) error {
	cmd, limit, err := r.readPRGate(run.Project)
	if err != nil {
		return err
	}
	if run.LocalCI.matches(head, cmd, limit) || run.LocalCI.blocked(head) {
		return nil
	}
	run.LocalCI = nil
	run.CIPosted = ""
	if strings.TrimSpace(cmd) == "" {
		return errors.New("ci_gate none and the project has no gate_cmd: never merged untested")
	}
	logdir := r.logDir(run)
	_ = os.MkdirAll(logdir, 0o700)
	if _, err := r.requestCIJob(run, head, cmd, limit, logdir, false); err != nil {
		return err
	}
	r.noteLocalCI(run)
	return nil
}

// redactHomes removes the App Store Connect key and the local home paths.
func (r *Runner) redactHomes(text string) string {
	// the key before the paths: a rewritten path inside a secret would hide it
	return r.replaceHomes(ScrubSecrets(text))
}

// replaceHomes removes only the local home paths: the public-text guard must still see a key.
func (r *Runner) replaceHomes(text string) string {
	// the factory home first: it is usually inside the user home
	for _, p := range [][2]string{{r.Env.Home, "<factory>"}, {r.Env.UserHome, "~"}} {
		if len(p[0]) > 1 {
			text = strings.ReplaceAll(text, p[0], p[1])
		}
	}
	return text
}

// redCI handles a red CI result on the head: the task session resumes with what failed, up to ci_rounds_max times.
func (r *Runner) redCI(run *Run, failed []string) {
	run.CIRounds++
	_ = r.Log.Emit("ci.red", run, Event{Data: map[string]any{"failed": failed, "ci_round": run.CIRounds}})
	if run.CIRounds > cfgInt(r.Store, "ci_rounds_max") {
		r.fail(run, fmt.Sprintf("CI red %d times: %s", run.CIRounds, strings.Join(failed, ", ")))
		return
	}
	run.History = append(run.History, fmt.Sprintf("round %d: CI red (%s)", run.Round, strings.Join(failed, ", ")))
	if r.ciNone(run.Project) && run.LocalCI != nil {
		r.resumeAs(run, "ci", "The project gate command (this project's CI) failed on your PR head: "+strings.Join(failed, ", ")+
			". Its log ends:\n"+run.LocalCI.Tail+"\nFix it, "+pushAndStop+".")
		return
	}
	r.resumeAs(run, "ci", "CI is red on your PR: "+strings.Join(failed, ", ")+". Read the failing log (`gh run view --log-failed`), "+
		"fix it, "+pushAndStop+".")
}

func (r *Runner) logDir(run *Run) string {
	return filepath.Join(r.Env.StateDir(), "runs", run.Task, fmt.Sprintf("round-%d", run.Round))
}

// localCITailLines bounds the gate log tail that goes on the PR, and so the line-by-line guard pass over it.
const localCITailLines = 20

// commentTail is the end of the gate log as it may appear on the PR: bounded, and without the local home paths.
func (r *Runner) commentTail(text string) string {
	// a bare CR also ends a markdown line, and only LF-ended lines get indented into the code block
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	tail := lastLines(r.redactHomes(text), localCITailLines)
	if len(tail) > 4000 {
		// cut at a line start: half a line could hide a blocked term from the public-text guard
		var whole bool
		if _, tail, whole = strings.Cut(tail[len(tail)-4001:], "\n"); !whole || strings.TrimSpace(tail) == "" {
			tail = "(the log ends in a line too long to quote: see gate-cmd.log)"
		}
	}
	return strings.ToValidUTF8(tail, "")
}

// postLocalCI puts one PR comment per head and exit code: the code, the head SHA and the log tail. The repo may be
// public, so only what publicTail lets through is posted: lines the public-text guard refuses are withheld, and a
// tail it still refuses is left out. A failed post is tried again by a later pass
// only while this is still the run's latest result.
func (r *Runner) postLocalCI(run *Run) {
	c := run.LocalCI
	if c == nil || run.Eval || run.PRURL == "" {
		return
	}
	key := fmt.Sprintf("%s:%d", c.Head, c.RC)
	if run.CIPosted == key {
		return
	}
	body := fmt.Sprintf("Project gate (no PR checks, ci_gate none): exit %d on head %s.\n", c.RC, c.Head)
	if strings.TrimSpace(c.Tail) != "" {
		if tail, ok := r.publicTail(c); ok {
			body += "\nLog tail:\n\n    " + strings.ReplaceAll(tail, "\n", "\n    ") + "\n"
		} else {
			body += "\nLog tail left out: the public-text guard did not pass it.\n"
		}
	}
	if rc, _, errs := r.Tools.GH(body, "pr", "comment", run.PRURL, "--body-file", "-"); rc != 0 {
		r.printf("%s: PR comment failed: %s\n", run.Task, firstLine(errs))
		return
	}
	run.CIPosted = key
}

// withheldLine stands in for each tail line that the public-text guard refuses.
const withheldLine = "[line withheld by the public-text guard]"

// tailGuard is the public-text guard as postLocalCI calls it; tests replace it.
var tailGuard = (*Runner).guardText

// publicTail is the part of the gate log tail that may go on the PR. A tail the guard passes goes as it is. A tail it
// refuses for owner terms or identity rules alone (who and where) is checked line by line (it is at most
// localCITailLines lines), each refused line is replaced by withheldLine, and the result goes only if the guard passes
// it as a whole. A Private tail, a guard that cannot run, a guard error, a token or key hit, or a private-key marker
// gives nothing: a secret may span lines that the guard does not flag on their own (a key body, a wrapped token).
func (r *Runner) publicTail(c *LocalCI) (string, bool) {
	if c.Private {
		return "", false
	}
	args, why := r.guardArgs()
	if why != "" {
		return "", false
	}
	rc, out := tailGuard(r, args, c.Tail)
	if rc == 0 {
		return c.Tail, true
	}
	if !identityHitsOnly(rc, out) || keyMarker(c.Tail) {
		return "", false
	}
	lines := strings.Split(c.Tail, "\n")
	if len(lines) > localCITailLines {
		return "", false
	}
	withheld := 0
	for i, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if rc, out := tailGuard(r, args, l); rc != 0 {
			if !identityHitsOnly(rc, out) {
				return "", false
			}
			lines[i] = withheldLine
			withheld++
		}
	}
	if withheld == 0 { // the guard refused the tail but no one line: keep it all out
		return "", false
	}
	tail := strings.Join(lines, "\n")
	if rc, _ := tailGuard(r, args, tail); rc != 0 {
		return "", false
	}
	return tail, true
}

// identityHitsOnly reports whether a guard run refused its text for owner-term or identity hits alone. Exit 1 with no
// hit line is a guard error, and any token or key hit is a secret: neither may be redacted line by line.
func identityHitsOnly(rc int, out string) bool {
	if rc != 1 {
		return false
	}
	owner, secrets := guard.CIHitParts(out)
	return owner && !secrets
}

// keyMarker reports whether the text holds a private-key block marker, such as the END line of a key whose BEGIN line
// is above the tail: the guard flags neither that line nor a short key line, so the tail is not posted redacted.
func keyMarker(text string) bool {
	u := strings.ToUpper(text)
	return strings.Contains(u, "PRIVATE KEY-----") || strings.Contains(u, "PRIVATE KEY BLOCK")
}

// pushAndStop is how a task session ends a round: it never waits for the checks. A literal, so that no resume text can
// drift from it.
const pushAndStop = "push and stop; the runner watches CI"

// bossGateRetryMeta is the meta key of the head at which the boss last retried a task's gate on its own, the record of
// earlier binaries; it is still written and read, so a binary on either record sees the retry spent.
func bossGateRetryMeta(id string) string { return "boss_gate_retry_" + id }

// BossGateRetried reports whether the boss has used its own gate retry of task id at head (hm_boss_gate_retry). An
// unreadable record reads as used, so a failed read never grants a second retry.
func (r *Runner) BossGateRetried(id, head string) bool {
	if head == "" {
		return false
	}
	if r.Store.Meta(bossGateRetryMeta(id)) == head { // main's earlier record (and a stable binary's)
		return true
	}
	s, err := r.sq()
	if err != nil {
		return true
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM hm_boss_gate_retry WHERE task=? AND head=?`, id, head).Scan(&n); err != nil {
		return true
	}
	return n > 0
}

// RetryGate retries only the gate after owner repair, without starting a coding session. The boss runs it on the
// owner's words (OwnerWordsSHA, checked by ownerWordsGate), on the owner's plain approval of its proposal
// (OwnerApproved), or as its own decision with --reason (owner 2026-12-09), once per head.
func (r *Runner) RetryGate(id string) error {
	approved := r.OwnerApproved != nil && r.isBoss()
	boss := !approved && r.OwnerWordsSHA != "" && r.isBoss()
	own := false // the boss's own decision with --reason (BossReason), once per task and head (hm_boss_gate_retry)
	if r.Env.Actor != "" && r.Env.Actor != "owner" && !boss && !approved {
		if !r.isBoss() {
			return fmt.Errorf("%w: gate retry is owner-only", ErrRefused)
		}
		own = true
	}
	reason := ""
	if own {
		if why := bossReasonWhy(r.BossReason); why != "" {
			return bossGateRefusal(id, "gate retry is owner-only unless the boss gives its own reason: "+why)
		}
		reason = strings.TrimSpace(ScrubSecrets(r.BossReason)) // stored, logged and sent to the owner
	}
	said := ""
	if boss {
		one := r.lock("owner-merge", false) // owner messages are spent one command at a time (OwnerMergeTask)
		if one == nil {
			return fmt.Errorf("%w: %s: another owner command is running; run it again", ErrRefused, id)
		}
		defer one.Close()
		var err error
		if said, err = r.ownerGateRetry(id); err != nil {
			return err
		}
	}
	l := r.lock(id, false)
	if l == nil {
		return fmt.Errorf("%w: task is busy", ErrRefused)
	}
	defer l.Close()
	if why := r.reservedWork(id); (boss || approved || own) && why != "" { // under the task lock, as Reserve takes it; the owner's own command may still retry
		if own {
			return bossGateRefusal(id, why)
		}
		return fmt.Errorf("%w: %s: %s", ErrRefused, id, why)
	}
	run, err := r.Store.Run(id)
	if err != nil {
		return err
	}
	if run == nil || run.State != Held || run.LocalCI == nil || !run.LocalCI.blocked(run.LocalCI.Head) {
		if own {
			return bossGateRefusal(id, "only a held gate infrastructure or baseline failure can be retried")
		}
		return fmt.Errorf("%w: only a held gate infrastructure or baseline failure can be retried", ErrRefused)
	}
	if own && r.BossGateRetried(id, run.LocalCI.Head) {
		return bossGateRefusal(id, fmt.Sprintf("the boss already retried the gate at head %.12s once: another retry at this head is the owner's (propose it with `hivemill ask add --task %s --action 'gate retry %s'`, after fixing what failed)",
			run.LocalCI.Head, id, id))
	}
	pr, err := r.prView(run)
	if err != nil {
		return err
	}
	if pr.State != "OPEN" || pr.HeadRefOid != run.LocalCI.Head {
		if own {
			return bossGateRefusal(id, "the PR must still be open at the timed-out head")
		}
		return fmt.Errorf("%w: PR must still be open at the timed-out head", ErrRefused)
	}
	head := run.LocalCI.Head
	if own {
		// a failed read is not a green main: the record is read with its error, not through RedMain
		red, err := r.Store.FactoryCfgErr("red_main:" + strings.ToLower(run.Repo))
		if err != nil {
			return bossGateRefusal(id, "cannot read whether main of "+run.Repo+" is red: "+err.Error())
		}
		if red != "" {
			return bossGateRefusal(id, "main of "+run.Repo+" is red")
		}
		if err := r.recordBossGateRetry(id, head, reason); err != nil {
			return err
		}
	}
	if boss { // spent before the run changes, and only while it is still the owner's latest message ("wait")
		if r.ownerSaidID("") != said {
			return fmt.Errorf("%w: %s: the owner typed again while the gate retry ran; read that message first", ErrRefused, id)
		}
		if err := r.useOwnerMessage(said); err != nil {
			return err
		}
	}
	run.LocalCI, run.CI, run.State, run.Outcome, run.MergeHold = nil, nil, Gated, "", ""
	run.OwnerMerge = ""
	if err := r.Store.PutRun(run); err != nil {
		if own { // the run did not change: the head's one retry is not spent
			return errors.Join(err, r.forgetBossGateRetry(id, head))
		}
		return err
	}
	if own { // the run changed: recorded and told before anything else can fail
		_ = r.Log.Emit("ci_gate.boss_retry", run, Event{Role: BossName, Data: map[string]any{"head": head, "by": BossName, "reason": reason}})
		alert := fmt.Sprintf("boss retried the gate of %s at %.7s: %s", id, head, reason)
		_ = r.Store.Event(BossName, "task", id, "boss-gate-retry", alert)
		// recorded as every own decision of the boss (boss.decision), which also alerts the owner in one line
		r.bossDecision(run, "gate retry", reason, alert, map[string]any{"task": id, "head": head})
	}
	if err := r.Store.TaskStatus(id, "in_review", ""); err != nil {
		return err
	}
	if own {
		return nil
	}
	data := map[string]any{"head": head, "by": "owner"}
	switch {
	case boss:
		data["by"], data["sha256"] = ownerViaBoss, r.OwnerWordsSHA
	case approved:
		data["by"], data["sha256"], data["ask"] = ownerViaBoss, r.OwnerWordsSHA, r.OwnerApproved.Ask
	}
	_ = r.Log.Emit("ci_gate.owner_retry", run, Event{Data: data})
	return nil
}

// bossReasonWhy says why reason is not the one line a boss's own decision needs ("" = it is).
func bossReasonWhy(reason string) string {
	switch {
	case strings.TrimSpace(reason) == "":
		return "give --reason 'WHY' (one line)"
	case strings.ContainsAny(reason, "\r\n"):
		return "--reason must be one line"
	}
	return ""
}

// bossGateRefusal refuses the boss's own gate retry of task, naming the condition that failed; the owner's words
// still retry it.
func bossGateRefusal(task, why string) error {
	return fmt.Errorf("%w: boss gate retry %s: %s; the owner can still say \"gate retry %s\"", ErrRefused, task, why, task)
}

// recordBossGateRetry spends the boss's one own gate retry of task at head (table hm_boss_gate_retry), so a second
// one of the same head is refused, also after a restart; a new head after a new coding round may be retried again.
func (r *Runner) recordBossGateRetry(task, head, reason string) error {
	s, err := r.sq()
	if err != nil {
		return err
	}
	res, err := s.db.Exec(`INSERT INTO hm_boss_gate_retry(task,head,reason,recorded) VALUES(?,?,?,?) ON CONFLICT(task,head) DO NOTHING`,
		task, head, reason, time.Now().Format(time.RFC3339))
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return bossGateRefusal(task, fmt.Sprintf("the boss already retried the gate at head %.12s", head))
	}
	if err := r.Store.SetMeta(bossGateRetryMeta(task), head); err != nil {
		return errors.Join(err, r.forgetBossGateRetry(task, head))
	}
	return nil
}

// forgetBossGateRetry gives back the boss's retry of task at head when the run could not be changed.
// A failure is returned, so the caller says the head's retry may still read as spent.
func (r *Runner) forgetBossGateRetry(task, head string) error {
	s, err := r.sq()
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM hm_boss_gate_retry WHERE task=? AND head=?`, task, head); err != nil {
		return fmt.Errorf("give back the boss gate retry of %s at %.12s: %w", task, head, err)
	}
	if r.Store.Meta(bossGateRetryMeta(task)) == head {
		return r.Store.SetMeta(bossGateRetryMeta(task), "")
	}
	return nil
}

// gateRetryRe is the whole of owner words that ask to retry a task's gate: "gate retry" or "retry"/"rerun", after at
// most a "yes" or "ok", then only words that point at the gate and the task ("retry the gate of T-1"). It is an
// allow-list like mergeMessageRe, so no refusal, question, report or other request ("don't retry it", "cancel the gate
// retry", "the gate retry failed", "requeue T-1") ever reads as a gate retry.
var gateRetryRe = regexp.MustCompile(`(?i)^\s*(?:(?:yes|ok|okay)[,.!]?\s+)?(?:please\s+)?(?:gate\s+)?(?:retry|rerun)` +
	`(?:[\s,.!]+(?:the|its|gate|ci|checks?|of|for|on|it|now|please|T-\d+(?:['’]s)?))*\s*[.!]?\s*$`)

// gateWordRe names the gate: a bare "retry T-1" asks for a new coding session (task retry), not a gate retry.
var gateWordRe = regexp.MustCompile(`(?i)\b(?:gate|ci|checks?)\b`)

// GateRetryWords says why owner words do not ask to retry the gate of task ("" = they do): they name this task and no
// other (a whole id: "T-12" is not in "T-123" or "x-t-12-a7") and are nothing but a gate retry request.
func GateRetryWords(task, words string) string {
	named := 0
	for _, m := range taskNameRe.FindAllStringIndex(words, -1) {
		if (m[0] > 0 && words[m[0]-1] == '-') || (m[1] < len(words) && words[m[1]] == '-') {
			continue // part of a longer name
		}
		if !strings.EqualFold(words[m[0]:m[1]], task) {
			return "the words name " + words[m[0]:m[1]] + ", not only " + task
		}
		named++
	}
	switch {
	case named == 0:
		return "the words do not name " + task
	case !gateRetryRe.MatchString(words) || !gateWordRe.MatchString(words):
		return "the words are not just a request to retry the gate"
	}
	return ""
}

// GateRetryRequest is the gate retry request at the end of owner words after a lead-in that cannot turn it around
// (ownerRequestTail), or the words themselves.
func GateRetryRequest(words string) string {
	if req, ok := ownerRequestTail(words, gateRetryRe); ok {
		return req
	}
	return words
}

// OwnerGateRetryWords says why the owner's latest message does not ask to retry the gate of task ("" = it does), and
// gives the id of that message, to spend once. The boss's quote is a part of the message, so the message itself must
// ask for this retry: a "retry T-1" cut out of "don't retry T-1" asks for nothing.
func (r *Runner) OwnerGateRetryWords(task string) (said, why string) {
	sid := r.Store.Meta("boss_sid")
	var last *ownerSaid
	all := r.ownerSaid() // read once: the id spent and the text checked are of one message
	for i := len(all) - 1; i >= 0; i-- {
		if sid != "" && all[i].SID == sid {
			last = &all[i]
			break
		}
	}
	switch {
	case last == nil || last.SHA256 != r.OwnerWordsSHA:
		return "", "the owner typed again after the quoted words; read that message first"
	case r.ownerMessageUsed(last.TS + " " + last.SHA256):
		return "", "that owner message was already used; the owner must say it again"
	case utf8.RuneCountInString(last.Text) >= ownerSaidMax:
		return "", "the message is too long to be read whole"
	}
	req, ok := ownerRequestTail(last.Text, gateRetryRe) // a lead-in that cannot turn it around may come first
	if !ok {
		req = last.Text // the whole message is checked, and refused with the reason why
	}
	if why := GateRetryWords(task, req); why != "" {
		return "", "in the owner's whole message " + why
	}
	return last.TS + " " + last.SHA256, ""
}

// ownerGateRetry is OwnerGateRetryWords as a refusal.
func (r *Runner) ownerGateRetry(task string) (string, error) {
	said, why := r.OwnerGateRetryWords(task)
	if why != "" {
		return "", fmt.Errorf("%w: gate retry %s: %s: ask the owner to say it explicitly (for example \"gate retry %s\"), then quote that; or propose it (`hivemill ask add --action '...'`) and record the owner's plain answer", ErrRefused, task, why, task)
	}
	return said, nil
}

// Older results without command provenance must be tested again. Blocked
// infrastructure/timeouts remain owner-held, independently of this cache key.
func (c *LocalCI) matches(head, cmd string, limit time.Duration) bool {
	return c != nil && c.Head == head && c.Cmd != "" && c.Cmd == cmd && c.LimitS == int64(limit/time.Second)
}

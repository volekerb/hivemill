package hm

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const ownerViaBoss = "owner (via boss)"

var (
	// a "no", a condition or a question anywhere in the message: it is not a plain request to merge
	mergeDoubtRe = regexp.MustCompile(`(?i)\?|n['’]t\b|\b(not|no|never|dont|cannot|cant|wont|wait|stop|before|until|unless|after|if|later|once|when|except|skip|reject|keep)\b|\bhold\s+(?:off\b|on\b|back\b|it\b|that\b|this\b|them\b|#?\d|T-)`)
	taskNameRe   = regexp.MustCompile(`(?i)\bT-\d+\b`)
	numberRe     = regexp.MustCompile(`\b\d+\b`)
)

// OwnerMergeWords says why the owner's message does not ask to merge this task ("" = it does). It reads the whole
// prompt the accepted quote came from: "merge it" cut out of "do not merge it" asks for the opposite.
func (r *Runner) OwnerMergeWords(task string) string {
	text := r.OwnerWords
	for _, x := range r.ownerSaid() {
		if x.SHA256 == r.OwnerWordsSHA {
			text = x.Text
		}
	}
	if utf8.RuneCountInString(text) >= ownerSaidMax {
		return "the message is too long to be read whole"
	}
	if m := mergeDoubtRe.FindString(text); m != "" {
		return fmt.Sprintf("the message they come from has %q: a no, a condition or a question", m)
	}
	// one message, one target: every task and number it names must be this task's, or "merge A, hold B" would merge B
	for _, n := range taskNameRe.FindAllString(text, -1) {
		if !strings.EqualFold(n, task) {
			return "the message names " + n + ", not only " + task
		}
	}
	numbers := numberRe.FindAllString(taskNameRe.ReplaceAllString(text, " "), -1)
	if len(numbers) == 0 {
		return ""
	}
	var own []string // the numbers that mean this task: its PR and its held questions, answered ones too
	if run, err := r.Store.Run(task); err == nil && run != nil {
		own = append(own, path.Base(run.PRURL))
	}
	if s, err := r.sq(); err == nil {
		for _, status := range []string{"open", "answered"} {
			asks, _ := s.Asks(status)
			for _, a := range asks {
				if strings.Contains(a.Ref, "held:"+task+":") {
					own = append(own, strconv.FormatInt(int64(a.ID), 10))
				}
			}
		}
	}
	for _, n := range numbers {
		if !slices.Contains(own, n) {
			return "the message names number " + n + ", which is neither the PR nor a held question of " + task
		}
	}
	return ""
}

// OwnerMergeTask is the boss's `hivemill merge T --owner-words`: the owner approves a held run and the runner merges it
// with its normal checks. A run behind the base takes the usual refresh-then-merge path, so it may finish on a later
// pass. The caller has checked the words (AcceptOwnerWords).
func (r *Runner) OwnerMergeTask(task string) (*Run, error) {
	if r.OwnerWords == "" {
		return nil, fmt.Errorf("%w: an owner merge needs the owner's words", ErrRefused)
	}
	l := r.lock(task, false)
	if l == nil {
		return nil, fmt.Errorf("%w: %s: another step of the task is running", ErrRefused, task)
	}
	defer l.Close()
	run, err := r.Store.Run(task)
	if err != nil || run == nil {
		return nil, fmt.Errorf("no run for %s", task)
	}
	refuse := func(format string, a ...any) (*Run, error) {
		return nil, fmt.Errorf("%w: %s: "+format, append([]any{ErrRefused, task}, a...)...)
	}
	if run.Eval {
		return refuse("an eval run is never merged")
	}
	if run.State == Failed && heldForOwner(run) { // an older runner failed such a run instead of holding it
		run.State, run.Outcome, run.MergeHold, run.FailReason = Held, "held for owner", strings.TrimPrefix(run.FailReason, "merge blocked: "), ""
	}
	if run.State != Held && run.State != Merging {
		return refuse("is %s, not held or merging", run.State)
	}
	in, _, err := r.gatherMerge(run)
	if err != nil {
		return nil, err
	}
	if in.PRState == "OPEN" && (in.Mergeable == "CONFLICTING" || (in.Behind && !in.MergeClean)) {
		retry := "the runner sends it back to its session on the next pass"
		if run.State == Held {
			retry = "retry it by answering its held question with what to do (`hivemill ask list`, then `hivemill ask answer N 'merge origin/" +
				or(run.Base, "main") + " and resolve the conflicts' --owner-words '...'`)"
		}
		return refuse("the PR conflicts with the base branch (DIRTY) and is not merged; %s", retry)
	}
	if run.State == Held {
		if err := r.ownerApproves(run, in); err != nil {
			return nil, err
		}
	}
	run.OwnerMerge = ScrubSecrets(r.OwnerWords)
	r.Merge(run)
	if run.State != Merging && run.State != Merged {
		run.OwnerMerge = ""
	}
	if run.State == Held { // a hold the owner has not seen needs its own words
		r.printf("%s: not merged, now held: %s. The owner can approve this hold with a new merge command\n", task, run.MergeHold)
	}
	if run.State != Merging && run.Flow != nil {
		r.enterFlow(run, "", "")
	}
	return run, r.Store.PutRun(run)
}

// ownerApproves checks a held run against every merge rule an approval cannot lift, then moves it to merging: a judge
// HOLD, a tier hold and a T3 hard limit are approved through the run's held question (approveHeld), like an answer.
func (r *Runner) ownerApproves(run *Run, in MergeInput) error {
	refuse := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s: "+format, append([]any{ErrRefused, run.Task}, a...)...)
	}
	if in.PRState != "OPEN" {
		return refuse("the PR is %s, not open", strings.ToLower(in.PRState))
	}
	if in.Mergeable != "MERGEABLE" {
		return refuse("GitHub has not decided that the PR is mergeable (%s); run it again", or(in.Mergeable, "UNKNOWN"))
	}
	if run.LocalCI != nil && run.LocalCI.blocked(in.Head) {
		return refuse("the gate could not run on this head; repair it, then `hivemill gate retry %s`", run.Task)
	}
	head := in.Head
	if head != run.JudgeHead {
		ok, err := r.mainMergeOnly(run, run.JudgeHead, head)
		if err != nil {
			return refuse("cannot compare head %.12s with the held head %.12s: %v", head, run.JudgeHead, err)
		}
		if !ok {
			return refuse("head mismatch: the PR is at %.12s, the held head is %.12s and the new commits are more than a main merge", head, run.JudgeHead)
		}
	}
	verdict, _, err := r.Store.LaneVerdict(run.Task, run.JudgeHead)
	if err != nil {
		return err
	}
	if verdict != "pass" && verdict != "fail" {
		return refuse("no judge verdict on head %.12s", run.JudgeHead)
	}
	// the rest of the merge decision, as it reads once the hold is approved; a refresh decides again on the new head
	c := in
	c.LaneVerdict, c.TierApproved, c.Behind = "pass", true, false
	if c.CI == "pending" && r.ciNone(run.Project) {
		c.CI = "green" // a main-merge head has no gate result yet: Merge runs the gate and merges only on green
	}
	if d := Decide(c); d.Action != "merge" {
		return refuse("not merged: %s", d.Why)
	}
	if head != run.JudgeHead {
		why := fmt.Sprintf("carried from %.12s: main merge only", run.JudgeHead)
		if err := r.Store.Verdict(run.Task, run.PRURL, head, verdict, why, "hivemill"); err != nil {
			return err
		}
		run.Head, run.JudgeHead = head, head
	}
	run.Refreshes = 0 // the owner asks again: a run held at the refresh limit gets new refreshes
	hold := run.MergeHold
	if verdict == "pass" && !tierHoldReason(run.MergeHold) && !strings.HasPrefix(run.MergeHold, "T3 hard limits") {
		// the judge passed it and something passing held it: no question to answer
		run.TierApproved = head // the command approves the merge: the tier does not ask a second time
		run.State, run.Outcome, run.MergeHold, run.Head = Merging, "", "", head
		_ = r.Store.TaskStatus(run.Task, "in_review", "")
		_ = r.Store.Event(r.actor(), "task", run.Task, "run-approved", "the hold was approved by the "+ownerViaBoss+": "+hold)
		_ = r.Log.Emit("run.approved", run, Event{Data: map[string]any{"head": head, "pr": run.PRURL}})
		return r.Store.PutRun(run)
	}
	if verdict == "fail" {
		run.TierApproved = head // the owner merges over the judge: the tier does not ask a second time
	}
	s, err := r.sq()
	if err != nil {
		return err
	}
	if err := r.Store.PutRun(run); err != nil { // the answer records the stored judged head
		return err
	}
	// a fresh question that shows the hold whole, so the approval can carry over a refresh (sameHold)
	ref := heldRef(run)
	open, err := s.Asks("open")
	if err != nil {
		return err
	}
	for _, a := range open {
		if a.Ref == ref {
			if err := s.CloseAsk(a.ID, "withdrawn", "replaced by the owner's merge command", "runner"); err != nil {
				return err
			}
		}
	}
	if _, err := s.db.Exec(`UPDATE hm_asks SET ref='superseded:' || id || ':' || ref WHERE ref=?`, ref); err != nil {
		return err
	}
	r.fileHeldAsk(s, run, hold)
	if open, err = s.Asks("open"); err != nil {
		return err
	}
	for _, a := range open {
		if a.Ref != ref {
			continue
		}
		if err := r.AskClose(a.ID, true, "approved"); err != nil {
			return err
		}
		r.approveHeld(run, head)
		if run.State == Held { // an unused approval must not merge on a later pass: retire it and ask again
			if _, err := s.db.Exec(`UPDATE hm_asks SET ref='superseded:' || id || ':' || ref WHERE id=?`, a.ID); err != nil {
				return err
			}
			r.fileHeldAsk(s, run, run.MergeHold)
			return refuse("the approval did not release the hold: %s", run.MergeHold)
		}
		return r.Store.PutRun(run)
	}
	return refuse("cannot file the held question to record the approval")
}

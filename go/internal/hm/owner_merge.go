package hm

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const ownerViaBoss = "owner (via boss)"

var (
	// mergeMessageRe is the whole owner message a boss merge accepts: merge, approve or ship, after at most a "yes" or
	// "ok", then only words that point at the PR. It is an allow-list like standingApproveRe, so no refusal, condition,
	// question or report about a merge ("abort the merge", "the merge failed") ever reads as a request.
	mergeMessageRe = regexp.MustCompile(`(?i)^\s*(?:(?:yes|ok|okay)[,.!]?\s+)?(?:please\s+)?(?:merge|approved?|ship)` +
		`(?:[\s,.!]+(?:and\s+)?(?:merge|approved?|ship|it|this|that|the|pr|task|question|ask|please|T-\d+|#?\d+))*\s*[.!]?\s*$`)
	taskNameRe = regexp.MustCompile(`(?i)\bT-\d+\b`)
	numberRe   = regexp.MustCompile(`\b\d+\b`)
)

// ownerMergeUsed is the meta key of the owner messages that have already approved a merge, one per line.
const ownerMergeUsed = "boss_merge_used"

// ownerSaidID identifies the owner's latest message in the boss's current session, or with a sha the latest one with
// that hash: the message a quote was found in ("" = none).
func (r *Runner) ownerSaidID(sha string) string {
	sid := r.Store.Meta("boss_sid")
	said := r.ownerSaid()
	for i := len(said) - 1; i >= 0; i-- {
		if sid != "" && said[i].SID == sid && (sha == "" || said[i].SHA256 == sha) {
			return said[i].TS + " " + said[i].SHA256
		}
	}
	return ""
}

// latestOwnerSaidAt is when the owner typed their latest message.
func (r *Runner) latestOwnerSaidAt() (time.Time, bool) {
	ts, _, _ := strings.Cut(r.ownerSaidID(""), " ")
	at, err := time.Parse(time.RFC3339, ts)
	return at, err == nil
}

func (r *Runner) ownerMessageUsed(id string) bool {
	return id != "" && slices.Contains(strings.Split(r.Store.Meta(ownerMergeUsed), "\n"), id)
}

// useOwnerMessage spends an owner message: one "merge it" approves one PR, also after the owner has typed again.
func (r *Runner) useOwnerMessage(id string) error {
	if id == "" || r.ownerMessageUsed(id) {
		return nil
	}
	used := id
	if old := r.Store.Meta(ownerMergeUsed); old != "" {
		used = old + "\n" + id
	}
	if lines := strings.Split(used, "\n"); len(lines) > ownerSaidKeep {
		used = strings.Join(lines[len(lines)-ownerSaidKeep:], "\n")
	}
	return r.Store.SetMeta(ownerMergeUsed, used)
}

// OwnerMergeWords says why the owner's latest message does not ask to merge this task ("" = it does). The quote must be
// that whole message: "merge it" cut out of "do not merge it", or said before "wait", asks for something else.
func (r *Runner) OwnerMergeWords(task string) string {
	text := r.latestOwnerPrompt()
	if utf8.RuneCountInString(text) >= ownerSaidMax {
		return "the message is too long to be read whole"
	}
	if text == "" {
		return "the quote is not the owner's latest message"
	}
	// the request may follow a lead-in ("I typed this already: merge it") that cannot turn it around (ownerRequestTail);
	// every task id and number in the whole message is still checked below
	req, ok := ownerRequestTail(text, mergeMessageRe)
	if !quotesRequest(r.OwnerWords, text, req) {
		return "the quote is not the owner's whole latest message or the whole merge request in it"
	}
	if !ok {
		return "the owner's latest message is not just a request to merge (a lead-in before it may not turn it around)"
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
	var own []string // the numbers that mean this task: its PR and the question of its current hold, answered or not
	if run, err := r.Store.Run(task); err == nil && run != nil {
		own = append(own, path.Base(run.PRURL))
		if s, err := r.sq(); err == nil {
			for _, status := range []string{"open", "answered"} {
				asks, _ := s.Asks(status)
				for _, a := range asks {
					if a.Ref == heldRef(run) { // an earlier hold's question is renamed or has another ref
						own = append(own, strconv.FormatInt(int64(a.ID), 10))
					}
				}
			}
		}
	}
	var others []Ask // "approve 12" is how the owner answers question 12: it must not merge the PR numbered 12
	if s, err := r.sq(); err == nil {
		others, _ = s.Asks("open")
	}
	runs, _ := r.Store.Runs()
	for _, n := range numbers {
		for _, x := range runs {
			if x.Task != task && (x.State == Held || x.State == Merging) && path.Base(x.PRURL) == n {
				return "the message names number " + n + ", which is also the PR of " + x.Task
			}
		}
		for _, a := range others {
			if a.Task != task && strconv.FormatInt(int64(a.ID), 10) == n {
				return "the message names number " + n + ", which is also open question #" + n
			}
		}
		if !slices.Contains(own, n) {
			return "the message names number " + n + ", which is neither the PR nor the held question of " + task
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
	one := r.lock("owner-merge", false) // one at a time: two commands must not both find the message unused
	if one == nil {
		return nil, fmt.Errorf("%w: %s: another owner merge is running; run it again", ErrRefused, task)
	}
	defer one.Close()
	l := r.lock(task, false)
	if l == nil {
		return nil, fmt.Errorf("%w: %s: another step of the task is running", ErrRefused, task)
	}
	defer l.Close()
	if why := r.reservedWork(task); why != "" {
		return nil, fmt.Errorf("%w: %s; unreserve before a runner-assisted merge", ErrRefused, why)
	}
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
	ref := heldRef(run)                                  // of the stored run: the hold's question was filed under it
	if run.State == Cancelled && stoppedOwnerHold(run) { // run stop ended the hold: it is held again first
		if err := r.restoreStoppedHold(run); err != nil {
			return nil, err
		}
		ref = heldRef(run)
	}
	if run.State == Failed && heldForOwner(run) { // an older runner failed such a run instead of holding it
		run.State, run.Outcome, run.MergeHold, run.FailReason = Held, "held for owner", strings.TrimPrefix(run.FailReason, "merge blocked: "), ""
	}
	if run.State != Held && run.State != Merging {
		return refuse("is %s, not held or merging", run.State)
	}
	said := r.ownerSaidID("") // the message the words were checked against: nothing typed since may be ignored
	if appr := r.OwnerApproved; appr != nil {
		// the owner's plain approval of this proposal (BindOwnerApproval checked and spends the message); a T3 hard
		// limit still needs an approving word of the owner's own, as an answer to its held question does
		if said != appr.Said {
			return refuse("the owner typed again after the approving message; read that message first")
		}
		if limitHeld(run) && !ownerWordsApprove(r.OwnerWords) {
			return refuse("a T3 hard limit is settled only by the owner's own approving word (\"yes\", \"ok\" or \"approve N\"); the quoted words %q are not one", r.OwnerWords)
		}
	} else if r.ownerMessageUsed(said) {
		return refuse("that owner message was already used for a merge; the owner must say it again")
	}
	if r.OwnerWordsSHA != "" && said != "" && !strings.HasSuffix(said, " "+r.OwnerWordsSHA) {
		return refuse("the owner typed again after the quoted words; read that message first")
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
		if err := r.ownerApproves(run, in, said, ref); err != nil {
			return nil, err
		}
	} else if err := r.spendUnchanged(task, said); err != nil {
		return nil, err
	}
	run.OwnerMerge = ScrubSecrets(r.OwnerWords)
	r.Merge(run)
	if run.State != Merging && run.State != Merged {
		run.OwnerMerge = ""
	}
	if run.State == Held && run.Handoff != "" {
		r.printf("%s: not merged: %s\n", task, run.MergeHold)
	} else if run.State == Held { // a hold the owner has not seen needs its own words
		r.printf("%s: not merged, now held: %s. The owner can approve this hold with a new merge command\n", task, run.MergeHold)
	}
	if run.State != Merging && run.Flow != nil {
		r.enterFlow(run, "", "")
	}
	return run, r.Store.PutRun(run)
}

// spendUnchanged spends the message the command started with, unless the owner typed again meanwhile ("wait"). An
// approval of a proposal is spent by its answer (AnswerAction), once the action ran.
func (r *Runner) spendUnchanged(task, said string) error {
	if r.ownerSaidID("") != said {
		return fmt.Errorf("%w: %s: the owner typed again while the merge ran; read that message first", ErrRefused, task)
	}
	if r.OwnerApproved != nil {
		return nil
	}
	return r.useOwnerMessage(said)
}

// ownerApproves checks a held run against every merge rule an approval cannot lift, then moves it to merging: a judge
// HOLD, a tier hold and a T3 hard limit are approved through the run's held question (approveHeld), like an answer.
func (r *Runner) ownerApproves(run *Run, in MergeInput, said, ref string) (err error) {
	refuse := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s: "+format, append([]any{ErrRefused, run.Task}, a...)...)
	}
	s, err := r.sq()
	if err != nil {
		return err
	}
	// a message typed before the hold's question was filed cannot have approved that hold
	if at, ok := r.latestOwnerSaidAt(); ok {
		var asked time.Time
		var id int64
		for _, status := range []string{"open", "answered", "withdrawn"} {
			asks, err := s.Asks(status)
			if err != nil {
				return err
			}
			for _, a := range asks {
				if a.Ref == ref {
					id = int64(a.ID)
					asked, _ = time.Parse(time.RFC3339, a.Asked)
				}
			}
		}
		if id == 0 { // no pass has asked about this hold yet: ask now, and take the owner's next message
			if err := r.Store.PutRun(run); err != nil { // an old failed run: the next command must find this question
				return err
			}
			r.fileHeldAsk(s, run, run.MergeHold)
			return refuse("the owner has not been asked about this hold yet; it is asked now, the owner must say it again")
		}
		// a second hold of the round keeps the first one's question, so the hold's own time counts too
		if held, err := time.Parse(time.RFC3339, run.HeldAt); asked.After(at) || (err == nil && held.After(at)) {
			return refuse("the hold (question #%d) is newer than the owner's message; the owner must say it again", id)
		}
	}
	head, verdict, err := r.mergeReady(run, in)
	if err != nil {
		return err
	}
	if err := r.spendUnchanged(run.Task, said); err != nil {
		return err
	}
	return r.approveByCommand(run, head, verdict, ref, OwnerViaBoss(r.OwnerWords, "approved"), "owner", BossName, ownerViaBoss)
}

// mergeReady checks a held run against every merge rule an approval cannot lift: the PR is open and mergeable, the gate
// ran, no handoff waits, the head is the judged one (or only merged the base in), a judge verdict exists and the merge
// decision, once the hold is approved, is merge. It returns the head and the judge's verdict on the held head.
func (r *Runner) mergeReady(run *Run, in MergeInput) (head, verdict string, err error) {
	refuse := func(format string, a ...any) (string, string, error) {
		return "", "", fmt.Errorf("%w: %s: "+format, append([]any{ErrRefused, run.Task}, a...)...)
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
	if run.Handoff != "" {
		return refuse("it waits for a handoff; run `hivemill run handoff %s` first", run.Task)
	}
	head = in.Head
	if head != run.JudgeHead {
		ok, err := r.mainMergeOnly(run, run.JudgeHead, head)
		if err != nil {
			return refuse("cannot compare head %.12s with the held head %.12s: %v", head, run.JudgeHead, err)
		}
		if !ok {
			return refuse("head mismatch: the PR is at %.12s, the held head is %.12s and the new commits are more than a main merge", head, run.JudgeHead)
		}
	}
	verdict, _, err = r.Store.LaneVerdict(run.Task, run.JudgeHead)
	if err != nil {
		return "", "", err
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
	return head, verdict, nil
}

// approveByCommand approves a held run that mergeReady passed, as a merge command's answer to its held question: by
// answers it with answer (recorded via via), and approveHeld moves the run to merging. A passing run held for another
// reason (a refresh limit) has no question to answer and moves to merging at once.
func (r *Runner) approveByCommand(run *Run, head, verdict, ref, answer, by, via, who string) (err error) {
	refuse := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s: "+format, append([]any{ErrRefused, run.Task}, a...)...)
	}
	s, err := r.sq()
	if err != nil {
		return err
	}
	open, err := s.Asks("open")
	if err != nil {
		return err
	}
	if head != run.JudgeHead {
		why := fmt.Sprintf("carried from %.12s: main merge only", run.JudgeHead)
		if err := r.Store.Verdict(run.Task, run.PRURL, head, verdict, why, "hivemill"); err != nil {
			return err
		}
		run.Head, run.JudgeHead = head, head
	}
	// the hold's question is retired: AddAsk dedupes on its ref, so a later hold would show it or none at all
	for _, a := range open {
		if a.Ref == ref {
			if err := s.CloseAsk(a.ID, "withdrawn", "replaced by the merge command of the "+who, "runner"); err != nil {
				return err
			}
		}
	}
	if _, err := s.db.Exec(`UPDATE hm_asks SET ref='superseded:' || id || ':' || ref WHERE ref=?`, ref); err != nil {
		return err
	}
	run.Refreshes = 0 // the owner asks again: a run held at the refresh limit gets new refreshes
	hold := run.MergeHold
	if verdict == "pass" && !tierHoldReason(run.MergeHold) && !strings.HasPrefix(run.MergeHold, "T3 hard limits") {
		// the judge passed it and something passing held it: no question to answer
		run.TierApproved = head // the command approves the merge: the tier does not ask a second time
		run.TierApproval = &HeldApproval{Head: head, Hold: hold, At: nowISO(), By: by}
		run.State, run.Outcome, run.MergeHold, run.Head = Merging, "", "", head
		_ = r.Store.TaskStatus(run.Task, "in_review", "")
		_ = r.Store.Event(r.actor(), "task", run.Task, "run-approved", "the hold was approved by the "+who+": "+hold)
		_ = r.Log.Emit("run.approved", run, Event{Data: map[string]any{"head": head, "pr": run.PRURL}})
		return r.Store.PutRun(run)
	}
	if verdict == "fail" {
		prev, prevApproval := run.TierApproved, run.TierApproval
		run.TierApproved = head // the owner merges over the judge: the tier does not ask a second time
		given := &HeldApproval{Head: head, Hold: hold, At: nowISO(), By: by}
		run.TierApproval = given
		defer func() { // an approval that did not go through leaves no tier approval behind
			if err != nil {
				if run.TierApproval == given { // an overrule already cleared it, and the one before it, otherwise
					run.TierApproved, run.TierApproval = prev, prevApproval
				}
				err = errors.Join(err, r.Store.PutRun(run))
			}
		}()
	}
	if err := r.Store.PutRun(run); err != nil { // the answer records the stored judged head
		return err
	}
	// a fresh question that shows the hold whole, so the approval can carry over a refresh (sameHold)
	ref = heldRef(run)
	r.fileHeldAsk(s, run, hold)
	if open, err = s.Asks("open"); err != nil {
		return err
	}
	for _, a := range open {
		if a.Ref != ref {
			continue
		}
		// not AskClose: this command has already spent the message
		if err := r.closeAsk(a.ID, true, answer, by, via); err != nil {
			return err
		}
		tierBefore, heldBefore := run.TierApproval, run.HeldApproval
		r.approveHeld(run, head)
		if run.State != Held && verdict == "pass" {
			// the record says who gave the command, as the record of a command without a question does (renews): the
			// approval this release recorded, whichever approving answer of the ref it took
			if run.TierApproval != nil && run.TierApproval != tierBefore {
				run.TierApproval.By = by
			}
			if run.HeldApproval != nil && run.HeldApproval != heldBefore {
				run.HeldApproval.By = by
			}
		}
		if run.State == Held { // an unused approval must not merge on a later pass: retire it and ask again
			if _, err := s.db.Exec(`UPDATE hm_asks SET ref='superseded:' || id || ':' || ref WHERE id=? AND ref NOT LIKE 'superseded:%'`, a.ID); err != nil {
				return err
			}
			r.fileHeldAsk(s, run, run.MergeHold)
			if err := r.Store.PutRun(run); err != nil { // an overruled approval changed the hold the question shows
				return err
			}
			return refuse("the approval did not release the hold: %s", run.MergeHold)
		}
		return r.Store.PutRun(run)
	}
	return refuse("cannot file the held question to record the approval")
}

package hm

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"factory/go/internal/shlex"
)

// Owner approvals in plain words (owner 2026-12-09: "I don't want to type commands in any ways. Only approve critical
// work on the factory like designs, when there are gaps in budget, architecture."). The boss proposes an owner-only
// command as a question with that command attached (`hivemill ask add --action '<hivemill args>'`). The owner answers in
// plain language ("yes", "approve 12", "yes to all"), and the boss records the answer with
// `hivemill ask answer N --owner-words 'QUOTE' 'ANSWER'`. When the owner's message approves and binds to question N
// (BindOwnerApproval), the CLI runs the attached command itself with the owner's authority, recorded as
// "owner (via boss)" with the owner's words, and the owner is alerted. A message that does not approve answers the
// question without running anything. The direct `--owner-words` paths stay as they were.

// OwnerApproval is one bound approval: question Ask, approved by the owner message Said ("TS SHA") whose whole text is
// Message.
type OwnerApproval struct {
	Ask     int64
	Said    string
	Message string
}

// plainApproveRe is the whole of an owner message that plainly approves: "yes", "ok", "approve", "go ahead", "do it",
// "approve 12", "approve 12 and 13", "yes to all", "approve all", "allow and run", "proceed", after at most a "yes" or "ok". It is an allow-list:
// no negation, condition, hedge or question fits in it.
var plainApproveRe = regexp.MustCompile(`(?i)^\s*(?:(?:yes|yep|yeah|ok|okay|sure)[,.!]?\s+)?(?:please\s+)?` +
	`(?:yes|yep|yeah|ok|okay|sure|approved?|allow(?:ed)?|proceed|go\s+ahead|do\s+it|run\s+it|lgtm)` +
	`(?:[\s,.!]+(?:to|and|&|it|that|this|both|all|please|now|run|proceed|go|#?\d+))*\s*[.!]?\s*$`)

// approvalWordRe finds an approving word anywhere: a message with one that is not a plain approval is unclear.
var approvalWordRe = regexp.MustCompile(`(?i)\b(?:yes|yep|yeah|ok|okay|sure|approved?|allow(?:ed)?|proceed|go\s+ahead|do\s+it|run\s+it|lgtm|ship|merge)\b`)

// declineRe finds a word that turns a message down: such a message answers without running the action.
var declineRe = regexp.MustCompile(`(?i)\b(?:no|nope|not|don['’]?t|do\s+not|never|hold|cancel|stop|reject(?:ed)?|decline[sd]?)\b`)

// allWordRe is how an owner message approves every open proposal at once.
var allWordRe = regexp.MustCompile(`(?i)\b(?:all|both)\b`)

// bothRe is "both": it covers exactly two.
var bothRe = regexp.MustCompile(`(?i)\bboth\b`)

// plainApproval reports whether the owner's whole message plainly approves, after a lead-in that cannot turn it
// around (ownerRequestTail), and returns the approval (the tail).
func plainApproval(text string) (string, bool) {
	return ownerRequestTail(text, plainApproveRe)
}

// ParseAction splits an --action into the hivemill arguments it stands for ("hivemill" itself may lead).
func ParseAction(action string) ([]string, error) {
	args, err := shlex.Split(strings.TrimSpace(action))
	if err != nil {
		return nil, fmt.Errorf("%w: --action: %v", ErrRefused, err)
	}
	if len(args) > 0 && args[0] == "hivemill" {
		args = args[1:]
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("%w: --action is empty", ErrRefused)
	}
	for _, a := range args {
		for _, f := range []string{"--owner-words", "--reason"} {
			if a == f || strings.HasPrefix(a, f+"=") {
				return nil, fmt.Errorf("%w: --action never carries %s: the owner's approval is its authority", ErrRefused, f)
			}
		}
	}
	return args, nil
}

// ActionArgs are the arguments of a question's action (nil = a plain question).
func ActionArgs(a Ask) []string {
	var args []string
	if a.Action != "" && json.Unmarshal([]byte(a.Action), &args) != nil {
		return nil
	}
	return args
}

// ActionText is the command a question proposes, as the owner reads it.
func ActionText(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = shlex.Quote(a)
	}
	return "hivemill " + strings.Join(q, " ")
}

// ranAction ends the recorded answer to a question whose action ran.
func ranAction(args []string) string { return " (ran `" + ActionText(args) + "`)" }

// EncodeAction is how an action is stored on its question.
func EncodeAction(args []string) string {
	b, _ := json.Marshal(args)
	return string(b)
}

// ownerMessage is the owner message in the boss's current session with this sha (the newest one), and whether it is
// the owner's latest message.
func (r *Runner) ownerMessage(sha string) (msg *ownerSaid, latest bool) {
	sid := r.Store.Meta("boss_sid")
	all := r.ownerSaid()
	first := true
	for i := len(all) - 1; i >= 0; i-- {
		if sid == "" || all[i].SID != sid {
			continue
		}
		if all[i].SHA256 == sha {
			return &all[i], first
		}
		first = false
	}
	return nil, false
}

// approvalUsed reports whether owner message said already approved question id, whether a direct --owner-words
// command used it (the bare id is spent without any approval of a proposal), and whether it approved any proposal.
func (r *Runner) approvalUsed(said string, id int64) (this, direct, any bool) {
	lines := strings.Split(r.Store.Meta(ownerMergeUsed), "\n")
	scoped := false
	for _, l := range lines {
		if strings.HasPrefix(l, said+" #") {
			scoped = true
		}
	}
	return slices.Contains(lines, fmt.Sprintf("%s #%d", said, id)), slices.Contains(lines, said) && !scoped, scoped
}

// BindOwnerApproval says whether the owner's message the boss quoted (r.OwnerWords, found by AcceptOwnerWords) approves
// question a, a proposal with an action. It fails closed:
//   - approve is false with no error when the message turns it down ("no", "hold", "change X") or does not mention an
//     approval at all: the question is answered without running the action;
//   - an error when the message holds an approving word but is no plain approval (a condition, hedge or question),
//     when it approves but does not bind to a, or when the quote, the message or its use do not fit.
//
// Binding: the quote is the owner's whole latest message or the whole approval in it. A message that names numbers
// binds exactly those questions, and each must be an open proposal asked before the message; "all" (or "both") binds
// every open proposal asked before the message; a bare approval binds only when exactly one proposal is open and it was
// asked before the message. One message approves each question once.
func (r *Runner) BindOwnerApproval(a *Ask) (approve bool, err error) {
	refuse := func(format string, x ...any) (bool, error) {
		return false, fmt.Errorf("%w: question #%d: "+format, append([]any{ErrRefused, a.ID}, x...)...)
	}
	msg, latest := r.ownerMessage(r.OwnerWordsSHA)
	if msg == nil {
		return refuse("the quoted owner words are not in the current boss session")
	}
	approval, plain := plainApproval(msg.Text)
	switch {
	case plain:
	case declineRe.MatchString(msg.Text) || !approvalWordRe.MatchString(msg.Text):
		return false, nil // turned down, or a plain answer ("change X"): recorded, nothing runs
	default:
		return refuse("the owner's message is not a plain approval (a condition, hedge or question may turn it around): nothing ran and the question stays open; ask the owner again in plain words")
	}
	if !latest {
		return refuse("the owner typed again after the approving message; read that message first")
	}
	if utf8.RuneCountInString(msg.Text) >= ownerSaidMax {
		return refuse("the message is too long to be read whole")
	}
	if !quotesRequest(r.OwnerWords, msg.Text, approval) {
		return refuse("the quote is not the owner's whole latest message or the whole approval in it: quote all of it")
	}
	at, err := time.Parse(time.RFC3339, msg.TS)
	if err != nil {
		return refuse("the owner message has no readable time")
	}
	s, err := r.sq()
	if err != nil {
		return false, err
	}
	open, err := s.Asks("open")
	if err != nil {
		return false, err
	}
	var proposals []Ask // open proposals, and those asked no later than the message (second-granular)
	before := map[int64]Ask{}
	for _, x := range open {
		if x.Action == "" {
			continue
		}
		proposals = append(proposals, x)
		if asked, err := time.Parse(time.RFC3339, x.Asked); err == nil && !asked.After(at) {
			before[int64(x.ID)] = x
		}
	}
	numbers := numberRe.FindAllString(taskNameRe.ReplaceAllString(msg.Text, " "), -1)
	all := allWordRe.MatchString(msg.Text)
	bound := map[int64]Ask{}
	switch {
	case len(numbers) > 0 && all:
		return refuse("the owner's message names numbers and \"all\": ask the owner which ones, in plain words")
	case len(numbers) > 0:
		for _, n := range numbers {
			id, _ := strconv.ParseInt(n, 10, 64)
			x, ok := before[id]
			if !ok {
				return refuse("the owner's message names %s, which is not an open proposal asked before it: nothing in it is approved", n)
			}
			bound[id] = x
		}
	case all:
		bound = before
		if strings.Contains(strings.ToLower(msg.Text), "both") && len(before) != 2 {
			return refuse("the owner said \"both\" while %d proposals asked before the message are open: ask the owner which ones", len(before))
		}
	default:
		if len(proposals) != 1 {
			return refuse("a bare approval binds only when exactly one proposal is open; %d are open, so the owner's message must name the number(s) or say \"all\": ask the owner which, in plain words", len(proposals))
		}
		if _, ok := before[int64(proposals[0].ID)]; !ok {
			return refuse("the only open proposal was asked after the owner's message: the message cannot approve it")
		}
		bound = before
	}
	if _, ok := bound[a.ID]; !ok {
		return refuse("the owner's message approves %s, not this question", boundList(bound))
	}
	for _, n := range taskNameRe.FindAllString(msg.Text, -1) { // a task id the message names must be one it approves
		named := false
		for _, x := range bound {
			named = named || strings.EqualFold(x.Task, n) || slices.ContainsFunc(ActionArgs(x), func(v string) bool { return strings.EqualFold(v, n) })
		}
		if !named {
			return refuse("the owner's message names %s, which no approved proposal is about", n)
		}
	}
	said := msg.TS + " " + msg.SHA256
	this, direct, any := r.approvalUsed(said, a.ID)
	switch {
	case this:
		return refuse("that owner message already approved it; the owner must say it again")
	case direct:
		return refuse("that owner message was already used for another command; the owner must say it again")
	case any && len(numbers) == 0 && !all:
		return refuse("that bare approval already approved a proposal; it approves no other one: the owner must say it again")
	}
	r.OwnerApproved = &OwnerApproval{Ask: a.ID, Said: said, Message: strings.TrimSpace(msg.Text)}
	return true, nil
}

func boundList(bound map[int64]Ask) string {
	var ids []int64
	for id := range bound {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var out []string
	for _, id := range ids {
		out = append(out, fmt.Sprintf("#%d", id))
	}
	if len(out) == 0 {
		return "no open proposal"
	}
	return strings.Join(out, ", ")
}

// AnswerAction is `hivemill ask answer N --owner-words 'QUOTE' 'ANSWER'` from the boss on a proposal (a question with
// an action). When the owner's message approves and binds to N (BindOwnerApproval), exec runs the action with the
// owner's authority (r.OwnerApproved set); only once it succeeded is the question answered as the owner's, via the
// boss, with the command named in the answer, and the message spent for this question. A message that does not approve
// answers the question as any owner decision the boss records, without running anything. ran reports whether the
// action ran.
func (r *Runner) AnswerAction(id int64, text string, exec func(args []string) error) (ran bool, err error) {
	if !r.isBoss() || r.OwnerWords == "" {
		return false, r.AskClose(id, true, text)
	}
	if strings.TrimSpace(text) == "" {
		return false, fmt.Errorf("%w: an empty answer", ErrRefused)
	}
	l := r.lock(fmt.Sprintf("ask-action-%d", id), false) // one answer of this question at a time: its action runs once
	if l == nil {
		return false, fmt.Errorf("%w: question #%d is being answered; run it again", ErrRefused, id)
	}
	defer l.Close()
	s, err := r.sq()
	if err != nil {
		return false, err
	}
	a, err := s.Ask(id)
	if err != nil {
		return false, err
	}
	args := ActionArgs(*a)
	if a.Status != "open" || args == nil {
		return false, r.AskClose(id, true, text)
	}
	one := r.lock("owner-merge", false) // owner messages are checked and spent one command at a time
	if one == nil {
		return false, fmt.Errorf("%w: another owner command is running; run it again", ErrRefused)
	}
	approve, err := r.BindOwnerApproval(a)
	one.Close()
	if err != nil {
		return false, err
	}
	if !approve {
		if approves(text) {
			return false, fmt.Errorf("%w: question #%d: the owner's message does not approve, so the answer may not say \"approved\": record what the owner decided", ErrRefused, id)
		}
		return false, r.AskClose(id, true, text)
	}
	defer func() { r.OwnerApproved = nil }()
	cmd := ActionText(args)
	if err := exec(args); err != nil {
		return false, fmt.Errorf("the owner approved #%d, but `%s` did not run: %w; the question stays open and the message unspent", id, cmd, err)
	}
	held, err := r.holdAnswer(id) // the answer lock first: waiting for a merge call must not hold the owner-merge lock
	if err != nil {
		return true, err
	}
	defer held.release()
	one = r.lock("owner-merge", false)
	if one == nil {
		return true, fmt.Errorf("%w: `%s` ran, but question #%d could not be answered while another owner command runs: answer it again", ErrRefused, cmd, id)
	}
	defer one.Close()
	said := r.OwnerApproved.Said
	answer := OwnerViaBoss(r.OwnerWords, strings.TrimSpace(text)+ranAction(args))
	if err := s.MarkActionRan(id, answer); err != nil { // without the marker the answer may hold the run again (ranMerge): that is the safe side
		r.printf("question #%d: cannot record that its command ran: %v\n", id, err)
	}
	if err := r.closeAskHeld(id, true, answer, "owner", BossName, "", held); err != nil {
		return true, err
	}
	if err := r.useOwnerMessage(fmt.Sprintf("%s #%d", said, id)); err != nil {
		return true, err
	}
	if err := r.useOwnerMessage(said); err != nil { // no direct --owner-words command takes this message again
		return true, err
	}
	_ = r.Log.Emit("ask.action_ran", nil, Event{Role: BossName, Project: a.Project, TaskID: a.Task, Data: map[string]any{
		"id": id, "command": truncate(cmd, 300), "by": ownerViaBoss, "sha256": r.OwnerWordsSHA}})
	return true, nil
}

// MergeActionWhy says why `merge T` is no proposal for the owner ("" = it is one): the run is held on a hold only the
// owner settles, a T3 hard limit of rules a-d (or unreadable rules) or a judge HOLD (verdict fail).
func (r *Runner) MergeActionWhy(task string) string {
	run, err := r.Store.Run(task)
	if err != nil || run == nil {
		return "no run for " + task
	}
	if run.Eval {
		return "an eval run is never merged"
	}
	if !heldForOwner(run) && !(run.State == Cancelled && stoppedOwnerHold(run)) {
		return fmt.Sprintf("%s is %s, not held", task, run.State)
	}
	if ownerOnlyHold(run) {
		return ""
	}
	if v, _, err := r.Store.LaneVerdict(run.Task, run.JudgeHead); err == nil && v == "fail" {
		return ""
	}
	return "its hold is yours to settle: `hivemill merge " + task + " --reason 'WHY'`"
}

// GateRetryActionWhy says why `gate retry T` is no proposal for the owner ("" = it is one): a held gate
// infrastructure or baseline failure the boss already retried once at this head on its own, or may not retry on its own
// because main is red.
func (r *Runner) GateRetryActionWhy(task string) string {
	run, err := r.Store.Run(task)
	if err != nil || run == nil || run.State != Held || run.LocalCI == nil || !run.LocalCI.blocked(run.LocalCI.Head) {
		return "only a held gate infrastructure or baseline failure can be retried"
	}
	// a red main (or one that cannot be read) keeps the retry the owner's (RetryGate): the boss proposes it
	red, rerr := r.Store.FactoryCfgErr("red_main:" + strings.ToLower(run.Repo))
	if !r.BossGateRetried(task, run.LocalCI.Head) && rerr == nil && red == "" {
		return "a gate retry is your own decision, once per head: `hivemill gate retry " + task + " --reason 'WHY'`"
	}
	return ""
}

// BindOwnerAnswer says whether the owner's message the boss quoted (r.OwnerWords, found by AcceptOwnerWords) settles
// question a, an open question without an action (a judge HOLD, a tier hold, a required-check hold, a planner question)
// that the boss answers as approved. It returns the message ("TS SHA") the answer spends for a ("" = no message to
// spend), or a refusal. One owner message settles each question it covers once (owner 2026-12-10: one "approve all"):
//   - a plain approval that names numbers ("approve 165 and 170") covers exactly those questions (by number, or a held
//     run's question by its PR number), each asked no later than the message;
//   - a plain approval that says "all" or "both" ("approve all", "approve all 5", "yes to all") covers every question
//     asked no later than the message; a count ("all 5", "both") must be the number of questions open when it was sent;
//   - any other approval (a bare "approved", "merge it") settles one question, the first it is used for.
//
// A message reused for another question must still be the owner's latest. A negation, condition, hedge or question
// approves nothing, and a message used by a direct --owner-words command is spent. The T3 hard-limit check
// (ownerOnlyRefusal) runs before this.
func (r *Runner) BindOwnerAnswer(a *Ask) (string, error) {
	refuse := func(format string, x ...any) (string, error) {
		return "", fmt.Errorf("%w: question #%d: "+format, append([]any{ErrRefused, a.ID}, x...)...)
	}
	var msg *ownerSaid
	latest := false
	if r.OwnerWordsSHA != "" {
		msg, latest = r.ownerMessage(r.OwnerWordsSHA)
	} else if id := r.ownerSaidID(""); id != "" { // words set without a quote check: the latest message
		_, sha, _ := strings.Cut(id, " ")
		msg, latest = r.ownerMessage(sha)
	}
	if msg == nil {
		return "", nil // no recorded message to spend, as before: the CLI checked the quote (AcceptOwnerWords)
	}
	said := msg.TS + " " + msg.SHA256
	text := msg.Text
	_, plain := plainApproval(text)
	if !plain {
		_, plain = ownerRequestTail(text, mergeMessageRe)
	}
	numbers := numberRe.FindAllString(taskNameRe.ReplaceAllString(text, " "), -1)
	slices.Sort(numbers)
	numbers = slices.Compact(numbers)
	all := allWordRe.MatchString(text)
	if !plain {
		if leadTurnRe.MatchString(text) || declineRe.MatchString(text) {
			return refuse("the owner's message is no plain approval (a negation, condition, hedge or question may turn it around): nothing was recorded; ask the owner again in plain words")
		}
		if all {
			return refuse("the owner's message says \"all\" or \"both\" but is no plain approval, so what it covers is unclear: ask the owner again in plain words (\"approve all\")")
		}
		numbers = nil // a number in a longer approval ("approve 22, the error text is minor") scopes nothing: one use
	}
	this, direct, used := r.approvalUsed(said, a.ID)
	switch {
	case this:
		return refuse("that owner message already settled this question; the owner must say it again")
	case direct:
		return refuse("that owner message was already used for another command; the owner must say it again")
	case used && !latest:
		return refuse("the owner typed again after the approving message; read that message first")
	}
	at, terr := time.Parse(time.RFC3339, msg.TS)
	asked, aerr := time.Parse(time.RFC3339, a.Asked)
	before := terr == nil && aerr == nil && !asked.After(at)
	switch {
	case all && len(numbers) > 1:
		return refuse("the owner's message names numbers and \"all\": ask the owner which ones, in plain words")
	case all:
		if !before {
			return refuse("the question was asked after the owner's message: \"all\" covers only what was open when the owner said it")
		}
		open, err := r.asksOpenAt(at)
		if err != nil {
			return "", err
		}
		if len(numbers) == 1 && numbers[0] != strconv.Itoa(len(open)) {
			return refuse("the owner said \"all %s\" while %d questions were open: nothing was recorded; ask the owner which ones", numbers[0], len(open))
		}
		if bothRe.MatchString(text) && len(open) != 2 {
			return refuse("the owner said \"both\" while %d questions were open: ask the owner which ones", len(open))
		}
	case len(numbers) > 0:
		if !before {
			return refuse("the question was asked after the owner's message: the message cannot settle it")
		}
		open, err := r.asksOpenAt(at)
		if err != nil {
			return "", err
		}
		// every number must name exactly one question open when the owner said it: its own number, or the PR of the
		// held run it asks about (PR numbers are per repo, so one may name two holds, or a hold and a question)
		prs := r.heldPRs()
		covered := false
		for _, n := range numbers {
			var hits []int64
			for _, x := range open {
				if strconv.FormatInt(x.ID, 10) == n || (prs[x.Ref] != "" && prs[x.Ref] == n) {
					hits = append(hits, x.ID)
				}
			}
			switch {
			case len(hits) == 0:
				return refuse("the owner's message names %s, which is no question open when the owner said it: nothing in it is settled; ask the owner which ones", n)
			case len(hits) > 1:
				return refuse("the owner's message names %s, which fits %d open questions (a question number and a PR number): ask the owner which one, by question number", n, len(hits))
			}
			covered = covered || hits[0] == a.ID
		}
		if !covered {
			return refuse("the owner's message names %s, not this question: it settles only the questions it names", strings.Join(numbers, ", "))
		}
	case used:
		return refuse("that bare approval already settled another question; it settles no other one: the owner must say it again, or name the numbers or say \"all\"")
	}
	if a.Task != "" { // a task id the message names must be this question's
		names := taskNameRe.FindAllString(text, -1)
		if len(names) > 0 && !slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, a.Task) }) {
			return refuse("the owner's message names %s, not %s", strings.Join(names, ", "), a.Task)
		}
	}
	return said, nil
}

// asksOpenAt are the questions that were open at time at: asked no later, and answered or withdrawn no earlier.
func (r *Runner) asksOpenAt(at time.Time) ([]Ask, error) {
	s, err := r.sq()
	if err != nil {
		return nil, err
	}
	asks, err := s.Asks("")
	if err != nil {
		return nil, err
	}
	var open []Ask
	for _, x := range asks {
		asked, err := time.Parse(time.RFC3339, x.Asked)
		if err != nil || asked.After(at) {
			continue
		}
		if closed, err := time.Parse(time.RFC3339, x.Answered); x.Status != "open" && (err != nil || closed.Before(at)) {
			continue
		}
		open = append(open, x)
	}
	return open, nil
}

// heldPRs maps the held question ref of each run to its PR number: "merge 1712" names that hold too.
func (r *Runner) heldPRs() map[string]string {
	out := map[string]string{}
	runs, _ := r.Store.Runs()
	for i := range runs {
		if runs[i].PRURL != "" {
			out[heldRef(&runs[i])] = path.Base(runs[i].PRURL)
		}
	}
	return out
}

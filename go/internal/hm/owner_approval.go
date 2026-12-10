package hm

import (
	"encoding/json"
	"fmt"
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
	var proposals []Ask // open proposals, and those asked no later than the message (second-granular, as namesSeveral)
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
	one = r.lock("owner-merge", false)
	if one == nil {
		return true, fmt.Errorf("%w: `%s` ran, but question #%d could not be answered while another owner command runs: answer it again", ErrRefused, cmd, id)
	}
	defer one.Close()
	said := r.OwnerApproved.Said
	answer := strings.TrimSpace(text) + " (ran `" + cmd + "`)"
	if err := r.closeAsk(id, true, OwnerViaBoss(r.OwnerWords, answer), "owner", BossName); err != nil {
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

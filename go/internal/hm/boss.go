package hm

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// The boss (docs/hivemill-planner.md#boss-chat) is the owner's chat: one interactive session, named `boss`, that only
// the owner types into. It is on by default: an unset meta boss counts as on, and the daemon opens its terminal when the
// factory starts and reopens it when it is lost (BossKeep, capped like the planner's restarts). `hivemill boss stop`
// turns it off until `hivemill boss start`. The daemon types into it only one short wake note (boss_wake.go) when open
// asks or held runs are new to it, and never as owner words. The planner stays the narrow, woken planning session.
// Each owner prompt in the boss pane is
// recorded (owner.said) by the boss's UserPromptSubmit hook, so an owner decision the boss records carries the owner's
// exact words (`--owner-words`), and the same hook hands the boss what changed in the factory since the last prompt.

// BossName is the boss's hc terminal, FACTORY_AGENT and agents row name (role boss).
const BossName = "boss"

func init() {
	Defaults["boss_model"] = "claude-opus-5-5" // the boss session's model (never Fable)
	Defaults["boss_effort"] = "medium"         // its --effort
	Defaults["boss_quote_ttl_s"] = "1800"      // an owner quote (--owner-words) must be from a prompt this recent
}

// actsForOwner reports whether an answer by `by` is the planner's or the boss's: either may approve a judge HOLD or a
// tier hold, never a release; of a T3 hard limit only the boss, and not one of rules a-d (mayApproveHold).
func actsForOwner(by string) bool { return by == PlannerName || by == BossName }

func (r *Runner) bossModel() (string, string, error) {
	m, eff := r.Store.Cfg("boss_model"), r.Store.Cfg("boss_effort")
	if err := CheckModel(m); err != nil {
		return "", "", err
	}
	switch eff {
	case "low", "medium", "high", "xhigh", "max":
	default:
		return "", "", fmt.Errorf("boss_effort %q must be low, medium, high, xhigh or max", eff)
	}
	return m, eff, nil
}

// bossOn reports whether the boss chat is on. It is on by default: only an explicit `hivemill boss stop` (meta boss
// "off") turns it off.
func (r *Runner) bossOn() bool { return strings.TrimSpace(r.Store.Meta("boss")) != "off" }

// BossStart starts the boss session unless it runs: `claude --resume` of meta boss_sid when there is one, with no
// kickoff prompt (the owner types first). It clears a lost or trust-prompt back-off of the daemon's BossKeep.
func (r *Runner) BossStart() error {
	if _, _, err := r.bossModel(); err != nil {
		return err
	}
	l := r.lock(BossName, true) // a daemon pass never reopens the boss while it starts
	if l != nil {
		defer l.Close()
	}
	_ = r.Store.SetMeta("boss", "on")
	for _, k := range []string{"boss_lost", "boss_resumes", "boss_trust", "boss_skip"} {
		_ = r.Store.SetMeta(k, "")
	}
	if list, ok := Terminals(r.Tools); ok && alive(list, true, BossName) {
		r.printf("boss already runs (%s)\n", or(r.Store.Meta("boss_sid"), "-"))
		return nil
	}
	if err := r.bossLaunch(); err != nil {
		return err
	}
	r.printf("boss started (%s); open the Herdr tab %s/%s\n", r.Store.Meta("boss_sid"), herdrPlannerSpace, BossName)
	return nil
}

// bossLaunch resumes meta boss_sid and falls back to a new session when that transcript is gone. It sends no prompt.
// A boss_sid without a transcript (a session nobody typed into is never saved) is not resumed: `claude --resume` of it
// prints "No conversation found" and exits. A resume whose terminal ends at once also falls back to one fresh session.
func (r *Runner) bossLaunch() error {
	sid := r.Store.Meta("boss_sid")
	if sid != "" && !r.resumable(sid) {
		r.printf("boss: no transcript for %s; starting a new session\n", sid)
		sid = ""
	}
	err := r.launchBoss(sid)
	if err == nil {
		err = r.launchedLive(BossName)
	}
	if err != nil && sid != "" && !errors.Is(err, ErrTrustPrompt) { // a transcript that is gone: a fresh session
		r.printf("boss: resume of %s failed (%v); starting a new session\n", sid, firstLine(err.Error()))
		r.Close(BossName)
		if err = r.launchBoss(""); err == nil {
			err = r.launchedLive(BossName)
		}
	}
	return err
}

// resumable reports whether session sid has a transcript on this machine (~/.claude/projects/*/<sid>.jsonl, as
// background.go finds it) that `claude --resume` can open.
func (r *Runner) resumable(sid string) bool {
	if sid == "" || strings.ContainsAny(sid, "/*?[\\") {
		return false
	}
	m, err := filepath.Glob(filepath.Join(r.Env.UserHome, ".claude", "projects", "*", sid+".jsonl"))
	return err == nil && len(m) > 0
}

// launchedLive is an error when the terminal a launch just started is no longer listed (hc hides a finished one) or
// is listed as ended. A listing hc cannot give is no evidence either way.
func (r *Runner) launchedLive(name string) error {
	list, ok := Terminals(r.Tools)
	if !ok {
		return nil
	}
	for _, t := range list {
		if t.Name == name && t.State != "finished" && t.State != "exited" && t.State != "dead" {
			return nil
		}
	}
	return fmt.Errorf("%s: the terminal ended right after its launch", name)
}

// BossStop closes the boss terminal (its transcript stays resumable). The daemon does not reopen it until
// `hivemill boss start`.
func (r *Runner) BossStop() error {
	l := r.lock(BossName, true)
	if l != nil {
		defer l.Close()
	}
	_ = r.Store.SetMeta("boss", "off")
	r.Close(BossName)
	r.printf("boss off\n")
	return nil
}

// bossTrustBackoff is how long BossKeep waits before it tries again after the boss stopped at the workspace trust prompt.
const bossTrustBackoff = time.Hour

// BossKeep is the daemon's boss step, run when the daemon starts and after each pass: while the boss is on (the
// default) and its terminal is missing, it opens it (resume of boss_sid, else a new session). It never sends a prompt
// or a key. Opens count against resume_max in 24 h like the planner's restarts; past that the boss is left closed and
// the owner is alerted once (`hivemill boss start` resets it). A session that stops at the workspace trust prompt is
// closed unanswered (StartSession), the owner is alerted once, and BossKeep waits bossTrustBackoff before it tries
// again. Without a working hc (no Herdr on this machine) it does nothing; `hivemill health` says so (BossHealth).
// It reports whether it tried to open the boss.
func (r *Runner) BossKeep(now time.Time) (tried bool) {
	if !r.bossOn() {
		return
	}
	l := r.lock(BossName, false)
	if l == nil {
		return // `boss start|stop` holds it
	}
	defer l.Close()
	if !r.bossOn() { // a `boss stop` that landed before the lock
		return
	}
	if r.Store.Meta("boss") == "" {
		_ = r.Store.SetMeta("boss", "on") // the default made explicit, for every reader of meta boss
	}
	if r.Store.Meta("boss_lost") != "" {
		return
	}
	if ts, err := strconv.ParseInt(r.Store.Meta("boss_trust"), 10, 64); err == nil && now.Sub(time.Unix(ts, 0)) < bossTrustBackoff {
		return
	}
	list, ok := Terminals(r.Tools)
	if !ok {
		r.bossSkip("hc cannot list terminals here (no Herdr/hc?)")
		return // never open blind
	}
	if _, _, err := r.bossModel(); err != nil {
		r.bossSkip(err.Error())
		return
	}
	r.bossSkip("")
	if alive(list, true, BossName) {
		return
	}
	recent := recentStamps(r.Store.Meta("boss_resumes"), now)
	if max := cfgInt(r.Store, "resume_max"); len(recent) >= max {
		_ = r.Store.SetMeta("boss_lost", now.Format(time.RFC3339))
		what := fmt.Sprintf("boss chat lost after %d opens in 24h", len(recent))
		_ = r.Store.AlertFeed("hivemill-boss", what, "hivemill boss start")
		r.ownerAlert("hivemill-boss", what+". Reopen it with `hivemill boss start`.")
		_ = r.Log.Emit("boss.lost", nil, Event{Role: BossName, Data: map[string]any{"restarts_24h": len(recent)}})
		r.printf("boss: lost after %d opens in 24h; owner alerted\n", len(recent))
		return
	}
	sid := r.Store.Meta("boss_sid")
	err := r.bossLaunch()
	if errors.Is(err, ErrTrustPrompt) {
		first := r.Store.Meta("boss_trust") == ""
		_ = r.Store.SetMeta("boss_trust", strconv.FormatInt(now.Unix(), 10))
		if first {
			what := "boss chat stopped at the workspace trust prompt"
			_ = r.Store.AlertFeed("hivemill-boss", what, "hivemill boss start")
			r.ownerAlert("hivemill-boss", what+". The runner never answers it. "+TrustInstruction(r.Env.Home)+
				", then run `hivemill boss start`.")
		}
		_ = r.Log.Emit("boss.trust_prompt", nil, Event{Role: BossName, Data: map[string]any{"alerted": first}})
		r.printf("boss: stopped at the trust prompt; retry in %s\n", bossTrustBackoff)
		return true
	}
	_ = r.Store.SetMeta("boss_trust", "")
	recent = append(recent, strconv.FormatInt(now.Unix(), 10))
	_ = r.Store.SetMeta("boss_resumes", strings.Join(recent, ","))
	data := map[string]any{"resumed": sid, "restarts_24h": len(recent)}
	if err != nil {
		data["error"] = firstLine(err.Error())
		r.printf("boss: open failed: %s\n", firstLine(err.Error()))
	} else {
		r.printf("boss: opened (%d in 24h); Herdr tab %s/%s\n", len(recent), herdrPlannerSpace, BossName)
	}
	_ = r.Log.Emit("boss.restarted", nil, Event{Session: sid, Role: BossName, Data: data})
	return true
}

// bossSkip records why BossKeep cannot open the boss ("" = it can) and prints it once per change.
func (r *Runner) bossSkip(why string) {
	if r.Store.Meta("boss_skip") == why {
		return
	}
	_ = r.Store.SetMeta("boss_skip", why)
	if why != "" {
		r.printf("boss: not opened: %s\n", why)
	}
}

// BossHealth is the `hivemill health` line about the boss chat; "" when it is off or its terminal runs.
func (r *Runner) BossHealth() string {
	if !r.bossOn() {
		return ""
	}
	if lost := r.Store.Meta("boss_lost"); lost != "" {
		return "boss: lost since " + lost + " (restart limit); run `hivemill boss start`"
	}
	if r.Store.Meta("boss_trust") != "" {
		return "boss: stopped at the workspace trust prompt; trust the folder, then run `hivemill boss start`"
	}
	list, ok := Terminals(r.Tools)
	if !ok {
		return "boss: on, not opened: hc cannot list terminals here (no Herdr/hc?); `hivemill boss stop` turns it off"
	}
	if !alive(list, true, BossName) {
		if why := r.Store.Meta("boss_skip"); why != "" {
			return "boss: on, not opened: " + why
		}
		return "boss: on, no terminal; the daemon opens it on its next pass"
	}
	return ""
}

func (r *Runner) launchBoss(resume string) error {
	model, effort, err := r.bossModel()
	if err != nil {
		return err
	}
	cwd := filepath.Join(r.Env.StateDir(), "boss")
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		return err
	}
	if err := trustPath(r.Env, cwd); err != nil {
		fmt.Fprintf(os.Stderr, "hivemill: trust %s: %v (the trust dialog may show)\n", cwd, err)
	}
	sid, err := r.StartSession(nil, Launch{Role: BossName, Name: BossName, Cwd: cwd, Model: model, Effort: effort,
		PromptFile: filepath.Join(r.Env.Home, "roles", "hivemill", "boss.md"), Resume: resume, SessRole: BossName, Task: BossName})
	if sid != "" {
		_ = r.Store.SetMeta("boss_sid", sid)
	}
	return err
}

// noteBossSession records a new boss session id (/clear, resume): owner quotes are checked against the current one.
func (r *Runner) noteBossSession(sid string) error {
	if sid == r.Store.Meta("boss_sid") {
		return nil
	}
	_ = r.Store.SetMeta("boss_sid", sid)
	_ = r.Store.AddSession(Session{SID: sid, Task: BossName, Role: BossName, Agent: BossName, Started: nowISO()})
	if s, err := r.sq(); err == nil { // a new session has not seen the wake notes: they go out again
		_ = s.redeliverBossWork()
	}
	return r.Store.AgentSession(BossName, sid)
}

// BossStatus prints the boss's state.
func (r *Runner) BossStatus() error {
	term := "missing"
	if list, ok := Terminals(r.Tools); !ok {
		term = "unknown (hc cannot list)"
	} else {
		for _, t := range list {
			if t.Name == BossName && t.State == "live" {
				term = "live " + t.Status
			}
		}
	}
	model, effort, _ := r.bossModel()
	r.printf("boss %s, terminal %s, %s effort %s, session %s\n", or(r.Store.Meta("boss"), "on (default)"), term, model, effort,
		or(r.Store.Meta("boss_sid"), "-"))
	r.printf("owner prompts recorded: %d (quotes valid for %ds)\n", len(r.ownerSaid()), cfgInt(r.Store, "boss_quote_ttl_s"))
	return nil
}

// ownerSaid is one owner prompt typed in the boss pane, as the hook recorded it (meta boss_said keeps the recent ones;
// the owner.said event keeps all).
type ownerSaid struct {
	SID    string `json:"sid"`
	TS     string `json:"ts"`
	SHA256 string `json:"sha256"`
	Text   string `json:"text"`
}

const (
	ownerSaidMax  = 2000 // chars of a prompt that are kept
	ownerSaidKeep = 100  // prompts kept in meta
	// a quote shorter than this must be the whole prompt ("b", "yes"): a short substring matches almost anything
	ownerQuoteMinSub = 8
)

func (r *Runner) ownerSaid() []ownerSaid {
	var out []ownerSaid
	_ = json.Unmarshal([]byte(r.Store.Meta("boss_said")), &out)
	// a prompt that holds a daemon wake note is never owner words, for every reader (quotes, latest message)
	return slices.DeleteFunc(out, func(x ownerSaid) bool { return ContainsBossWake(x.Text) })
}

// normWords is the text as a quote is compared: case folded, whitespace collapsed.
func normWords(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// BossHook is the boss's UserPromptSubmit hook (`hivemill boss hook`). It records the prompt as owner.said, only for
// the boss's own agents row and current session, and prints the factory's change since the previous prompt as
// additionalContext. It never blocks the owner's prompt.
func (r *Runner) BossHook(in io.Reader, out io.Writer, now time.Time) error {
	var h struct {
		SessionID string `json:"session_id"`
		Event     string `json:"hook_event_name"`
		Prompt    string `json:"prompt"`
	}
	if err := json.NewDecoder(in).Decode(&h); err != nil {
		return fmt.Errorf("boss hook: unreadable hook input: %w", err)
	}
	if r.Env.Actor != BossName || r.Store.AgentRole(BossName) != BossName {
		return fmt.Errorf("boss hook: not the boss session (%q)", r.Env.Actor)
	}
	if h.Event != "" && h.Event != "UserPromptSubmit" {
		return fmt.Errorf("boss hook: %s is not a prompt", h.Event)
	}
	note := ""
	if h.SessionID == "" || h.SessionID != r.Store.Meta("boss_sid") {
		note = "(this prompt was not recorded as owner words: the session is not the current boss session)"
	} else if ContainsBossWake(h.Prompt) { // a daemon wake note is never owner words, even pasted into an owner draft
		r.ackBossWakePrompt(h.Prompt, now)
		note = "(this prompt is a daemon wake note, not the owner's words: it was not recorded, and no part of it may be quoted as --owner-words)"
	} else if strings.TrimSpace(h.Prompt) != "" {
		r.recordOwnerSaid(h.SessionID, h.Prompt, now)
	}
	ctx := r.BriefDelta(now)
	if note != "" {
		ctx += "\n" + note
	}
	b, err := json.Marshal(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "UserPromptSubmit", "additionalContext": ctx}})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s\n", b)
	return err
}

func (r *Runner) recordOwnerSaid(sid, prompt string, now time.Time) {
	text := ScrubSecrets(prompt)
	rec := ownerSaid{SID: sid, TS: now.UTC().Format(time.RFC3339), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(text)))}
	if utf8.RuneCountInString(text) > ownerSaidMax {
		text = string([]rune(text)[:ownerSaidMax])
	}
	rec.Text = text
	_ = r.Log.Emit("owner.said", nil, Event{Session: sid, Role: BossName, Data: map[string]any{"sid": sid, "ts": rec.TS,
		"sha256": rec.SHA256, "text": text}})
	keep := append(r.ownerSaid(), rec)
	day := now.Add(-24 * time.Hour)
	keep = slices.DeleteFunc(keep, func(x ownerSaid) bool {
		at, err := time.Parse(time.RFC3339, x.TS)
		return err != nil || at.Before(day)
	})
	if len(keep) > ownerSaidKeep {
		keep = keep[len(keep)-ownerSaidKeep:]
	}
	if b, err := json.Marshal(keep); err == nil {
		_ = r.Store.SetMeta("boss_said", string(b))
	}
}

// AcceptOwnerWords checks a boss's --owner-words quote: words must be part of a prompt the owner typed in the current
// boss session within boss_quote_ttl_s (whitespace and case do not count; a quote under 8 chars must be the whole
// prompt). On success the runner acts with the owner's authority for this one command (r.OwnerWords).
func (r *Runner) AcceptOwnerWords(words string, now time.Time) error {
	q := normWords(ScrubSecrets(words))
	if q == "" {
		return fmt.Errorf("%w: --owner-words is empty", ErrRefused)
	}
	sid := r.Store.Meta("boss_sid")
	ttl := time.Duration(cfgInt(r.Store, "boss_quote_ttl_s")) * time.Second
	said := r.ownerSaid()
	for i := len(said) - 1; i >= 0; i-- {
		x := said[i]
		at, err := time.Parse(time.RFC3339, x.TS)
		if err != nil || sid == "" || x.SID != sid || now.Sub(at) > ttl || at.After(now.Add(time.Minute)) || ContainsBossWake(x.Text) {
			continue
		}
		text := normWords(x.Text)
		if text == q || (utf8.RuneCountInString(q) >= ownerQuoteMinSub && strings.Contains(text, q)) {
			r.OwnerWords, r.OwnerWordsSHA = strings.TrimSpace(words), x.SHA256
			return nil
		}
	}
	return fmt.Errorf("%w: --owner-words %q is not in what the owner typed in the boss pane in the last %s: quote the owner's exact words, never a paraphrase",
		ErrRefused, truncate(words, 80), ttl)
}

const viaBossPrefix = "owner (via boss): "

// OwnerViaBoss is the stored answer of an owner decision the boss recorded: the owner's quoted words, then the answer.
func OwnerViaBoss(words, answer string) string {
	return viaBossPrefix + strconv.Quote(strings.TrimSpace(words)) + " " + strings.TrimSpace(answer)
}

// splitViaBoss returns the owner's words and the boss's answer of an OwnerViaBoss text (ok false for any other text).
func splitViaBoss(answer string) (words, body string, ok bool) {
	rest, found := strings.CutPrefix(answer, viaBossPrefix)
	if !found {
		return "", answer, false
	}
	q, err := strconv.QuotedPrefix(rest)
	if err != nil {
		return "", answer, false
	}
	w, err := strconv.Unquote(q)
	if err != nil {
		return "", answer, false
	}
	return w, strings.TrimSpace(rest[len(q):]), true
}

var ownerApproveRe = regexp.MustCompile(`(?i)\b(approve[sd]?|merge|ship)\b`)

// ownerWordsApprove reports whether the owner's own words approve: an approving word, or the whole quote is yes, ok or go.
func ownerWordsApprove(words string) bool {
	switch normWords(strings.Trim(words, ".!")) {
	case "yes", "ok", "go":
		return true
	}
	return ownerApproveRe.MatchString(words)
}

// viaBossUnapproved reports an owner answer the boss recorded whose quoted owner words do not approve: it never
// settles a T3 hard limit, whatever the boss wrote after the quote.
func viaBossUnapproved(a Ask) bool {
	words, _, ok := splitViaBoss(a.Answer)
	return a.AnsweredBy == "owner" && ok && !ownerWordsApprove(words)
}

// approves reports whether an answer approves a hold ("approved..." or "merge it..."; for an owner decision the boss
// recorded, its answer after the owner's quoted words).
func approves(answer string) bool {
	_, body, _ := splitViaBoss(answer)
	return approvalRe.MatchString(body)
}

// bossReservedCfg are the config keys only the owner sets: a boss needs the owner's words (--owner-words) for them.
var bossReservedCfg = map[string]bool{
	"max_day_pct": true, "day_start_hour": true, "max_five_hour_pct": true, "max_seven_day_pct": true, "usage_max_age_s": true,
	"usage_require_5h": true, "mem_floor_mb": true, "task_budget_usd": true, "project_daily_budget_usd": true, "weekly_budget_usd": true,
	"budget_warn_pct": true, "retry_min_headroom_pct": true, "judge_budget_usd": true, totalBudgetKey: true,
	"t3_auto_merge": true, "auto_revert": true, "alert_cmd": true, "model": true, "risk_model": true, "planner_model": true,
	"risk_model_tier": true, "boss_model": true, "boss_effort": true, "boss_quote_ttl_s": true, "boss_budget_max_usd": true,
	"boss_wake": true, "build_slot_wrapper": true,
	"budget_auto_week_usd": true, "budget_auto_extend_pct": true, "budget_auto_ceiling_usd": true, // the automatic extension (budget_extend.go)
}

// BossConfigReserved reports whether setting key needs the owner's words when the boss sets it: the usage halt, the
// budgets, the merge and guard keys, the models and alerts, and every factory key.
func BossConfigReserved(key string) bool {
	_, factory := FactoryKeys[key]
	return bossReservedCfg[key] || factory || strings.Contains(key, "guard")
}

// --- brief ---

// Brief is the factory at a glance (`hivemill brief`): state, open asks, held and unhandled failed runs, queue levels.
// Each line is one item, so BriefDelta can tell what is new.
func (r *Runner) Brief(now time.Time) []string {
	var out []string
	state := []string{"drain " + map[bool]string{true: "on", false: "off"}[r.Draining()]}
	if ps := r.DrainedProjects(); len(ps) > 0 {
		state = append(state, "drained: "+strings.Join(ps, ","))
	}
	if u := r.newestUsage(now); u.SevenDay != nil {
		pct := *u.SevenDay
		s := fmt.Sprintf("weekly usage %.0f%%", pct)
		if pct >= float64(cfgInt(r.Store, "max_seven_day_pct")) {
			s += " (halt: no new runs until the weekly reset)"
		}
		state = append(state, s)
	} else {
		state = append(state, "weekly usage unknown")
	}
	planner := or(r.Store.Meta("planner"), "off")
	if r.Store.Meta("planner_lost") != "" {
		planner += " (lost)"
	}
	state = append(state, "planner "+planner)
	out = append(out, "state: "+strings.Join(state, ", "))
	s, err := r.sq()
	if err != nil {
		return out
	}
	if asks, err := s.Asks("open"); err == nil {
		for _, a := range asks {
			scope := or(strings.TrimSpace(strings.Join([]string{a.Project, a.Goal, a.Task}, " ")), "-")
			out = append(out, fmt.Sprintf("ask #%d %s: %s", a.ID, scope, oneLine(a.Question, 100)))
		}
	}
	runs, _ := r.Store.Runs()
	for i := range runs {
		x := &runs[i]
		if heldForOwner(x) && !x.Eval {
			out = append(out, fmt.Sprintf("held %s: %s %s", x.Task, oneLine(or(x.MergeHold, x.FailReason), 100), x.PRURL))
		}
	}
	if work, err := s.OpenPlannerWork(); err == nil {
		for _, w := range work {
			if w.Kind != "task.failed" && w.Kind != "task.refile" && w.Kind != "release.failed" {
				continue
			}
			why := ""
			if x, err := r.Store.Run(w.Ref); err == nil && x != nil {
				why = oneLine(x.FailReason, 100)
			}
			out = append(out, strings.TrimSpace(fmt.Sprintf("failed %s (planner has it): %s", w.Ref, why)))
		}
	}
	if levels, err := r.PlannerLevels(); err == nil && len(levels) > 0 {
		out = append(out, "queue: "+strings.Join(levels, " "))
	} else if err == nil {
		out = append(out, "queue: ok")
	}
	// Boss decisions come last: their lines are long, and the brief's cap cuts from the end.
	if decisions, err := r.BossDecisions(now.Add(-24 * time.Hour)); err == nil {
		for _, x := range decisions {
			out = append(out, x.Line())
		}
	}
	// Merge notes (a merge that went ahead with something to read, not a hold) follow: they only inform.
	if notes, err := r.MergeNotes(now.Add(-24 * time.Hour)); err == nil {
		for _, n := range notes {
			out = append(out, n.Line())
		}
	}
	return out
}

const briefMax = 1500

// BriefText joins lines under briefMax chars; what does not fit is counted. A first line over the cap is cut short,
// so the text always shows at least one line.
func BriefText(lines []string) string {
	n := briefFit(lines)
	shown := slices.Clone(lines[:n])
	if n > 0 && len(shown[0]) > briefLine {
		k := briefLine
		for k > 0 && !utf8.RuneStart(shown[0][k]) {
			k--
		}
		shown[0] = shown[0][:k] + "…"
	}
	text := strings.Join(shown, "\n")
	if n < len(lines) {
		text += fmt.Sprintf("\n+%d more (`hivemill brief`, `hivemill ask list`)", len(lines)-n)
	}
	return text
}

// briefLine is the most of one line BriefText prints.
const briefLine = briefMax - 80

// briefFit is how many of lines, from the first, BriefText prints: always the first, cut short when it is too long.
func briefFit(lines []string) int {
	size := 0
	for i, l := range lines {
		if i > 0 && size+len(l)+1 > briefMax-40 {
			return i
		}
		size += min(len(l), briefLine+3) + 1
	}
	return len(lines)
}

// BriefDelta is what the boss hook adds to a prompt: the brief lines that are new since the last delta (meta
// boss_brief keeps the last brief), or one line when nothing changed. It moves the cursor.
func (r *Runner) BriefDelta(now time.Time) string {
	lines := r.Brief(now)
	var prev []string
	_ = json.Unmarshal([]byte(r.Store.Meta("boss_brief")), &prev)
	seen := map[string]bool{}
	for _, l := range prev {
		seen[l] = true
	}
	var fresh []string
	gone := 0
	for _, l := range lines {
		if !seen[l] {
			fresh = append(fresh, l)
		}
		delete(seen, l)
	}
	gone = len(seen)
	// a fresh line the cap cuts is not saved as seen, so a later delta prints it
	cut := map[string]bool{}
	for _, l := range fresh[briefFit(fresh):] {
		cut[l] = true
	}
	var keep []string
	for _, l := range lines {
		if !cut[l] {
			keep = append(keep, l)
		}
	}
	if b, err := json.Marshal(keep); err == nil {
		_ = r.Store.SetMeta("boss_brief", string(b))
	}
	asks := 0
	for _, l := range lines {
		if strings.HasPrefix(l, "ask #") {
			asks++
		}
	}
	if len(fresh) == 0 {
		s := fmt.Sprintf("factory: %d asks open, nothing new", asks)
		if gone > 0 {
			s += fmt.Sprintf(" (%d items cleared)", gone)
		}
		return s
	}
	head := fmt.Sprintf("factory changes since the owner's last message (%d asks open; %d items cleared):", asks, gone)
	return head + "\n" + BriefText(fresh)
}

// --- guard ---

// BossGuard is the boss's PreToolUse hook (`hivemill boss guard`, fail closed): the boss has a broad shell, but never
// merges, never commits or pushes, never opens the DB, never types into or starts or kills terminals, never records
// owner words itself and never touches the event log. It returns the reason to block ("" = allow).
func BossGuard(in io.Reader) string {
	var h struct {
		Tool  string         `json:"tool_name"`
		Input map[string]any `json:"tool_input"`
	}
	if err := json.NewDecoder(in).Decode(&h); err != nil {
		return "boss guard: unreadable hook input"
	}
	switch h.Tool {
	case "Bash":
		cmd, _ := h.Input["command"].(string)
		return BossBash(cmd)
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		return "the boss never edits files: code changes go through hivemill tasks (`hivemill task add`, or `hivemill planner wake 'owner: ...'`)"
	}
	return ""
}

// BossBash returns why the boss may not run a shell command ("" = allowed). It reads words, not a shell grammar, and
// refuses on any match: a quoted or echoed mention of a refused command is refused too.
func BossBash(cmd string) string {
	low := strings.ToLower(cmd)
	for _, s := range []string{"events.jsonl", "factory.db", "boss_said"} {
		if strings.Contains(low, s) {
			return "the boss does not touch " + s + ": read the factory with hivemill commands"
		}
	}
	split := func(s string) []string {
		return strings.Fields(strings.Map(func(c rune) rune {
			switch c {
			case '\'', '"', '\\':
				return -1
			case ';', '&', '|', '(', ')', '<', '>', '`', '$', '{', '}', '\n', '\t':
				return ' '
			}
			return c
		}, s))
	}
	words := split(low)
	exact := split(cmd) // same tokens with their case: git -O is not -o
	next := func(i int) string {
		if i < len(words) {
			return words[i]
		}
		return ""
	}
	for i, w := range words {
		base := filepath.Base(w)
		switch {
		case w == "--admin" || strings.HasPrefix(w, "--admin="):
			return "no --admin: branch protection is never bypassed"
		case base == "sqlite3" || base == "sqlite":
			return "no sqlite3: the factory DB is read through hivemill"
		case strings.Contains(w, "/merge") && strings.Contains(w, "pulls/"):
			return "the boss never merges a PR"
		case base == "gh" && next(i+1) == "pr" && next(i+2) == "merge":
			return "the boss never merges a PR (gh pr merge): the runner merges, the owner merges T3"
		case base == "git":
			j := i + 1
			for j < len(words) && strings.HasPrefix(words[j], "-") {
				switch g := words[j]; g {
				case "-c", "--config-env":
					if gitConfigRunsProgram(next(j + 1)) {
						return "no git -c with a program or alias setting: use plain git reads"
					}
					j++
				default:
					if strings.HasPrefix(g, "--config-env=") && gitConfigRunsProgram(g) {
						return "no git --config-env with a program or alias setting: use plain git reads"
					}
				case "-C", "--git-dir", "--work-tree", "--namespace", "--super-prefix", "--exec-path":
					j++
				}
				j++
			}
			sub := next(j)
			if sub == "push" || sub == "commit" {
				return "no git " + sub + ": code changes go through hivemill tasks"
			}
			if sub != "" {
				opts := words
				if len(exact) == len(words) {
					opts = exact
				}
				if why := gitOptionRefusal(opts[j+1:]); why != "" {
					return why
				}
			}
		case (base == "systemctl" || base == "launchctl") && !serviceRead(base, words[i+1:]):
			return "no " + base + " changes: read with status, show, list-units, is-active or cat (launchctl: list, print); the owner changes services"
		case base == "pkill" || base == "killall":
			return "no " + base + ": kill one process by its id, or ask the owner"
		case base == "kill" && killsGroup(words[i+1:]):
			return "no kill of a process group: kill one process by its id"
		case base == "hc" && (next(i+1) == "send" || next(i+1) == "run" || next(i+1) == "kill"):
			return "no hc " + next(i+1) + ": the boss never types into, starts or kills sessions (`hivemill planner wake` wakes the planner)"
		case strings.HasPrefix(base, "herdr") && next(i+1) == "pane" && next(i+2) == "send":
			return "no herdr pane send: the boss never types into sessions"
		case base == "hivemill" && next(i+1) == BossName:
			return "hivemill boss is the owner's (start, stop) and the hooks'"
		}
	}
	return ""
}

var serviceReadVerbs = map[string]map[string]bool{
	"systemctl": {"status": true, "show": true, "list-units": true, "list-timers": true, "is-active": true, "is-enabled": true, "is-failed": true, "cat": true},
	"launchctl": {"list": true, "print": true},
}

// serviceRead reports whether the first word after systemctl or launchctl that is not an option is a read verb.
func serviceRead(tool string, args []string) bool {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			return serviceReadVerbs[tool][a]
		}
	}
	return false
}

// gitConfigRunsProgram reports a git -c setting that can run a program or define an alias.
func gitConfigRunsProgram(kv string) bool {
	for _, k := range []string{"alias", "pager", "editor", "ssh", "command", "fsmonitor", "hookspath", "askpass", "program", "textconv", "external", "exec", "gpg", "credential", "filter", "gitproxy", "hook", "include", "cmd", "tool"} {
		if strings.Contains(kv, k) {
			return true
		}
	}
	return false
}

// killsGroup reports a kill of a process group: id 0, or a negative id (a longer number than any signal).
func killsGroup(args []string) bool {
	sig, dd := false, false // a signal option came first; "--" ended the options
	for _, a := range args {
		switch {
		case a == "0":
			return true
		case a == "--":
			dd = true
		case len(a) > 1 && a[0] == '-' && a[1] >= '0' && a[1] <= '9':
			if dd || sig || len(a) > 3 {
				return true
			}
			sig = true
		case len(a) > 1 && a[0] == '-':
			sig = true // -s TERM, -TERM: the next -N is a negative id
		}
	}
	return false
}

// BossInitNote is the line `hivemill init` prints about the boss chat.
const BossInitNote = "the boss chat opens in Herdr tab " + herdrPlannerSpace + "/" + BossName +
	" when the daemon starts (on by default; `hivemill boss stop` turns it off)"

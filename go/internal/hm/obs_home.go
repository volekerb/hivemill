package hm

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Home (/ and /now): what needs the owner, then what the agents do, then usage and what shipped
// (docs/design/obs-ui.md, "Home"). The needs-you inbox acts in place for a signed-in owner: POST /act/answer,
// /act/approve and /act/hold, under the console's rules (docs/adr/0010-obs-console-writes.md): same origin, an open
// session, its form token, and a console.change event per action. An answer goes through Runner.AskAnswerConsole, the
// path of `hivemill ask answer` with answered_by owner and via console. Approve answers the held run's own question
// with "approved", which approveHeld turns into a merge on the runner's next pass; the handler never merges.

// HomePage is Home's model beyond the Overview's (obs_now_top.go).
type HomePage struct {
	Signed     bool   // the reader is signed in to the console: the inbox has forms
	CSRF       string // the session's form token
	Back       string // where an action returns to
	Flash      string // the result of the last action
	FlashBad   bool
	Inbox      []InboxRow
	InboxUnset string // why the inbox could not be listed
	Waiting    int    // what waits for the owner (ownerWaiting): the inbox's total
	Unlisted   int    // of Waiting, what the inbox does not list
	Agents     HomeAgents
	Usage      []HomeMeter
	SpentToday float64 // the project's under a filter, else the factory's
	SpentWeek  float64
	WeekCap    float64 // the factory's weekly cap: it is over all projects
	AllWeek    float64 // the factory's spend this week, set under a project filter to show beside the cap
	Project    string  // the project filter ("" = all): what Home narrows to, and what stays factory-wide says so
	Shipped    HomeShipped
	Confirm    *HomeConfirm // the second step of an action that cannot be undone
}

// MoreLine says what the inbox leaves out ("" = it lists everything).
func (h *HomePage) MoreLine() string {
	switch h.Unlisted {
	case 0:
		return ""
	case 1:
		return "1 more waits for you and is not listed here."
	}
	return fmt.Sprintf("%d more wait for you and are not listed here.", h.Unlisted)
}

// InboxRow is one row of the inbox: a question, a held run, or a held run with its own question.
type InboxRow struct {
	NeedRow
	Anchor    string
	Text      string     // the question's whole text from the factory DB, or the summary's
	Preview   string     // a verbatim excerpt for long ordinary questions; empty keeps material approval context visible
	Open      bool       // the question is open in this factory's DB, so it can be answered here
	Options   []InboxOpt // one-click answers the question lists
	Held      bool       // a held run of this factory
	Approve   bool       // an approval lifts this hold
	NoApprove string     // why it cannot be approved here
	T3        bool       // a T3 hard limit: approving needs the confirm step
	Release   string     // the build number a release question names
	Run       string     // the held run's task
	// the hold this row shows, carried by its approve and answer forms (an older page cannot approve a newer hold)
	HoldAsk int64
	Head    string
	Round   int
}

// InboxOpt is a one-click answer.
type InboxOpt struct{ Label, Answer string }

// HomeAgents is the agents strip.
type HomeAgents struct {
	Boss, BossTone       string
	BossWhy              string // why the boss is in that state (bossState)
	Planner, PlannerTone string
	Rows                 []AgentRow // live working and judging sessions (the project's under a filter)
	Unread               string
	Project              string // the project filter; the boss and the planner serve all projects
}

// HomeMeter is one usage meter with its stop drawn as a tick.
type HomeMeter struct {
	Label, Aria      string
	Has              bool
	Value, Stop      int
	Low, High        int
	Text, Word, Tone string
	Sub              string
}

// HomeShipped is merged work: the last 7 days with a sparkline, and two quality figures over the page's range.
type HomeShipped struct {
	Week, Today int
	Spark       string // polyline points in a 160x24 box
	SparkLabel  string
	Days        int
	FirstTry    string   // "83%", or "-": FirstTryRate, the same number as Quality's gauge
	FirstDef    string   // what FirstTry counts, shown under it
	FirstCohort FirstTry // shared numerator and denominator, not a second calculation
	Median      string   // "4.2 h", or "-"
	HasMerges   bool
}

// HomeConfirm restates an action that cannot be undone and carries its fields to the second POST.
type HomeConfirm struct {
	Action, Verb string // the route and the button
	ID           int64
	Task         string
	Answer       string
	Question     string
	What         string // what will happen, in one sentence
	Release      string // the build number: the owner types "release build N"
	Words        string // what the owner typed
	Err          string
	// a T3 approval is bound to the hold the owner saw: its question, the judged head that merges, and the round.
	// The second POST carries them back, and the server compares them with the hold that stands then.
	HoldAsk int64
	Head    string
	Round   int
	Stale   bool // the hold changed so that this answer no longer approves it: nothing to confirm
}

var (
	// releaseAskRe finds the build a question asks to release: "release build 12", or "release ... build 12".
	releaseAskRe = regexp.MustCompile(`(?i)\brelease\b(?:[^.?!\n]{0,80}?)\bbuild\s+#?(\d+)\b`)
	// releaseWordsRe finds "release build N" in an answer.
	releaseWordsRe = regexp.MustCompile(`(?i)\brelease build (\d+)\b`)
	// askOptRe is a listed option: "(a) ", "a) " at a word start.
	askOptRe = regexp.MustCompile(`(?:^|[\s:;,])\(?([a-f])\)\s`)
	// optEndRe ends an option's text: a sentence end or a new line.
	optEndRe = regexp.MustCompile(`[.?!](?:\s|$)|\n`)
	// yesNoRe is a question that asks yes or no.
	yesNoRe = regexp.MustCompile(`(?i)\byes\s*(?:/|or)\s*no\b`)
	// flashRe is a flash cookie: a kind and up to two values.
	flashRe = regexp.MustCompile(`^[a-z]+(?:\.[A-Za-z0-9-]{1,40}){0,2}$`)
)

const homeFlashCookie = "hm_flash"

// askOptions are the one-click answers a question lists: (a) (b) (c) in order, or yes and no.
func askOptions(q string) []InboxOpt {
	locs := askOptRe.FindAllStringSubmatchIndex(q, -1)
	var out []InboxOpt
	for i, l := range locs {
		letter := q[l[2]:l[3]]
		if letter[0] != byte('a'+len(out)) {
			break
		}
		end := len(q)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		text := q[l[1]:end]
		if j := optEndRe.FindStringIndex(text); j != nil {
			text = text[:j[0]]
		}
		text = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(strings.TrimRight(strings.TrimSpace(text), ".,;")), " or"))
		text = strings.TrimRight(text, ".,;")
		if text == "" {
			break
		}
		out = append(out, InboxOpt{Label: "(" + letter + ") " + truncate(text, 60), Answer: "(" + letter + ") " + text})
	}
	if len(out) >= 2 {
		return out
	}
	if yesNoRe.MatchString(q) {
		return []InboxOpt{{"Yes", "yes"}, {"No", "no"}}
	}
	return nil
}

// releaseOf is the build a question asks to release ("" when it asks none).
func releaseOf(q string) string {
	if m := releaseWordsRe.FindStringSubmatch(q); m != nil {
		return m[1]
	}
	if m := releaseAskRe.FindStringSubmatch(q); m != nil {
		return m[1]
	}
	return ""
}

// releaseWordBuilds are the builds an answer names with release words, each once. releaseWordsRe is no narrower
// than ReleaseAllowed's matcher (any case, any word boundary), so a build ReleaseAllowed could accept is listed.
func releaseWordBuilds(text string) []string {
	var out []string
	for _, m := range releaseWordsRe.FindAllStringSubmatch(text, -1) {
		if !slices.Contains(out, m[1]) {
			out = append(out, m[1])
		}
	}
	return out
}

// bindHold puts the hold the owner is shown into a T3 confirm.
func bindHold(c *HomeConfirm, ask int64, run *Run) {
	c.HoldAsk, c.Head, c.Round = ask, run.JudgeHead, run.Round
}

// heldBound says whether a confirmed T3 approval names the hold that stands now: its question, its judged head and
// its round. Missing fields do not match.
func heldBound(f url.Values, ask int64, run *Run) bool {
	return run.JudgeHead != "" && strings.TrimSpace(f.Get("head")) == run.JudgeHead &&
		strings.TrimSpace(f.Get("hold_ask")) == strconv.FormatInt(ask, 10) && strings.TrimSpace(f.Get("round")) == strconv.Itoa(run.Round)
}

// holdFields says whether a POST carries any of the fields that bind a hold.
func holdFields(f url.Values) bool {
	return f.Get("hold_ask") != "" || f.Get("head") != "" || f.Get("round") != ""
}

const holdChanged = "This hold changed since you saw it (a new question, judged head or round). Nothing was sent: review it again."

// heldApproval says whether an owner's "approved" lifts a held run (approveHeld's own conditions), and why not.
func (s *obsServer) heldApproval(run *Run) (bool, string) {
	if run.State != Held {
		return false, "it is not held for an approval: merge or close its PR by hand"
	}
	if run.LocalCI != nil && run.LocalCI.blocked(run.LocalCI.Head) {
		return false, "the gate holds it: repair the gate, then run hivemill gate retry for it"
	}
	if run.Handoff != "" {
		return false, "it waits for a handoff: run hivemill run handoff " + run.Task
	}
	if run.JudgeHead == "" {
		return false, "no judged head to approve: merge or close its PR by hand"
	}
	v, _, err := s.r.Store.LaneVerdict(run.Task, run.JudgeHead)
	if err != nil || (v != "fail" && !(v == "pass" && tierHoldReason(run.MergeHold))) {
		return false, "an answer does not lift this hold: merge or close its PR by hand"
	}
	return true, ""
}

// heldAsk is the open question of a held run's round, the one approveHeld reads.
func (s *obsServer) heldAsk(run *Run) *Ask {
	sq, err := s.r.sq()
	if err != nil {
		return nil
	}
	open, err := sq.Asks("open")
	if err != nil {
		return nil
	}
	ref := heldRef(run)
	for i := range open {
		if open[i].Ref == ref {
			return &open[i]
		}
	}
	return nil
}

// inbox lists what waits for the owner with the whole text of each question and what can be done in place.
func (s *obsServer) inbox(p *obsPage, top *NowTop) []InboxRow {
	if top == nil {
		return nil
	}
	l := needList(top.Acts, func(key string) string { return p.Q("/task", "k", key) })
	sq, _ := s.r.sq()
	var out []InboxRow
	for _, g := range l.Groups {
		for _, nr := range append(append([]NeedRow{}, g.Rows...), g.Rest...) {
			row := InboxRow{NeedRow: nr, Text: or(nr.Full, nr.Text)}
			row.Name = s.redactor().title(row.Name)
			if nr.Ask != 0 {
				row.Anchor = "ask-" + strconv.FormatInt(nr.Ask, 10)
				if sq != nil {
					if a, err := sq.Ask(nr.Ask); err == nil && a != nil && a.Status == "open" && (a.Task == nr.Task || nr.Task == "") {
						row.Text, row.Open = a.Question, true
					}
				}
			} else {
				row.Anchor = "held-" + nr.Task
			}
			heldText := nr.Kind == "held" || heldAskRe.MatchString(row.Text)
			if heldText && nr.Task != "" { // a run in this factory's runs table
				if run, err := s.r.Store.Run(nr.Task); err == nil && run != nil && heldForOwner(run) {
					row.Held, row.Run = true, run.Task
					row.T3 = strings.HasPrefix(run.MergeHold, "T3 hard limits")
					row.Approve, row.NoApprove = s.heldApproval(run)
					ha := s.heldAsk(run)
					if row.Approve && ha == nil {
						row.Approve, row.NoApprove = false, "its question is answered already: the runner acts on that answer"
					}
					if ha != nil {
						row.HoldAsk, row.Head, row.Round = ha.ID, run.JudgeHead, run.Round
					}
				}
			}
			if !heldText {
				row.Options = askOptions(row.Text)
			}
			row.Release = releaseOf(row.Text)
			if !heldText && row.Release == "" && !row.T3 {
				row.Preview = homeQuestionPreview(row.Text)
			}
			out = append(out, row)
		}
	}
	return out
}

// homeQuestionPreview is an exact prefix, never a generated summary or consequence.
// Approval and release questions do not call it: their material context stays visible.
func homeQuestionPreview(question string) string {
	const previewRunes = 180
	runes := []rune(strings.TrimSpace(question))
	if len(runes) <= previewRunes {
		return ""
	}
	preview := string(runes[:previewRunes])
	if last := strings.LastIndex(preview, " "); last > len(preview)/2 {
		preview = preview[:last]
	}
	return strings.TrimSpace(preview) + "…"
}

// homeAgents is the strip: the boss and the planner, then the live working and judging sessions.
func (s *obsServer) homeAgents(o *Obs, p *obsPage, sum *Summary) HomeAgents {
	var ha HomeAgents
	labels := MachineLabels(s.r.Store.Cfg("obs_machine_labels"))
	av := s.agentsView(o, p, nil, SpawnGate{Open: true}, labels, p.Me, s.now())
	ha.Unread = av.Unread
	ha.Project = p.PFilter
	// a session row names its task; under a project filter it shows only when the task is that project's
	inProject := func(r AgentRow) bool {
		if p.PFilter == "" {
			return true
		}
		t := o.Tasks[TaskKey(p.Me, r.Name)]
		return t != nil && projectMatches(p.PFilter, t.Project)
	}
	plannerLive := false
	for _, r := range av.Rows {
		if r.State != "Live" {
			continue
		}
		switch r.Role {
		case "planner":
			plannerLive = true
		case "task": // as the rail counts: a gated run is in CI, a judged or merging one in Merge
			if r.runState == Working && inProject(r) {
				ha.Rows = append(ha.Rows, r)
			}
		case "judge":
			if r.runState == Judging && inProject(r) {
				ha.Rows = append(ha.Rows, r)
			}
		}
	}
	boss := s.bossState()
	ha.Boss, ha.BossTone, ha.BossWhy = boss.Text, boss.Tone, boss.Reason
	pl := SummaryPlanner{On: s.r.Store.Meta("planner") == "on"}
	if sum != nil {
		pl = sum.Planner
	}
	switch {
	case pl.LostSince != "":
		ha.Planner, ha.PlannerTone = "Session lost", "bad"
	case !pl.On:
		ha.Planner, ha.PlannerTone = "Off", "bad"
	case plannerLive:
		ha.Planner, ha.PlannerTone = "Live", "ok"
	default:
		ha.Planner, ha.PlannerTone = "On", "ok"
	}
	if at := parseTS(pl.LastWake); pl.On && !at.IsZero() && s.now().After(at) {
		ha.Planner += ", woke " + dur(int64(s.now().Sub(at).Seconds())) + " ago"
	}
	return ha
}

// homeMeters are the 5-hour and weekly usage against their stops (config max_five_hour_pct, max_seven_day_pct).
func homeMeters(sum *Summary) []HomeMeter {
	if sum == nil {
		return nil
	}
	b := sum.Budget
	age := ""
	if b.UsageAgeSec != nil {
		age = ", read " + dur(int64(*b.UsageAgeSec)) + " ago"
	}
	m := func(label string, v *float64, stop int) HomeMeter {
		h := HomeMeter{Label: label, Stop: stop, Low: max(0, stop-10), High: stop}
		if v == nil {
			h.Text, h.Sub = "no reading", fmt.Sprintf("stops new runs at %d%%", stop)
			return h
		}
		h.Has, h.Value = true, min(100, max(0, int(*v+0.5)))
		h.Text = strconv.Itoa(h.Value) + "%"
		if b.UsageStale { // the same freshness decision as the spawn gate: an old reading is unknown, never OK
			h.Has, h.Word, h.Tone = false, "Stale", "warn"
			if h.Value >= stop {
				h.Tone = "bad"
			}
			read := "undated"
			if b.UsageAgeSec != nil {
				read = dur(int64(*b.UsageAgeSec)) + " old"
			}
			h.Sub = fmt.Sprintf("last reading, %s (trusted up to %s); stops new runs at %d%%", read, dur(int64(b.UsageMaxAgeSec)), stop)
			h.Aria = fmt.Sprintf("%s: unknown, the last reading (%s) is stale; new runs stop at %d%%", label, h.Text, stop)
			return h
		}
		switch {
		case h.Value >= stop:
			h.Word, h.Tone = "Stopped", "bad"
		case h.Value >= stop-10:
			h.Word, h.Tone = "Near the stop", "warn"
		default:
			h.Word, h.Tone = "OK", "ok"
		}
		h.Sub = fmt.Sprintf("stops new runs at %d%%%s", stop, age)
		h.Aria = fmt.Sprintf("%s: %s of the plan, %s; new runs stop at %d%%", label, h.Text, strings.ToLower(h.Word), stop)
		return h
	}
	return []HomeMeter{m("5-hour usage", b.Usage5hPct, b.Usage5hCapPct), m("Weekly usage", b.Usage7dPct, b.Usage7dCapPct)}
}

// homeSpark draws counts as polyline points in a 160x24 box (2px inset), oldest first.
func homeSpark(vals []int) string {
	if len(vals) < 2 {
		return ""
	}
	hi := 1
	for _, v := range vals {
		hi = max(hi, v)
	}
	pts := make([]string, len(vals))
	for i, v := range vals {
		x := 2 + float64(i)*156/float64(len(vals)-1)
		y := 22 - float64(v)*20/float64(hi)
		pts[i] = strconv.FormatFloat(x, 'f', 1, 64) + "," + strconv.FormatFloat(y, 'f', 1, 64)
	}
	return strings.Join(pts, " ")
}

// homeShipped is merged work for the page's project ("" = all): merged is that scope's merges per day, now the page's
// projects table, whose own line (the project's under a filter) gives the median.
func homeShipped(merged *SummaryMerged, now *NowPage, project string, days int, ft FirstTry) HomeShipped {
	sh := HomeShipped{Days: days, FirstTry: ft.Text(), FirstDef: FirstTryDefinition, FirstCohort: ft, Median: "-", HasMerges: ft.Merged > 0}
	if merged != nil {
		sh.Today = merged.Today
		var vals []int
		for _, d := range merged.PerDay {
			sh.Week += d.N
			vals = append(vals, d.N)
		}
		sh.Spark = homeSpark(vals)
		trend := "flat"
		if len(vals) >= 2 {
			half := len(vals) / 2
			a, b := 0, 0
			for i, v := range vals {
				if i < half {
					a += v
				} else if i >= len(vals)-half {
					b += v
				}
			}
			switch {
			case b > a:
				trend = "rising"
			case b < a:
				trend = "falling"
			}
		}
		sh.SparkLabel = fmt.Sprintf("Merged per day, last %d days, %s", len(vals), trend)
	}
	if l := portfolioLine(now, project); l != nil && l.Merged > 0 && l.MedianHours != nil {
		sh.Median = strconv.FormatFloat(*l.MedianHours, 'f', 1, 64) + " h"
	}
	return sh
}

// home fills Home's model for a GET of / or /now.
func (s *obsServer) home(w http.ResponseWriter, req *http.Request, p *obsPage, o *Obs) {
	hp := &HomePage{Back: p.Q("/")}
	if tok := formTokenOf(req); tok != "" && validForm(s.consoleDir(), tok, s.now()) {
		hp.Signed, hp.CSRF = true, tok
	}
	if c, err := req.Cookie(homeFlashCookie); err == nil {
		hp.Flash, hp.FlashBad = flashText(c.Value)
		http.SetCookie(w, &http.Cookie{Name: homeFlashCookie, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: req.TLS != nil})
	}
	sum, err := s.pageSummary(p)
	if err != nil {
		hp.InboxUnset = "The list did not load: " + err.Error() + ". Reload to retry."
		sum = nil
	}
	top := p.Head
	if top == nil {
		top = nowTop(sum, p.PFilter)
	}
	hp.Inbox = s.inbox(p, top)
	if top != nil {
		hp.Waiting = top.Needs
		hp.Unlisted = max(0, top.Needs-len(hp.Inbox))
	}
	hp.Agents = s.homeAgents(o, p, sum)
	hp.Usage = homeMeters(sum)
	hp.Project = p.PFilter
	var merged *SummaryMerged
	if sum != nil {
		p.UsageRead = sum.Spend.UsageRead
		p.includeRead(sum.Now, parseTS(sum.Spend.UsageRead.At))
		hp.SpentToday, hp.SpentWeek, merged = sum.Spend.TodayUSD, sum.Spend.WeekUSD, &sum.Merged
		if p.PFilter != "" { // the project's own spend and merges; the cap stays the factory's, beside its spend
			sc := sum.scope(p.PFilter)
			hp.SpentToday, hp.SpentWeek, hp.AllWeek, merged = sc.TodayUSD, sc.WeekUSD, sum.Spend.WeekUSD, &sc.Merged
		}
		if c := sum.Budget.WeeklyCapUSD; c != nil {
			hp.WeekCap = *c
		}
	}
	hp.Shipped = homeShipped(merged, p.NowPg, p.PFilter, p.Days, o.FirstTryRate(p.Days, p.PFilter))
	p.HomePg = hp
}

// flashText is the message of a flash cookie: the page composes it, so a cookie cannot carry text of its own.
func flashText(v string) (string, bool) {
	if !flashRe.MatchString(v) {
		return "", false
	}
	f := strings.Split(v, ".")
	arg := func(i int) string {
		if i < len(f) {
			return f[i]
		}
		return ""
	}
	switch f[0] {
	case "answered":
		return "Answered #" + arg(1) + ". The planner reads it on its next wake.", false
	case "released":
		return "Answered #" + arg(1) + ": release build " + arg(2) + " is on record as your decision.", false
	case "approved":
		return "Approved " + arg(1) + ". It merges on the next pass, while its PR stays at the judged head.", false
	case "kept":
		return arg(1) + " stays held. Nothing was sent; it waits until you approve it, or merge or close its PR.", false
	case "notopen":
		return "Nothing was sent: question #" + arg(1) + " is no longer open.", true
	case "noapprove":
		return "Nothing was approved: " + arg(1) + " is not waiting for an approval any more.", true
	case "empty":
		return "Nothing was sent: type an answer to #" + arg(1) + " first.", true
	case "failed":
		return "Could not record the answer to #" + arg(1) + ". Reload and try again.", true
	}
	return "", false
}

// actDone ends an action: the flash cookie, a fresh summary on the next page, and a 303 back.
func (s *obsServer) actDone(w http.ResponseWriter, req *http.Request, flash string) {
	s.sumMu.Lock()
	s.sum = nil
	s.sumMu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: homeFlashCookie, Value: flash, Path: "/", MaxAge: 300, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: req.TLS != nil})
	http.Redirect(w, req, s.actionBack(req), http.StatusSeeOther)
}

// act answers POST /act/answer, /act/approve and /act/hold. The console has checked the origin, the session and the
// form token.
func (s *obsServer) act(w http.ResponseWriter, req *http.Request) {
	f := req.PostForm
	confirmed := f.Get("confirm") == "yes"
	sq, err := s.r.sq()
	if err != nil {
		http.Error(w, "obs: "+err.Error(), http.StatusInternalServerError)
		return
	}
	switch req.URL.Path {
	case "/act/hold":
		run, err := s.r.Store.Run(strings.TrimSpace(f.Get("task")))
		if err != nil || run == nil || !heldForOwner(run) {
			s.actDone(w, req, "noapprove."+flashArg(f.Get("task")))
			return
		}
		s.consoleAudit(req, "hold "+run.Task, "held", "kept holding")
		s.actDone(w, req, "kept."+run.Task)
	case "/act/approve":
		run, err := s.r.Store.Run(strings.TrimSpace(f.Get("task")))
		if err != nil || run == nil {
			s.actDone(w, req, "noapprove."+flashArg(f.Get("task")))
			return
		}
		ok, _ := s.heldApproval(run)
		a := s.heldAsk(run)
		if !ok || a == nil {
			s.actDone(w, req, "noapprove."+run.Task)
			return
		}
		t3 := strings.HasPrefix(run.MergeHold, "T3 hard limits")
		// an approval names the hold it was shown (the inbox row or the confirm): question, judged head and round. Only
		// a T3 first step may come unbound, since it ends at a confirm that binds them.
		bound := heldBound(f, a.ID, run)
		stale := !bound && (confirmed || !t3 || holdFields(f))
		if t3 && !confirmed || stale {
			c := &HomeConfirm{Action: "/act/approve", Verb: "Approve merge of " + run.Task, Task: run.Task,
				Question: a.Question, What: fmt.Sprintf("%s is held on a T3 hard limit (%s). Approving answers question #%d as you, "+
					"and the runner merges PR %s at the judged head %.12s on its next pass. A merge cannot be undone here.",
					run.Task, strings.TrimPrefix(run.MergeHold, "T3 hard limits: "), a.ID, or(run.PRURL, "-"), run.JudgeHead)}
			if !t3 {
				c.What = fmt.Sprintf("Approving answers question #%d as you, and the runner merges PR %s at the judged head %.12s on its next pass.",
					a.ID, or(run.PRURL, "-"), run.JudgeHead)
			}
			bindHold(c, a.ID, run)
			if stale {
				c.Err = holdChanged
				s.confirmCode(w, req, c, http.StatusConflict)
				return
			}
			s.confirm(w, req, c)
			return
		}
		text := "approved from the obs console: merge it"
		if err := s.r.AskAnswerConsoleAt(a.ID, text, run.JudgeHead); err != nil {
			s.actDone(w, req, "failed."+strconv.FormatInt(a.ID, 10))
			return
		}
		s.consoleAudit(req, "approve "+run.Task, "held", fmt.Sprintf("approved (question #%d)", a.ID))
		s.actDone(w, req, "approved."+run.Task)
	case "/act/answer":
		id, _ := strconv.ParseInt(strings.TrimSpace(f.Get("id")), 10, 64)
		a, err := sq.Ask(id)
		if err != nil || a == nil || a.Status != "open" {
			s.actDone(w, req, "notopen."+strconv.FormatInt(id, 10))
			return
		}
		text := strings.TrimSpace(f.Get("answer"))
		if text == "" {
			s.actDone(w, req, "empty."+strconv.FormatInt(id, 10))
			return
		}
		c := &HomeConfirm{Action: "/act/answer", ID: id, Answer: text, Question: a.Question, Task: a.Task}
		need := false
		var held *Run // the hold this answer approves, bound to what the page showed
		t3 := false
		if strings.HasPrefix(a.Ref, "held:") && approves(text) {
			if run, err := s.r.Store.Run(a.Task); err == nil && run != nil && run.State == Held {
				held, t3 = run, strings.HasPrefix(run.MergeHold, "T3 hard limits")
				need = t3
				c.Verb = "Approve merge of " + run.Task
				c.What = fmt.Sprintf("Your answer approves the hold: the runner merges PR %s at the judged head %.12s on its next pass.", or(run.PRURL, "-"), run.JudgeHead)
				if t3 {
					c.What = fmt.Sprintf("Your answer approves a T3 hard-limit hold: the runner merges PR %s at the judged head %.12s on its next pass. A merge cannot be undone here.", or(run.PRURL, "-"), run.JudgeHead)
				}
				bindHold(c, id, run)
				if a.Ref != heldRef(run) {
					c.Stale = true // an earlier hold's question: the hold now waits on another one
				}
			}
		}
		named := releaseWordBuilds(text)
		n := releaseOf(a.Question)
		if n == "" && len(named) == 1 {
			n = named[0]
		}
		if n == "" && len(named) == 0 {
			n = releaseOf(text)
		}
		if n != "" {
			need, c.Release = true, n
			c.Verb = "Send answer to #" + strconv.FormatInt(id, 10)
			c.What = fmt.Sprintf("Question #%d asks about a public release of build %s. Type release build %s below to release it: "+
				"your words go on record as the owner's decision, and the release task may then submit build %s. "+
				"Leave the field empty to answer without releasing.", id, n, n, n)
		}
		// one confirm releases one build: an answer that names release words for another build is refused, so the
		// recorded text never carries release words the owner did not type in the confirm field
		var other []string
		for _, b := range named {
			if b != n {
				other = append(other, b)
			}
		}
		if len(other) > 0 || len(named) > 0 && n == "" {
			c.Words = strings.Join(strings.Fields(f.Get("words")), " ")
			c.Err = fmt.Sprintf("Your answer names release build %s, but this confirm releases build %s only. "+
				"Answer about one build: remove the other release words, or answer its own question.", strings.Join(other, ", "), or(n, "-"))
			s.confirmCode(w, req, c, http.StatusUnprocessableEntity)
			return
		}
		if held != nil && (c.Stale || !heldBound(f, id, held) && (confirmed || !t3 || holdFields(f))) {
			c.Err = holdChanged
			s.confirmCode(w, req, c, http.StatusConflict)
			return
		}
		if need && !confirmed {
			s.confirm(w, req, c)
			return
		}
		flash := "answered." + strconv.FormatInt(id, 10)
		if c.Release != "" {
			words := strings.Join(strings.Fields(f.Get("words")), " ")
			want := "release build " + c.Release
			switch {
			case words == want:
				if !strings.Contains(text, want) {
					text = want + ". " + text
				}
				flash = "released." + strconv.FormatInt(id, 10) + "." + c.Release
			case words != "" || releaseWordsRe.MatchString(text):
				c.Words, c.Err = words, fmt.Sprintf("Type release build %s exactly to release, or answer without those words.", c.Release)
				s.confirmCode(w, req, c, http.StatusUnprocessableEntity)
				return
			}
		}
		seen := ""
		if held != nil {
			seen = held.JudgeHead
		}
		if err := s.r.AskAnswerConsoleAt(id, text, seen); err != nil {
			s.actDone(w, req, "failed."+strconv.FormatInt(id, 10))
			return
		}
		s.consoleAudit(req, "ask #"+strconv.FormatInt(id, 10), "open", truncate(text, 300))
		s.actDone(w, req, flash)
	}
}

// flashArg keeps a value a flash cookie may carry.
func flashArg(v string) string {
	if m := regexp.MustCompile(`^[A-Za-z0-9-]{1,40}$`).FindString(strings.TrimSpace(v)); m != "" {
		return m
	}
	return "it"
}

func (s *obsServer) confirm(w http.ResponseWriter, req *http.Request, c *HomeConfirm) {
	s.confirmCode(w, req, c, http.StatusOK)
}

// confirmCode renders the confirm step in the shell. It never refreshes, and its forms post the same fields again.
func (s *obsServer) confirmCode(w http.ResponseWriter, req *http.Request, c *HomeConfirm, code int) {
	p := &obsPage{Days: 30, Now: s.now().Format("2006-01-02 15:04 MST"), Me: s.r.Machine(), path: "/",
		Section: "now", Kind: "now", Title: "Confirm", Sel: req.URL.Query(), HasHub: s.hub != nil,
		Label: strings.TrimSpace(s.r.Store.Cfg("obs_label"))}
	p.Theme = pageTheme(w, req)
	if ids, err := s.r.Store.ProjectIDs(); err == nil {
		p.Projects = ids
	}
	p.Crumbs = []crumb{{"now", p.Q("/")}}
	p.Rail = s.rail(p)
	p.HomePg = &HomePage{Signed: true, CSRF: req.PostForm.Get("csrf"), Back: s.actionBack(req), Confirm: c}
	s.taskConfirmContext(p, req, c)
	renderObs(w, req, s.tmpl, p, code)
}

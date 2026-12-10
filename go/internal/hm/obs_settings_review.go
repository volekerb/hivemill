package hm

import (
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// /settings/review, the Review bot: the judge, the gate and the merge rules hivemill already has, each with a plain
// description and its source. Judge rounds, CI rounds and gate blocks are editable and only tighten (consoleCheck);
// t3_auto_merge is owner-reserved and may only be turned off here, through the confirm page. Turning it on, auto_revert
// stay read-only. Effective timing controls use bounded ranges and tighten gate limits.

// reviewRoundKeys are the editable guardrails of the review loop, in the order shown.
var reviewRoundKeys = []string{"gate_max_blocks", "judge_rounds_max", "ci_rounds_max"}

// reviewTimingKeys are the gate, CI and merge settings, including legacy/reference rows.
var reviewTimingKeys = []struct{ key, name, help, unit string }{
	{"gate_wait_s", "Wait for a test slot", "Legacy setting: the current runner does not read it. Changing it has no effect.", "s"},
	{"local_ci_timeout_s", "Local gate timeout", "Used when a project sets no gate timeout of its own.", "s"},
	{"ci_poll_s", "Read CI at most every", "A gated run reads its PR's checks at most this often.", "s"},
	{"ci_timeout_s", "CI pending alert after", "Checks still pending after this send you one alert; the run stays.", "s"},
	{"ci_queue_max_min", "Longest CI queue", "The PR flow controller's limit for a PR queued for CI.", "min"},
	{"merge_train", "Merge train length", "PRs that share no file merge one after another without a fresh CI run each.", ""},
	{"merge_refresh_max", "Base refreshes per run", "Successful refreshes onto a moved main per run, then the run is held for you.", ""},
	{"merge_batch_max", "Merge batch size", "PRs waiting for a refresh that share no file are checked together in one local CI run on main plus all of them, then merged in order; 1 = one at a time.", ""},
	{"stale_pr_min", "PR counts as stale after", "The PR flow controller's age for a PR with no progress.", "min"},
}

// reviewTier is one row of "Who merges each tier".
type reviewTier struct{ Tier, What, Merges string }

// reviewLimit is one T3 hard limit.
type reviewLimit struct{ ID, What string }

// reviewRules is where a project's tier rules come from.
type reviewRules struct {
	Project, From, Src string
	Small, Large       int
	Sensitive          int
	Err                string
}

// reviewView is the model of /settings/review.
type reviewView struct {
	Rounds      []setRow
	RoundsEdit  bool
	Judge       []setRow
	Merge       []setRow
	MergeEdit   bool
	Timing      []setRow
	TimingEdit  bool
	Tiers       []reviewTier
	Limits      []reviewLimit
	Rules       []reviewRules
	JudgePrompt string
	JudgeSrc    string
	Lessons     []Lesson
	LessonsErr  string
	MaxTier     string
}

func (s *obsServer) reviewSettings(signed bool, entered, errs map[string]string) *reviewView {
	v := &reviewView{MaxTier: MaxMechTier}
	val := func(k string) string { return strings.TrimSpace(s.r.Store.Cfg(k)) }
	defs := map[string]limitDef{}
	for _, g := range limitDefs {
		for _, d := range g.defs {
			defs[d.key] = d
		}
	}
	for _, k := range reviewRoundKeys {
		d := defs[k]
		_, ok := consoleEditable(k)
		r := setRow{Key: k, Name: d.name, Help: d.help + " Only lowers here; raise it in the boss chat.", Value: val(k),
			Shown: limitShow(val(k), d.unit), Src: s.cfgSource(k), Edit: signed && ok}
		if x, ok := entered[k]; ok {
			r.Value = x
		}
		r.Err = errs[k]
		v.RoundsEdit = v.RoundsEdit || r.Edit
		v.Rounds = append(v.Rounds, r)
	}
	v.Judge = []setRow{
		{Key: "model", Name: "Judge model", Help: "The same key as the worker's.", Shown: val("model"), Src: s.cfgSource("model"),
			Link: "/settings/agents#agent-task", LinkText: "Change on Agents"},
		{Key: "risk_model", Name: "Risk model", Help: "Judges a PR whose diff touches a sensitive path, or a T3 task.", Shown: val("risk_model"),
			Src: s.cfgSource("risk_model"), Link: "/settings/agents#agent-task", LinkText: "Change on Agents"},
	}
	t3 := val("t3_auto_merge")
	t3row := setRow{Key: "t3_auto_merge", Name: "Merge T3 on a judge MERGE",
		Help:  "On: a T3 PR the judge passes merges without you unless a hard limit below holds it. Off: every T3 PR waits for you.",
		Value: t3, Shown: or(t3, "off"), Src: s.cfgSource("t3_auto_merge"), Confirm: true}
	if signed && t3 == "on" {
		t3row.Edit, t3row.Options = true, []string{"on", "off"}
		t3row.Help += " Only turns off here."
	} else {
		t3row.Cmd = "hivemill config t3_auto_merge on"
		t3row.Help += " Turning it on loosens a merge guard: do it in the boss chat."
	}
	if x, ok := entered["t3_auto_merge"]; ok {
		t3row.Value = x
	}
	t3row.Err = errs["t3_auto_merge"]
	ar := val("auto_revert")
	v.Merge = []setRow{t3row, {Key: "auto_revert", Name: "Revert a merge that turns main red",
		Help:  "On: when a runner merge is the head of a failed main run and the newest runner merge in its repo, a revert PR is opened. It covers any merge the runner made, whatever its tier, including a T3 merge you approved. A red main the main gate job recorded is never reverted. Owner-reserved: change it in the boss chat.",
		Shown: or(ar, "off"), Src: s.cfgSource("auto_revert"), Cmd: "hivemill config auto_revert " + map[bool]string{true: "off", false: "on"}[ar == "on"]}}
	v.MergeEdit = t3row.Edit
	for _, k := range reviewTimingKeys {
		r := setRow{Key: k.key, Name: k.name, Help: k.help, Value: val(k.key), Shown: limitShow(val(k.key), k.unit), Src: s.cfgSource(k.key)}
		if rule, ok := reviewTimingRules[k.key]; ok {
			r.Edit = signed
			r.Help += rule.help()
			if unit := map[string]string{"s": "seconds", "min": "minutes"}[k.unit]; unit != "" {
				r.Help += " Values are in " + unit + "."
			}
			if x, ok := entered[k.key]; ok {
				r.Value = x
			}
			r.Err = errs[k.key]
			if !signed {
				r.Cmd = "hivemill config " + k.key + " " + or(val(k.key), "off")
			}
		} else if k.key == "ci_timeout_s" {
			r.Link, r.LinkText = "/settings/notifications#f-ci_timeout_s", "Change on Notifications"
		}
		v.TimingEdit = v.TimingEdit || r.Edit
		v.Timing = append(v.Timing, r)
	}
	// Tiers: risktier's classes, MaxMechTier and the T3 rule of Decide (merge.go).
	t3m := "The runner, when the judge says MERGE, T3 auto-merge is on, no criterion is manual and no hard limit holds it. Otherwise you."
	if t3 != "on" {
		t3m = "You: T3 auto-merge is off, so every T3 PR is held for you."
	}
	v.Tiers = []reviewTier{
		{"T0", "Docs only.", "The runner, on the judge's MERGE and green checks."},
		{"T1", "Tests only, or a small change (at most the rules' small_lines changed lines).", "The runner, on the judge's MERGE and green checks."},
		{"T2", "Everything else below T3.", "The runner, on the judge's MERGE and green checks."},
		{"T3", "A sensitive path or definition, or more than large_lines changed lines.", t3m},
		{"none", "The tier cannot be decided (rules missing or unreadable).", "You: the merge is held."},
	}
	v.Limits = []reviewLimit{
		{"a", "A deny, ask or hook entry of a settings file is removed or changed, or defaultMode or disableAllHooks is set."},
		{"b", "A guard test file, test or case is removed, or a skip or build constraint is added to one."},
		{"c", "A CI job or required check is removed, or if: false or continue-on-error: true is added."},
		{"d", "The guard's source changes, or a new allow covers gh pr merge --admin or --auto."},
		{"e", "CI is not all green, or the PR is not mergeable."},
		{"f", "The PR changes the merge gate, the tier classification or the t3_auto_merge default."},
	}
	// Tier rules: the home's, then each project's.
	projects := []string{""}
	if ids, err := s.r.Store.ProjectIDs(); err == nil {
		projects = append(projects, ids...)
	}
	for _, p := range projects {
		rules, from, err := s.r.TierRules(p)
		rr := reviewRules{Project: or(p, "every project without its own"), Src: srcDefault, From: from}
		switch {
		case from == "":
			rr.From = "-"
		case strings.HasPrefix(from, "built-in"):
			rr.From = "built-in ci/tier_rules.json"
		case strings.HasPrefix(from, s.r.Env.Home+string(filepath.Separator)):
			rr.From, rr.Src = strings.TrimPrefix(from, s.r.Env.Home+string(filepath.Separator)), srcFile
		default:
			rr.From, rr.Src = filepath.Base(from), srcFile // a project's own file: its name only, never a path
		}
		if err != nil {
			rr.Err = "cannot be loaded, so every merge is held: " + firstLine(err.Error())
		} else {
			rr.Small, rr.Large, rr.Sensitive = rules.SmallLines, rules.LargeLines, len(rules.SensitivePaths)
		}
		if p != "" && rr.Err == "" && len(v.Rules) > 0 && rr.From == v.Rules[0].From && rr.Sensitive == v.Rules[0].Sensitive {
			continue // the same rules as the home's
		}
		v.Rules = append(v.Rules, rr)
	}
	v.JudgePrompt = "roles/hivemill/task-judge.md"
	if _, err := os.Stat(filepath.Join(s.r.Env.Home, v.JudgePrompt)); err == nil {
		v.JudgeSrc = srcFile
	} else {
		v.JudgeSrc = srcDefault
	}
	if sq, ok := s.r.Store.(*SQLite); ok {
		ls, err := sq.Lessons("", "judge")
		if err != nil {
			v.LessonsErr = firstLine(err.Error())
		}
		sort.SliceStable(ls, func(i, j int) bool { return ls[i].Status == "verified" && ls[j].Status != "verified" })
		v.Lessons = ls
	}
	return v
}

// getReview answers GET /settings/review.
func (s *obsServer) getReview(w http.ResponseWriter, req *http.Request, cv *consoleView) {
	cv.Tab = "review"
	cv.Saved = takeFlash(w, req)
	cv.Review = s.reviewSettings(cv.Signed, nil, nil)
	s.settingsPage(w, req, cv, "Settings: review bot", http.StatusOK)
}

// postReview saves the rounds form (tighten only, all or nothing) or turns t3_auto_merge off after the confirm page.
func (s *obsServer) postReview(w http.ResponseWriter, req *http.Request, sess string) {
	f := req.PostForm
	group := f.Get("group")
	allowed := map[string]bool{}
	switch group {
	case "rounds":
		for _, k := range reviewRoundKeys {
			allowed[k] = true
		}
	case "merge":
		allowed["t3_auto_merge"] = true
	case "timing":
		for k := range reviewTimingRules {
			allowed[k] = true
		}
	default:
		http.Error(w, "group is rounds, merge or timing", http.StatusBadRequest)
		return
	}
	var keys []string
	for k := range f {
		if k == "csrf" || k == "group" || k == "confirm" {
			continue
		}
		if !allowed[k] {
			http.Error(w, k+" is not changed in this form: owner-reserved keys are changed in the boss chat", http.StatusForbidden)
			return
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	entered, errs := map[string]string{}, map[string]string{}
	var changes []setChange
	for _, k := range keys {
		v, old := strings.TrimSpace(f.Get(k)), strings.TrimSpace(s.r.Store.Cfg(k))
		if old == "" {
			old = Defaults[k]
		}
		if v == old {
			continue
		}
		entered[k] = v
		var err error
		if k == "t3_auto_merge" {
			switch {
			case v != "on" && v != "off":
				err = errString("choose on or off")
			case v == "on":
				err = errString("turning T3 auto-merge on loosens a merge guard: do it in the boss chat")
			}
		} else if group == "timing" {
			err = reviewTimingRules[k].check(old, v)
		} else {
			err = consoleCheck(k, old, v)
		}
		if err != nil {
			errs[k] = err.Error()
			continue
		}
		changes = append(changes, setChange{Key: k, Name: k, Old: old, New: v})
	}
	cv := &consoleView{Tab: "review", Signed: true, CSRF: csrfToken(sess)}
	fail := func() {
		cv.Review = s.reviewSettings(true, entered, errs)
		for _, r := range append(append(append([]setRow{}, cv.Review.Rounds...), cv.Review.Merge...), cv.Review.Timing...) {
			if r.Err != "" {
				cv.Errs = append(cv.Errs, consoleRow{Key: r.Key, Name: r.Name, Err: r.Err})
			}
		}
		s.settingsPage(w, req, cv, "Settings: review bot", http.StatusUnprocessableEntity)
	}
	if len(errs) > 0 {
		fail()
		return
	}
	back := "/settings/review#rv-" + group
	if len(changes) == 0 {
		setFlash(w, req, "nochange")
		settingsRedirect(w, req, back)
		return
	}
	if group == "merge" && f.Get("confirm") != "yes" {
		cv.Confirm = &setConfirm{Action: "/settings/review", Verb: "Turn T3 auto-merge off", Back: back,
			Changes: []setChange{{Key: "t3_auto_merge", Name: "Merge T3 on a judge MERGE", Old: changes[0].Old, New: "off",
				Effect: "Every T3 PR the judge passes is held for you instead of merging on its own. T0 to T2 still merge on the judge's MERGE. Turning it back on is done in the boss chat."}},
			Fields: [][2]string{{"group", "merge"}, {"t3_auto_merge", "off"}}}
		s.settingsPage(w, req, cv, "Confirm", http.StatusOK)
		return
	}
	saved := 0
	for _, c := range changes {
		if err := s.r.Store.SetCfg(c.Key, c.New); err != nil {
			errs[c.Key] = err.Error()
			fail()
			return
		}
		s.consoleAudit(req, c.Key, c.Old, c.New)
		saved++
	}
	setFlash(w, req, "saved."+strconv.Itoa(saved))
	settingsRedirect(w, req, back)
}

type errString string

func (e errString) Error() string { return string(e) }

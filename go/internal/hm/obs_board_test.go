package hm

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func pageBody(t *testing.T, r *Runner, target string) string {
	t.Helper()
	return pageBodyAt(t, r, target, time.Time{})
}

func pageBodyAt(t *testing.T, r *Runner, target string, now time.Time) string {
	t.Helper()
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	if !now.IsZero() {
		h.(*obsServer).now = func() time.Time { return now }
	}
	h.(*obsServer).warmUsages()
	waitUsageRefresh(t, h.(*obsServer))
	req := httptest.NewRequest("GET", target, nil)
	req.Host = "127.0.0.1:7461"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("GET %s: %d", target, w.Code)
	}
	return w.Body.String()
}

func boardOf(t *testing.T, r *Runner, target string) *Board {
	t.Helper()
	return boardOfAt(t, r, target, time.Time{})
}

func boardOfAt(t *testing.T, r *Runner, target string, now time.Time) *Board {
	t.Helper()
	var b Board
	if err := json.Unmarshal([]byte(pageBodyAt(t, r, target, now)), &b); err != nil {
		t.Fatal(err)
	}
	return &b
}

func (b *Board) col(id string) BoardColumn {
	for _, c := range b.Columns {
		if c.ID == id {
			return c
		}
	}
	return BoardColumn{}
}

func TestBoardPutsEveryTaskInItsColumnWithItsCause(t *testing.T) {
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	r, s := summaryRunnerAt(t, now)
	_ = s.SetCfg("projects", "www")
	// T-0001 is the fixture's task; give T-3 a run record that says why its merge waits, and a title
	if _, err := s.db.Exec(`INSERT INTO tasks(id,goal_id,title,spec,status,acceptance) VALUES('T-3','G-001','Runner channel per project','spec','in_review','1. x. cmd:true => exit 0')`); err != nil {
		t.Fatal(err)
	}
	if err := s.PutRun(&Run{Task: "T-3", Project: "www", State: Merging, MergeHold: "hold: main's push run for its head is pending"}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutRun(&Run{Task: "T-1", Project: "www", State: Working, IdleSince: now.Format(time.RFC3339), IdleNudges: 1}); err != nil {
		t.Fatal(err)
	}
	b := boardOfAt(t, r, "/api/obs/v1/board", now)
	var ids []string
	for _, c := range b.Columns {
		ids = append(ids, c.ID)
	}
	if strings.Join(ids, ",") != "queued,working,ci,merge,held,done" || b.API != ObsAPI {
		t.Fatalf("columns: %v", ids)
	}
	merge := b.col("merge")
	if merge.Count != 1 || merge.Groups[0].Cause != "Main's checks still running" || merge.Groups[0].Cards[0].Title != "Runner channel per project" || merge.Groups[0].Cards[0].Key != "box-a/T-3" {
		t.Fatalf("merge: %+v", merge)
	}
	if !merge.Groups[0].Bad {
		t.Fatal("6h in merge is over the stage limit, so the group is marked")
	}
	if w := b.col("working"); w.Count != 1 || w.Groups[0].Cause != "Idle after a nudge" || !w.Groups[0].Bad {
		t.Fatalf("working: %+v", w)
	}
	if c := b.col("ci"); c.Count != 1 || c.Groups[0].Cause != "" {
		t.Fatalf("ci: %+v", c)
	}
	held := b.col("held")
	if held.Count != 1 || held.Groups[0].Cards[0].Note != "tier T3 is above T2; the owner merges" || held.Groups[0].Cards[0].PR == "" {
		t.Fatalf("held: %+v", held)
	}
	done := b.col("done")
	if b.Done.Failed != 1 || b.Done.Merged != 0 || done.Count != 1 || done.Groups[0].Cause != "Failed, not re-filed" || done.Groups[0].Cards[0].Note != "stalled" {
		t.Fatalf("done: %+v %+v", b.Done, done)
	}
	if q := b.col("queued"); q.Count != 0 {
		t.Fatalf("the fixture's only todo task has a run: %+v", q)
	}
	if other := boardOfAt(t, r, "/api/obs/v1/board?project=none-such", now); other.col("working").Count+other.col("merge").Count != 0 || len(other.Projects) != 1 {
		t.Fatalf("project filter: %+v", other)
	}
}

func TestMergeCauseNamesWhatTheRunWaitsFor(t *testing.T) {
	for hold, want := range map[string]string{
		"": "Merging",
		"hold: main's push run for its head is pending":                              "Main's checks still running",
		"hold: main is red; merges wait for a green push run":                        "Main is red",
		"hold: main's push run for its head failed":                                  "Main is red",
		"refresh: the head does not contain the base branch; a merge of it is clean": "Behind main, refreshing",
		"resume: the branch conflicts with the base branch":                          "Conflicts with main",
	} {
		if got, _ := mergeCause(hold); got != want {
			t.Errorf("%q: %q, want %q", hold, got, want)
		}
	}
}

func TestTraceV1CarriesTheTitleAndPromptText(t *testing.T) {
	r, s := summaryRunner(t)
	if _, err := s.db.Exec(`INSERT INTO tasks(id,goal_id,title,spec,status,acceptance) VALUES('T-4','G-001','Owner hard limits','spec','in_review','1. x. cmd:true => exit 0')`); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(r.Env.StateDir(), "prompts", "T-4")
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, "001-first.txt"), []byte("You are the coder for T-4."), 0o600)
	_ = os.WriteFile(filepath.Join(r.Env.StateDir(), "secret.txt"), []byte("outside"), 0o600)
	at := time.Now().UTC().Add(-80 * time.Minute).Format(time.RFC3339)
	writeEvents(t, r.Log.Path,
		ev(at, "prompt.sent", "T-4", "G-1", "www", "", "task", map[string]any{"kind": "first", "path": "prompts/T-4/001-first.txt"}),
		ev(at, "prompt.sent", "T-4", "G-1", "www", "", "task", map[string]any{"kind": "other", "path": "prompts/../secret.txt"}))
	var tr TraceV1
	if err := json.Unmarshal([]byte(pageBody(t, r, "/api/obs/v1/task?k=box-a%2FT-4")), &tr); err != nil {
		t.Fatal(err)
	}
	if tr.Title != "Owner hard limits" || tr.Stage != "held" || tr.Task != "T-4" || len(tr.Steps) < 3 {
		t.Fatalf("trace: %+v", tr)
	}
	if len(tr.Prompts) != 1 {
		t.Fatalf("one prompt is readable, the one outside prompts/ is not served: %+v", tr.Prompts)
	}
	for i, p := range tr.Prompts {
		if p.Text != "You are the coder for T-4." || p.Kind != "first" || tr.Steps[i].Kind != "prompt.sent" {
			t.Fatalf("prompt: %+v", p)
		}
	}
}

func TestBoardPageShowsColumnsCausesAndTraceLinks(t *testing.T) {
	r, s := summaryRunner(t)
	_ = s.SetCfg("projects", "www")
	if _, err := s.db.Exec(`INSERT INTO tasks(id,goal_id,title,spec,status,acceptance) VALUES('T-3','G-001','Runner channel per project','spec','in_review','1. x. cmd:true => exit 0')`); err != nil {
		t.Fatal(err)
	}
	if err := s.PutRun(&Run{Task: "T-3", Project: "www", State: Merging, MergeHold: "hold: main's push run for its head is pending"}); err != nil {
		t.Fatal(err)
	}
	body := pageBody(t, r, "/board")
	for _, want := range []string{
		`<h2 id="col-queued">Queued `, `<h2 id="col-held">Held for you `, `<h2 id="col-done">Done today `,
		`<h3 class="bad">Main&#39;s checks still running <span class="n">1</span></h3>`,
		`<li id="c-box-a/T-3">`, `<a class="t" href="/board?t=box-a%2FT-3#c-box-a%2fT-3">Runner channel per project</a>`,
		`<details open>`, `<h3>Needs your answer <span class="n">1</span></h3>`,
		`aria-current="page">Board</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("board page lacks %q", want)
		}
	}
	if strings.Contains(body, "last 30 days") {
		t.Error("the board is about now: its header names no range")
	}
	if strings.Contains(body, "tpanel") || regexp.MustCompile(`<a class="t"[^>]*aria-current="true"`).MatchString(body) {
		t.Error("without ?t= the board shows no panel and marks no card")
	}
}

func TestBoardOpensATaskBesideTheLanes(t *testing.T) {
	r, _ := summaryRunner(t)
	body := pageBody(t, r, "/board?t=box-a%2FT-4&theme=dark")
	for _, want := range []string{
		`<div class="bwrap has-panel">`, `<li id="c-box-a/T-4" class="on">`,
		`href="/board?t=box-a%2FT-4&amp;theme=dark#c-box-a%2fT-4" aria-current="true"`,
		`<aside class="task tpanel" aria-label="Task T-4">`,
		`<p class="pbar"><a class="btn primary" href="/task?k=box-a%2FT-4&amp;theme=dark&amp;view=investigate">Investigate</a><a class="btn quiet" href="/task?k=box-a%2FT-4&amp;theme=dark&amp;view=history">Full history</a><a class="btn quiet" href="/board?theme=dark#c-box-a%2fT-4">Close</a></p>`,
		`<b class="warn">Held for you for `, `Tier T3 is above T2; the owner merges.`,
		`<dt>Cost</dt>`, `<h3>Current phase</h3>`, `<b>Held</b>`, `<h3>Latest steps</h3>`,
		`<a href="/board?t=box-a%2FT-4&amp;theme=light">light</a>`, // the theme switch keeps the panel
	} {
		if !strings.Contains(body, want) {
			t.Errorf("board with a task open lacks %q", want)
		}
	}
	if n := len(regexp.MustCompile(`<a class="t"[^>]*aria-current="true"`).FindAllString(body, -1)); n != 1 {
		t.Errorf("one card is marked as open, got %d", n)
	}
	gone := pageBody(t, r, "/board?t=box-z%2FT-999") // pageBody fails unless the answer is 200
	if !strings.Contains(gone, `aria-label="Task not found"`) || strings.Contains(gone, `class="btn primary"`) || strings.Contains(gone, "Full history") || !strings.Contains(gone, `<a class="btn quiet" href="/board#c-box-z%2fT-999">Close</a>`) {
		t.Error("an unknown task still renders the board, with a short note and a close link in the panel")
	}
	if !strings.Contains(gone, `<h2 id="col-held">Held for you `) {
		t.Error("an unknown task keeps the lanes")
	}
}

func TestBoardPageWording(t *testing.T) {
	b := &Board{Columns: []BoardColumn{
		{ID: "working", Count: 3, Groups: []BoardGroup{{Cause: "", Bad: true, Count: 1}, {Cause: "", Count: 2}}},
		{ID: "held", Count: 1, Groups: []BoardGroup{{Bad: true, Count: 1}}},
		{ID: "done", Count: 9},
	}}
	if got := boardLine(b, 1); got != "4 open tasks. 1 thing waits for you. 1 is in trouble." {
		t.Errorf("boardLine: %q", got)
	}
	if got := doneLine(BoardDone{Merged: 2, Failed: 1}); got != "2 merged, 1 failed, not re-filed." {
		t.Errorf("doneLine: %q", got)
	}
	if causeName("working", BoardGroup{Bad: true}) != "Over the stage limit" || causeName("held", BoardGroup{Bad: true}) != "" {
		t.Error("an unnamed trouble group is over its stage limit, except in Held, where the column is the reason")
	}
	if groupName("ci", BoardGroup{}) != "Checks running" || groupName("merge", BoardGroup{Cause: "Merging"}) != "Merging" || groupName("held", BoardGroup{Bad: true}) != "Needs your answer" {
		t.Error("every group has a name to fold under: its cause, or what the lane's ordinary cards do")
	}
	open := &boardPanel{Key: "box-a/T-2"}
	if cards := []BoardCard{{Key: ""}, {Key: "box-a/T-2"}}; !holdsCard(cards, open) || holdsCard(cards[:1], open) || holdsCard(cards, nil) {
		t.Error("the fold around the open task's card is found by its key")
	}
	six := BoardGroup{Count: 6, Cards: make([]BoardCard, 6)}
	if p := cardParts(six); len(p[0]) != 6 || len(p[1]) != 0 {
		t.Errorf("one card is never hidden alone: %d shown", len(p[0]))
	}
	if p := cardParts(BoardGroup{Count: 9, Cards: make([]BoardCard, 9)}); len(p[0]) != boardShown || len(p[1]) != 4 {
		t.Errorf("nine cards: %d shown, %d behind", len(p[0]), len(p[1]))
	}
}

func TestRunViewGroupsStepsIntoPhasesAndFoldsRepeats(t *testing.T) {
	usd := 0.5
	tr := &TraceV1{Outcome: "merged", Prompts: map[int]*TracePrompt{1: {Kind: "first", Chars: 5, Text: "hello"}}}
	tr.Steps = []TraceStep{
		{TS: "2026-11-27T09:00:00Z", Kind: "task.dispatched", Summary: "dispatched"},
		{TS: "2026-11-27T09:00:10Z", Kind: "prompt.sent", Role: "task", Summary: "prompt sent: first prompts/a.md"},
		{TS: "2026-11-27T09:01:00Z", Kind: "session.started", Role: "task", Summary: "task session started", CostUSD: &usd},
		{TS: "2026-11-27T09:30:00Z", Kind: "gate.deferred", Summary: "gate deferred: no PR yet"},
		{TS: "2026-11-27T09:31:00Z", Kind: "gate.deferred", Summary: "gate deferred: no PR yet"},
		{TS: "2026-11-27T09:40:00Z", Kind: "gate.blocked", Summary: "gate blocked: 1 cmd exit 1"},
		{TS: "2026-11-27T10:00:00Z", Kind: "gate.passed", Summary: "gate passed"},
		{TS: "2026-11-27T10:30:00Z", Kind: "pr.merged", Summary: "merged"},
	}
	v := runView(tr, time.Now())
	var names []string
	for _, p := range v.Phases {
		names = append(names, p.Name)
	}
	// every phase has its row, reached or not; the time of a phase is the time the task spent in that stage
	if strings.Join(names, ",") != "Build,Gate,CI,Judge,Merge" || len(v.Attempts) != 1 {
		t.Fatalf("phases: %v, attempts: %d", names, len(v.Attempts))
	}
	b, g, j := v.Phases[0], v.Phases[1], v.Phases[3]
	if b.Sec != 2400 || b.USD != 0.5 || b.Text != "1 session, 1 prompt sent." || j.Reached {
		t.Errorf("build: %+v, judge: %+v", b, j)
	}
	if g.Sec != 1200 || g.Text != "Blocked once, passed once, deferred twice." || v.Phases[2].Sec != 1800 || v.MaxSec != 2400 {
		t.Errorf("gate: %+v", g)
	}
	rows := v.Attempts[0].Rows
	if len(rows) != 7 || rows[1].Text != "First prompt to the task session" || rows[1].Prompt == nil || rows[1].Phase != "build" {
		t.Fatalf("rows: %+v", rows)
	}
	if d := rows[3]; d.Times != 2 || d.Bad || d.Phase != "gate" || !d.NewPhase || !rows[4].Bad || rows[4].NewPhase {
		t.Errorf("gate rows: %+v %+v", d, rows[4])
	}
	if v.State != "Merged after 1h 30m." || v.StateClass != "ok" || v.Lede != "1h 30m in 1 attempt, 1 session, 1 prompt." {
		t.Errorf("state %q, lede %q", v.State, v.Lede)
	}
}

func TestTaskPageShowsTheRunWithItsPromptText(t *testing.T) {
	r, _ := summaryRunner(t)
	dir := filepath.Join(r.Env.StateDir(), "prompts", "T-4")
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, "001-first.txt"), []byte("Build the <thing> first."), 0o600)
	at := time.Now().UTC().Add(-80 * time.Minute).Format(time.RFC3339)
	writeEvents(t, r.Log.Path,
		ev(at, "prompt.sent", "T-4", "G-1", "www", "", "task", map[string]any{"kind": "first", "path": "prompts/T-4/001-first.txt"}))
	body := pageBody(t, r, "/task?k=box-a%2FT-4&view=history")
	for _, want := range []string{`<h3 id="phases-h">Phases</h3>`, `<h3 id="steps-h">Prompts &amp; actions</h3>`, `<th scope="row">Build</th>`, "First prompt to the task session",
		`<summary>Show the prompt (24 characters)</summary><pre class="evidence-pre">Build the &lt;thing&gt; first.</pre>`} {
		if !strings.Contains(body, want) {
			t.Errorf("task page lacks %q", want)
		}
	}
}

func TestLimitsListSettingsWithDefaultsReadingsAndCommands(t *testing.T) {
	r, s := summaryRunner(t)
	_ = s.SetCfg("task_budget_usd", "18")
	_ = s.SetCfg("obs_stuck_ci_min", "60")
	_ = s.SetCfg("alert_cmd", "notify --token SECRET")
	body := pageBody(t, r, "/api/obs/v1/limits")
	var l Limits
	if err := json.Unmarshal([]byte(body), &l); err != nil {
		t.Fatal(err)
	}
	find := func(key string) (Setting, LimitGroup) {
		for _, g := range l.Groups {
			for _, x := range g.Limits {
				if x.Key == key {
					return x, g
				}
			}
		}
		t.Fatalf("no limit %s", key)
		return Setting{}, LimitGroup{}
	}
	cap, money := find("task_budget_usd")
	if cap.Value != "$18" || cap.Default != "$5" || !cap.Changed || cap.Cmd != "hivemill config task_budget_usd 18" || money.Changed != 1 {
		t.Errorf("task cap: %+v, group changed %d", cap, money.Changed)
	}
	if w, _ := find("weekly_budget_usd"); w.Value != "off" || w.Changed || !strings.Contains(w.Now, "in the last 7 days") {
		t.Errorf("weekly cap: %+v", w)
	}
	if c, _ := find("obs_stuck_ci_min"); c.Value != "60 min" || c.Default != "45 min" || !c.Changed {
		t.Errorf("ci stuck limit: %+v", c)
	}
	if m, _ := find("max_concurrent"); m.Pct == nil || !strings.Contains(m.Now, "working now") {
		t.Errorf("sessions: %+v", m)
	}
	if strings.Contains(body, "SECRET") || strings.Contains(body, "alert_cmd") {
		t.Error("a key that can hold a command or a secret is never served")
	}
}

// The fixture's failure is one hour old; "today" is a UTC calendar day.
func TestBoardDoneTodayAcrossUTCMidnight(t *testing.T) {
	for _, tc := range []struct{ hour, minute, want int }{
		{0, 0, 0}, {0, 30, 0}, {1, 0, 1}, {12, 0, 1}, {23, 59, 1},
	} {
		now := time.Date(2026, 1, 2, tc.hour, tc.minute, 0, 0, time.UTC)
		t.Run(now.Format("15:04"), func(t *testing.T) {
			r, _ := summaryRunnerAt(t, now)
			b := boardOfAt(t, r, "/api/obs/v1/board", now)
			if b.Done.Failed != tc.want || b.col("done").Count != tc.want {
				t.Fatalf("done at %s: %+v %+v", now, b.Done, b.col("done"))
			}
		})
	}
}

// G-092 D6: the board panel is the compact Investigate summary (state, current phase, latest steps, then facts) and
// computes no stage of its own: its phase is the one the task page's run view marks current, and its state line is
// Investigate's.
func TestBoardPanelIsTheInvestigateSummary(t *testing.T) {
	r, _ := summaryRunner(t)
	body := pageBody(t, r, "/board?t=box-a%2FT-4")
	i := strings.Index(body, `<aside class="task tpanel"`)
	if i < 0 {
		t.Fatal("no panel")
	}
	panel := body[i:]
	panel = panel[:strings.Index(panel, "</aside>")]
	at := func(s string) int {
		n := strings.Index(panel, s)
		if n < 0 {
			t.Fatalf("panel lacks %q:\n%s", s, panel)
		}
		return n
	}
	if !(at(`<a class="btn primary" href="/task?k=box-a%2FT-4&amp;view=investigate">Investigate</a>`) < at(`<p class="state">`) &&
		at(`<p class="state">`) < at(`<h3>Current phase</h3>`) && at(`<h3>Current phase</h3>`) < at(`<h3>Latest steps</h3>`) &&
		at(`<h3>Latest steps</h3>`) < at(`<dl class="kv facts">`)) {
		t.Errorf("want Investigate first, then state, current phase, latest steps and facts:\n%s", panel)
	}
	at(`<a href="/task?k=box-a%2FT-4&amp;view=investigate">Open the timeline and each step's evidence in Investigate</a>`)

	phase := regexp.MustCompile(`<h3>Current phase</h3>\s*<p><b>(\w+)</b>`).FindStringSubmatch(panel)
	now := regexp.MustCompile(`<tr class="now"><th scope="row">(\w+)</th>`).FindStringSubmatch(pageBody(t, r, "/task?k=box-a%2FT-4&view=history"))
	if phase == nil || now == nil || phase[1] != now[1] {
		t.Errorf("the panel's phase %v is not the run view's current phase %v", phase, now)
	}
	state := regexp.MustCompile(`<p class="state"><b class="(\w+)">([^<]+)</b>`)
	ps, is := state.FindStringSubmatch(panel), state.FindStringSubmatch(pageBody(t, r, "/task?k=box-a%2FT-4&view=investigate"))
	if ps == nil || is == nil || ps[1] != is[1] || ps[2] != is[2] {
		t.Errorf("the panel's state %v differs from Investigate's %v", ps, is)
	}
}

func TestPanelPhaseOnlySelectsFromTheRunView(t *testing.T) {
	v := &RunView{Phases: []RunPhase{{Name: "Build", Reached: true}, {Name: "Gate", Reached: true, Now: true}, {Name: "CI", Reached: true}}}
	if got := panelPhase(v); got != &v.Phases[1] {
		t.Errorf("the phase marked now wins: %+v", got)
	}
	v.Phases[1].Now = false
	if got := panelPhase(v); got != &v.Phases[2] {
		t.Errorf("without a current phase, the last reached: %+v", got)
	}
	if got := panelPhase(&RunView{Phases: []RunPhase{{Name: "Build"}}}); got != nil {
		t.Errorf("no phase reached, none shown: %+v", got)
	}
}

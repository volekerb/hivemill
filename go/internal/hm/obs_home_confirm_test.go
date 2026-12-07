package hm

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// hidden is the value of a hidden input on a rendered page ("" without one).
func hidden(body, name string) string {
	if m := regexp.MustCompile(`<input type="hidden" name="` + name + `" value="([^"]*)">`).FindStringSubmatch(body); m != nil {
		return m[1]
	}
	return ""
}

func TestConsoleReleaseConfirmRejectsOtherBuild(t *testing.T) {
	c := newConsoleRig(t)
	sess, _ := homeSignIn(c)
	post := func(id int64, answer, words string, confirm bool) (int, string) {
		f := url.Values{"id": {fmt.Sprint(id)}, "answer": {answer}, "words": {words}, "csrf": {csrfToken(sess)}}
		if confirm {
			f.Set("confirm", "yes")
		}
		w := c.post("/act/answer", f, sess)
		return w.Code, w.Body.String()
	}
	allowed := func(build string) bool {
		answered, _ := c.sq.Asks("answered")
		return ReleaseAllowed(answered, build)
	}
	// the reviewer's case: the question asks for 41, the answer names 42, the owner types the words for 41
	id, _, _ := c.sq.AddAsk(Ask{Project: "app", Question: "May I release build 41?", AskedBy: "planner"})
	if code, _ := post(id, "release build 42", "release build 41", true); allowed("42") {
		t.Fatalf("confirmed only build 41, but build 42 is authorized too (HTTP %d)", code)
	}
	if code, body := post(id, "release build 42", "release build 41", true); code != http.StatusUnprocessableEntity ||
		!strings.Contains(body, "Your answer names release build 42, but this confirm releases build 41 only.") {
		t.Errorf("another build in the answer: %d, want 422 with the reason", code)
	}
	if code, _ := post(id, "release build 42", "", false); code != http.StatusUnprocessableEntity {
		t.Errorf("first step with another build: %d, want 422", code)
	}
	// several builds in one answer: one confirm releases one build
	for _, answer := range []string{"release build 41 and release build 42", "Release Build 43. release build 41"} {
		if code, _ := post(id, answer, "release build 41", true); code != http.StatusUnprocessableEntity {
			t.Errorf("%q: %d, want 422", answer, code)
		}
	}
	if a := openAsk(t, c.sq); a.ID != id || allowed("41") || allowed("42") || allowed("43") {
		t.Fatal("a refused answer was recorded")
	}
	if code, _ := post(id, "go ahead", "release build 41", true); code != http.StatusSeeOther || !allowed("41") || allowed("42") {
		t.Fatalf("the confirmed build: %d", code)
	}
	// a question that names no build: two builds in the answer are refused, one is confirmed on its own
	id2, _, _ := c.sq.AddAsk(Ask{Project: "app", Question: "Anything else before Friday?", AskedBy: "planner"})
	if code, _ := post(id2, "release build 44 and release build 45", "release build 44", true); code != http.StatusUnprocessableEntity || allowed("44") || allowed("45") {
		t.Errorf("two builds in an answer to a plain question: %d", code)
	}
	if code, _ := post(id2, "release build 44", "release build 44", true); code != http.StatusSeeOther || !allowed("44") || allowed("45") {
		t.Errorf("one build in an answer to a plain question: %d", code)
	}
}

// supersede gives the held run a new judged head in the same round: the hold keeps its question.
func supersedeHead(t *testing.T, c *consoleRig, run *Run, head string) {
	t.Helper()
	run.Head, run.JudgeHead = head, head
	putRuns(t, c.sq, run)
	if err := c.sq.Verdict(run.Task, run.PRURL, head, "fail", "HOLD", "judge"); err != nil {
		t.Fatal(err)
	}
}

func TestConsoleT3ApproveConfirmBoundToAskAndHead(t *testing.T) {
	c, run := heldRig(t, "T3 hard limits: guard path")
	old := openAsk(t, c.sq)
	sess, _ := homeSignIn(c)
	stale := url.Values{"task": {run.Task}, "csrf": {csrfToken(sess)}, "confirm": {"yes"},
		"hold_ask": {fmt.Sprint(old.ID)}, "head": {landHead}, "round": {fmt.Sprint(run.Round)}}
	if w := c.post("/act/approve", url.Values{"task": {run.Task}, "csrf": {csrfToken(sess)}}, sess); w.Code != 200 {
		t.Fatalf("first step: %d", w.Code)
	}
	// a new judged head in the same round: same question, different head
	newHead := strings.Repeat("b", 40)
	supersedeHead(t, c, run, newHead)
	w := c.post("/act/approve", stale, sess)
	if a, _ := c.sq.Ask(old.ID); a.Status != "open" {
		t.Fatalf("an old confirm approved judged head %s it never showed (HTTP %d)", newHead, w.Code)
	}
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "This hold changed since you saw it") {
		t.Errorf("stale head: %d, want 409 with review again", w.Code)
	}
	// the reviewer's case: a new round with a new question and head
	if err := c.sq.CloseAsk(old.ID, "withdrawn", "superseded", "owner"); err != nil {
		t.Fatal(err)
	}
	run.Round++
	supersedeHead(t, c, run, strings.Repeat("c", 40))
	c.r.fileHeldAsk(c.sq, run, run.MergeHold)
	next := openAsk(t, c.sq)
	for _, f := range []url.Values{stale, {"task": {run.Task}, "csrf": {csrfToken(sess)}, "confirm": {"yes"}}} {
		w := c.post("/act/approve", f, sess)
		if a, _ := c.sq.Ask(next.ID); a.Status != "open" {
			t.Fatalf("old confirmation for question %d approved new question %d, round %d (HTTP %d)", old.ID, next.ID, run.Round, w.Code)
		}
		if w.Code != http.StatusConflict {
			t.Errorf("stale or missing binding %v: %d, want 409", f, w.Code)
		}
	}
	c.r.checkHeld(run)
	if run.State != Held {
		t.Fatalf("a stale confirm moved the run: %s", run.State)
	}
	// the 409 page is bound to the hold that stands now, and confirming it approves that hold
	w = c.post("/act/approve", stale, sess)
	body := w.Body.String()
	if hidden(body, "hold_ask") != fmt.Sprint(next.ID) || hidden(body, "head") != run.JudgeHead || hidden(body, "round") != fmt.Sprint(run.Round) {
		t.Fatalf("the review-again page is not bound to the current hold:\n%s", body)
	}
	cur := url.Values{"task": {run.Task}, "csrf": {csrfToken(sess)}, "confirm": {"yes"},
		"hold_ask": {hidden(body, "hold_ask")}, "head": {hidden(body, "head")}, "round": {hidden(body, "round")}}
	if w := c.post("/act/approve", cur, sess); w.Code != http.StatusSeeOther {
		t.Fatalf("the current confirm: %d", w.Code)
	}
	if a, _ := c.sq.Ask(next.ID); a.Status != "answered" || a.AnsweredBy != "owner" || !approves(a.Answer) {
		t.Fatalf("the current confirm did not approve: %+v", a)
	}
}

func TestConsoleT3AnswerConfirmBoundToAskAndHead(t *testing.T) {
	c, run := heldRig(t, "T3 hard limits: guard path")
	ask := openAsk(t, c.sq)
	sess, _ := homeSignIn(c)
	f := url.Values{"id": {fmt.Sprint(ask.ID)}, "answer": {"approved"}, "csrf": {csrfToken(sess)}}
	if w := c.post("/act/answer", f, sess); w.Code != 200 {
		t.Fatalf("first step: %d", w.Code)
	}
	f.Set("confirm", "yes")
	f.Set("hold_ask", fmt.Sprint(ask.ID))
	f.Set("head", landHead)
	f.Set("round", fmt.Sprint(run.Round))
	supersedeHead(t, c, run, strings.Repeat("b", 40))
	w := c.post("/act/answer", f, sess)
	if a, _ := c.sq.Ask(ask.ID); a.Status != "open" {
		t.Fatalf("a typed approval confirmed for head %.12s approved head %.12s (HTTP %d)", landHead, run.JudgeHead, w.Code)
	}
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "This hold changed since you saw it") {
		t.Errorf("stale head: %d, want 409", w.Code)
	}
	f.Del("head")
	if w := c.post("/act/answer", f, sess); w.Code != http.StatusConflict {
		t.Errorf("missing head: %d, want 409", w.Code)
	}
	f.Set("head", run.JudgeHead)
	if w := c.post("/act/answer", f, sess); w.Code != http.StatusSeeOther {
		t.Fatalf("the current confirm: %d", w.Code)
	}
	if a, _ := c.sq.Ask(ask.ID); a.Status != "answered" || !approves(a.Answer) {
		t.Fatalf("the current confirm did not approve: %+v", a)
	}
}

// The reviewer's probes, as written: they replay the hidden fields the confirm page renders.
func confirmFields(t *testing.T, body, action string) url.Values {
	t.Helper()
	form := regexp.MustCompile(`(?s)<form[^>]*action="` + regexp.QuoteMeta(action) + `"[^>]*>(.*?)</form>`).FindStringSubmatch(body)
	if len(form) != 2 {
		t.Fatal("confirmation form missing")
	}
	f := url.Values{}
	for _, m := range regexp.MustCompile(`<input\s+type="hidden"\s+name="([^"]*)"\s+value="([^"]*)"[^>]*>`).FindAllStringSubmatch(form[1], -1) {
		f.Add(html.UnescapeString(m[1]), html.UnescapeString(m[2]))
	}
	if f.Get("confirm") != "yes" {
		t.Fatal("confirmation hidden fields missing")
	}
	return f
}

func TestConsoleReviewReleaseConfirmationCannotAuthorizeAnotherBuild(t *testing.T) {
	c := newConsoleRig(t)
	id, _, err := c.sq.AddAsk(Ask{Project: "app", Question: "May I release build 41?", AskedBy: "planner"})
	if err != nil {
		t.Fatal(err)
	}
	sess, _ := homeSignIn(c)
	f := url.Values{"id": {fmt.Sprint(id)}, "answer": {"release build 42"}, "csrf": {csrfToken(sess)}}
	first := c.post("/act/answer", f, sess)
	if first.Code == 422 {
		return
	} // Rejecting contradictory release text at the first step is also safe.
	if first.Code != 200 {
		t.Fatalf("first step: %d", first.Code)
	}
	f = confirmFields(t, first.Body.String(), "/act/answer")
	f.Set("words", "release build 41")
	w := c.post("/act/answer", f, sess)
	answered, _ := c.sq.Asks("answered")
	if ReleaseAllowed(answered, "42") {
		t.Fatalf("confirmed only build 41, but build 42 is authorized too (HTTP %d, answer %q)", w.Code, answered[0].Answer)
	}
}

func TestConsoleReviewOldT3ConfirmationCannotApproveNewRound(t *testing.T) {
	c, run := heldRig(t, "T3 hard limits: guard path")
	old := openAsk(t, c.sq)
	sess, _ := homeSignIn(c)
	f := url.Values{"task": {run.Task}, "csrf": {csrfToken(sess)}}
	first := c.post("/act/approve", f, sess)
	if first.Code != 200 {
		t.Fatalf("first step: %d", first.Code)
	}
	f = confirmFields(t, first.Body.String(), "/act/approve")
	if err := c.sq.CloseAsk(old.ID, "withdrawn", "superseded", "owner"); err != nil {
		t.Fatal(err)
	}
	run.Round++
	run.Head, run.JudgeHead = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	putRuns(t, c.sq, run)
	if err := c.sq.Verdict(run.Task, run.PRURL, run.JudgeHead, "fail", "HOLD", "judge"); err != nil {
		t.Fatal(err)
	}
	c.r.fileHeldAsk(c.sq, run, run.MergeHold)
	next := openAsk(t, c.sq)
	w := c.post("/act/approve", f, sess)
	a, err := c.sq.Ask(next.ID)
	if err != nil {
		t.Fatal(err)
	}
	if a.Status == "answered" && approves(a.Answer) {
		t.Fatalf("old confirmation for question %d approved new question %d, round %d, different head (HTTP %d)", old.ID, next.ID, run.Round, w.Code)
	}
}

func TestConsoleReviewFreshT3ConfirmationStillWorks(t *testing.T) {
	c, run := heldRig(t, "T3 hard limits: guard path")
	a := openAsk(t, c.sq)
	sess, _ := homeSignIn(c)
	first := c.post("/act/approve", url.Values{"task": {run.Task}, "csrf": {csrfToken(sess)}}, sess)
	if first.Code != 200 {
		t.Fatalf("first step: %d", first.Code)
	}
	f := confirmFields(t, first.Body.String(), "/act/approve")
	w := c.post("/act/approve", f, sess)
	after, err := c.sq.Ask(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if w.Code != 303 || after.Status != "answered" || !approves(after.Answer) {
		t.Fatalf("fresh confirmation refused: HTTP %d, status %s", w.Code, after.Status)
	}
}

func TestConsoleOneClickApproveBoundToAskAndHead(t *testing.T) {
	c, run := heldRig(t, "judge HOLD")
	ask := openAsk(t, c.sq)
	sess, form := homeSignIn(c)
	f := approvalForm(t, homeGet(c, "/", formCookie(form)).Body.String())
	if f.Get("hold_ask") != fmt.Sprint(ask.ID) || f.Get("head") != landHead || f.Get("round") != fmt.Sprint(run.Round) {
		t.Fatalf("the one-click form is not bound to the hold it shows: %v", f)
	}
	supersedeHead(t, c, run, strings.Repeat("b", 40)) // same round, same question, another judged head
	w := c.post("/act/approve", f, sess)
	if a, _ := c.sq.Ask(ask.ID); a.Status != "open" {
		t.Fatalf("a one-click approval shown for %.12s approved %.12s (HTTP %d)", landHead, run.JudgeHead, w.Code)
	}
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "This hold changed since you saw it") {
		t.Errorf("stale one-click: %d, want 409", w.Code)
	}
	// a typed approval in the row's answer form is bound the same way
	typed := url.Values{"id": {fmt.Sprint(ask.ID)}, "answer": {"approved"}, "csrf": {csrfToken(sess)},
		"hold_ask": {fmt.Sprint(ask.ID)}, "head": {landHead}, "round": {fmt.Sprint(run.Round)}}
	if w := c.post("/act/answer", typed, sess); w.Code != http.StatusConflict {
		t.Errorf("stale typed approval: %d, want 409", w.Code)
	}
	typed.Del("head")
	if w := c.post("/act/answer", typed, sess); w.Code != http.StatusConflict {
		t.Errorf("unbound typed approval: %d, want 409", w.Code)
	}
	if a, _ := c.sq.Ask(ask.ID); a.Status != "open" {
		t.Fatal("a stale typed approval was recorded")
	}
	typed.Set("head", run.JudgeHead)
	if w := c.post("/act/answer", typed, sess); w.Code != http.StatusSeeOther {
		t.Fatalf("the current typed approval: %d", w.Code)
	}
	if a, _ := c.sq.Ask(ask.ID); a.ApprovedHead != run.JudgeHead {
		t.Fatalf("the approval is not recorded at the judged head: %q", a.ApprovedHead)
	}
}

// An approval counts only at the judged head it was recorded at, whichever path recorded it.
func TestConsoleApprovalHeadIsPersistedForTheRunner(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"console", "owner", "planner"} {
		c, run := heldRig(t, "judge HOLD")
		ask := openAsk(t, c.sq)
		if path == "console" {
			sess, form := homeSignIn(c)
			if w := c.post("/act/approve", approvalForm(t, homeGet(c, "/", formCookie(form)).Body.String()), sess); w.Code != http.StatusSeeOther {
				t.Fatalf("%s: approve: %d", path, w.Code)
			}
		} else {
			c.r.Env.Actor, c.r.Env.AgentSession = path, false // hivemill ask answer from the owner's shell, or the planner
			if err := c.r.AskClose(ask.ID, true, "approved"); err != nil {
				t.Fatal(err)
			}
		}
		if a, _ := c.sq.Ask(ask.ID); a.ApprovedHead != landHead {
			t.Fatalf("%s: approved head %q, want %.12s", path, a.ApprovedHead, landHead)
		}
		at := *run // at its own head the approval counts
		c.r.approveHeld(&at, landHead)
		if at.State != Merging {
			t.Fatalf("%s: the approval at its own head did not count: %s", path, at.State)
		}
		supersedeHead(t, c, run, strings.Repeat("b", 40))
		c.r.approveHeld(run, run.JudgeHead)
		if run.State != Held {
			t.Fatalf("%s: an approval recorded at %.12s merged judged head %.12s", path, landHead, run.JudgeHead)
		}
	}
}

// A stored answer without a recorded head (one recorded before the column) approves nothing.
// Positive control: a fresh one-click approval of an ordinary hold still approves, and the runner merges it.
func TestConsoleFreshOneClickApprovalStillWorks(t *testing.T) {
	c, run := heldRig(t, "judge HOLD")
	ask := openAsk(t, c.sq)
	sess, form := homeSignIn(c)
	if w := c.post("/act/approve", approvalForm(t, homeGet(c, "/", formCookie(form)).Body.String()), sess); w.Code != http.StatusSeeOther {
		t.Fatalf("fresh one-click approval: %d", w.Code)
	}
	if a, _ := c.sq.Ask(ask.ID); a.Status != "answered" || !approves(a.Answer) {
		t.Fatalf("fresh one-click approval not recorded: %+v", a)
	}
	c.r.checkHeld(run)
	if run.State != Merging {
		t.Fatalf("fresh one-click approval did not merge: %s", run.State)
	}
}

func TestConsoleApprovalWithoutHeadDoesNotCount(t *testing.T) {
	c, run := heldRig(t, "judge HOLD")
	ask := openAsk(t, c.sq)
	if err := c.sq.CloseAsk(ask.ID, "answered", "approved", "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.sq.db.Exec(`UPDATE hm_asks SET approved_head=''`); err != nil {
		t.Fatal(err)
	}
	c.r.approveHeld(run, landHead)
	if run.State != Held {
		t.Fatal("an approval with no recorded head merged")
	}
}

// The reviewer's follow-up probes, as written.
func approvalForm(t *testing.T, body string) url.Values {
	t.Helper()
	m := regexp.MustCompile(`(?s)<form[^>]*action="/act/approve"[^>]*>(.*?)</form>`).FindStringSubmatch(body)
	if len(m) != 2 {
		t.Fatal("approve form missing")
	}
	f := url.Values{}
	for _, a := range regexp.MustCompile(`<input\s+type="hidden"\s+name="([^"]*)"\s+value="([^"]*)"[^>]*>`).FindAllStringSubmatch(m[1], -1) {
		f.Add(html.UnescapeString(a[1]), html.UnescapeString(a[2]))
	}
	return f
}

func TestConsoleReviewApprovalMustStayBoundUntilRunnerConsumesIt(t *testing.T) {
	c, run := heldRig(t, "T3 hard limits: guard path")
	sess, _ := homeSignIn(c)
	first := c.post("/act/approve", url.Values{"task": {run.Task}, "csrf": {csrfToken(sess)}}, sess)
	if first.Code != 200 {
		t.Fatalf("first step: %d", first.Code)
	}
	f := approvalForm(t, first.Body.String())
	if w := c.post("/act/approve", f, sess); w.Code != 303 {
		t.Fatalf("approval: %d", w.Code)
	}
	approvedHead := run.JudgeHead
	run.Head, run.JudgeHead = strings.Repeat("b", 40), strings.Repeat("b", 40)
	putRuns(t, c.sq, run)
	if err := c.sq.Verdict(run.Task, run.PRURL, run.JudgeHead, "fail", "HOLD", "judge"); err != nil {
		t.Fatal(err)
	}
	c.r.approveHeld(run, run.JudgeHead)
	if run.State == Merging {
		t.Fatalf("approval for %.12s was reused to merge different judged head %.12s in the same round", approvedHead, run.JudgeHead)
	}
}

func TestConsoleReviewOneClickApprovalCannotApproveNewRound(t *testing.T) {
	c, run := heldRig(t, "judge HOLD")
	old := openAsk(t, c.sq)
	sess, form := homeSignIn(c)
	body := homeGet(c, "/", formCookie(form)).Body.String()
	f := approvalForm(t, body)
	if err := c.sq.CloseAsk(old.ID, "withdrawn", "superseded", "owner"); err != nil {
		t.Fatal(err)
	}
	run.Round++
	run.Head, run.JudgeHead = strings.Repeat("b", 40), strings.Repeat("b", 40)
	putRuns(t, c.sq, run)
	if err := c.sq.Verdict(run.Task, run.PRURL, run.JudgeHead, "fail", "HOLD", "judge"); err != nil {
		t.Fatal(err)
	}
	c.r.fileHeldAsk(c.sq, run, run.MergeHold)
	next := openAsk(t, c.sq)
	w := c.post("/act/approve", f, sess)
	a, err := c.sq.Ask(next.ID)
	if err != nil {
		t.Fatal(err)
	}
	if a.Status == "answered" && approves(a.Answer) {
		t.Fatalf("old one-click approval for question %d approved new question %d (HTTP %d)", old.ID, next.ID, w.Code)
	}
}

// A drifted approval is retired with its history kept, and the hold gets a fresh open question at the new head.
func TestConsoleDriftedApprovalReasksTheOwner(t *testing.T) {
	t.Parallel()
	for _, legacy := range []bool{false, true} {
		c, run := heldRig(t, "judge HOLD")
		ask := openAsk(t, c.sq)
		if err := c.sq.CloseAsk(ask.ID, "answered", "approved", "owner"); err != nil {
			t.Fatal(err)
		}
		head := run.JudgeHead
		if legacy { // answered before approved_head existed
			if _, err := c.sq.db.Exec(`UPDATE hm_asks SET approved_head=''`); err != nil {
				t.Fatal(err)
			}
		} else {
			head = strings.Repeat("b", 40)
			supersedeHead(t, c, run, head)
		}
		c.r.approveHeld(run, head)
		if run.State != Held {
			t.Fatalf("legacy %v: a drifted approval merged", legacy)
		}
		old, _ := c.sq.Ask(ask.ID)
		if old.Status != "answered" || old.Answer != "approved" || !strings.HasPrefix(old.Ref, "superseded:") {
			t.Fatalf("legacy %v: the drifted answer was not retired with its history: %+v", legacy, old)
		}
		fresh := openAsk(t, c.sq)
		if fresh.Ref != heldRef(run) || fresh.ID == ask.ID {
			t.Fatalf("legacy %v: no fresh question for the hold: %+v", legacy, fresh)
		}
		c.r.approveHeld(run, head) // nothing more to retire: the fresh question stays open, once
		if open, _ := c.sq.Asks("open"); len(open) != 1 || run.State != Held {
			t.Fatalf("legacy %v: second pass: %d open, %s", legacy, len(open), run.State)
		}
		// the owner answers the fresh question at this head, and it counts
		sess, form := homeSignIn(c)
		if w := c.post("/act/approve", approvalForm(t, homeGet(c, "/", formCookie(form)).Body.String()), sess); w.Code != http.StatusSeeOther {
			t.Fatalf("legacy %v: approving the fresh question: %d", legacy, w.Code)
		}
		c.r.approveHeld(run, head)
		if run.State != Merging {
			t.Fatalf("legacy %v: the fresh approval did not count: %s", legacy, run.State)
		}
	}
}

// The approved_head migration is idempotent: an old table gains the column once, and a DB that has it is untouched.
func TestAskApprovedHeadMigrationIsIdempotent(t *testing.T) {
	c := newConsoleRig(t)
	db := c.sq.db
	if _, err := db.Exec(`ALTER TABLE hm_asks DROP COLUMN approved_head`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := addAskApprovedHead(db); err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('hm_asks') WHERE name='approved_head'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("approved_head columns %d %v", n, err)
	}
}

// The reviewer's recovery probe, as written.
func TestConsoleReviewHeadDriftReopensOwnerDecision(t *testing.T) {
	c, run := heldRig(t, "T3 hard limits: guard path")
	sess, _ := homeSignIn(c)
	first := c.post("/act/approve", url.Values{"task": {run.Task}, "csrf": {csrfToken(sess)}}, sess)
	if first.Code != 200 {
		t.Fatalf("first step: %d", first.Code)
	}
	f := approvalForm(t, first.Body.String())
	if w := c.post("/act/approve", f, sess); w.Code != 303 {
		t.Fatalf("approval: %d", w.Code)
	}
	approvedHead := run.JudgeHead
	run.Head, run.JudgeHead = strings.Repeat("b", 40), strings.Repeat("b", 40)
	putRuns(t, c.sq, run)
	if err := c.sq.Verdict(run.Task, run.PRURL, run.JudgeHead, "fail", "HOLD", "judge"); err != nil {
		t.Fatal(err)
	}
	c.r.approveHeld(run, run.JudgeHead)
	if run.State == Merging {
		t.Fatalf("approval for %.12s was reused to merge different judged head %.12s in the same round", approvedHead, run.JudgeHead)
	}
	c.r.fileHeldAsk(c.sq, run, run.MergeHold)
	open, err := c.sq.Asks("open")
	if err != nil {
		t.Fatal(err)
	}
	if len(open) == 0 {
		t.Fatal("head drift is safely held, but no open question exists for a new owner decision")
	}
}

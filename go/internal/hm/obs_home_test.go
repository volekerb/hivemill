package hm

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// homeSignIn signs in through a one-time link, as a browser would, and returns the session cookie (sent only to
// /settings and /act) and the form cookie (sent to every page).
func homeSignIn(c *consoleRig) (sess, form string) {
	c.t.Helper()
	tok, err := ConsoleLogin(c.r.Env, time.Now())
	if err != nil {
		c.t.Fatal(err)
	}
	w := c.do("GET", "/settings/login?t="+url.QueryEscape(tok), nil, "", nil)
	for _, ck := range w.Result().Cookies() {
		switch {
		case ck.Name == consoleCookie:
			sess = ck.Value
		case ck.Name == consoleFormCookie && ck.Path == "/" && ck.HttpOnly && ck.SameSite == http.SameSiteStrictMode:
			form = ck.Value
		}
	}
	if sess == "" || form == "" || form != csrfToken(sess) {
		c.t.Fatalf("sign-in cookies: session %q form %q", sess, form)
	}
	return sess, form
}

// homeGet is a browser's GET of a page outside the console: only cookies scoped to "/" go with it.
func homeGet(c *consoleRig, target string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	c.t.Helper()
	req := httptest.NewRequest("GET", target, nil)
	req.Host = "127.0.0.1:7461"
	for _, ck := range cookies {
		req.AddCookie(ck)
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, req)
	if w.Code != 200 {
		c.t.Fatalf("GET %s: %d", target, w.Code)
	}
	return w
}

func formCookie(v string) *http.Cookie { return &http.Cookie{Name: consoleFormCookie, Value: v} }

// heldRig is a run held on a judge HOLD with its owner question still open, behind the obs handler.
func heldRig(t *testing.T, hold string) (*consoleRig, *Run) {
	t.Helper()
	r, s, run := landRunner(t, "OPEN", landHead)
	run.State, run.PRURL, run.Head, run.JudgeHead, run.MergeHold = Held, landPR, landHead, landHead, hold
	putRuns(t, s, run)
	if err := s.Verdict(run.Task, landPR, landHead, "fail", "HOLD", "judge"); err != nil {
		t.Fatal(err)
	}
	r.fileHeldAsk(s, run, hold)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	return &consoleRig{t: t, r: r, sq: s, h: h}, run
}

func openAsk(t *testing.T, s *SQLite) Ask {
	t.Helper()
	asks, err := s.Asks("open")
	if err != nil || len(asks) != 1 {
		t.Fatalf("open asks %v %v", asks, err)
	}
	return asks[0]
}

func TestHomeSignedOutIsReadOnlyWithTheWholeText(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	long := "Which region should the www deploy use? " + strings.Repeat("The latency numbers differ by market. ", 14) + "Options: (a) eu-west (b) us-east. THE-END-OF-THE-QUESTION"
	id, _, err := c.sq.AddAsk(Ask{Project: "www", Question: long, AskedBy: "planner"})
	if err != nil {
		t.Fatal(err)
	}
	if len(long) <= needTextMax {
		t.Fatal("the question must be longer than the summary's cut")
	}
	sess, form := homeSignIn(c)
	for name, cookies := range map[string][]*http.Cookie{
		"no cookie": nil,
		// a browser never sends the session to "/", and the session alone is not a sign-in for Home
		"session only": {{Name: consoleCookie, Value: sess}},
		"forged form":  {formCookie(strings.Repeat("0", 64))},
	} {
		body := homeGet(c, "/", cookies...).Body.String()
		if strings.Contains(body, `<form method="post"`) || strings.Contains(body, "Send answer") {
			t.Errorf("%s: Home has a write form", name)
		}
		if !strings.Contains(body, "Sign in to answer: run <code>hivemill console login</code>") || !strings.Contains(body, "THE-END-OF-THE-QUESTION") {
			t.Errorf("%s: no sign-in note, or the question's tail is cut", name)
		}
		if strings.Contains(body, "<script") || strings.Contains(body, " style=") {
			t.Errorf("%s: script or inline style on Home", name)
		}
	}
	body := homeGet(c, "/", formCookie(form)).Body.String()
	for _, want := range []string{`<form method="post" action="/act/answer"`, `name="csrf" value="` + csrfToken(sess) + `"`,
		fmt.Sprintf(`<input type="hidden" name="id" value="%d">`, id), `<button type="submit">Answer (a) eu-west</button>`,
		`<button type="submit">Answer (b) us-east</button>`, `<textarea id="a-` + fmt.Sprint(id) + `" name="answer"`, `<span class="chip ok">Signed in</span>`} {
		if !strings.Contains(body, want) {
			t.Errorf("signed in, Home lacks %q", want)
		}
	}
	if strings.Contains(body, "Sign in to answer") {
		t.Error("signed in, the sign-in note stays")
	}
	if _, err := ConsoleLogout(c.r.Env, time.Now()); err != nil {
		t.Fatal(err)
	}
	if body := homeGet(c, "/", formCookie(form)).Body.String(); strings.Contains(body, `<form method="post"`) {
		t.Error("after `hivemill console logout` Home still shows forms")
	}
}

func TestHomeActNeedsSessionTokenAndOrigin(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	id, _, _ := c.sq.AddAsk(Ask{Project: "www", Question: "Ship it?", AskedBy: "planner"})
	sess, _ := homeSignIn(c)
	form := url.Values{"id": {fmt.Sprint(id)}, "answer": {"yes"}, "csrf": {csrfToken(sess)}}
	for _, path := range []string{"/act/answer", "/act/approve", "/act/hold"} {
		if w := c.post(path, form, ""); w.Code != http.StatusUnauthorized {
			t.Errorf("%s without a session: %d, want 401", path, w.Code)
		}
		bad := url.Values{"id": form["id"], "answer": form["answer"], "csrf": {"nope"}}
		if w := c.post(path, bad, sess); w.Code != http.StatusForbidden {
			t.Errorf("%s with a bad form token: %d, want 403", path, w.Code)
		}
		if w := c.do("POST", path, form, sess, map[string]string{"Origin": "http://evil.example"}); w.Code != http.StatusForbidden {
			t.Errorf("%s from another origin: %d, want 403", path, w.Code)
		}
		if w := c.do("GET", path+"?id=1&answer=yes", nil, sess, nil); w.Code == http.StatusSeeOther || w.Code == 200 {
			t.Errorf("GET %s acted: %d", path, w.Code)
		}
	}
	if a := openAsk(t, c.sq); a.ID != id {
		t.Error("a refused POST answered the question")
	}
}

func TestHomeAnswerIsTheOwnersViaConsoleAndAudited(t *testing.T) {
	c := newConsoleRig(t)
	c.r.Env.Actor, c.r.Env.AgentSession = PlannerName, true // the server's own environment does not name the writer
	id, _, _ := c.sq.AddAsk(Ask{Project: "www", Question: "Which colour for the header?", AskedBy: "planner"})
	sess, form := homeSignIn(c)
	w := c.post("/act/answer", url.Values{"id": {fmt.Sprint(id)}, "answer": {"  honey, as on the logo "}, "csrf": {csrfToken(sess)}, "back": {"/?project=www"}}, sess)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/?project=www" {
		t.Fatalf("answer: %d %q", w.Code, w.Header().Get("Location"))
	}
	var flash *http.Cookie
	for _, ck := range w.Result().Cookies() {
		if ck.Name == homeFlashCookie {
			flash = ck
		}
	}
	if flash == nil || flash.Value != fmt.Sprintf("answered.%d", id) || flash.Path != "/" || !flash.HttpOnly {
		t.Fatalf("flash cookie %+v", flash)
	}
	a, err := c.sq.Ask(id)
	if err != nil || a.Status != "answered" || a.AnsweredBy != "owner" || a.Answer != "honey, as on the logo" {
		t.Fatalf("ask %+v %v", a, err)
	}
	evs, _ := c.r.Log.Read()
	answered, audited := false, false
	for _, e := range evs {
		switch e.Event {
		case "ask.answered":
			answered = e.Data["by"] == "owner" && e.Data["via"] == "console" && e.Data["sha256"] == nil
		case "console.change":
			audited = e.Data["by"] == consoleBy && e.Data["what"] == fmt.Sprintf("ask #%d", id) && e.Data["new"] == "honey, as on the logo"
		}
	}
	if !answered || !audited {
		t.Errorf("events: answered as owner via console %v, audited %v", answered, audited)
	}
	page := homeGet(c, "/", formCookie(form), flash)
	if body := page.Body.String(); !strings.Contains(body, fmt.Sprintf(`<p class="flash ok" role="status"><i class="dot"></i>Answered #%d.`, id)) ||
		!strings.Contains(body, "Nothing needs you.") {
		t.Error("Home after the redirect: no flash, or the answered question still listed")
	}
	cleared := false
	for _, ck := range page.Result().Cookies() {
		cleared = cleared || (ck.Name == homeFlashCookie && ck.MaxAge < 0)
	}
	if !cleared {
		t.Error("the flash shows once: its cookie is cleared")
	}
	if text, _ := flashText("answered.<b>"); text != "" {
		t.Error("a flash cookie carries no text of its own")
	}
	// an answer to a question that is no longer open sends nothing
	w = c.post("/act/answer", url.Values{"id": {fmt.Sprint(id)}, "answer": {"again"}, "csrf": {csrfToken(sess)}}, sess)
	if a, _ := c.sq.Ask(id); w.Code != http.StatusSeeOther || a.Answer != "honey, as on the logo" {
		t.Error("a second answer changed the first")
	}
}

func TestHomeApproveHeldRunMergesOnTheNextPass(t *testing.T) {
	c, run := heldRig(t, "judge HOLD")
	ask := openAsk(t, c.sq)
	sess, form := homeSignIn(c)
	body := homeGet(c, "/", formCookie(form)).Body.String()
	for _, want := range []string{`<form method="post" action="/act/approve"`, `<input type="hidden" name="task" value="T-0001"><input type="hidden" name="hold_ask" value="1"><input type="hidden" name="head" value="` + landHead + `"><input type="hidden" name="round" value="1"><button type="submit" class="primary">Approve merge</button>`,
		`<form method="post" action="/act/hold"`, `Answer with what to change`, "T-0001 is held for the boss: judge HOLD."} {
		if !strings.Contains(body, want) {
			t.Errorf("held row lacks %q", want)
		}
	}
	// Keep holding sends nothing: an answer would resume the coding session (answerHeld)
	if w := c.post("/act/hold", url.Values{"task": {"T-0001"}, "csrf": {csrfToken(sess)}}, sess); w.Code != http.StatusSeeOther {
		t.Fatalf("hold: %d", w.Code)
	}
	if a := openAsk(t, c.sq); a.ID != ask.ID {
		t.Fatal("Keep holding answered the question")
	}
	c.r.checkHeld(run)
	if run.State != Held {
		t.Fatalf("Keep holding moved the run: %s", run.State)
	}
	// the one-click form carries the hold it shows: an unbound approval is refused
	if w := c.post("/act/approve", url.Values{"task": {"T-0001"}, "csrf": {csrfToken(sess)}}, sess); w.Code != http.StatusConflict {
		t.Fatalf("unbound approve: %d, want 409", w.Code)
	}
	if w := c.post("/act/approve", url.Values{"task": {"T-0001"}, "csrf": {csrfToken(sess)}, "hold_ask": {hidden(body, "hold_ask")},
		"head": {hidden(body, "head")}, "round": {hidden(body, "round")}}, sess); w.Code != http.StatusSeeOther {
		t.Fatalf("approve: %d %s", w.Code, w.Body.String())
	}
	a, _ := c.sq.Ask(ask.ID)
	if a.Status != "answered" || a.AnsweredBy != "owner" || !approves(a.Answer) {
		t.Fatalf("the held question was not approved as the owner: %+v", a)
	}
	if run.State != Held {
		t.Fatal("the handler moved the run itself: only the runner does")
	}
	c.r.checkHeld(run) // the runner's next pass
	if run.State != Merging || run.MergeHold != "" {
		t.Fatalf("approveHeld did not accept the console's approval: %s %q", run.State, run.MergeHold)
	}
	evs, _ := c.r.Log.Read()
	n := 0
	for _, e := range evs {
		if e.Event == "console.change" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("console.change events %d, want 2 (hold, approve)", n)
	}
}

func TestHomeT3HoldNeedsTheConfirmStep(t *testing.T) {
	c, run := heldRig(t, "T3 hard limits: guard path")
	ask := openAsk(t, c.sq)
	sess, _ := homeSignIn(c)
	f := url.Values{"task": {"T-0001"}, "csrf": {csrfToken(sess)}}
	w := c.post("/act/approve", f, sess)
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, "Approve merge of T-0001?") || !strings.Contains(body, "T3 hard limit (guard path)") ||
		!strings.Contains(body, `<input type="hidden" name="confirm" value="yes">`) || strings.Contains(body, `http-equiv="refresh"`) {
		t.Fatalf("first POST: %d, want the confirm page\n%s", w.Code, body)
	}
	// an "approved" answer typed by hand takes the same step
	if w := c.post("/act/answer", url.Values{"id": {fmt.Sprint(ask.ID)}, "answer": {"approved"}, "csrf": {csrfToken(sess)}}, sess); w.Code != 200 || !strings.Contains(w.Body.String(), "Approve merge of T-0001?") {
		t.Errorf("a typed approval of a T3 hold skipped the confirm: %d", w.Code)
	}
	if a := openAsk(t, c.sq); a.ID != ask.ID {
		t.Fatal("the first step answered the question")
	}
	c.r.checkHeld(run)
	if run.State != Held {
		t.Fatal("a T3 hold without the confirm was approved")
	}
	f.Set("confirm", "yes")
	for _, k := range []string{"hold_ask", "head", "round"} { // the confirm binds the hold it showed
		f.Set(k, hidden(body, k))
	}
	if f.Get("hold_ask") != fmt.Sprint(ask.ID) || f.Get("head") != run.JudgeHead {
		t.Fatalf("the confirm is not bound to question #%d at %s: %v", ask.ID, run.JudgeHead, f)
	}
	if w := c.post("/act/approve", f, sess); w.Code != http.StatusSeeOther {
		t.Fatalf("confirmed: %d", w.Code)
	}
	c.r.checkHeld(run)
	if run.State != Merging {
		t.Fatalf("the confirmed approval of the T3 hold: %s %q", run.State, run.MergeHold)
	}
}

func TestHomeReleaseNeedsTheExactWords(t *testing.T) {
	c := newConsoleRig(t)
	id, _, _ := c.sq.AddAsk(Ask{Project: "app", Question: "Build 41 passed TestFlight. Submit it for public release? Answer release build 41 to release it.", AskedBy: "planner"})
	sess, form := homeSignIn(c)
	if body := homeGet(c, "/", formCookie(form)).Body.String(); !strings.Contains(body, `<span class="chip bad">Release build 41</span>`) {
		t.Error("the release question is not marked")
	}
	post := func(answer, words string, confirm bool) *httptest.ResponseRecorder {
		f := url.Values{"id": {fmt.Sprint(id)}, "answer": {answer}, "words": {words}, "csrf": {csrfToken(sess)}}
		if confirm {
			f.Set("confirm", "yes")
		}
		return c.post("/act/answer", f, sess)
	}
	if w := post("go ahead", "", false); w.Code != 200 || !strings.Contains(w.Body.String(), `<label for="c-words">Type <code>release build 41</code>`) {
		t.Fatalf("first POST: %d, want the confirm page with the words field", w.Code)
	}
	for _, c2 := range []struct{ answer, words string }{
		{"go ahead", "release build 4"}, {"go ahead", "Release build 41"}, {"go ahead", "release build 411"},
		{"release build 41", ""}, // the words in the answer still need the typed confirmation
	} {
		w := post(c2.answer, c2.words, true)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `<p class="err" id="c-err">Type release build 41 exactly`) {
			t.Errorf("%+v: %d, want 422 with the error under the field", c2, w.Code)
		}
	}
	if a := openAsk(t, c.sq); a.ID != id {
		t.Fatal("a refused confirmation answered the question")
	}
	if w := post("go ahead", "release build 41", true); w.Code != http.StatusSeeOther {
		t.Fatalf("exact words: %d", w.Code)
	}
	answered, _ := c.sq.Asks("answered")
	if !ReleaseAllowed(answered, "41") || ReleaseAllowed(answered, "4") {
		t.Fatalf("the owner's release is not on record for build 41 only: %+v", answered)
	}
	// without the words the answer is recorded and releases nothing
	id2, _, _ := c.sq.AddAsk(Ask{Project: "app", Question: "May I release build 42?", AskedBy: "planner"})
	f := url.Values{"id": {fmt.Sprint(id2)}, "answer": {"not yet"}, "confirm": {"yes"}, "csrf": {csrfToken(sess)}}
	if w := c.post("/act/answer", f, sess); w.Code != http.StatusSeeOther {
		t.Fatalf("not yet: %d", w.Code)
	}
	answered, _ = c.sq.Asks("answered")
	if ReleaseAllowed(answered, "42") {
		t.Error("an answer without the words released build 42")
	}
}

func TestAskOptions(t *testing.T) {
	for q, want := range map[string]string{
		"Options: (a) wait (b) drop.":                  "(a) wait|(b) drop",
		"Pick one: a) keep the old API, b) remove it?": "(a) keep the old API|(b) remove it",
		"Merge now? yes/no":                            "Yes|No",
		"Which colour?":                                "",
		"Only (a) one option":                          "",
		"(b) out of order (a) here":                    "",
	} {
		var got []string
		for _, o := range askOptions(q) {
			got = append(got, o.Label)
		}
		if strings.Join(got, "|") != want {
			t.Errorf("%q: %q, want %q", q, strings.Join(got, "|"), want)
		}
	}
	if releaseOf("Submit build 41 for release?") != "" || releaseOf("May I release build 7 today?") != "7" || releaseOf("Release the iOS app as build #12?") != "12" {
		t.Error("releaseOf")
	}
}

// G-092: Home's bare sections are cards with a head, and a running run links to its Investigate view next to its
// prompts and actions.
func TestHomeSectionsAreCardsAndRunningLinksInvestigate(t *testing.T) {
	r, _ := summaryRunner(t)
	at := time.Now().UTC().Add(-20 * time.Minute).Format(time.RFC3339)
	writeEvents(t, r.Log.Path, ev(at, "task.dispatched", "T-7", "G-1", "www", "", "task", nil))
	look := pageBody(t, r, "/")
	if !strings.Contains(look, `<section class="card" aria-labelledby="look-h"><h2 id="look-h">Worth a look</h2>`) {
		t.Error("Worth a look is a card with its head")
	}
	act := pageBody(t, r, "/?tab=activity")
	for _, want := range []string{
		`<section class="card" aria-label="Running"><h2>Running</h2>`,
		`<section class="card" aria-label="Planner"><h2>Planner</h2>`,
		`<section class="card" aria-labelledby="machines"><h2 id="machines">Machines</h2>`,
		`<span class="trace-link"><a href="/task?k=box-a%2FT-7&amp;view=history#steps">Prompts &amp; actions</a> · <a href="/task?k=box-a%2FT-7&amp;view=investigate">Investigate</a></span>`,
	} {
		if !strings.Contains(act, want) {
			t.Errorf("activity tab lacks %q", want)
		}
	}
	if res := pageBody(t, r, "/?tab=results"); !strings.Contains(res, `<section class="card" aria-label="Projects"><h2>Projects</h2>`) {
		t.Error("the results tab's projects table is a card")
	}
}

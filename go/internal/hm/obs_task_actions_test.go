package hm

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func taskActionURL(c *consoleRig, task string) string {
	return "/task?k=" + url.QueryEscape(c.r.Machine()+"/"+task)
}

func taskActionEvents(t *testing.T, c *consoleRig, task string) {
	t.Helper()
	writeEvents(t, c.r.Log.Path, ev(time.Now().UTC().Format(time.RFC3339), "task.dispatched", task, "G-001", "www", "", "", nil))
}

func taskAnswerForm(t *testing.T, body string) url.Values {
	t.Helper()
	m := regexp.MustCompile(`(?s)<form[^>]*action="/act/answer"[^>]*>(.*?)</form>`).FindStringSubmatch(body)
	if len(m) != 2 {
		t.Fatal("task-local answer form missing")
	}
	f := url.Values{}
	for _, a := range regexp.MustCompile(`<input\s+type="hidden"\s+name="([^"]*)"\s+value="([^"]*)"[^>]*>`).FindAllStringSubmatch(m[1], -1) {
		f.Add(html.UnescapeString(a[1]), html.UnescapeString(a[2]))
	}
	return f
}

func TestTaskActionsAnswerAndVerifyInContext(t *testing.T) {
	c := newConsoleRig(t)
	taskActionEvents(t, c, "T-1")
	question := strings.Repeat("The evidence has two possible readings. ", 30) + "QUESTION-END: which reading should we use?"
	id, _, err := c.sq.AddAsk(Ask{Task: "T-1", Project: "www", Question: question, AskedBy: "planner"})
	if err != nil {
		t.Fatal(err)
	}
	sess, form := homeSignIn(c)
	target := taskActionURL(c, "T-1")
	body := homeGet(c, target, formCookie(form)).Body.String()
	f := taskAnswerForm(t, body)
	if !strings.Contains(body, "QUESTION-END") || strings.Index(body, "QUESTION-END") > strings.Index(body, `action="/act/answer"`) {
		t.Fatal("full question must precede its answer form")
	}
	if f.Get("back") != target+"&view=investigate#decisions" || f.Get("id") != fmt.Sprint(id) {
		t.Fatalf("task form context: %v", f)
	}
	f.Set("answer", "Use the documented reading.")
	w := c.post("/act/answer", f, sess)
	if w.Code != 303 || w.Header().Get("Location") != target+"&view=investigate#decisions" {
		t.Fatalf("answer lost task context: %d %q", w.Code, w.Header().Get("Location"))
	}
	saved, _ := c.sq.Ask(id)
	if saved.Status != "answered" || saved.AnsweredBy != "owner" || saved.Answer != f.Get("answer") {
		t.Fatalf("answer not recorded: %+v", saved)
	}
	body = homeGet(c, strings.Split(w.Header().Get("Location"), "#")[0], append(w.Result().Cookies(), formCookie(form))...).Body.String()
	for _, want := range []string{"Answer saved", "Use the documented reading.", `id="decisions"`, "Return to inbox"} {
		if !strings.Contains(body, want) {
			t.Errorf("result lacks %q", want)
		}
	}
	if strings.Contains(body, `action="/act/answer"`) || strings.Contains(body, `http-equiv="refresh"`) {
		t.Fatal("answered task still offers answer or refreshes")
	}
}

func TestTaskActionsApprovalPendingAndResolved(t *testing.T) {
	t.Parallel()
	c, run := heldRig(t, "judge HOLD")
	taskActionEvents(t, c, run.Task)
	sess, form := homeSignIn(c)
	target := taskActionURL(c, run.Task)
	f := approvalForm(t, homeGet(c, target, formCookie(form)).Body.String())
	if f.Get("head") != run.JudgeHead || f.Get("round") != fmt.Sprint(run.Round) || f.Get("hold_ask") == "" {
		t.Fatalf("unbound task approval: %v", f)
	}
	w := c.post("/act/approve", f, sess)
	if w.Code != 303 || w.Header().Get("Location") != target+"&view=investigate#decisions" {
		t.Fatalf("approval lost context: %d %q", w.Code, w.Header().Get("Location"))
	}
	body := homeGet(c, target, formCookie(form)).Body.String()
	if !strings.Contains(body, "Saved — waiting for runner") || strings.Contains(body, `action="/act/approve"`) {
		t.Fatal("approval is not visibly pending")
	}
	run.State = Merged
	putRuns(t, c.sq, run)
	body = homeGet(c, target, formCookie(form)).Body.String()
	if !strings.Contains(body, "Resolved — merged") {
		t.Fatal("merged outcome is not shown")
	}
}

func TestTaskActionsStaleApprovalAndConfirmKeepContext(t *testing.T) {
	t.Parallel()
	for _, hold := range []string{"judge HOLD", "T3 hard limits: guard path"} {
		t.Run(hold, func(t *testing.T) {
			c, run := heldRig(t, hold)
			taskActionEvents(t, c, run.Task)
			sess, form := homeSignIn(c)
			target := taskActionURL(c, run.Task)
			f := approvalForm(t, homeGet(c, target, formCookie(form)).Body.String())
			if strings.HasPrefix(hold, "T3") {
				first := c.post("/act/approve", f, sess)
				if first.Code != 200 || !strings.Contains(first.Body.String(), `href="`+html.EscapeString(target+"&view=investigate#decisions")+`"`) {
					t.Fatal("confirm lost task return")
				}
				f = approvalForm(t, first.Body.String())
			}
			supersedeHead(t, c, run, strings.Repeat("b", 40))
			w := c.post("/act/approve", f, sess)
			if w.Code != http.StatusConflict {
				t.Fatalf("stale task approval got %d", w.Code)
			}
			a := openAsk(t, c.sq)
			if a.Status != "open" {
				t.Fatal("stale approval changed question")
			}
			if !strings.Contains(w.Body.String(), html.EscapeString(target+"&view=investigate#decisions")) {
				t.Fatal("stale recovery lost task")
			}
			fresh := approvalForm(t, w.Body.String())
			if next := c.post("/act/approve", fresh, sess); next.Code != 303 || next.Header().Get("Location") != target+"&view=investigate#decisions" {
				t.Fatalf("fresh confirmation failed: %d %q", next.Code, next.Header().Get("Location"))
			}
		})
	}
}

func TestTaskActionsSignedOutAndForeignStayReadOnly(t *testing.T) {
	c, run := heldRig(t, "judge HOLD")
	taskActionEvents(t, c, run.Task)
	_, form := homeSignIn(c)
	local := taskActionURL(c, run.Task)
	for _, cookies := range [][]*http.Cookie{nil, {formCookie("forged")}} {
		body := homeGet(c, local, cookies...).Body.String()
		if strings.Contains(body, `action="/act/`) || !strings.Contains(body, "Sign in on this factory") {
			t.Fatal("signed-out task is not truthfully read-only")
		}
	}
	at := time.Now().UTC().Format(time.RFC3339)
	e := ev(at, "task.dispatched", run.Task, "G-001", "www", "", "", nil)
	e.Machine = "other-factory"
	writeEvents(t, filepath.Join(c.r.Env.ObsDir(), "other-factory", "events.jsonl"), e)
	body := homeGet(c, "/task?k=other-factory%2F"+run.Task, formCookie(form)).Body.String()
	if strings.Contains(body, `action="/act/`) || strings.Contains(body, "Approve merge") || !strings.Contains(body, "Decisions belong to the origin factory") {
		t.Fatal("foreign task implies local write rights")
	}
}

func TestTaskActionsGuardAndReturnValidation(t *testing.T) {
	c := newConsoleRig(t)
	taskActionEvents(t, c, "T-1")
	id, _, err := c.sq.AddAsk(Ask{Task: "T-1", Question: "Which path?", AskedBy: "planner"})
	if err != nil {
		t.Fatal(err)
	}
	sess, form := homeSignIn(c)
	target := taskActionURL(c, "T-1")
	f := taskAnswerForm(t, homeGet(c, target, formCookie(form)).Body.String())
	f.Set("answer", "Use path A.")
	for _, tc := range []struct {
		session, csrf, origin string
		code                  int
	}{{"", f.Get("csrf"), consoleOrigin, 401}, {sess, "bad", consoleOrigin, 403}, {sess, f.Get("csrf"), "https://other.invalid", 403}} {
		copy := url.Values{}
		for key, values := range f {
			copy[key] = append([]string(nil), values...)
		}
		copy.Set("csrf", tc.csrf)
		w := c.do("POST", "/act/answer", copy, tc.session, map[string]string{"Origin": tc.origin})
		if w.Code != tc.code {
			t.Errorf("guard got %d want %d", w.Code, tc.code)
		}
	}
	a, _ := c.sq.Ask(id)
	if a.Status != "open" {
		t.Fatal("guard rejection wrote answer")
	}
	for _, back := range []string{"https://other.invalid/task?k=x", "//other.invalid/task?k=x", "/task?k=other-factory%2FT-1", taskActionURL(c, "T-2"), "/settings/limits", "/task?k=" + url.QueryEscape(c.r.Machine()+"/T-1") + "&k=other%2FT-1"} {
		f.Set("back", back)
		f.Set("answer", "") // exercise real handler without closing the question
		w := c.post("/act/answer", f, sess)
		if w.Header().Get("Location") != "/" {
			t.Errorf("unrelated return accepted: %q -> %q", back, w.Header().Get("Location"))
		}
	}
}

func TestTaskActionsOldRoundCannotApproveNewQuestion(t *testing.T) {
	c, run := heldRig(t, "judge HOLD")
	taskActionEvents(t, c, run.Task)
	sess, form := homeSignIn(c)
	target := taskActionURL(c, run.Task)
	f := approvalForm(t, homeGet(c, target, formCookie(form)).Body.String())
	old := openAsk(t, c.sq)
	if err := c.sq.CloseAsk(old.ID, "withdrawn", "superseded", "owner"); err != nil {
		t.Fatal(err)
	}
	run.Round++
	putRuns(t, c.sq, run)
	c.r.fileHeldAsk(c.sq, run, run.MergeHold)
	next := openAsk(t, c.sq)
	w := c.post("/act/approve", f, sess)
	if w.Code != http.StatusConflict {
		t.Fatalf("old round accepted: %d", w.Code)
	}
	current, _ := c.sq.Ask(next.ID)
	if current.Status != "open" {
		t.Fatalf("old round changed current question: %+v", current)
	}
	fresh := approvalForm(t, w.Body.String())
	if fresh.Get("hold_ask") != fmt.Sprint(next.ID) || fresh.Get("round") != fmt.Sprint(run.Round) {
		t.Fatalf("recovery is not bound to current question: %v", fresh)
	}
	if w := c.post("/act/approve", fresh, sess); w.Code != 303 {
		t.Fatalf("fresh current round refused: %d", w.Code)
	}
}

func TestTaskActionsReleaseConfirmReturnsToTask(t *testing.T) {
	c := newConsoleRig(t)
	taskActionEvents(t, c, "T-1")
	id, _, err := c.sq.AddAsk(Ask{Task: "T-1", Question: "May I release build 41?", AskedBy: "planner"})
	if err != nil {
		t.Fatal(err)
	}
	sess, form := homeSignIn(c)
	target := taskActionURL(c, "T-1")
	f := taskAnswerForm(t, homeGet(c, target, formCookie(form)).Body.String())
	f.Set("answer", "Proceed with the release.")
	w := c.post("/act/answer", f, sess)
	if w.Code != 200 {
		t.Fatalf("release confirm: %d", w.Code)
	}
	f = confirmFields(t, w.Body.String(), "/act/answer")
	if f.Get("back") != target+"&view=investigate#decisions" {
		t.Fatalf("release confirm lost context: %v", f)
	}
	a, _ := c.sq.Ask(id)
	if a.Status != "open" {
		t.Fatal("first step wrote release answer")
	}
	f.Set("words", "release build 41")
	w = c.post("/act/answer", f, sess)
	if w.Code != 303 || w.Header().Get("Location") != target+"&view=investigate#decisions" {
		t.Fatalf("release return: %d %q", w.Code, w.Header().Get("Location"))
	}
	a, _ = c.sq.Ask(id)
	if a.Status != "answered" || !strings.Contains(a.Answer, "release build 41") {
		t.Fatalf("release decision not recorded: %+v", a)
	}
}

func TestTaskActionsWithheldQuestionOffersNoApproval(t *testing.T) {
	c, run := heldRig(t, "judge HOLD")
	taskActionEvents(t, c, run.Task)
	if err := c.sq.SetFactoryCfg("scrub_terms_file", filepath.Join(t.TempDir(), "missing-terms")); err != nil {
		t.Fatal(err)
	}
	_, form := homeSignIn(c)
	body := homeGet(c, taskActionURL(c, run.Task), formCookie(form)).Body.String()
	if !strings.Contains(body, termsWithheld) || strings.Contains(body, `action="/act/approve"`) || strings.Contains(body, `action="/act/answer"`) {
		t.Fatal("withheld question must be readable before answering or approving")
	}
}

func TestTaskActionsConfirmKeepsQuestionRedacted(t *testing.T) {
	c, run := heldRig(t, "T3 hard limits: Acme Corp guard path")
	taskActionEvents(t, c, run.Task)
	terms := filepath.Join(t.TempDir(), "terms.txt")
	if err := os.WriteFile(terms, []byte("Acme Corp\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := c.sq.SetFactoryCfg("scrub_terms_file", terms); err != nil {
		t.Fatal(err)
	}
	sess, form := homeSignIn(c)
	target := taskActionURL(c, run.Task)
	body := homeGet(c, target, formCookie(form)).Body.String()
	f := approvalForm(t, body)
	w := c.post("/act/approve", f, sess)
	if w.Code != 200 || strings.Contains(w.Body.String(), "Acme Corp") || !strings.Contains(w.Body.String(), "[redacted]") {
		t.Fatal("task confirmation revealed redacted question context")
	}
}

// A decision lands back on the view it was taken from, with its flash: the
// default Investigate view keeps its selected step, the history keeps history.
func TestTaskActionsReturnToTheViewTheyCameFrom(t *testing.T) {
	c := newConsoleRig(t)
	taskActionEvents(t, c, "T-1")
	sess, form := homeSignIn(c)
	target := taskActionURL(c, "T-1")
	answer := func(view, back string) string {
		t.Helper()
		if _, _, err := c.sq.AddAsk(Ask{Task: "T-1", Project: "www", Question: "Which reading for " + view + "?", AskedBy: "planner"}); err != nil {
			t.Fatal(err)
		}
		page := homeGet(c, back, formCookie(form)).Body.String()
		if view == "investigate" && (!strings.Contains(page, `class="investigation-layout"`) || strings.Index(page, `id="decisions"`) > strings.Index(page, `class="investigation-layout"`)) {
			t.Fatal("an open decision must sit above the investigation, where the owner can act")
		}
		f := taskAnswerForm(t, page)
		f.Set("answer", "Answered from "+view+".")
		w := c.post("/act/answer", f, sess)
		if w.Code != 303 || w.Header().Get("Location") != f.Get("back") {
			t.Fatalf("%s: answer returned %d %q, form back %q", view, w.Code, w.Header().Get("Location"), f.Get("back"))
		}
		body := homeGet(c, strings.Split(w.Header().Get("Location"), "#")[0], append(w.Result().Cookies(), formCookie(form))...).Body.String()
		if !strings.Contains(body, `<p class="flash ok" role="status">`) || !strings.Contains(body, "Answered from "+view+".") {
			t.Fatalf("%s: no flash after the answer", view)
		}
		return w.Header().Get("Location")
	}

	inv := homeGet(c, target, formCookie(form)).Body.String()
	if !strings.Contains(inv, `<section class="investigation" aria-label="Task investigation">`) || !strings.Contains(inv, `id="decisions"`) {
		t.Fatal("the default task view must be Investigate with the decisions in it")
	}
	if strings.Index(inv, `id="decisions"`) < strings.Index(inv, `class="investigation-layout"`) {
		t.Fatal("with nothing to decide, the decisions record sits below the investigation")
	}
	step := regexp.MustCompile(`step=([0-9a-f]{24})`).FindStringSubmatch(inv)
	if step == nil {
		t.Fatal("no recorded step to select")
	}
	got := answer("investigate", target+"&view=investigate&step="+step[1])
	if want := target + "&step=" + step[1] + "&view=investigate#decisions"; got != want {
		t.Fatalf("Investigate return %q, want %q", got, want)
	}
	if body := homeGet(c, strings.Split(got, "#")[0], formCookie(form)).Body.String(); !strings.Contains(body, `aria-current="true"`) || !strings.Contains(body, `class="investigation"`) {
		t.Fatal("the return lost Investigate or its selected step")
	}

	got = answer("history", target+"&view=history")
	if want := target + "&view=history#decisions"; got != want {
		t.Fatalf("history return %q, want %q", got, want)
	}

	if _, _, err := c.sq.AddAsk(Ask{Task: "T-1", Project: "www", Question: "Tampered?", AskedBy: "planner"}); err != nil {
		t.Fatal(err)
	}
	f := taskAnswerForm(t, homeGet(c, target, formCookie(form)).Body.String())
	f.Set("back", target+"&view=elsewhere&step=../x")
	f.Set("answer", "Answered.")
	if w := c.post("/act/answer", f, sess); w.Header().Get("Location") != target+"&view=investigate#decisions" {
		t.Fatalf("an unknown view or step must not pass through: %q", w.Header().Get("Location"))
	}
}

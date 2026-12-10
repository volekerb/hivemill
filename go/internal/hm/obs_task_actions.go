package hm

import (
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// TaskActions reads decisions from the owning factory's question store. Event
// history remains evidence; it never grants permission to answer a pulled task.
type TaskActions struct {
	Signed, FlashBad                      bool
	CSRF, Back, Inbox, Flash, Unavailable string
	Open, Recent                          []TaskDecision
}

type TaskDecision struct {
	InboxRow
	Answer, Status, Outcome, Answered string
	Primary                           bool
}

func (s *obsServer) taskActions(w http.ResponseWriter, req *http.Request, p *obsPage) {
	d := &TaskActions{Back: taskBack(p.Task.Key, req.URL.Query()), Inbox: p.Q("/") + "#inbox"}
	p.Decisions = d
	if p.Foreign {
		d.Unavailable = "Decisions belong to the origin factory. This copy shows recorded activity and cannot answer or approve that factory's task."
		return
	}
	sq, err := s.r.sq()
	if err != nil {
		d.Unavailable = "Decisions could not be read. Reload this task to try again."
		return
	}
	rows, err := sq.db.Query(`SELECT `+askCols+` FROM hm_asks WHERE task=? AND (status='open' OR id IN (SELECT id FROM hm_asks WHERE task=? AND status!='open' ORDER BY id DESC LIMIT 5)) ORDER BY CASE WHEN status='open' THEN 0 ELSE 1 END, id DESC`, p.Task.Task, p.Task.Task)
	if err != nil {
		d.Unavailable = "Decisions could not be read. Reload this task to try again."
		return
	}
	var asks []Ask
	for rows.Next() {
		a, err := scanAsk(rows)
		if err != nil {
			rows.Close()
			d.Unavailable = "Decisions could not be read. Reload this task to try again."
			return
		}
		asks = append(asks, *a)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		d.Unavailable = "Decisions could not be read. Reload this task to try again."
		return
	}
	if tok := formTokenOf(req); tok != "" && validForm(s.consoleDir(), tok, s.now()) {
		d.Signed, d.CSRF = true, tok
	}
	rd := s.redactor()
	run, _ := s.r.Store.Run(p.Task.Task)
	for _, a := range asks {
		row := TaskDecision{InboxRow: InboxRow{NeedRow: NeedRow{Ask: a.ID}, Text: rd.text(a.Question), Open: a.Status == "open", Release: releaseOf(a.Question)}, Answer: rd.text(a.Answer), Answered: a.Answered}
		if rd.mode == redactWithheld {
			row.Text, row.Answer = termsWithheld, ""
			row.Open = false
		}
		if run != nil && a.Ref == heldRef(run) && heldForOwner(run) && a.Status == "open" {
			row.Held, row.Run, row.T3 = true, run.Task, strings.HasPrefix(run.MergeHold, "T3 hard limits")
			row.HoldAsk, row.Head, row.Round = a.ID, run.JudgeHead, run.Round
			row.Approve, row.NoApprove = s.heldApproval(run)
			if rd.mode == redactWithheld {
				row.Approve = false
				row.NoApprove = "Read the question before approving: fix scrub_terms_file and reload."
			}
		}
		switch a.Status {
		case "open":
			row.Status = "Needs your decision"
			row.Primary = len(d.Open) == 0
			d.Open = append(d.Open, row)
		case "answered":
			row.Status, row.Outcome = taskDecisionOutcome(a, run)
			if len(d.Recent) < 5 {
				d.Recent = append(d.Recent, row)
			}
		case "withdrawn":
			row.Status, row.Outcome = "Withdrawn", "This question no longer needs an answer."
			if len(d.Recent) < 5 {
				d.Recent = append(d.Recent, row)
			}
		}
	}
	if c, err := req.Cookie(homeFlashCookie); err == nil && s.taskFlashMatches(c.Value, p.Task.Task, sq) {
		d.Flash, d.FlashBad = flashText(c.Value)
		http.SetCookie(w, &http.Cookie{Name: homeFlashCookie, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: req.TLS != nil})
	}
}

func taskDecisionOutcome(a Ask, run *Run) (string, string) {
	if strings.HasPrefix(a.Ref, "superseded:") {
		return "Saved — superseded", "The hold changed after this answer. Review the current question before approving again."
	}
	if strings.HasPrefix(a.Ref, "held:") && approves(a.Answer) {
		// an approval carried over a main merge names the head it carried to (approveHeld, CarryApproval)
		if run != nil && a.Ref == heldRef(run) && a.ApprovedHead != "" && a.ApprovedHead == run.JudgeHead {
			switch run.State {
			case Merged:
				return "Resolved — merged", "The runner recorded this task as merged."
			case Merging:
				return "Accepted — merge in progress", "The runner is processing this approval. Reload this task to check the outcome."
			case Held:
				return "Saved — waiting for runner", "Approval is recorded for the judged head. The runner must recheck the PR before merging. Reload this task to check the outcome."
			}
		}
		return "Answer saved — review current state", "This answer does not establish an approval for the current hold."
	}
	return "Answer saved", "The answer is on record. Its effect is not confirmed by the question record; check this task's activity for progress."
}

func (s *obsServer) taskFlashMatches(flash, task string, sq *SQLite) bool {
	if !flashRe.MatchString(flash) {
		return false
	}
	parts := strings.Split(flash, ".")
	if len(parts) < 2 {
		return false
	}
	switch parts[0] {
	case "approved", "kept", "noapprove":
		return parts[1] == task
	default:
		id, _ := strconv.ParseInt(parts[1], 10, 64)
		a, err := sq.Ask(id)
		return err == nil && a != nil && a.Task == task
	}
}

// actionBack preserves Home's return behavior and allows only the task that the
// action actually addresses. It never trusts a posted task on an answer action.
func (s *obsServer) actionBack(req *http.Request) string {
	back := safeBack(req.PostForm.Get("back"))
	if back == "/" || strings.HasPrefix(back, "/?") || strings.HasPrefix(back, "/now") {
		return back
	}
	u, err := url.Parse(back)
	if err != nil || u.Path != "/task" || len(u.Query()["k"]) != 1 {
		return "/"
	}
	task := strings.TrimSpace(req.PostForm.Get("task"))
	if req.URL.Path == "/act/answer" {
		sq, err := s.r.sq()
		if err != nil {
			return "/"
		}
		id, _ := strconv.ParseInt(req.PostForm.Get("id"), 10, 64)
		a, err := sq.Ask(id)
		if err != nil || a == nil {
			return "/"
		}
		task = a.Task
	}
	if task == "" || u.Query().Get("k") != s.r.Machine()+"/"+task {
		return "/"
	}
	return taskBack(s.r.Machine()+"/"+task, u.Query())
}

var investigationStepRe = regexp.MustCompile(`^[0-9a-f]{24}$`)

// taskBack is where a decision on a task returns: the view it was taken from
// (Investigate keeps its selected step) with the decisions in view. Only the
// known view names and a well-formed step ID are carried over.
func taskBack(key string, from url.Values) string {
	v := url.Values{"k": {key}}
	switch from.Get("view") {
	case "history":
		v.Set("view", "history")
	default:
		v.Set("view", "investigate")
		if step := from.Get("step"); investigationStepRe.MatchString(step) {
			v.Set("step", step)
		}
	}
	return "/task?" + v.Encode() + "#decisions"
}

// The existing confirm page keeps the task named and its evidence one link away.
func (s *obsServer) taskConfirmContext(p *obsPage, req *http.Request, c *HomeConfirm) {
	back := s.actionBack(req)
	if !strings.HasPrefix(back, "/task?") {
		return
	}
	rd := s.redactor()
	c.Question, c.What = rd.text(c.Question), rd.text(c.What)
	if rd.mode == redactWithheld {
		c.Question, c.What = termsWithheld, "Read the question before confirming this decision."
		c.Stale = true
	}
	p.Section, p.Title = "tasks", "Review decision · "+c.Task
	p.Crumbs = []crumb{{"Tasks", "/tasks"}, {c.Task, back}, {"Review decision", ""}}
}

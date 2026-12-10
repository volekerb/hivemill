package hm

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The Tasks and Goals pages (obs_tasks.go, obs_goals.go) on the summary fixture: T-1 has an open question, T-2 is in
// CI, T-3 waits to merge, T-4 is held for the owner, T-5 failed. Every id and name is made up.

func workGet(t *testing.T, r *Runner, target string, now time.Time) (int, string, string) {
	t.Helper()
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	h.(*obsServer).now = func() time.Time { return now }
	req := httptest.NewRequest("GET", target, nil)
	req.Host = "127.0.0.1:7461"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w.Code, w.Body.String(), w.Header().Get("Location")
}

// workRunner is the summary fixture with goal G-1 in the DB: two success criteria, the first named by a done task.
func workRunner(t *testing.T) (*Runner, time.Time) {
	t.Helper()
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	r, s := summaryRunnerAt(t, now)
	for _, q := range []string{
		`ALTER TABLE goals ADD COLUMN intent TEXT`, // the test schema predates it; the factory's own has it
		`INSERT OR IGNORE INTO projects(id,name,created) VALUES('www','www','2026-01-01T00:00:00Z')`,
		`INSERT INTO goals(id,project_id,title,intent,success_criteria,status,priority,created,updated) VALUES('G-1','www','Sign-in page',
			'People sign in with a passkey.` + "\n\n" + `No passwords are stored.','1. A passkey signs in` + "\n" + `2. The docs say how','active',1,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
		`INSERT INTO tasks(id,goal_id,title,spec,status,created,updated) VALUES('T-3','G-1','[SC1] Passkey form','s','done','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
		`INSERT INTO tasks(id,goal_id,title,spec,status,created,updated) VALUES('T-9','G-1','Write the sign-in docs','s','blocked','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return r, now
}

func checkShell(t *testing.T, body, current string) {
	t.Helper()
	if n := strings.Count(body, `aria-current="page"`); n != 1 {
		t.Fatalf("aria-current=page %d times", n)
	}
	if !strings.Contains(body, `class="on" aria-current="page">`+current+`</a>`) {
		t.Fatalf("%s is not the current nav entry", current)
	}
	for _, bad := range []string{"<script", "style=", "Goal (none)"} {
		if strings.Contains(body, bad) {
			t.Fatalf("page has %q", bad)
		}
	}
}

func TestTasksPageGroupsByStateAndLinksTheTrace(t *testing.T) {
	r, now := workRunner(t)
	code, body, _ := workGet(t, r, "/tasks?sort=id", now)
	if code != 200 {
		t.Fatalf("GET /tasks: %d", code)
	}
	checkShell(t, body, "Tasks")
	for _, want := range []string{`<h1>Tasks</h1>`, `scope="rowgroup" colspan="12">Waiting on you`, `scope="rowgroup" colspan="12">In CI`,
		`scope="rowgroup" colspan="12">To merge`, `scope="rowgroup" colspan="12">Failed`, `scope="rowgroup" colspan="12">Queued`,
		`href="/task?k=box-a%2FT-4"`, "tier T3 is above T2; the owner merges", "a question waits for you", "<code>T-9</code>",
		`aria-sort="ascending"><a href="/tasks?dir=desc&amp;sort=id">ID`, `role="region" aria-label="tasks"`,
		`<label for="tk-q">Search</label>`, `<label for="tk-goal">Goal</label>`,
		`href="/task?k=box-a%2FT-4&amp;view=history#steps">Prompts &amp; actions</a> · <a href="/task?k=box-a%2FT-4&amp;view=investigate">Investigate</a>`,
		`<a href="/tasks?view=investigate">Investigate</a>`} {
		if !strings.Contains(body, want) {
			t.Fatalf("/tasks lacks %q:\n%s", want, body)
		}
	}
	if strings.Index(body, ">Waiting on you <span") > strings.Index(body, ">Failed <span") {
		t.Fatal("what waits for the owner comes before the record")
	}
}

// /tasks?view=investigate is the Investigate entry without a task: every started row opens its investigate view, and
// filters, sorting and search keep the mode.
func TestTasksInvestigateModeLinksEveryRow(t *testing.T) {
	t.Parallel()
	r, now := workRunner(t)
	code, body, _ := workGet(t, r, "/tasks?view=investigate&sort=id", now)
	if code != 200 {
		t.Fatalf("GET /tasks?view=investigate: %d", code)
	}
	checkShell(t, body, "Investigate")
	for _, want := range []string{`<h1>Investigate</h1>`, "Pick a task to investigate its run",
		`<a href="/task?k=box-a%2FT-4&amp;view=investigate">T-4</a>`, `href="/task?k=box-a%2FT-4&amp;view=history#steps">Prompts &amp; actions</a>`,
		`href="/tasks?sort=id&amp;status=failed&amp;view=investigate"`, `<input type="hidden" name="view" value="investigate">`,
		`aria-sort="ascending"><a href="/tasks?dir=desc&amp;sort=id&amp;view=investigate">ID`, "<code>T-9</code>"} {
		if !strings.Contains(body, want) {
			t.Fatalf("/tasks?view=investigate lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, `<a href="/task?k=box-a%2FT-4">T-4</a>`) || strings.Contains(body, `class="on" aria-current="page">Tasks</a>`) {
		t.Fatal("in investigate mode a row's id opens Investigate and only Investigate is current")
	}
	_, body, _ = workGet(t, r, "/tasks?view=investigate&g=G-none", now)
	if !strings.Contains(body, `<a href="/tasks?view=investigate">Clear the filters</a>`) {
		t.Fatal("clearing the filters keeps investigate mode")
	}
}

func TestTasksPageFiltersAndSortsThroughLinks(t *testing.T) {
	t.Parallel()
	r, now := workRunner(t)
	_, body, _ := workGet(t, r, "/tasks?status=failed", now)
	if !strings.Contains(body, `href="/task?k=box-a%2FT-5"`) || strings.Contains(body, `href="/task?k=box-a%2FT-3"`) {
		t.Fatalf("status=failed:\n%s", body)
	}
	if !strings.Contains(body, `href="/tasks?status=failed" aria-current="true">Failed 1</a>`) {
		t.Fatalf("the failed chip is current:\n%s", body)
	}
	if !strings.Contains(body, `<a href="/tasks?theme=dark&amp;status=failed">dark</a>`) && !strings.Contains(body, `status=failed&amp;theme=dark`) {
		t.Fatalf("the theme switch keeps the filter:\n%s", body)
	}
	_, body, _ = workGet(t, r, "/tasks?sort=id&dir=asc", now)
	if !strings.Contains(body, `aria-sort="ascending"><a href="/tasks?dir=desc&amp;sort=id">ID`) {
		t.Fatalf("the sorted head flips:\n%s", body)
	}
	_, body, _ = workGet(t, r, "/tasks?q=t-4", now)
	if !strings.Contains(body, `href="/task?k=box-a%2FT-4"`) || strings.Contains(body, `href="/task?k=box-a%2FT-5"`) {
		t.Fatalf("search:\n%s", body)
	}
	_, body, _ = workGet(t, r, "/tasks?g=G-none", now)
	if !strings.Contains(body, "No task matches these filters") || !strings.Contains(body, `<a href="/tasks">Clear the filters</a>`) {
		t.Fatalf("no match:\n%s", body)
	}
	_, body, _ = workGet(t, r, "/tasks?machine=box-z", now)
	if strings.Contains(body, "<code>T-9</code>") {
		t.Fatal("a queued task has no machine: a machine filter leaves it out")
	}
}

func TestTasksPageShowsFiftyAtATime(t *testing.T) {
	t.Parallel()
	r, now := workRunner(t)
	var evs []Event
	for i := 0; i < 60; i++ {
		evs = append(evs, ev(now.Add(-time.Duration(i+1)*time.Hour).Format(time.RFC3339), "task.dispatched", fmt.Sprintf("T-%d", 100+i), "G-2", "www", "", "", nil))
	}
	writeEvents(t, r.Log.Path, evs...)
	_, body, _ := workGet(t, r, "/tasks", now)
	if !strings.Contains(body, "50 of 66 tasks shown.") || !strings.Contains(body, `limit=100`) || !strings.Contains(body, "Show 16 more") {
		t.Fatalf("paging:\n%s", body)
	}
	_, body, _ = workGet(t, r, "/tasks?limit=100", now)
	if !strings.Contains(body, "66 of 66 tasks shown.") || strings.Contains(body, "more</a>") {
		t.Fatal("limit=100 shows every task")
	}
}

func TestTaskRowsSortUnknownLast(t *testing.T) {
	rows := []TaskRow{{Task: "T-1", Key: "a/T-1"}, {Task: "T-2", Key: "a/T-2", Sessions: 1, USD: 2}, {Task: "T-3", Key: "a/T-3", Sessions: 1, USD: 5}}
	for _, desc := range []bool{false, true} {
		sortTaskRows(rows, "cost", desc)
		if rows[2].Task != "T-1" {
			t.Fatalf("desc=%v: a task without a session sorts last: %+v", desc, rows)
		}
	}
	if rows[0].Task != "T-3" {
		t.Fatalf("desc: %+v", rows)
	}
	sortTaskRows(rows, "id", false)
	if rows[0].Task != "T-1" || rows[2].Task != "T-3" {
		t.Fatalf("id: %+v", rows)
	}
}

func TestWorkPagesEmptyStatesNameTheNextStep(t *testing.T) {
	t.Parallel()
	r, _ := testRunner(t, "")
	r.Log.Machine = "box-a"
	now := time.Now()
	_, body, _ := workGet(t, r, "/tasks", now)
	if !strings.Contains(body, "No task yet") || !strings.Contains(body, "Open setup guide") {
		t.Fatalf("empty /tasks:\n%s", body)
	}
	_, body, _ = workGet(t, r, "/goals", now)
	checkShell(t, body, "Goals")
	if strings.Contains(body, `class="empty-box"><b>No goal yet`) == strings.Contains(body, `<h2 id="goals-open">`) {
		t.Fatalf("the goals page shows its goals or the empty box:\n%s", body)
	}
}

func TestGoalsPageListsProgressAndWhatWaits(t *testing.T) {
	t.Parallel()
	r, now := workRunner(t)
	code, body, _ := workGet(t, r, "/goals", now)
	if code != 200 {
		t.Fatalf("GET /goals: %d", code)
	}
	checkShell(t, body, "Goals")
	for _, want := range []string{`<h1>Goals</h1>`, `<a href="/goal?g=G-1">G-1</a>`, "Sign-in page", `<span class="chip">P1</span>`,
		`<progress max="6" value="0" aria-hidden="true"></progress>0 of 6 merged`, "1 of 2 met", `<i class="dot"></i>Needs you 2</span>`,
		`href="/goals?show=needs"`, `<h2 id="goals-open">Open goals</h2>`} {
		if !strings.Contains(body, want) {
			t.Fatalf("/goals lacks %q:\n%s", want, body)
		}
	}
	_, body, _ = workGet(t, r, "/goals?show=done", now)
	if strings.Contains(body, `<h2 id="goals-open">`) || !strings.Contains(body, "No goal is done yet") {
		t.Fatalf("show=done:\n%s", body)
	}
}

func TestGoalPageAnswersStateBlockersAndTasks(t *testing.T) {
	t.Parallel()
	r, now := workRunner(t)
	code, _, loc := workGet(t, r, "/goal?theme=dark", now)
	if code != 303 || loc != "/goals?theme=dark" {
		t.Fatalf("/goal without g: %d %q", code, loc)
	}
	code, body, _ := workGet(t, r, "/goal?g=G-404", now)
	if code != 404 || !strings.Contains(body, "no goal G-404") {
		t.Fatalf("unknown goal: %d", code)
	}
	code, body, _ = workGet(t, r, "/goal?g=G-1", now)
	if code != 200 {
		t.Fatalf("GET /goal?g=G-1: %d", code)
	}
	checkShell(t, body, "Goals")
	for _, want := range []string{`<h1>Goal G-1</h1>`, `<a href="/goals">Goals</a>`, `<b class="warn">Waits for you.</b>`,
		"People sign in with a passkey.", "No passwords are stored.", "A passkey signs in", `<span class="chip ok">Met</span>`,
		"tier T3 is above T2; the owner merges", "Ship with the old colours?", "blocked by another task",
		`href="/goal?dir=asc&amp;g=G-1&amp;sort=updated"`, `href="/tasks?g=G-1"`, "box-a (5 tasks)",
		`<a href="/task?k=box-a%2FT-4&amp;view=investigate">Investigate</a>`, `<a href="/tasks?view=investigate">Investigate</a>`} {
		if !strings.Contains(body, want) {
			t.Fatalf("/goal lacks %q:\n%s", want, body)
		}
	}
}

// G-092: the Tasks table area and the goal page's bare sections are cards, and a run that blocks a goal links to its
// Investigate view.
func TestWorkPagesUseCardsAndBlockersLinkInvestigate(t *testing.T) {
	t.Parallel()
	r, now := workRunner(t)
	_, body, _ := workGet(t, r, "/tasks", now)
	if !strings.Contains(body, `<section class="card" id="task-list" aria-labelledby="task-list-h"><h2 id="task-list-h">Tasks <span class="n">`) {
		t.Error("/tasks: the table area is a card with a head")
	}
	_, body, _ = workGet(t, r, "/tasks?view=investigate", now)
	if !strings.Contains(body, `<h2 id="task-list-h">Runs to investigate <span class="n">`) {
		t.Error("/tasks?view=investigate: the card head names the mode")
	}
	_, body, _ = workGet(t, r, "/goal?g=G-1", now)
	for _, want := range []string{
		`<section class="card" aria-labelledby="goal-intent"><h2 id="goal-intent">Intent</h2>`,
		`<section class="card" aria-labelledby="goal-place"><h2 id="goal-place">Machines and teams</h2>`,
		`tier T3 is above T2; the owner merges<span class="trace-link"><a href="/task?k=box-a%2FT-4&amp;view=investigate">Investigate</a></span></td>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/goal lacks %q", want)
		}
	}
}

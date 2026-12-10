package hm

import (
	"fmt"
	"html"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// A large unstarted queue must not push recent failed and merged runs off page one.
func TestTaskHistoryLatestActivityBeforeQueuedPagination(t *testing.T) {
	t.Parallel()
	r, now := workRunner(t)
	sq, err := r.sq()
	if err != nil {
		t.Fatal(err)
	}
	for i := 100; i < 160; i++ {
		if _, err := sq.db.Exec(`INSERT INTO tasks(id,goal_id,title,spec,status) VALUES(?,'G-1','Queued work','s','todo')`, fmt.Sprintf("T-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	writeEvents(t, r.Log.Path, ev(now.Add(-time.Minute).Format(time.RFC3339), "pr.merged", "T-6", "G-1", "www", "", "", nil))
	_, body, _ := workGet(t, r, "/tasks", now)
	for _, want := range []string{`>Latest activity <span`, `href="/task?k=box-a%2FT-6&amp;view=history#steps">Prompts &amp; actions`, `href="/task?k=box-a%2FT-5&amp;view=history#steps">Prompts &amp; actions`, "Not started", "50 of 67 tasks shown.", `aria-sort="descending"><a href="/tasks?dir=asc&amp;sort=updated">Updated`} {
		if !strings.Contains(body, want) {
			t.Errorf("default task history lacks %q", want)
		}
	}
	if strings.Index(body, `href="/task?k=box-a%2FT-6"`) > strings.Index(body, `href="/task?k=box-a%2FT-1"`) || strings.Index(body, `href="/task?k=box-a%2FT-5"`) > strings.Index(body, `<code>T-100</code>`) {
		t.Error("runs must be in latest activity order ahead of the unstarted queue")
	}
	if strings.Contains(body, `/task?k=box-a%2FT-100`) {
		t.Error("unstarted task has a broken history link")
	}
	_, asc, _ := workGet(t, r, "/tasks?sort=updated&dir=asc&status=merged&theme=dark", now)
	if !strings.Contains(asc, ">Oldest activity <span") || !historyHref(asc, "box-a/T-6", "dark") || historyHref(asc, "box-a/T-5", "dark") {
		t.Error("activity sort must retain direction, status and theme")
	}
}

// Clear links on the work pages lead to the same redacted prompts and tool calls.
func TestTaskHistoryEntryPointsKeepRedaction(t *testing.T) {
	sq, get := redactFixture(t, func(dir string) string {
		p := filepath.Join(dir, "terms.txt")
		if err := os.WriteFile(p, []byte("Acme Corp\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	})
	for _, q := range []string{
		`INSERT INTO goals(id,project_id,title,status) VALUES('G-1','www','Demo history','active')`,
		`INSERT INTO tasks(id,goal_id,title,spec,status) VALUES('T-4','G-1','Portal for Acme Corp','s','in_review')`,
	} {
		if _, err := sq.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/tasks", "/goal?g=G-1", "/"} {
		body := get(path)
		if !strings.Contains(body, `href="/task?k=box-a%2FT-4&amp;view=history#steps">Prompts &amp; actions</a>`) {
			t.Errorf("%s lacks explicit run history link", path)
		}
		if !strings.Contains(body, `href="/task?k=box-a%2FT-4&amp;view=investigate">Investigate</a>`) {
			t.Errorf("%s lacks the Investigate link beside the history link", path)
		}
		if strings.Contains(strings.ToLower(body), "acme") {
			t.Errorf("%s leaks owner term", path)
		}
	}
	task := get("/task?k=box-a%2FT-4&view=history")
	session := get("/session?s=s-task-1")
	for body, nav := range map[string]string{task: "Full history", session: "Tasks"} {
		checkShell(t, body, nav)
		if strings.Contains(strings.ToLower(body), "acme") || !strings.Contains(body, "[redacted]") {
			t.Error("linked history no longer redacts owner terms")
		}
	}
	for _, want := range []string{`id="steps" aria-labelledby="steps-h"><h3 id="steps-h">Prompts &amp; actions</h3>`, `id="sessions" aria-labelledby="sessions-h"><h3 id="sessions-h">Transcripts &amp; tool calls</h3>`, ">Inspect attempt 1 in Investigate</a>", `href="/session?s=s-task-1">Read transcript &amp; tool calls</a>`, `href="/session?s=s-task-1#transcript">Read transcript</a>`, "Show the prompt"} {
		if !strings.Contains(task, want) {
			t.Errorf("task lacks %q", want)
		}
	}
	for _, want := range []string{`id="transcript" aria-labelledby="transcript-h"><h3 id="transcript-h">Transcript</h3>`, `<details class="tool">`, `<h3>Input</h3><pre class="evidence-pre">`, `<h3>Result</h3>`, "echo [redacted]"} {
		if !strings.Contains(session, want) {
			t.Errorf("session lacks %q", want)
		}
	}
}

func TestTaskHistoryHomeWorkingHeldAndQuestionLinks(t *testing.T) {
	srv, _ := staleAgentsFixture(t)
	writeEvents(t, srv.r.Log.Path, ev(time.Now().UTC().Format(time.RFC3339), "session.started", "T-0002", "G-001", "www", "sid-judge", "judge", nil))
	working := machinesGet(t, srv, "/?tab=activity")
	for _, id := range []string{"T-0001", "T-0002"} {
		if !strings.Contains(working, `href="/task?k=box-a%2F`+id+`&amp;view=history#steps">Prompts &amp; actions</a>`) {
			t.Errorf("live %s lacks history link", id)
		}
		if !strings.Contains(working, `&amp;view=history#steps">Prompts &amp; actions</a> · <a href="/task?k=box-a%2F`+id+`&amp;view=investigate">Investigate</a>`) {
			t.Errorf("live %s lacks the Investigate link beside the history link", id)
		}
	}
	r, now := workRunner(t)
	_, home, _ := workGet(t, r, "/", now)
	for _, id := range []string{"T-1", "T-4"} {
		if !strings.Contains(home, `href="/task?k=box-a%2F`+id+`&amp;view=history#steps">Prompts &amp; actions</a>`) {
			t.Errorf("question/held %s lacks history link", id)
		}
		if !strings.Contains(home, `href="/task?k=box-a%2F`+id+`&amp;view=investigate">Investigate</a>`) {
			t.Errorf("question/held %s lacks the Investigate link", id)
		}
	}
	if strings.Contains(home, `<form method="post"`) || strings.Contains(working, `<form method="post"`) {
		t.Error("read-only history links must not add write access")
	}
}

func historyHref(body, key, theme string) bool {
	for _, m := range regexp.MustCompile(`href="([^"]+)"`).FindAllStringSubmatch(body, -1) {
		u, err := url.Parse(html.UnescapeString(m[1]))
		if err == nil && u.Path == "/task" && u.Fragment == "steps" && u.Query().Get("k") == key && u.Query().Get("theme") == theme {
			return true
		}
	}
	return false
}

// "Inspect attempt N in Investigate" opens Investigate with that attempt's first step selected, from the history page
// at either of its URLs. Attempt 2 ends in trouble, so Investigate's default selection is not either link's step.
func TestTaskHistoryAttemptLinkSelectsAttempt(t *testing.T) {
	r, now := workRunner(t)
	at := func(m int) string { return now.Add(time.Duration(m-60) * time.Minute).Format(time.RFC3339) }
	writeEvents(t, r.Log.Path,
		ev(at(0), "task.dispatched", "T-20", "G-1", "www", "", "", nil),
		ev(at(5), "gate.passed", "T-20", "G-1", "www", "", "", nil),
		ev(at(20), "task.dispatched", "T-20", "G-1", "www", "", "", nil),
		ev(at(30), "ci.red", "T-20", "G-1", "www", "", "", nil))
	active := regexp.MustCompile(`aria-current="true"><span class="investigation-step-title[^"]*">([^<]*)</span><span class="note">[^<]* · attempt (\d+)</span>`)
	selected := func(body string) (text, attempt string) {
		if m := active.FindStringSubmatch(body); m != nil {
			return m[1], m[2]
		}
		return "", ""
	}
	for _, page := range []string{"/task?k=box-a%2FT-20&view=history"} {
		_, body, _ := workGet(t, r, page, now)
		for _, n := range []string{"1", "2"} {
			m := regexp.MustCompile(`href="([^"]+)">Inspect attempt ` + n + ` in Investigate</a>`).FindStringSubmatch(body)
			if m == nil {
				t.Fatalf("%s lacks the attempt %s link", page, n)
			}
			u, err := url.Parse(html.UnescapeString(m[1]))
			if err != nil || u.Path != "/task" || u.Query().Get("view") != "investigate" || u.Query().Get("step") == "" || u.Query().Get("k") != "box-a/T-20" {
				t.Fatalf("attempt %s link %q does not name a step in Investigate", n, m[1])
			}
			_, inv, _ := workGet(t, r, u.RequestURI(), now)
			if strings.Contains(inv, "Selected evidence is unavailable") {
				t.Fatalf("attempt %s link selects no recorded step", n)
			}
			if text, got := selected(inv); got != n || !strings.Contains(strings.ToLower(text), "dispatch") {
				t.Errorf("attempt %s link selects %q of attempt %q, want the attempt's first step", n, text, got)
			}
		}
	}
	_, def, _ := workGet(t, r, "/task?k=box-a%2FT-20&view=investigate", now)
	if text, got := selected(def); got != "2" || strings.Contains(strings.ToLower(text), "dispatch") {
		t.Errorf("default selection is %q of attempt %q; it must be attempt 2's trouble, so the links prove their own selection", text, got)
	}
}

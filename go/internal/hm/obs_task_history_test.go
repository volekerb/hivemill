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
	task := get("/task?k=box-a%2FT-4")
	session := get("/session?s=s-task-1")
	for _, body := range []string{task, session} {
		checkShell(t, body, "Tasks")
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

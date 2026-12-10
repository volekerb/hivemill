package hm

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestHomeAttentionPrecedesCompactStatusAndHistory(t *testing.T) {
	c := newConsoleRig(t)
	c.r.Log.Machine = "box-a"
	writeEvents(t, c.r.Log.Path, ev(time.Now().UTC().Format(time.RFC3339), "task.dispatched", "T-77", "G-1", "demo", "", "", nil))
	question := "Which region should the demo deploy use? " + strings.Repeat("The latency numbers differ by market. ", 20) + "QUESTION-CONTEXT-END"
	id, _, err := c.sq.AddAsk(Ask{Task: "T-77", Project: "demo", Question: question, AskedBy: "planner"})
	if err != nil {
		t.Fatal(err)
	}
	_, token := homeSignIn(c)
	body := homeGet(c, "/", formCookie(token)).Body.String()
	start := strings.Index(body, `id="inbox"`)
	tabs := strings.Index(body, `id="home-sections"`)
	work := strings.Index(body, `id="current-work-h"`)
	usage := strings.Index(body, `id="usage-h"`)
	if start < 0 || tabs <= start || work <= tabs || usage <= work {
		t.Errorf("want attention, reachable tabs, compact work, then usage: %d %d %d %d", start, tabs, work, usage)
	}
	for _, duplicate := range []string{`class="lead homelead"`, `<dt>Needs you</dt>`, `<dt>Held</dt>`, `<dt>Spent today</dt>`, `id="shipped-h"`, `id="agents-h"`} {
		if strings.Contains(body, duplicate) {
			t.Errorf("default Home repeats or foregrounds secondary content %q", duplicate)
		}
	}
	if strings.Count(body, `<dt>Planner</dt>`) != 1 || strings.Count(body, `<span class="k">Spent today</span>`) != 1 {
		t.Error("planner and today's spend each need one primary display")
	}
	context := regexp.MustCompile(`(?s)<details class="question-context"><summary>Full question</summary>(.*?)</details>`).FindStringSubmatch(body)
	if len(context) != 2 || !strings.Contains(context[1], "QUESTION-CONTEXT-END") || strings.Contains(body, `<details class="question-context" open`) {
		t.Fatal("long question needs one initially closed disclosure with the complete original text")
	}
	visible := strings.Replace(body, context[0], "", 1)
	if strings.Contains(visible, "QUESTION-CONTEXT-END") || !strings.Contains(visible, "Which region should the demo deploy use?") {
		t.Error("default view should show the question's actual excerpt, not its long context")
	}
	for _, want := range []string{`#steps">Prompts &amp; actions</a>`, `&amp;view=investigate">Investigate</a>`, `<summary class="btn primary">Write an answer</summary>`, fmt.Sprintf(`name="id" value="%d"`, id)} {
		if !strings.Contains(visible, want) {
			t.Errorf("exact evidence and answer action must stay outside the question disclosure: %q", want)
		}
	}
}

func TestHomeReleaseAndHeldApprovalContextStaysVisible(t *testing.T) {
	t.Parallel()
	long := "go/internal/guard/public_text_corpus_test.go: " + strings.Repeat("The deployment has an important constraint. ", 18) + "MATERIAL-CONTEXT-END"
	t.Run("release", func(t *testing.T) {
		c := newConsoleRig(t)
		if _, _, err := c.sq.AddAsk(Ask{Question: "Release build 42? " + long, AskedBy: "planner"}); err != nil {
			t.Fatal(err)
		}
		body := homeGet(c, "/").Body.String()
		if strings.Contains(body, `class="question-context"`) || !strings.Contains(body, "MATERIAL-CONTEXT-END") || !strings.Contains(body, "Release build 42") {
			t.Error("release approval context must not be collapsed into an ordinary-question preview")
		}
	})
	for _, hold := range []string{"judge HOLD: " + long, "T3 hard limits: " + long} {
		t.Run(hold[:5], func(t *testing.T) {
			c, _ := heldRig(t, hold)
			_, token := homeSignIn(c)
			for _, path := range []string{"/", "/?tab=results"} {
				body := homeGet(c, path, formCookie(token)).Body.String()
				if strings.Contains(body, `class="question-context"`) || !strings.Contains(body, hold) || !strings.Contains(body, `action="/act/approve"`) || !strings.Contains(body, `name="hold_ask"`) || !strings.Contains(body, `name="head"`) || !strings.Contains(body, `name="round"`) {
					t.Errorf("%s: held decisions need their full material context and exact hold binding", path)
				}
			}
		})
	}
}

func TestHomeHistoryMovesToResultsWithoutChangingProjectFigures(t *testing.T) {
	_, h := twoProjects(t)
	_, body := obsGet(t, h, "/?project=docs")
	if strings.Contains(body, `id="shipped-h"`) || !strings.Contains(body, `href="/?project=docs&amp;tab=results#home-sections"`) {
		t.Error("shipping history belongs behind the reachable Results tab")
	}
	_, results := obsGet(t, h, "/?project=docs&tab=results")
	if !strings.Contains(results, `<h2 id="shipped-h">Shipped in docs</h2>`) || shippedWeek(t, results) != "1/1" || strings.Contains(results, `id="usage-h"`) {
		t.Error("Results must retain scoped shipping figures without repeating the default usage status")
	}
	_, activity := obsGet(t, h, "/?project=docs&tab=activity")
	if !strings.Contains(activity, `id="agents-h"`) || strings.Contains(activity, `id="shipped-h"`) {
		t.Error("detailed agent sessions belong in Activity")
	}
}

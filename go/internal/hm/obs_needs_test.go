package hm

import (
	"fmt"
	"strings"
	"testing"
)

const testPR = "https://github.com/zz-test/www/pull/7"

func heldAskText(task, why, pr string) string {
	return fmt.Sprintf("%s is held for you: %s. PR %s. Merge it by hand, close it, or answer with what to change. Answer approved to merge it.", task, why, pr)
}

func TestAskTextGivesTaskPRAndReason(t *testing.T) {
	for _, c := range []struct{ text, task, pr, num, why string }{
		{heldAskText("T-12", "tier T3 is above T2", testPR), "T-12", testPR, "7", "tier T3 is above T2"},
		{heldAskText("T-12", "the judge said HOLD. It names two risks", "-"), "T-12", "", "", "the judge said HOLD. It names two risks"},
		{"T-12 is held for you: the gate is blocked. It has no open PR: push that head first. Automatic retries are exhausted.", "T-12", "", "", "the gate is blocked"},
		{"T-30 (see " + testPR + "/files) failed twice. Rewrite the spec?", "T-30", testPR, "7", "T-30 (see PR #7) failed twice. Rewrite the spec?"},
		{"Which region do we deploy to?\n(a) one (b) two.", "", "", "", "Which region do we deploy to? (a) one (b) two"},
		{"Compare " + testPR + " and https://github.com/zz-test/www/pull/8 first", "", "", "", "Compare PR #7 and PR #8 first"},
		{"Not at the start: T-12 waits, see http://github.com/zz-test/www/pull/7 or https://example.org/pull/7", "", "", "", ""},
		{"t-12 and T-12x are not task ids", "", "", "", ""},
	} {
		if got := askTask(c.text); got != c.task {
			t.Errorf("task of %q: %q, want %q", c.text, got, c.task)
		}
		if pr, num := askPR(c.text); pr != c.pr || num != c.num {
			t.Errorf("PR of %q: %q %q, want %q %q", c.text, pr, num, c.pr, c.num)
		}
		if got := askWhy(c.text, false); c.why != "" && got != c.why {
			t.Errorf("reason of %q: %q, want %q", c.text, got, c.why)
		}
	}
	cut := "T-12 is held for you: a long reason goes on and on PR https://github.com/zz-te"
	if got := askWhy(cut, true); got != "a long reason goes on and on" {
		t.Errorf("a cut address is dropped: %q", got)
	}
}

func TestNeedListGroupsFoldsAndCaps(t *testing.T) {
	href := func(key string) string { return "/task?k=" + key }
	acts := []Need{
		{Kind: "question", Act: true, Ask: 3, Task: "T-1", Key: "box-a/T-1", Title: "Runner channel", Project: "www", Text: heldAskText("T-1", "tier T3 is above T2", testPR), PR: testPR, AgeSec: 900},
		{Kind: "question", Act: true, Ask: 4, Project: "app", Text: "Which region?", AgeSec: 600},
		{Kind: "question", Act: true, Ask: 5, Task: "T-9", Text: heldAskText("T-9", "the judge said HOLD", "-"), AgeSec: 300},
		{Kind: "held", Act: true, Task: "T-1", Key: "box-a/T-1", Title: "Runner channel", Project: "www", Text: "tier T3 is above T2", AgeSec: 900},
	}
	l := needList(acts, href)
	if l.Rows != 3 || l.Items != 4 || !l.Answer || len(l.Groups) != 2 || l.Groups[0].Label != "Held runs" || l.Groups[1].N() != 2 {
		t.Fatalf("groups: %+v", l)
	}
	h := l.Groups[0].Rows[0]
	if h.Ask != 3 || h.PR != testPR || h.PRN != "#7" || h.Why != "tier T3 is above T2" || h.TaskHref != "/task?k=box-a/T-1" || !strings.HasPrefix(h.Full, "T-1 is held for you") {
		t.Errorf("a held run carries its question: %+v", h)
	}
	q, lone := l.Groups[1].Rows[0], l.Groups[1].Rows[1]
	if q.Name != "Question about app" || q.Why != "Which region?" || q.Full != "" || q.TaskHref != "" {
		t.Errorf("a plain question: %+v", q)
	}
	if lone.Name != "Held run" || lone.Why != "the judge said HOLD" || lone.Full == "" || lone.PR != "" {
		t.Errorf("a hold question without its run stays a question: %+v", lone)
	}

	long := needRow(Need{Kind: "question", Ask: 6, Text: strings.Repeat("A long question goes on. ", 8) + "Which one?"})
	if long.Full == "" || long.Cut {
		t.Errorf("a question longer than its two lines keeps its whole text within reach: %+v", long)
	}

	var many []Need
	for i := 0; i < 6; i++ {
		many = append(many, Need{Kind: "held", Act: true, Task: fmt.Sprintf("T-%d", 100+i), Text: "held"})
	}
	for i := 0; i < 9; i++ {
		many = append(many, Need{Kind: "question", Act: true, Ask: int64(i + 1), Text: "Question text"})
	}
	l = needList(many, href)
	if g := l.Groups; len(g[0].Rows) != 4 || len(g[0].Rest) != 2 || len(g[1].Rows) != 4 || len(g[1].Rest) != 5 || g[0].MoreLabel() != "2 more held runs" || g[1].MoreLabel() != "5 more questions" {
		t.Errorf("fifteen rows show eight: %+v", l)
	}
	if l = needList(many[5:], href); len(l.Groups[0].Rows) != 1 || len(l.Groups[1].Rows) != 7 || l.Groups[1].MoreLabel() != "2 more questions" {
		t.Errorf("one held run leaves seven rows to the questions: %+v", l)
	}
	if l = needList(many[:8], href); len(l.Groups) != 2 || len(l.Groups[0].Rest)+len(l.Groups[1].Rest) != 0 {
		t.Errorf("eight rows all show: %+v", l)
	}
}

// The rows moved from the Overview's "Needs you" tab to Home's inbox: the whole question is in the open now (the
// task asks for the full text visible), so the "Full question" disclosure and the CLI hint are gone.
func TestNeedsTabRows(t *testing.T) {
	t.Parallel()
	r, s := summaryRunner(t)
	if _, err := s.db.Exec(`INSERT INTO tasks(id,goal_id,title,spec,status,acceptance) VALUES('T-4','G-001','Runner channel per project','spec','in_review','1. x. cmd:true => exit 0')`); err != nil {
		t.Fatal(err)
	}
	held, _, err := s.AddAsk(Ask{Project: "www", Task: "T-4", Question: heldAskText("T-4", "tier T3 is above T2; the owner merges", testPR), AskedBy: "runner"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AddAsk(Ask{Project: "www", Question: "T-2 needs a call, see " + testPR + ". Options: (a) wait (b) drop.", AskedBy: "planner"}); err != nil {
		t.Fatal(err)
	}
	sum, raw := getSummary(t, r)
	var got *Need
	for i, n := range sum.NeedsYou {
		if n.Ask == held {
			got = &sum.NeedsYou[i]
		}
	}
	if got == nil || got.Key != "box-a/T-4" || got.Title != "Runner channel per project" || got.PR != testPR || got.Href != fmt.Sprintf("/#ask-%d", held) || !strings.Contains(raw, `"ask":`) {
		t.Fatalf("the summary's question row names its number, task and PR: %+v", got)
	}
	body := pageBody(t, r, "/?theme=dark")
	for _, want := range []string{
		`<a href="/task?k=box-a%2FT-4&amp;theme=dark"><code>T-4</code> Runner channel per project</a><span class="chip warn">Held</span>`,
		`<p class="why">Held: tier T3 is above T2; the owner merges</p>`,
		fmt.Sprintf(`<span>question <code>#%d</code></span>`, held),
		`<p class="qtext">T-4 is held for you: tier T3 is above T2; the owner merges. PR ` + testPR, `<span class="age">held `,
		`<a class="btn" href="` + testPR + `" rel="noreferrer">Open PR #7</a>`,
		`<code>T-2</code> `, `<p class="qtext">T-2 needs a call, see ` + testPR + `. Options: (a) wait (b) drop.</p>`,
		`run <code>hivemill console login</code>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the inbox lacks %q", want)
		}
	}
	if strings.Contains(body, "A question from the factory</span>") || strings.Count(body, "Open PR #7") != 2 {
		t.Error("no row has the generic title, and both rows that name the PR have its button")
	}
}

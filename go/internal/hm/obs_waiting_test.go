package hm

import (
	"fmt"
	"strings"
	"testing"
)

// Home, the header and the board show one owner-waiting total, counted before any display cut.
func TestOwnerWaitingCountAgrees(t *testing.T) {
	r, s, run := landRunner(t, "OPEN", landHead)
	held := func(x *Run) {
		x.State, x.PRURL, x.Head, x.JudgeHead, x.MergeHold = Held, landPR, landHead, landHead, "judge HOLD"
		putRuns(t, s, x)
		if err := r.Log.Emit("run.held", x, Event{Data: map[string]any{"why": x.MergeHold}}); err != nil { // the console reads holds from the ledger
			t.Fatal(err)
		}
	}
	held(run) // one held run with its own question: one item
	r.fileHeldAsk(s, run, "judge HOLD")
	const alone, asks = 3, maxNeeds + 5
	for i := range alone { // held runs with no question
		x := *run
		x.Task = fmt.Sprintf("T-90%02d", i)
		held(&x)
	}
	for i := range asks { // two projects; the second one's questions fall behind the cut
		project := "www"
		if i >= maxNeeds {
			project = "app"
		}
		if _, _, err := s.AddAsk(Ask{Project: project, Question: fmt.Sprintf("Question number %d?", i), AskedBy: "planner"}); err != nil {
			t.Fatal(err)
		}
	}
	const want = 1 + alone + asks

	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	c := &consoleRig{t: t, r: r, sq: s, h: h}
	has := func(page, body, text string) {
		t.Helper()
		if !strings.Contains(body, text) {
			t.Errorf("%s: no %q", page, text)
		}
	}

	home := homeGet(c, "/").Body.String()
	has("Home", home, fmt.Sprintf(`<h2 id="inbox-h">Needs you</h2><span class="n">%d</span>`, want))
	listed := strings.Count(home, `<div class="iact">`)
	if listed == 0 || listed >= want {
		t.Fatalf("Home lists %d of %d: the test needs a cut list", listed, want)
	}
	has("Home", home, fmt.Sprintf("%d more wait for you and are not listed here.", want-listed))

	board := homeGet(c, "/board").Body.String()
	has("header", board, `<i class="dot"></i>`+waitsLine(want)+`</a>`)
	has("board", shellSection(t, board, `<p class="summary">`, "</p>"), waitsLine(want)+".")

	// Under a project the board and Home count that project's items, and the header still counts all of them.
	const app = asks - maxNeeds
	scoped := homeGet(c, "/?project=app").Body.String()
	has("Home ?project=app", scoped, fmt.Sprintf(`<h2 id="inbox-h">Needs you</h2><span class="n">%d</span>`, app))
	if n := strings.Count(scoped, `<div class="iact">`); n != app {
		t.Errorf("Home ?project=app lists %d of its %d", n, app)
	}
	scopedBoard := homeGet(c, "/board?project=app").Body.String()
	has("board ?project=app", shellSection(t, scopedBoard, `<p class="summary">`, "</p>"), waitsLine(app)+".")
	has("header ?project=app", scopedBoard, waitsLine(want)+" in all projects</a>")

	// All factories lists a held run and its question as the one item the total counts.
	pair := []Need{
		{Kind: "question", Task: "T-0001", Key: "a/T-0001", Ask: 1, Act: true, Href: "/#ask-1", PR: landPR, Text: "T-0001 is held for you: judge HOLD"},
		{Kind: "held", Task: "T-0001", Key: "a/T-0001", Act: true, Href: "/task?k=a/T-0001", Text: "owner"},
	}
	hub := BuildHubPage([]HubPeer{{Self: true, Summary: &Summary{API: 1, NeedsYou: pair, NeedsCount: ownerWaiting(pair, "")}}})
	if hub.NeedsCount != 1 || len(hub.Needs) != 1 {
		t.Fatalf("All factories: %d counted, rows %+v", hub.NeedsCount, hub.Needs)
	}
	if n := hub.Needs[0]; n.Kind != "held" || n.Text != pair[1].Text || n.Href != "/#ask-1" || n.PR != landPR {
		t.Errorf("All factories: the folded row lost the run's reason or the question's link or PR: %+v", n)
	}
	// Another machine's run with the same task id is a second item, not the one the question was filed for.
	pair[1].Key = "b/T-0001"
	if n, rows := ownerWaiting(pair, ""), foldHeldAsks(pair); n != 2 || len(rows) != 2 {
		t.Errorf("another machine's T-0001: %d counted, %d rows", n, len(rows))
	}
	// A question with no key has no task in this ledger, so a keyed run is never the one it was filed for.
	pair[0].Key = ""
	if n, rows := ownerWaiting(pair, ""), foldHeldAsks(pair); n != 2 || len(rows) != 2 {
		t.Errorf("a question with no key: %d counted, %d rows", n, len(rows))
	}
}

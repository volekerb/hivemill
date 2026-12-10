package hm

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// step is a trace step at base plus min minutes.
func step(min int, kind, role, summary string) TraceStep {
	base := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)
	return TraceStep{TS: base.Add(time.Duration(min) * time.Minute).Format(time.RFC3339), Kind: kind, Role: role, Summary: summary}
}

func TestTaskPageStateSentence(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	limits := map[string]time.Duration{"ci": 45 * time.Minute, "dispatched": 4 * time.Hour}
	start := []TraceStep{step(0, "task.dispatched", "", "dispatched"), step(1, "session.started", "task", "task session started on box-a")}
	for _, c := range []struct {
		name               string
		steps              []TraceStep
		state, class, more string
	}{
		{"held", append(start[:2:2], step(150, "run.held", "", "held: tier T3 is above T2; the owner merges")),
			"Held for you for 30m.", "warn", "Tier T3 is above T2; the owner merges."},
		{"failed", append(start[:2:2], step(90, "task.failed", "", "failed: stalled: the session stayed idle")),
			"Failed after 1h 30m.", "bad", "Stalled: the session stayed idle."},
		{"running inside its limit", start, "Building for 3h 00m.", "", "The limit is 4h 00m."},
		{"running past its limit", append(start[:2:2], step(60, "gate.passed", "task", "gate passed")),
			"Past the 45m limit.", "bad", "In CI for 2h 00m."},
		{"running past the working limit", append(start[:2:2], step(120, "run.long_working", "", "long in working: 120 minutes, 100% of the 120 minute limit")),
			"Past the 2h 00m limit.", "bad", "Working for 3h 00m."},
		{"merged", append(start[:2:2], step(40, "gate.passed", "task", "gate passed"), step(90, "pr.merged", "", "merged")),
			"Merged after 1h 30m.", "ok", ""},
		{"no step yet", nil, "No step is recorded yet.", "", "Steps appear here once the task is dispatched."},
	} {
		v := runViewLimits(&TraceV1{Trace: Trace{Steps: c.steps}}, now, limits)
		if v.State != c.state || v.StateClass != c.class || v.More != c.more {
			t.Errorf("%s: %q (%s) %q, want %q (%s) %q", c.name, v.State, v.StateClass, v.More, c.state, c.class, c.more)
		}
	}
}

func TestTaskPageGroupsStepsByAttemptNewestFirst(t *testing.T) {
	steps := []TraceStep{
		step(0, "task.dispatched", "", "dispatched"),
		step(1, "session.started", "task", "task session started on box-a"),
		step(30, "gate.passed", "task", "gate passed"),
		step(40, "judge.verdict", "judge", "judge REJECT: the proof is missing"),
		step(60, "task.failed", "", "failed: judge REJECT x2: the proof is missing"),
		step(600, "task.dispatched", "", "dispatched"),
		step(601, "session.started", "task", "task session started on box-a"),
		step(630, "gate.blocked", "task", "gate blocked: 1 cmd exit 1"),
		step(640, "prompt.sent", "task", "prompt sent: resume prompts/T-1/003-resume.txt"),
	}
	now := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC).Add(700 * time.Minute)
	v := runView(&TraceV1{Trace: Trace{Steps: steps}}, now)
	if len(v.Attempts) != 3 {
		t.Fatalf("a dispatch and a resume each start an attempt: %d", len(v.Attempts))
	}
	latest, second, first := v.Attempts[0], v.Attempts[1], v.Attempts[2]
	if latest.N != 3 || !latest.Open || latest.End != "running" || second.Open || first.Open {
		t.Errorf("the latest attempt is first and the only open one: %+v", v.Attempts)
	}
	if first.End != "failed: judge REJECT x2: the proof is missing" || !first.Bad || first.Sec != 3600 || first.Steps != 5 || second.End != "started again" {
		t.Errorf("an earlier attempt says how it ended: %+v", first)
	}
	if !strings.HasSuffix(first.When, " to 10:00") && !strings.Contains(first.When, " to ") {
		t.Errorf("when: %q", first.When)
	}
	// the links in the head land on the closed attempt that holds the row
	if len(v.Jumps) != 2 || v.Jumps[0] != (RunJump{"#attempt-2", "Latest trouble"}) || v.Jumps[1] != (RunJump{"#attempt-1", "The judge's verdict"}) {
		t.Errorf("jumps: %+v", v.Jumps)
	}
	if v.State != "Fixing what the gate blocked for 1h 10m." || !strings.Contains(v.More, "This is attempt 3.") {
		t.Errorf("state: %q %q", v.State, v.More)
	}
	if first.Rows[3].Text != "The judge rejected it: the proof is missing" || !first.Rows[3].Bad {
		t.Errorf("verdict row: %+v", first.Rows[3])
	}
	// trouble in the open attempt is a row's own anchor
	v = runView(&TraceV1{Trace: Trace{Steps: steps[:8]}}, now)
	if len(v.Jumps) == 0 || v.Jumps[0].Href != "#trouble" || v.Attempts[0].Rows[2].ID != "trouble" {
		t.Errorf("jumps: %+v", v.Jumps)
	}
	if !strings.Contains(v.More, "Attempt 1 failed: judge REJECT x2: the proof is missing.") {
		t.Errorf("a running task names the failure before it: %q", v.More)
	}
}

func TestTaskPageFoldsALongRunAndClampsLongSteps(t *testing.T) {
	steps := []TraceStep{step(0, "task.dispatched", "", "dispatched")}
	for i := 1; i <= 150; i++ {
		steps = append(steps, step(i, "gate.deferred", "task", "gate deferred: no PR yet"))
	}
	steps = append(steps, step(151, "gate.blocked", "task", "gate blocked: "+strings.Repeat("a long problem; ", 30)))
	v := runView(&TraceV1{Trace: Trace{Steps: steps}}, time.Now())
	rows := v.Attempts[0].Rows
	if len(rows) != 3 || rows[1].Times != 150 || rows[1].Long || !rows[2].Long || v.Attempts[0].Steps != 152 {
		t.Fatalf("152 steps are three rows: %d rows, %+v", len(rows), rows[1])
	}
}

func TestTaskPageLayout(t *testing.T) {
	r, s := summaryRunner(t)
	if _, err := s.db.Exec(`INSERT INTO tasks(id,goal_id,title,spec,status,acceptance) VALUES('T-5','G-001','Queue drains in order','spec','failed','1. x. cmd:true => exit 0')`); err != nil {
		t.Fatal(err)
	}
	at := func(minAgo int) string {
		return time.Now().UTC().Add(-time.Duration(minAgo) * time.Minute).Format(time.RFC3339)
	}
	long := strings.Repeat("the check fails on an empty queue; ", 12)
	writeEvents(t, r.Log.Path,
		ev(at(119), "session.started", "T-5", "G-1", "www", "s-task-5", "task", nil),
		ev(at(50), "task.dispatched", "T-5", "G-1", "www", "", "", nil),
		ev(at(10), "gate.blocked", "T-5", "G-1", "www", "s-task-5", "task", map[string]any{"problems": []any{long}}))
	body := pageBody(t, r, "/task?k=box-a%2FT-5&view=history")
	for _, want := range []string{
		`<section class="task investigation-head" aria-label="Task">`, `<h2>T-5 · Queue drains in order</h2>`,
		`<dl class="facts-grid">`,
		`<p class="state"><b>Fixing what the gate blocked for 10m.</b> <span class="more">The limit is 15m. This is attempt 2. Attempt 1 failed: stalled: the task session stayed idle.</span></p>`,
		`<span>project <a href="/project?p=www">www</a></span>`,
		`<nav class="toc" aria-label="On this page"><span>On this page</span><a href="#trouble">Latest trouble</a><a href="#phases">Phases</a>`,
		`<dt>Gate</dt><dd>Blocked once.</dd>`,
		`<details class="att" id="attempt-2" open>`, `<details class="att" id="attempt-1">`,
		`<span class="bad">failed: stalled: the task session stayed idle</span></summary>`,
		`<tr id="trouble" class="np">`, `<details class="long"><summary><span>Gate blocked: the check fails`,
		`<a href="/session?s=s-task-5">Read transcript &amp; tool calls</a>`,
		`<section class="card task" id="phases" aria-labelledby="phases-h"><h3 id="phases-h">Phases</h3>`,
		`<section class="card task" id="steps" aria-labelledby="steps-h"><h3 id="steps-h">Prompts &amp; actions</h3>`,
		`<section class="card task" id="sessions" aria-labelledby="sessions-h"><h3 id="sessions-h">Transcripts &amp; tool calls</h3>`, `<th scope="col" class="num">tokens</th>`,
		`<section class="card task" id="reference" aria-labelledby="reference-h"><h3 id="reference-h">Reference</h3>`, `<dt>Trace id</dt><dd><code>` + TraceID("box-a/T-5") + `</code></dd>`,
		`<details class="raw" id="events"><summary>All events (5)</summary>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("task page lacks %s", want)
		}
	}
	if strings.Index(body, `id="attempt-2"`) > strings.Index(body, `id="attempt-1"`) {
		t.Error("the latest attempt comes first")
	}
	// the timeline in Investigate: one link under Phases, one per attempt in Prompts & actions
	timeline := regexp.MustCompile(`<a href="/task\?k=box-a%2FT-5&amp;[^"]*view=investigate[^"]*">Open the timeline in Investigate</a>`)
	if !timeline.MatchString(body) || strings.Index(body, "Open the timeline in Investigate") < strings.Index(body, `id="phases"`) ||
		strings.Index(body, "Open the timeline in Investigate") > strings.Index(body, `id="steps"`) {
		t.Error("Phases lacks its one-line link to the Investigate timeline")
	}
	for _, n := range []string{"1", "2"} {
		inspect := regexp.MustCompile(`<a href="(/task\?k=box-a%2FT-5&amp;[^"]*view=investigate[^"]*)">Inspect attempt ` + n + ` in Investigate</a>`)
		m := inspect.FindStringSubmatch(body)
		if m == nil {
			t.Errorf("attempt %s lacks its Inspect in Investigate link", n)
			continue
		}
		if inv := pageBody(t, r, strings.ReplaceAll(m[1], "&amp;", "&")); !strings.Contains(inv, `<section class="investigation"`) || strings.Contains(inv, "Selected evidence is unavailable") {
			t.Errorf("attempt %s link does not open Investigate on recorded evidence", n)
		}
	}
	for _, old := range []string{`id="timeline"`, `<p class="ttl">`, `<dl class="kv`, "<th>cache write</th>", "<dt>trace id</dt>", `style="`} {
		if strings.Contains(body, old) {
			t.Errorf("task page still has %s", old)
		}
	}
	// the session page keeps its timeline open
	sess := pageBody(t, r, "/session?s=s-task-5")
	if !strings.Contains(sess, `<section class="card task" id="timeline" aria-labelledby="timeline-h"><h3 id="timeline-h">Timeline</h3>`) || !strings.Contains(sess, "gate.blocked") || strings.Contains(sess, `<details class="raw"`) {
		t.Error("the session page shows its events under Timeline")
	}
	// the session page reads like Investigate: its facts a facts grid in a card, transcript and timeline as cards
	for _, want := range []string{`<section class="card task" aria-labelledby="session-facts-h"><h3 id="session-facts-h">Session</h3>
<dl class="facts-grid">`, `<section class="card task" id="transcript" aria-labelledby="transcript-h"><h3 id="transcript-h">Transcript</h3>`} {
		if !strings.Contains(sess, want) {
			t.Errorf("session page lacks %s", want)
		}
	}
	if strings.Contains(sess, `<dl class="kv">`) || strings.Contains(sess, `style="`) {
		t.Error("the session page keeps the old facts list")
	}
	// the project page holds its goals in a card
	if prj := pageBody(t, r, "/project?p=www"); !strings.Contains(prj, `<section class="card task" aria-labelledby="project-goals-h"><h3 id="project-goals-h">Goals</h3>`) {
		t.Error("the project page lacks its goals card")
	}
	// a task with a PR has it as the one button; a held task says why
	held := pageBody(t, r, "/task?k=box-a%2FT-4&view=history")
	for _, want := range []string{`<a class="btn" href="https://github.com/zz-test/www/pull/7" rel="noreferrer">Open PR 7</a>`,
		`<b class="warn">Held for you for 32m.</b> <span class="more">Tier T3 is above T2; the owner merges.</span>`,
		`<span class="muted">No title recorded</span>`} {
		if !strings.Contains(held, want) {
			t.Errorf("held task page lacks %s", want)
		}
	}
}

func TestTaskPageOfAnotherMachinesTask(t *testing.T) {
	r, _ := summaryRunner(t)
	at := time.Now().UTC().Add(-30 * time.Minute).Format(time.RFC3339)
	var evs []Event
	for _, e := range []Event{
		ev(at, "task.dispatched", "T-7", "G-9", "api", "", "", nil),
		ev(at, "prompt.sent", "T-7", "G-9", "api", "", "task", map[string]any{"kind": "first", "path": "prompts/T-7/001-first.txt"}),
	} {
		e.Machine = "box-b"
		evs = append(evs, e)
	}
	writeEvents(t, filepath.Join(r.Env.ObsDir(), "box-b", "events.jsonl"), evs...)
	body := pageBody(t, r, "/task?k=box-b%2FT-7&view=history")
	for _, want := range []string{
		`<h2>T-7 · <span class="muted">No title on this machine</span></h2>`,
		`This task is from the log of box-b. Its title and the texts of its prompts stay on that machine.`,
		"First prompt to the task session", "<b>Building for 30m.</b>", `<span>machine box-b</span>`,
		`<details class="raw" id="events"><summary>All events (2)</summary>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("a pulled task's page lacks %s", want)
		}
	}
	if strings.Contains(body, "Show the prompt") {
		t.Error("another machine's prompt text is not here to show")
	}
	// a task with no step of the trace still has a page
	writeEvents(t, r.Log.Path, ev(at, "run.note", "T-8", "G-1", "www", "", "", nil))
	empty := pageBody(t, r, "/task?k=box-a%2FT-8&view=history")
	if !strings.Contains(empty, "<b>No step is recorded yet.</b>") || strings.Contains(empty, `id="phases"`) || !strings.Contains(empty, "No session has started for this task.") {
		t.Errorf("a task with no step says so:\n%s", fmt.Sprint(len(empty)))
	}
}

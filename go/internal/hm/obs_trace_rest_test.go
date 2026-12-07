package hm

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestObsQuestionsDoNotChangeRunAccounting(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	base := traceEvents("2026-12-07")
	base = append(base, ev("2026-12-07T04:00:00Z", "task.dispatched", "T-1", "G-1", "www", "", "", nil))
	base[len(base)-1].Machine = "box-c" // same task ID, another factory
	for i := range base {
		if base[i].Machine == "" {
			base[i].Machine = "box-a"
		}
		base[i].Harness = "claude"
		if base[i].Event == "task.dispatched" && base[i].Machine == "box-a" {
			base[i].Data = map[string]any{"machine": "box-b"}
		}
	}
	asks := []Event{}
	for i, kind := range []string{"ask.added", "ask.answered", "ask.withdrawn", "ask.superseded"} {
		e := ev(now.Add(time.Duration(i)*time.Minute).Format(time.RFC3339), kind, "", "", "www", "fake-session", "", map[string]any{
			"id": float64(42), "task": "T-1", "text": "PRIVATE-QUESTION", "answer": "PRIVATE-ANSWER", "pr": "PRIVATE-PR",
		})
		if i > 1 {
			e.TaskID = "T-1"
		}
		e.Machine = "box-a"
		fakeCost := 99.0
		e.CostUSD = &fakeCost
		asks = append(asks, e)
	}
	orphan := asks[0]
	orphan.TaskID = "unknown"
	asks = append(asks, orphan)
	with := append(append([]Event{}, base...), asks...)
	for _, events := range [][]Event{base, with} {
		sort.SliceStable(events, func(i, j int) bool { return events[i].TS < events[j].TS })
	}
	for _, filter := range []ObsFilter{{}, {Machine: "box-b"}, {Harness: "claude"}, {Machine: "box-c"}} {
		a := BuildObs(base, filter, "box-a", nil, now)
		b := BuildObs(with, filter, "box-a", nil, now)
		if len(a.Tasks) != len(b.Tasks) || !reflect.DeepEqual(a.Sessions, b.Sessions) {
			t.Fatalf("%+v: questions added tasks/sessions", filter)
		}
		for key, task := range b.Tasks {
			before := a.Tasks[key]
			copy := *task
			copy.AskEvents = nil
			if !reflect.DeepEqual(before, &copy) {
				t.Fatalf("%+v %s: questions changed run state, placement, counts or costs", filter, key)
			}
			want := 0
			if key == "box-a/T-1" {
				want = 4
			}
			tr := buildTrace(task)
			if len(tr.Questions) != want || len(task.AskEvents) != want {
				t.Fatalf("%s: questions attached to wrong origin: %+v", key, tr.Questions)
			}
			if !reflect.DeepEqual(buildTrace(before).Steps, tr.Steps) {
				t.Fatal("question changed run steps")
			}
			v := runView(&TraceV1{Trace: tr}, now)
			v.Questions = nil
			if !reflect.DeepEqual(v, runView(&TraceV1{Trace: buildTrace(before)}, now)) {
				t.Fatal("question changed attempts, phases or elapsed time")
			}
			data, _ := json.Marshal(tr)
			if strings.Contains(string(data), "PRIVATE") || strings.Contains(string(data), "fake-session") {
				t.Fatal("question text or accounting metadata leaked")
			}
		}
		checks := []struct {
			name string
			a, b any
		}{
			{"portfolio", a.Portfolio(30, nil), b.Portfolio(30, nil)},
			{"spend", a.BuildSpend(30, "", "day"), b.BuildSpend(30, "", "day")},
			{"flow", a.BuildFlow(30, ""), b.BuildFlow(30, "")},
			{"quality", a.BuildQuality(30, "", nil, "box-a", url.Values{}), b.BuildQuality(30, "", nil, "box-a", url.Values{})},
			{"changelog", a.BuildChangelog(30, "", url.Values{}), b.BuildChangelog(30, "", url.Values{})},
		}
		for _, check := range checks {
			if !reflect.DeepEqual(check.a, check.b) {
				t.Fatalf("%+v: questions changed %s", filter, check.name)
			}
		}
	}
}

func TestObsTraceIncludesRecordedLifecycle(t *testing.T) {
	r := traceRunner(t)
	day := time.Now().UTC().Format("2006-01-02")
	writeEvents(t, r.Log.Path,
		ev(day+"T05:01:00Z", "task.cancelled", "T-2", "G-1", "www", "", "", nil),
		ev(day+"T05:02:00Z", "task.retried", "T-2", "G-1", "www", "", "", map[string]any{"attempt": 2.0}),
		ev(day+"T05:03:00Z", "run.approved", "T-2", "G-1", "www", "", "", map[string]any{"ask": 42.0}),
		ev(day+"T05:04:00Z", "ask.answered", "", "", "www", "", "", map[string]any{"task": "T-2", "id": 42.0, "answer": "PRIVATE-ANSWER"}))
	body := pageBody(t, r, "/task?k=box-a/T-2")
	for _, want := range []string{"Task cancelled", "Retry queued for attempt 2", "Merge approved after question #42", "Questions &amp; decisions", "Question #42 answered", "view=tools"} {
		if !strings.Contains(body, want) {
			t.Errorf("task page lacks %q", want)
		}
	}
	if strings.Contains(body, "PRIVATE-ANSWER") {
		t.Fatal("question answer leaked to task page")
	}
}

const timedTranscriptFixture = `{"type":"user","timestamp":"2026-12-07T10:00:00Z","message":{"content":"MESSAGE-ONLY"}}
{"type":"assistant","timestamp":"2026-12-07T10:00:01.100Z","message":{"content":[{"type":"tool_use","id":"one","name":"Bash","input":{"command":"go test ./..."}}]}}
{"type":"user","timestamp":"2026-12-07T10:00:03.600Z","message":{"content":[{"type":"tool_result","tool_use_id":"one","is_error":true,"content":"RESULT-FAILED"}]}}
{"type":"assistant","timestamp":"2026-12-07T10:00:04Z","message":{"content":[{"type":"tool_use","id":"two","name":"Read","input":{"file_path":"/repo/a.go"}}]}}
{"type":"user","timestamp":"2026-12-07T10:00:04.200Z","message":{"content":[{"type":"tool_result","tool_use_id":"two","content":"RESULT-READ"}]}}
{"type":"assistant","timestamp":"PRIVATE-INVALID-TIME","message":{"content":[{"type":"tool_use","id":"three","name":"Bash","input":{"command":"go vet ./..."}}]}}
`

func TestObsTranscriptRecordedTimeAndResults(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dir := filepath.Join(home, ".claude", "projects", "p")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sid.jsonl"), []byte(timedTranscriptFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	tr := SessionTranscript(home, "sid")
	if len(tr.Turns) != 4 || tr.ToolCount() != 3 {
		t.Fatalf("turns: %+v", tr)
	}
	failed, good, missing := tr.Turns[1], tr.Turns[2], tr.Turns[3]
	if failed.TS != "2026-12-07T10:00:01.1Z" || failed.ResultTS != "2026-12-07T10:00:03.6Z" || failed.Status() != "Error" || failed.Elapsed() != "2s" {
		t.Fatalf("failed tool: %+v duration %s", failed, failed.Elapsed())
	}
	if good.Status() != "Result recorded" || good.Elapsed() != "under 1s" {
		t.Fatalf("good tool: %+v", good)
	}
	if missing.TS != "" || missing.Status() != "No result recorded" || missing.Elapsed() != "" {
		t.Fatalf("missing tool: %+v", missing)
	}
	if (Turn{TS: good.ResultTS, ResultTS: good.TS}).Elapsed() != "" {
		t.Fatal("negative elapsed time shown")
	}
	for _, gz := range []bool{false, true} {
		get := obsTranscriptServer(t, timedTranscriptFixture, gz)
		for _, view := range []string{"", "&view=tools"} {
			code, body := get("/session?s=s-task-1&theme=dark" + view)
			if code != 200 {
				t.Fatalf("status %d", code)
			}
			for _, want := range []string{"Tool calls (3)", "RESULT-FAILED", "RESULT-READ", "Time not recorded", "No result recorded", "Result recorded", "Error", "under 1s", "Back to task prompts &amp; actions", "theme=dark"} {
				if !strings.Contains(body, want) {
					t.Errorf("gz=%v view=%s missing %q", gz, view, want)
				}
			}
			if view != "" && !strings.Contains(body, `href="/session?s=s-task-1&amp;theme=light&amp;view=tools"`) {
				t.Fatal("theme switch loses the tools view")
			}
			if strings.Contains(body, "MESSAGE-ONLY") != (view == "") || strings.Contains(body, "PRIVATE-INVALID-TIME") {
				t.Fatal("view filter or timestamp validation failed")
			}
		}
	}
	get := obsTranscriptServer(t, `{"type":"user","message":{"content":"MESSAGE-ONLY"}}`, false)
	_, body := get("/session?s=s-task-1&view=tools")
	if !strings.Contains(body, "No tool calls are recorded in this excerpt") || strings.Contains(body, "MESSAGE-ONLY") {
		t.Fatal("missing tool-only empty state")
	}
}

func TestObsTaskFactsRespectPendingCosts(t *testing.T) {
	for _, state := range []ObsUsageRead{{Incomplete: true, Refreshing: true}, {Incomplete: true, Failed: true}} {
		v := runView(&TraceV1{Trace: Trace{UsageRead: state}}, time.Now())
		facts := taskFacts(&ObsTask{}, v, nil)
		if facts[0].Text != state.Cost(0)+"; cost totals are incomplete." || strings.Contains(facts[0].Text, "$0.00") {
			t.Fatalf("invented complete total: %+v", facts)
		}
	}
}

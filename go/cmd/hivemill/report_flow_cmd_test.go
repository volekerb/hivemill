package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"factory/go/internal/hm"
)

// `hivemill report flow --json` prints the first-try rate and the hold table from the event log, and refuses bad flags.
func TestReportFlowJSON(t *testing.T) {
	c, home := standalone(t)
	log := hm.Log{Path: filepath.Join(home, "state", "hivemill", "events.jsonl")}
	now := time.Now().UTC()
	ts := func(h int) string { return now.Add(-time.Duration(h) * time.Hour).Format(time.RFC3339) }
	line := func(h int, kind, task string, data map[string]any) hm.Event {
		return hm.Event{TS: ts(h), Event: kind, TaskID: task, Project: "www", Harness: hm.Harness, Data: data}
	}
	evs := []hm.Event{
		line(9, "task.dispatched", "T-0001", nil),
		line(8, "run.held", "T-0001", map[string]any{"why": "T3 hard limits: rule a"}),
		line(5, "run.approved", "T-0001", nil),
		line(4, "pr.merged", "T-0001", map[string]any{"pr": "https://github.com/example/www/pull/1"}),
		line(2, "run.held", "T-0002", map[string]any{"why": "gate infrastructure failure: timeout"}),
	}
	writeFlowEvents(t, log.Path, evs)
	out := c.ok("report", "flow", "--json", "--project", "www")
	var rep hm.FlowReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if rep.Days != 7 || rep.Project != "www" || rep.FirstTry.Merged != 1 || rep.FirstTry.First != 1 || rep.Rate != "100%" {
		t.Errorf("rate %+v", rep)
	}
	if len(rep.Holds) != 2 || rep.Holds[0].Reason != "T3 hard limits" || rep.Holds[0].Hours != 3 ||
		rep.Holds[1].Reason != "gate infrastructure failure" || rep.Holds[1].Open != 1 {
		t.Errorf("holds %+v", rep.Holds)
	}
	if text := c.ok("report", "flow", "--days", "30"); !strings.Contains(text, "first-try merge rate 100%") || !strings.Contains(text, "T3 hard limits") {
		t.Errorf("text report: %s", text)
	}
	for _, bad := range [][]string{{"report", "flow", "--days", "0"}, {"report", "flow", "extra"}} {
		if code, _, errs := c.run("", bad...); code != 2 || !strings.Contains(errs, "usage: hivemill report flow") {
			t.Errorf("%v: code %d %s", bad, code, errs)
		}
	}
}

func writeFlowEvents(t *testing.T, path string, evs []hm.Event) {
	t.Helper()
	var b strings.Builder
	for _, e := range evs {
		j, _ := json.Marshal(e)
		b.Write(append(j, '\n'))
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

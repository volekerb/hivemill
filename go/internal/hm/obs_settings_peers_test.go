package hm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writePeerPull lays out what `hivemill obs pull` leaves for one peer: <obs>/<label>/events.jsonl and meta.json.
// A nil evs writes no log; a zero pulled writes no meta.
func writePeerPull(t *testing.T, c *consoleRig, label string, evs []Event, pulled time.Time) {
	t.Helper()
	dir := filepath.Join(c.r.Env.ObsDir(), label)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if evs != nil {
		var b strings.Builder
		for _, e := range evs {
			j, err := json.Marshal(e)
			if err != nil {
				t.Fatal(err)
			}
			b.Write(j)
			b.WriteByte('\n')
		}
		if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if !pulled.IsZero() {
		j, _ := json.Marshal(pullMeta{From: label, Pulled: pulled.UTC().Format(time.RFC3339), Lines: len(evs)})
		if err := os.WriteFile(filepath.Join(dir, "meta.json"), j, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMachinesPagePeerSessions(t *testing.T) {
	c := newConsoleRig(t)
	_ = c.sq.SetCfg("session_machines", "local,box-b")
	now := time.Now().UTC()
	ts := func(m int) string { return now.Add(time.Duration(-60+m) * time.Minute).Format(time.RFC3339) }
	writePeerPull(t, c, "peer-x", []Event{
		{TS: ts(1), Event: "planner.restarted", Role: PlannerName, Machine: "peer-x"},
		{TS: ts(2), Event: "session.started", TaskID: "T-9001", Session: "s1", Role: "coder", Machine: "peer-x"},
		{TS: ts(3), Event: "session.started", TaskID: "T-9002", Session: "s2", Role: "judge", Machine: "peer-x"},
		{TS: ts(4), Event: "session.started", TaskID: "T-9003", Session: "s3", Role: "coder", Machine: "peer-x"},
		{TS: ts(5), Event: "run.merged", TaskID: "T-9003", Machine: "peer-x"},
		{TS: ts(6), Event: "planner.woken", Role: PlannerName, Machine: "peer-x"},
	}, now.Add(-5*time.Minute))
	// A pulled listed machine is one of this runner's session machines: it keeps today's row, no peer row.
	writePeerPull(t, c, "box-b", []Event{{TS: ts(1), Event: "session.started", TaskID: "T-9100", Session: "s9", Role: "coder", Machine: "box-b"}}, now.Add(-time.Minute))
	sess := c.login()
	body := c.do("GET", "/settings/machines", nil, sess, nil).Body.String()
	i := strings.Index(body, `id="peers-h"`)
	if i < 0 {
		t.Fatalf("no Other factories section:\n%s", body)
	}
	peers := body[i:]
	if j := strings.Index(peers, "</section>"); j >= 0 {
		peers = peers[:j]
	}
	for _, want := range []string{"Other factories", "not from this runner", `<th scope="row">peer-x</th>`,
		"<code>T-9001</code> working", "<code>T-9002</code> judging", `<span class="chip ok">live</span>`,
		`<span class="chip">no record</span>`, "5m ago"} {
		if !strings.Contains(peers, want) {
			t.Errorf("peer section: no %q in\n%s", want, peers)
		}
	}
	for _, not := range []string{"T-9003", "box-b", "T-9100", "no recent pull"} {
		if strings.Contains(peers, not) {
			t.Errorf("peer section: has %q in\n%s", not, peers)
		}
	}
	if !strings.Contains(body, `>box-b</a>`) {
		t.Errorf("listed machine box-b lost its row")
	}
}

func TestMachinesPagePeerPullStale(t *testing.T) {
	c := newConsoleRig(t)
	now := time.Now().UTC()
	old := now.Add(-2 * time.Hour)
	writePeerPull(t, c, "peer-old", []Event{
		{TS: old.Format(time.RFC3339), Event: "session.started", TaskID: "T-9201", Session: "s1", Role: "coder", Machine: "peer-old"},
	}, old)
	writePeerPull(t, c, "peer-none", nil, time.Time{})
	body := c.do("GET", "/settings/machines", nil, "", nil).Body.String()
	i := strings.Index(body, `id="peers-h"`)
	if i < 0 {
		t.Fatalf("no Other factories section:\n%s", body)
	}
	peers := body[i:]
	if j := strings.Index(peers, "</section>"); j >= 0 {
		peers = peers[:j]
	}
	for _, want := range []string{`<th scope="row">peer-old</th>`, "no recent pull, last 120 min ago", "2h 00m ago",
		`<th scope="row">peer-none</th>`, "no recent pull: no pulled log", "never"} {
		if !strings.Contains(peers, want) {
			t.Errorf("stale pulls: no %q in\n%s", want, peers)
		}
	}
	for _, not := range []string{"T-9201", "—", "<td>-</td>"} {
		if strings.Contains(peers, not) {
			t.Errorf("stale pulls: has %q in\n%s", not, peers)
		}
	}
}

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
	ts := func(m int) string { return now.Add(time.Duration(-20+m) * time.Minute).Format(time.RFC3339) }
	writePeerPull(t, c, "peer-x", []Event{
		{TS: ts(1), Event: "planner.restarted", Role: PlannerName, Machine: "peer-x"},
		{TS: ts(2), Event: "session.started", TaskID: "T-9001", Session: "s1", Role: "coder", Machine: "peer-x"},
		{TS: ts(3), Event: "session.started", TaskID: "T-9002", Session: "s2", Role: "judge", Machine: "peer-x"},
		{TS: ts(4), Event: "session.started", TaskID: "T-9003", Session: "s3", Role: "coder", Machine: "peer-x"},
		{TS: ts(5), Event: "run.merged", TaskID: "T-9003", Machine: "peer-x"},
		{TS: ts(6), Event: "planner.woken", Role: PlannerName, Machine: "peer-x"},
		{TS: ts(7), Event: "session.started", TaskID: "T-9004", Session: "s4", Role: "judge", Machine: "peer-x"},
		{TS: ts(8), Event: "judge.verdict", TaskID: "T-9004", Role: "judge", Machine: "peer-x"},
		{TS: ts(9), Event: "boss.lost", Role: BossName, Machine: "peer-x"},
		{TS: ts(10), Event: "boss.wake_skipped", Role: BossName, Machine: "peer-x"},
	}, now.Add(-5*time.Minute))
	// The same machine pulled earlier under another label: the newest pull wins, one row.
	writePeerPull(t, c, "peer-x-alias", []Event{{TS: ts(1), Event: "session.started", TaskID: "T-9300", Session: "s7", Role: "coder", Machine: "peer-x"}}, now.Add(-20*time.Minute))
	// A machine set up with `machine add` but not listed keeps its own section, no peer row.
	_ = c.sq.SetCfg("machine_box-c_mode", "clone")
	writePeerPull(t, c, "box-c", []Event{{TS: ts(1), Event: "session.started", TaskID: "T-9101", Session: "s8", Role: "coder", Machine: "box-c"}}, now.Add(-time.Minute))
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
		`<span class="chip bad">not live</span>`, "5m ago"} {
		if !strings.Contains(peers, want) {
			t.Errorf("peer section: no %q in\n%s", want, peers)
		}
	}
	for _, not := range []string{"T-9003", "T-9004", "T-9300", "box-b", "T-9100", "box-c", "T-9101", "no recent pull", `id="peer-1"`} {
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
	// A fresh pull of a runner that stopped writing hours ago: its open sessions are not shown as running.
	writePeerPull(t, c, "peer-quiet", []Event{
		{TS: old.Format(time.RFC3339), Event: "session.started", TaskID: "T-9202", Session: "s2", Role: "coder", Machine: "peer-quiet"},
	}, now.Add(-time.Minute))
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
		`<th scope="row">peer-none</th>`, "no recent pull: no pulled log", "never",
		`<th scope="row">peer-quiet</th>`, "no recent event: the newest in the pull is 120 min old"} {
		if !strings.Contains(peers, want) {
			t.Errorf("stale pulls: no %q in\n%s", want, peers)
		}
	}
	for _, not := range []string{"T-9201", "T-9202", "—", "<td>-</td>"} {
		if strings.Contains(peers, not) {
			t.Errorf("stale pulls: has %q in\n%s", not, peers)
		}
	}
}

package hm

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"factory/go/internal/kit/spend"
)

// pollTurn is one request of a transcript, one line per content block as Claude Code writes them: the first line says
// text, so a tool call is on a later line than the usage that is counted. cmd is the Bash command, or tool's none.
func pollTurn(id string, output int, tool, cmd string) string {
	blocks := []map[string]any{{"type": "text", "text": "ok"}}
	if tool != "" {
		blocks = append(blocks, map[string]any{"type": "tool_use", "name": tool, "input": map[string]any{"command": cmd}})
	}
	var b strings.Builder
	for i, block := range blocks {
		line, _ := json.Marshal(map[string]any{"type": "assistant", "timestamp": time.Now().UTC().Format(time.RFC3339Nano),
			"requestId": "q-" + id, "uuid": fmt.Sprintf("%s-%d", id, i), "message": map[string]any{"id": "m-" + id,
				"model": "claude-sonnet-5-5", "content": []any{block},
				"usage": map[string]any{"input_tokens": 10, "output_tokens": output, "cache_read_input_tokens": 1000000}}})
		b.Write(line)
		b.WriteByte('\n')
	}
	return b.String()
}

// pollingToolFixture is one merged run with two sessions, a run still working and a run that ended long ago.
func pollingToolFixture(t *testing.T) *Runner {
	t.Helper()
	r, s := testRunner(t, "")
	now := time.Now().UTC().Format(time.RFC3339)
	for _, run := range []Run{
		{Task: "T-0001", Project: "p1", Agent: "a1", State: Merged, Ended: now},
		{Task: "T-0002", Project: "p1", Agent: "a2", State: Working},
		{Task: "T-0003", Project: "p1", Agent: "a3", State: Failed, Ended: "2020-01-01T00:00:00Z"},
	} {
		if err := s.PutRun(&run); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(r.Env.UserHome, ".claude", "projects", "p")
	write := func(file string, turns ...string) {
		p := filepath.Join(dir, file)
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte(strings.Join(turns, "")), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for sid, task := range map[string]string{"s-one": "T-0001", "s-two": "T-0001", "s-live": "T-0002", "s-old": "T-0003"} {
		if err := s.AddSession(Session{SID: sid, Task: task, Role: "task", Agent: "a", Started: now}); err != nil {
			t.Fatal(err)
		}
	}
	write("s-one.jsonl",
		pollTurn("a0", 5, "Bash", "gh pr view 1"), // the first request is the spawn, not polling
		pollTurn("a1", 20, "Bash", "cd /w && GH_PAGER= gh pr view 1"),
		pollTurn("a2", 20, "Bash", "# CI\ngh run list"),
		pollTurn("a3", 20, "Read", ""),
		pollTurn("a4", 5000, "Bash", "sleep 60"), // a big output is work
		pollTurn("a5", 20, "", ""))
	write("s-one/subagents/agent-x.jsonl", pollTurn("x0", 20, "", ""), pollTurn("x1", 20, "Bash", "/usr/bin/sleep 30"))
	write("s-two.jsonl", pollTurn("b0", 5, "", ""), pollTurn("b1", 20, "Bash", "gh pr checks 1"))
	write("s-live.jsonl", pollTurn("c0", 5, "", ""), pollTurn("c1", 20, "Bash", "git status"))
	write("s-old.jsonl", pollTurn("d0", 5, "", ""), pollTurn("d1", 20, "Bash", "git status"))
	return r
}

func TestPollingAttributionByTool(t *testing.T) {
	r := pollingToolFixture(t)
	rep, err := r.SpendPolling(time.Now().Add(-time.Hour), "", 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	var sum, share float64
	for _, tool := range rep.Tools {
		got = append(got, fmt.Sprintf("%s=%d", tool.Tool, tool.Count))
		sum, share = sum+tool.USD, share+tool.Share
	}
	if want := "Bash gh=3 (no tool)=1 Bash sleep=1 Read=1"; strings.Join(got, " ") != want {
		t.Errorf("tools = %v, want %s", got, want)
	}
	if rep.Runs != 1 || rep.Sessions != 2 || rep.Requests != 6 || rep.USD <= 0 {
		t.Errorf("totals = %+v, want 1 ended run, 2 sessions, 6 tiny requests", rep)
	}
	if sum < rep.USD-0.001 || sum > rep.USD+0.001 || share < 99.5 || share > 100.5 {
		t.Errorf("tools sum to $%v (%v%%), total $%v", sum, share, rep.USD)
	}
	// the same requests and price as the polling bucket of `hivemill report`
	scan, err := spend.Scan(filepath.Join(r.Env.UserHome, ".claude", "projects"), time.Now().Add(-time.Hour), time.Now().Add(time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	each := rep.USD / float64(rep.Requests)
	if all := scan.Total.PollingCost; all < rep.USD+2*each-0.001 || all > rep.USD+2*each+0.001 { // plus s-live and s-old
		t.Errorf("polling bucket $%v, attributed $%v at $%v a request", all, rep.USD, each)
	}
	gh := rep.Tools[0]
	if len(gh.Top) != 2 || gh.Top[0].Session != "s-one" || gh.Top[0].Count != 2 || gh.Top[0].Task != "T-0001" || gh.Top[0].Role != "task" {
		t.Errorf("most expensive sessions of gh = %+v", gh.Top)
	}
	if one, err := r.SpendPolling(time.Now().Add(-time.Hour), "", 1); err != nil || len(one.Tools) != 1 || one.Requests != 6 {
		t.Errorf("top 1 = %+v %v, want one row and the totals of all", one, err)
	}
	if none, err := r.SpendPolling(time.Now().Add(-time.Hour), "p2", 0); err != nil || none.Requests != 0 {
		t.Errorf("another project = %+v %v", none, err)
	}
	for cmd, want := range map[string]string{
		"hivemill affected --quick":        "Bash hivemill",
		"set -e; cat a.txt":                "Bash cat",
		"export A=1 && /opt/x/go test .":   "Bash go",
		"X=$(date) echo hi":                "Bash",
		`H="$(git rev-parse HEAD)"; gh x`:  "Bash",
		`MSG="fix the bug" git commit`:     "Bash",
		`D="$HOME/a" gh pr view`:           "Bash gh",
		"":                                 "Bash",
		"until gh pr checks 1; do :; done": "Bash gh",
		"timeout -k 5 600 gh run watch":    "Bash gh",
		"timeout --signal KILL 60 gh x":    "Bash gh",
		"while true; do gh x; done":        "Bash gh",
		"until [ -f done ]; do sleep 5":    "Bash sleep",
		"if ! cd x; then gh y; fi":         "Bash gh",
		"test -f a && cat a":               "Bash test",
	} {
		if got := spend.ToolLabel("Bash", cmd); got != want {
			t.Errorf("label of %q = %q, want %q", cmd, got, want)
		}
	}
}

func TestSpendPollingJSON(t *testing.T) {
	t.Parallel()
	r := pollingToolFixture(t)
	rep, err := r.SpendPolling(time.Now().Add(-time.Hour), "", 10)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := PrintPolling(&out, rep, true); err != nil {
		t.Fatal(err)
	}
	var back struct {
		Requests int     `json:"requests"`
		USD      float64 `json:"usd"`
		Tools    []struct {
			Tool  string  `json:"tool"`
			Count int     `json:"count"`
			USD   float64 `json:"usd"`
			Share float64 `json:"share_pct"`
			Top   []struct {
				Session string  `json:"session"`
				USD     float64 `json:"usd"`
			} `json:"top_sessions"`
		} `json:"tools"`
	}
	if err := json.Unmarshal([]byte(out.String()), &back); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	if back.Requests != 6 || back.USD <= 0 || len(back.Tools) != 4 || back.Tools[0].Tool != "Bash gh" || back.Tools[0].Count != 3 ||
		back.Tools[0].Share != 50 || len(back.Tools[0].Top) != 2 || back.Tools[0].Top[0].Session != "s-one" {
		t.Errorf("json = %s", out.String())
	}
	out.Reset()
	if err := PrintPolling(&out, rep, false); err != nil || !strings.Contains(out.String(), "Bash gh") {
		t.Errorf("text = %q %v", out.String(), err)
	}
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	code, body := obsGet(t, h, "/api/obs/spend")
	if code != 200 || !strings.Contains(body, "Still reading the transcripts") {
		t.Fatalf("first spend request must return a pending estimate: %d %s", code, body)
	}
	waitPollingReads(t, h.(*obsServer))
	code, body = obsGet(t, h, "/api/obs/spend")
	if code != 200 || !strings.Contains(body, `"tool":"Bash gh"`) && !strings.Contains(body, `"tool": "Bash gh"`) {
		t.Errorf("/api/obs/spend = %d %s", code, body)
	}
	if code, body = obsGet(t, h, "/spend"); code != 200 || !strings.Contains(body, "Inspect ended-run sessions by tool") || !strings.Contains(body, "<td>Bash gh</td>") {
		t.Errorf("/spend = %d, no polling table: %s", code, body)
	}
	if code, body = obsGet(t, h, "/spend?harness=codex"); code != 200 || !strings.Contains(body, "not shown for this filter") {
		t.Errorf("/spend of another harness = %d: %s", code, body)
	}
}

func TestWriteStatus(t *testing.T) {
	r, _ := testRunner(t, "")
	wt := t.TempDir()
	_ = os.MkdirAll(filepath.Join(wt, ".hivemill"), 0o755)
	run := &Run{Task: "T-0001", Worktree: wt, Round: 2, pr: &PR{State: "OPEN", HeadRefOid: "abc", Mergeable: "CONFLICTING",
		Checks: []map[string]any{{"name": "unit", "status": "COMPLETED", "conclusion": "FAILURE"}}}}
	if note := r.writeStatus(run, "", nil); note != "" {
		t.Errorf("no PR: note %q", note)
	}
	if note := r.writeStatus(run, "https://example.test/pr/1", []string{"body: empty"}); note != statusNote {
		t.Fatalf("note = %q", note)
	}
	b, err := os.ReadFile(filepath.Join(wt, statusFile))
	if err != nil {
		t.Fatal(err)
	}
	var s sessionStatus
	if err := json.Unmarshal(b, &s); err != nil || s.Mergeable != "CONFLICTING" || s.Head != "abc" || s.CI != "red" ||
		len(s.FailedChecks) != 1 || s.FailedChecks[0] != "unit" || len(s.GateProblems) != 1 || s.Round != 2 {
		t.Errorf("status = %s %v", b, err)
	}
}

func TestWriteStatusUnreadablePR(t *testing.T) {
	r, _ := testRunner(t, "")
	wt := t.TempDir()
	_ = os.MkdirAll(filepath.Join(wt, ".hivemill"), 0o755)
	r.Tools.GH = func(string, ...string) (int, string, string) { return 1, "", "rate limited" }
	if note := r.writeStatus(&Run{Task: "T-0001", Worktree: wt}, "https://example.test/pr/1", nil); note != "" {
		t.Errorf("unreadable PR: note %q", note)
	}
	if _, err := os.Stat(filepath.Join(wt, statusFile)); !os.IsNotExist(err) {
		t.Errorf("unreadable PR: %s written (%v)", statusFile, err)
	}
	_ = os.WriteFile(filepath.Join(wt, statusFile), []byte(`{"ci":"green"}`), 0o644)
	r.writeStatus(&Run{Task: "T-0001", Worktree: wt}, "https://example.test/pr/1", nil)
	if _, err := os.Stat(filepath.Join(wt, statusFile)); !os.IsNotExist(err) {
		t.Errorf("unreadable PR: the earlier %s stays (%v)", statusFile, err)
	}
}

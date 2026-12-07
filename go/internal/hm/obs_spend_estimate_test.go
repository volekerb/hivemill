package hm

import (
	"encoding/json"
	"html"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func shortOutputServer(t *testing.T) (*Runner, *obsServer, string) {
	t.Helper()
	r := pollingToolFixture(t)
	r.Log.Machine = "box-a"
	at := time.Now().UTC().Format(time.RFC3339)
	writeEvents(t, r.Log.Path,
		ev(at, "session.started", "T-0001", "", "p1", "s-one", "task", nil),
		ev(at, "session.started", "T-0001", "", "p1", "s-two", "task", nil))
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	s := h.(*obsServer)
	primeObsUsage(t, s, []string{"s-one", "s-two"})
	day := time.Now().UTC().Format("2006-01-02")
	path := "/spend?project=p1&from=" + day + "&to=" + day + "&theme=dark"
	obsGet(t, s, path)
	waitPollingReads(t, s)
	t.Cleanup(func() { waitUsageRefresh(t, s); waitPollingReads(t, s) })
	return r, s, path
}

func TestSpendShortOutputEstimatesHaveDistinctCohorts(t *testing.T) {
	t.Parallel()
	_, s, path := shortOutputServer(t)
	_, body := obsGet(t, s, path)
	for _, want := range []string{`<h2 id="sp-estimates">Short-output requests</h2>`, "Session-start estimate:", "Short output can be useful", "Inspect ended-run sessions by tool", "Ended-run estimate:", "run ended in", "sessions started in", "local transcripts only", "project p1", "(UTC)"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, bad := range []string{"Action: replace wait turns", "Estimated polling is", `class="banner is-trouble"`} {
		if strings.Contains(body, bad) {
			t.Errorf("unsupported diagnosis %q", bad)
		}
	}
	// The fixture includes a useful short Read: its cost remains an estimate, outside recorded findings.
	estimates := spendPart(t, body, `<section class="panel sp-estimates"`, "</section>")
	if !strings.Contains(estimates, "<td>Read</td>") {
		t.Fatal("fixture did not include useful short Read")
	}
	recorded := spendPart(t, body, `<section class="panel sp-waste"`, "</section>")
	if strings.Contains(recorded, "<td>Read</td>") || strings.Contains(recorded, "Session-start estimate") {
		t.Fatal("heuristic mixed into recorded findings")
	}
	_, raw := obsGet(t, s, strings.Replace(path, "/spend?", "/api/obs/spend?", 1))
	var api struct {
		Spend SpendPage `json:"spend"`
	}
	if err := json.Unmarshal([]byte(raw), &api); err != nil {
		t.Fatal(err)
	}
	if api.Spend.Polling == nil || api.Spend.Polling.Requests != 6 || api.Spend.Polling.USD <= 0 || api.Spend.PollingUSD <= 0 {
		t.Fatalf("estimate accounting changed: %+v", api.Spend)
	}
}

func TestSpendSessionInspectionUsesKnownLocalEvidence(t *testing.T) {
	t.Parallel()
	r, s, path := shortOutputServer(t)
	_, body := obsGet(t, s, path)
	matches := regexp.MustCompile(`<a href="([^"]+)"[^>]*>Inspect <code>s-one</code></a>`).FindStringSubmatch(body)
	if len(matches) != 2 {
		t.Fatal("known local session has no inspect action")
	}
	u, err := url.Parse(html.UnescapeString(matches[1]))
	if err != nil {
		t.Fatal(err)
	}
	if u.Path != "/session" || u.Query().Get("s") != "s-one" || u.Query().Get("project") != "p1" || u.Query().Get("theme") != "dark" || u.Query().Get("view") != "tools" || u.Fragment != "transcript" {
		t.Fatalf("wrong inspection context: %s", u)
	}
	if code, body := obsGet(t, s, u.RequestURI()); code != 200 || !strings.Contains(body, "Read") {
		t.Fatalf("inspect does not reach tool evidence: %d", code)
	}
	// A known session may outlive its transcript; the same inspection route must explain the limitation.
	if err := os.Rename(filepath.Join(r.Env.UserHome, ".claude", "projects", "p", "s-one.jsonl"), filepath.Join(r.Env.UserHome, ".claude", "projects", "p", "s-one.gone")); err != nil {
		t.Fatal(err)
	}
	if code, body := obsGet(t, s, u.RequestURI()); code != 200 || !strings.Contains(body, "No transcript of this session is on this machine") {
		t.Fatalf("missing transcript not explained: %d", code)
	}
	// A copied source with the same ID must remove the local link, even when local logs come first.
	foreign := ev(time.Now().UTC().Format(time.RFC3339), "session.started", "T-9000", "", "p1", "s-one", "task", nil)
	foreign.Machine = "box-b"
	writeEvents(t, filepath.Join(r.Env.ObsDir(), "peer", "events.jsonl"), foreign)
	_, body = obsGet(t, s, path)
	if regexp.MustCompile(`<a [^>]+>Inspect <code>s-one</code></a>`).MatchString(body) || !strings.Contains(body, "session evidence unavailable here") {
		t.Fatal("ambiguous evidence still has a local inspect link")
	}
	// A report can retain a session whose event record has gone; no dead link is offered.
	if err := os.WriteFile(r.Log.Path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	_, body = obsGet(t, s, path)
	if regexp.MustCompile(`<a [^>]+>Inspect <code>s-(one|two)</code></a>`).MatchString(body) {
		t.Fatal("foreign or missing session linked as local evidence")
	}
}

func TestSpendRecordedReportKeepsItsOwnWindowAndScope(t *testing.T) {
	t.Parallel()
	r, s, path := shortOutputServer(t)
	rep := WasteReport{At: "2026-02-02T03:04:05Z", Window: "2h", WasteUSD: 1.25, SpendUSD: 8, Findings: []WasteFinding{{Kind: WasteCIChurn, Subject: "T-0001", USD: 1.25, Hint: "Inspect the repeated failure."}}}
	data, _ := json.Marshal(rep)
	if err := os.MkdirAll(filepath.Dir(r.Env.WastePath()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.Env.WastePath(), data, 0600); err != nil {
		t.Fatal(err)
	}
	_, body := obsGet(t, s, path)
	recorded := spendPart(t, body, `<section class="panel sp-waste"`, "</section>")
	for _, want := range []string{"Recorded cost patterns", "$1.25 of $8.00", "2 h report window", "Factory-wide", "2026-02-02T03:04:05Z", "do not follow the page filters"} {
		if !strings.Contains(recorded, want) {
			t.Errorf("report missing %q", want)
		}
	}
	if strings.Contains(recorded, "in the last 2 h") {
		t.Fatal("old report window falsely described as current")
	}
}

package hm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

var fleetTestNow = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

func fleetSummary(id, coordinator, label string) *Summary {
	return &Summary{API: ObsAPI, Now: fleetTestNow, Runner: RunnerInfo{ID: id, Label: label}, NeedsCount: 1,
		Counts: SummaryCounts{Working: 2, Held: 1}, Machines: []SummaryMachine{{Name: coordinator, Coordinator: coordinator != ""}},
		NeedsYou: []Need{{Kind: "question", Act: true, Ask: 7, Task: "T-42", Key: coordinator + "/T-42", Href: "/#ask-7", Text: "Keep search available while the replacement index warms in the background?", AgeSec: 900}}}
}

func fleetCachedHub(summaries ...*Summary) *Hub {
	var peers []string
	for i := range summaries {
		peers = append(peers, "https://"+string(rune('a'+i))+".example")
	}
	h := NewHub(peers)
	h.now = func() time.Time { return fleetTestNow }
	for i, u := range peers {
		h.state[u] = &hubPeerState{sum: summaries[i], okAt: fleetTestNow.Add(-10 * time.Second), triedAt: fleetTestNow}
	}
	return h
}

func TestHubAliasesCountOneFactoryAndPreserveConnections(t *testing.T) {
	h := fleetCachedHub(fleetSummary("r-one", "box-a", "Workshop"), fleetSummary("r-one", "box-a", "Alias"))
	handler, err := HubHandler(h, false)
	if err != nil {
		t.Fatal(err)
	}
	code, body := obsGet(t, handler, "/api/obs/v1/factories")
	var result struct {
		Factories []struct {
			HubPeer
			Aliases []map[string]any `json:"aliases"`
		}
	}
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		t.Fatal(err)
	}
	if code != http.StatusOK || len(result.Factories) != 1 {
		t.Fatalf("two URLs for one runner must yield one factory: status %d, rows %d", code, len(result.Factories))
	}
	peer := result.Factories[0]
	if peer.URL != h.Peers[0] || len(peer.Aliases) != 2 {
		t.Fatalf("canonical route and both connection records: %+v", peer)
	}
	_, page := obsGet(t, handler, "/all")
	if !strings.Contains(page, "1 needs you, over 1 factory.") {
		t.Error("alias inflated fleet attention or factory totals")
	}
	if strings.Count(page, ">Keep search available while the replacement index warms in the background?</p>") != 1 {
		t.Error("question must appear once in the fleet attention list")
	}
	if !strings.Contains(page, h.Peers[1]) {
		t.Error("the alternate connection must remain inspectable")
	}
}

func TestHubIdentitySelfAndLabels(t *testing.T) {
	self := fleetSummary("r-local", "box-a", "Workshop")
	h := fleetCachedHub(fleetSummary("r-local", "box-a", "Other label"), fleetSummary("r-other", "box-b", "Workshop"))
	peers := h.list(self)
	if len(peers) != 2 || !peers[0].Self || peers[0].URL != "" {
		t.Fatalf("self alias must collapse, different IDs with equal labels stay separate: %+v", peers)
	}
	if p := BuildHubPage(peers); p.NeedsCount != 2 || len(p.Rows) != 2 {
		t.Fatalf("fleet totals after self alias: %+v", p)
	}
}

func TestHubAliasFailoverUsesFreshVerifiedRoute(t *testing.T) {
	h := fleetCachedHub(fleetSummary("r-one", "box-a", "Workshop"), fleetSummary("r-one", "box-a", "Workshop"))
	h.state[h.Peers[0]].err = "unreachable"
	peers := h.list(nil)
	if len(peers) != 1 || peers[0].URL != h.Peers[1] || peers[0].Stale || peers[0].Error != "" {
		t.Fatalf("fresh alternate must provide the one current snapshot: %+v", peers)
	}
	if p := BuildHubPage(peers); p.NeedsCount != 1 || p.Needs[0].Base != h.Peers[1] {
		t.Fatalf("action must use the healthy configured alias: %+v", p)
	}
	h.state[h.Peers[0]].err = ""
	h.state[h.Peers[0]].sum = fleetSummary("r-one", "", "Workshop")
	if peers = h.list(nil); len(peers) != 1 || peers[0].URL != h.Peers[1] {
		t.Fatal("an alias lacking a coordinator must not hide a verified origin route")
	}
	h.state[h.Peers[1]].okAt = fleetTestNow.Add(-2 * time.Minute)
	h.state[h.Peers[0]].okAt = fleetTestNow.Add(-3 * time.Minute)
	if p := BuildHubPage(h.list(nil)); p.NeedsCount != 0 || p.Left != 1 {
		t.Fatalf("all aliases stale: no actionable total, one excluded factory: %+v", p)
	}
}

func TestHubAmbiguousIdentityIsVisibleButNotActionable(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		summaries []*Summary
	}{
		{"conflicting coordinators", []*Summary{fleetSummary("r-one", "box-a", "Workshop"), fleetSummary("r-one", "box-b", "Workshop")}},
		{"missing ID", []*Summary{fleetSummary("", "box-a", "Workshop")}},
		{"multiple coordinators", []*Summary{func() *Summary {
			s := fleetSummary("r-one", "box-a", "Workshop")
			s.Machines = append(s.Machines, SummaryMachine{Name: "box-b", Coordinator: true})
			return s
		}()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := fleetCachedHub(tc.summaries...)
			handler, err := HubHandler(h, false)
			if err != nil {
				t.Fatal(err)
			}
			peers := h.list(nil)
			if len(peers) != 1 || peers[0].Error == "" || !peers[0].Stale {
				t.Fatalf("ambiguous identity must expose Error and Stale for cached origin resolvers: %+v", peers)
			}
			if p := BuildHubPage(peers); p.NeedsCount != 0 || p.Left != 1 || len(p.Needs) != 1 || p.Needs[0].Kind != "system" {
				t.Fatalf("identity problem may be inspected but cannot contribute decisions: %+v", p)
			}
			_, body := obsGet(t, handler, "/all")
			if strings.Contains(body, "/#ask-7") || !strings.Contains(strings.ToLower(body), "identity") {
				t.Error("ambiguous identity needs a visible explanation without an actionable question link")
			}
		})
	}
}

type fleetRejectTransport struct{ calls int }

func (r *fleetRejectTransport) RoundTrip(*http.Request) (*http.Response, error) {
	r.calls++
	return nil, fmt.Errorf("unexpected peer request")
}

func TestHubIdentityListOnlyReadsCachedSnapshots(t *testing.T) {
	h := fleetCachedHub(fleetSummary("r-one", "box-a", "Workshop"), fleetSummary("r-one", "box-a", "Workshop"))
	transport := &fleetRejectTransport{}
	h.client = &http.Client{Transport: transport}
	for _, state := range h.state {
		state.triedAt = fleetTestNow.Add(-time.Hour)
	}
	before := h.state[h.Peers[0]].sum
	peers := h.list(nil)
	if len(peers) != 1 || transport.calls != 0 || h.state[h.Peers[0]].flight != nil || h.state[h.Peers[0]].sum != before {
		t.Fatalf("identity grouping must remain cache-only and leave cache entries unchanged: rows %d requests %d", len(peers), transport.calls)
	}
}

func TestHubAttentionKeepsDecisionAndOriginTogether(t *testing.T) {
	summary := fleetSummary("r-one", "box-a", "Workshop")
	summary.NeedsYou[0].Text = "Should the new search index keep the old ranking available until every project has completed a successful warm-up, including projects with a large archive of older documents?"
	summary.NeedsYou[0].Title = "Warm the replacement search index without interrupting existing queries"
	summary.NeedsYou[0].PR = "https://example.com/pull/42"
	h := fleetCachedHub(summary)
	handler, err := HubHandler(h, false)
	if err != nil {
		t.Fatal(err)
	}
	_, body := obsGet(t, handler, "/all?theme=dark")
	for _, want := range []string{`<ul class="hub-needs" aria-label="Fleet attention">`, ">" + summary.NeedsYou[0].Text + "</p>", summary.NeedsYou[0].Title, "Data fresh: answered 10s ago", `href="https://a.example/#ask-7">Open question</a>`, `href="https://a.example/task?k=box-a%2FT-42">T-42</a>`, `href="https://example.com/pull/42" rel="noreferrer">Open PR</a>`, `data-label="Data"`, `data-label="Working"`, `data-label="Needs you"`} {
		if !strings.Contains(body, want) {
			t.Errorf("fleet decision lacks %q", want)
		}
	}
	if strings.Count(body, summary.NeedsYou[0].Text) != 1 {
		t.Error("desktop and phone must share one copy of the complete available question")
	}
	if strings.Contains(body, `/#ask-7">Open PR`) {
		t.Error("question action mislabeled as a PR")
	}
	summary.NeedsYou[0].Text = strings.Repeat("Question wording. ", 30)
	_, body = obsGet(t, handler, "/all")
	if !strings.Contains(body, "may have shortened this preview") {
		t.Error("a source-limited preview must disclose that full wording remains at the origin")
	}
}

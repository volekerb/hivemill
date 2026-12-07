package hm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestObsJourneyQuestionLinksReachTheExactInboxRow(t *testing.T) {
	t.Parallel()
	r, store := summaryRunner(t)
	if _, _, err := store.AddAsk(Ask{Project: "www", Task: "T-4", Question: heldAskText("T-4", "tier T3 is above T2", testPR), AskedBy: "runner"}); err != nil {
		t.Fatal(err)
	}
	sum, _ := getSummary(t, r)
	body := pageBody(t, r, "/")
	seen := 0
	for _, need := range sum.NeedsYou {
		if need.Kind != "question" {
			continue
		}
		seen++
		want := fmt.Sprintf("/#ask-%d", need.Ask)
		if need.Href != want {
			t.Errorf("question %d links to %q, want %q", need.Ask, need.Href, want)
		}
		u, err := url.Parse(need.Href)
		if err != nil || u.Path != "/" || u.Fragment == "" {
			t.Fatalf("invalid question destination %q: %v", need.Href, err)
		}
		if n := strings.Count(body, `id="`+u.Fragment+`"`); n != 1 {
			t.Errorf("question %d has %d matching inbox rows, want one", need.Ask, n)
		}
	}
	if seen != 2 {
		t.Fatalf("fixture needs a standalone question and a held-run question, got %d", seen)
	}
}

func TestObsJourneyHubLabelsMatchTheirDestinations(t *testing.T) {
	const pr = "https://github.com/demo/app/pull/42"
	sum := Summary{API: ObsAPI, Runner: RunnerInfo{ID: "r-workshop", Label: "Workshop"}, NeedsCount: 2, NeedsYou: []Need{
		{Kind: "question", Ask: 42, Href: "/#ask-42", PR: pr, Act: true},
		{Kind: "failed", Task: "T-2", Key: "box-a/T-2", Href: "/task?k=box-a%2FT-2", PR: pr},
		{Kind: "held", Task: "T-3", Key: "box-a/T-3", Href: pr, PR: pr, Act: true},
		{Kind: "system", Href: "/", Text: "the planner is off"},
	}}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/api/obs/v1/summary" {
			http.NotFound(w, req)
			return
		}
		_ = json.NewEncoder(w).Encode(sum)
	}))
	t.Cleanup(peer.Close)
	hub := NewHub([]string{peer.URL})
	h, err := HubHandler(hub, false)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = obsGet(t, h, "/all") // the page never waits for a peer: it asks in the background
	hub.wait()
	code, body := obsGet(t, h, "/all")
	if code != http.StatusOK {
		t.Fatalf("hub status %d", code)
	}
	for _, want := range []string{
		`<a class="btn" href="` + peer.URL + `/#ask-42">Open question</a><a href="` + pr + `" rel="noreferrer">Open PR</a>`,
		`<a class="btn" href="` + peer.URL + `/task?k=box-a%2FT-2">Open task</a><a href="` + pr + `" rel="noreferrer">Open PR</a>`,
		`<a class="btn" href="` + pr + `">Open PR</a>`,
		`<a class="btn" href="` + peer.URL + `/">Open factory</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("hub action missing %s", want)
		}
	}
	for _, wrong := range []string{`/#ask-42">Open PR</a>`, `/task?k=box-a%2FT-2">Open PR</a>`} {
		if strings.Contains(body, wrong) {
			t.Errorf("hub labels a local action as a PR: %s", wrong)
		}
	}
}

func TestObsJourneySpokeSettingsKeepTheHubReturn(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	if err := c.sq.SetCfg("obs_hub_url", " http://192.0.2.9:7461/ "); err != nil {
		t.Fatal(err)
	}
	sess := c.login()
	const link = `<a href="http://192.0.2.9:7461/all?theme=auto">All factories</a>`
	for _, token := range []string{"", sess} {
		for _, path := range []string{"/settings/limits", "/settings/agents", "/settings/projects", "/settings/search?q=machine", "/settings/audit"} {
			w := c.do(http.MethodGet, path, nil, token, nil)
			if w.Code != http.StatusOK || strings.Count(w.Body.String(), link) != 1 {
				t.Errorf("%s signed=%v: status %d, missing or duplicated hub return", path, token != "", w.Code)
			}
		}
	}
	// Hosting a hub takes precedence over a configured external hub, as it does
	// on the factory's non-settings pages.
	c.h.(*obsServer).hub = NewHub(nil)
	w := c.do(http.MethodGet, "/settings/limits", nil, sess, nil)
	if !strings.Contains(w.Body.String(), `<a href="/all?theme=auto">All factories</a>`) || strings.Contains(w.Body.String(), link) {
		t.Fatal("settings did not prefer this factory's own hub")
	}
}

func TestObsJourneyHubReturnRejectsNonWebSchemes(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	for _, value := range []string{"javascript:alert(1)", "data:text/html,hidden", "//hub-a.example"} {
		if err := c.sq.SetCfg("obs_hub_url", value); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"/", "/settings/limits", "/settings/search?q=obs_hub_url"} {
			w := c.do(http.MethodGet, path, nil, "", nil)
			if w.Code != http.StatusOK || strings.Contains(w.Body.String(), ">All factories</a>") {
				t.Errorf("%s rendered a hub return for %q or did not load", path, value)
			}
		}
	}
}

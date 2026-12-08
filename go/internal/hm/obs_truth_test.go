package hm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The console's truth contract: a narrowed page shows the project's numbers or says "all projects"; a peer's numbers
// carry their age and state and are never summed when not current; /all never waits for a peer; polling is an
// estimate; every page says when its data was read.

// twoProjects is summaryRunner (project www: working, in CI, to merge, held, a question; no merges) plus project docs
// with one working run and one merge today, and a weekly cap.
func twoProjects(t *testing.T) (*Runner, http.Handler) {
	t.Helper()
	// Keep the today sessions on the same calendar day, even when CI runs near midnight.
	now := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	r, s := summaryRunnerAt(t, now)
	at := func(minAgo int) string {
		return now.Add(-time.Duration(minAgo) * time.Minute).Format(time.RFC3339)
	}
	writeEvents(t, r.Log.Path,
		ev(at(10), "task.dispatched", "T-9", "G-2", "docs", "", "", nil),
		ev(at(9), "task.dispatched", "T-8", "G-2", "docs", "", "", nil),
		ev(at(1), "pr.merged", "T-8", "G-2", "docs", "", "", nil),
	)
	// Distinct recorded costs today and earlier in the rolling week prove both scoped amounts.
	for _, x := range []struct {
		project, session string
		minutes          int
		usd              float64
	}{
		{"www", "www-today", 2, 2.5}, {"www", "www-week", 1440, 5},
		{"docs", "docs-today", 2, 11}, {"docs", "docs-week", 1440, 17},
	} {
		writeEvents(t, r.Log.Path, ev(at(x.minutes+1), "session.started", "", "", x.project, x.session, "task", nil),
			cost(ev(at(x.minutes), "session.ended", "", "", x.project, x.session, "task", nil), x.usd, 100, 20))
	}
	_ = s.SetCfg("weekly_budget_usd", "500")
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	h.(*obsServer).now = func() time.Time { return now }
	return r, h
}

func homeNum(t *testing.T, body, label string) string {
	t.Helper()
	m := regexp.MustCompile(`<dt>` + regexp.QuoteMeta(label) + `</dt><dd[^>]*>([^<]*)</dd>`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no %q figure on Home", label)
	}
	return m[1]
}

func shippedWeek(t *testing.T, body string) string {
	t.Helper()
	m := regexp.MustCompile(`<span class="k">Merged, last 7 days</span><span class="v">(\d+)</span><span class="sub">(\d+) today</span>`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no Shipped tile:\n%s", body)
	}
	return m[1] + "/" + m[2]
}

func TestHomeProjectFilterShowsTheProjectsOwnFiguresOrSaysAllProjects(t *testing.T) {
	_, h := twoProjects(t)
	_, all := obsGet(t, h, "/")
	_, www := obsGet(t, h, "/?project=www")
	_, docs := obsGet(t, h, "/?project=docs")

	// Compact status remains scoped; the held count belongs to the attention queue.
	for name, tc := range map[string]struct{ body, counts, shipped string }{
		"":     {all, "2,1,1", "1/1"},
		"www":  {www, "1,1,1", "0/0"},
		"docs": {docs, "1,0,0", "1/1"},
	} {
		if got := []string{homeNum(t, tc.body, "Working"), homeNum(t, tc.body, "In CI"), homeNum(t, tc.body, "To merge")}; strings.Join(got, ",") != tc.counts {
			t.Errorf("%q compact status: %v, want %s", name, got, tc.counts)
		}
		if strings.Contains(tc.body, `id="shipped-h"`) || strings.Contains(tc.body, `<dt>Needs you</dt>`) || strings.Contains(tc.body, `<dt>Held</dt>`) {
			t.Errorf("%q duplicates attention or history on the default view", name)
		}
		_, results := obsGet(t, h, "/?tab=results&project="+name)
		if got := shippedWeek(t, results); got != tc.shipped {
			t.Errorf("%q shipped in Results: %s, want %s", name, got, tc.shipped)
		}
	}
	for _, tc := range []struct{ body, amount string }{
		{all, `<b>$13.50</b> <span class="muted">$35.50 this week`},
		{www, `<b>$2.50</b> <span class="muted">$7.50 this week · all projects: $35.50 of $500.00 this week`},
		{docs, `<b>$11.00</b> <span class="muted">$28.00 this week · all projects: $35.50 of $500.00 this week`},
	} {
		if !strings.Contains(tc.body, tc.amount) {
			t.Errorf("project cost scope lacks %q", tc.amount)
		}
	}
	if !strings.Contains(docs, `<h2 id="current-work-h">Current work in docs</h2>`) {
		t.Error("the compact work summary must name its project scope")
	}
	_, res := obsGet(t, h, "/?project=docs&tab=results")
	if !strings.Contains(res, `<h2 id="shipped-h">Shipped in docs</h2>`) || !strings.Contains(res, `<h2>Projects</h2>`) {
		t.Error("Results retains the selected project's shipping history and project table")
	}

	// what stays factory-wide says so, on either project
	for name, body := range map[string]string{"www": www, "docs": docs} {
		for _, want := range []string{
			"<dt>Planner</dt>",
			`<span class="n">plan usage: all projects</span>`,
			`<span class="k">Spent today in ` + name + `</span>`,
			"· all projects: ",
			"The boss and the planner serve all projects.",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: missing %q", name, want)
			}
		}
	}
	_, act := obsGet(t, h, "/?project=docs&tab=activity")
	for _, want := range []string{`<h2>Planner <span class="muted">all projects</span></h2>`, `<h2 id="machines">Machines <span class="muted">all projects</span></h2>`} {
		if !strings.Contains(act, want) {
			t.Errorf("activity tab: missing %q", want)
		}
	}
}

// peerSum is a peer's summary with machines and what waits.
func peerSum(label string, machines, needs int, at time.Time) *Summary {
	s := &Summary{API: 1, Now: at, Runner: RunnerInfo{ID: "r-" + label, Label: label}, NeedsCount: needs, NeedsYou: []Need{}, Counts: SummaryCounts{Working: 2}}
	for i := 0; i < machines; i++ {
		s.Machines = append(s.Machines, SummaryMachine{Name: label + string(rune('a'+i)), Label: label})
	}
	return s
}

func TestHubPeersShowTheirAgeAndStaleOrFailedNumbersAreNotSummed(t *testing.T) {
	r, s := summaryRunner(t)
	fresh, stale, failed := "http://192.0.2.10:7461", "http://192.0.2.11:7461", "http://192.0.2.12:7461"
	_ = s.SetCfg("obs_peers", fresh+","+stale+","+failed)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	hub := h.(*obsServer).hub
	clock := time.Now()
	hub.now = func() time.Time { return clock }
	// every peer was tried just now, so nothing is asked over the network in this test
	hub.state[fresh] = &hubPeerState{sum: peerSum("Pilot", 2, 1, clock), okAt: clock.Add(-12 * time.Second), triedAt: clock}
	hub.state[stale] = &hubPeerState{sum: peerSum("Annex", 3, 5, clock), okAt: clock.Add(-3 * time.Minute), triedAt: clock}
	hub.state[failed] = &hubPeerState{sum: peerSum("Depot", 4, 7, clock), okAt: clock.Add(-5 * time.Minute), triedAt: clock, err: "unreachable"}

	sum, _ := getSummary(t, r)
	_, body := obsGet(t, h, "/all")
	for _, want := range []string{
		`<td class="freshness" data-label="Data">fresh: answered 12s ago`,
		`<span class="warn">stale: last answer 3m ago</span>`,
		`<span class="bad">failed: unreachable; last answer 5m ago</span>`,
		`2 factories not counted: no current answer: the count leaves out their old numbers.`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/all misses %q", want)
		}
	}
	if !strings.Contains(body, ">"+itoa(sum.NeedsCount+1)+" need") {
		t.Errorf("the needs count sums this factory and the fresh peer only (%d):\n%s", sum.NeedsCount+1, shellSection(t, body, `<p class="summary">`, "</p>"))
	}
	tree := shellSection(t, body, `<nav aria-label="Factories and projects">`, "</nav>")
	for _, want := range []string{
		`Pilot<span class="n">2 open</span></a><span class="pa">answered 12s ago</span>`,
		`Annex<span class="n">2 open</span></a><span class="pa warn">stale: answered 3m ago</span>`,
		`Depot<span class="n">2 open</span></a><span class="pa bad">failed: unreachable; answered 5m ago</span>`,
	} {
		if !strings.Contains(tree, want) {
			t.Errorf("the rail misses %q:\n%s", want, tree)
		}
	}
	if strings.Contains(tree, `<i class="dot"></i><span class="vh">Waits for you: </span>Annex`) || strings.Contains(tree, `Waits for you: </span>Depot`) {
		t.Error("a stale or failed peer's old needs do not light the dot")
	}
	mach := shellSection(t, body, `<section class="mach"`, "</section>")
	want := "this factory: " + plural(len(sum.Machines), "machine", "machines") + " · all factories: " + plural(len(sum.Machines)+2, "machine", "machines") +
		" (2 factories not counted: no current answer)"
	if !strings.Contains(mach, want) {
		t.Errorf("machines over all factories leave out the stale and failed peers and say so, want %q:\n%s", want, mach)
	}
	// time passes with no new answer: the ages on the page grow, they are not the ages at fetch time
	clock = clock.Add(10 * time.Second)
	hub.state[fresh].triedAt, hub.state[stale].triedAt, hub.state[failed].triedAt = clock, clock, clock
	if _, b := obsGet(t, h, "/"); !strings.Contains(b, `<span class="pa">answered 22s ago</span>`) {
		t.Errorf("the rail's age is counted now:\n%s", shellSection(t, b, `<nav aria-label="Factories and projects">`, "</nav>"))
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// lockedClock is a clock a test moves while the hub's background asks read it.
type lockedClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *lockedClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *lockedClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func TestHubAllNeverWaitsForASlowPeer(t *testing.T) {
	var hits int32
	release, entered := make(chan struct{}), make(chan struct{}, 4)
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/api/obs/v1/summary" {
			http.NotFound(w, req)
			return
		}
		if atomic.AddInt32(&hits, 1) > 1 { // the first ask answers; later ones hang until released
			entered <- struct{}{}
			<-release
		}
		_ = json.NewEncoder(w).Encode(peerSum("Slow", 1, 1, time.Now()))
	}))
	t.Cleanup(slow.Close)
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free) // runs before slow.Close, which waits for the handler
	ok := peerServer(t, "Pilot", nil, nil)

	hub := NewHub([]string{slow.URL, ok.URL})
	hub.timeout = time.Hour // only the test ends the slow ask
	clock := &lockedClock{t: time.Now()}
	hub.now = clock.now
	h, err := HubHandler(hub, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := hub.Factories(context.Background(), nil); got[0].Summary == nil || got[1].Summary == nil {
		t.Fatalf("both peers answer once: %+v", got)
	}
	clock.add(2 * time.Minute) // both answers are past the TTL and stale

	get := func() string {
		done := make(chan string, 1)
		go func() { _, b := obsGet(t, h, "/all"); done <- b }()
		select {
		case b := <-done:
			return b
		case <-time.After(30 * time.Second): // a guard against a hang, not a wait: the page answers at once
			t.Fatal("/all waited for a peer that does not answer")
			return ""
		}
	}
	body := get()
	<-entered // the background ask reached the slow peer, which still holds it
	for _, want := range []string{"stale: last answer 2m ago; refreshing", `<span class="pa warn">stale: answered 2m ago, refreshing</span>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the slow peer's row misses %q:\n%s", want, body)
		}
	}
	// a second page while the ask hangs: it joins that ask (single flight) and still does not wait
	body = get()
	if !strings.Contains(body, "; refreshing</span>") {
		t.Error("the second page says the peer is still refreshing")
	}
	if n := atomic.LoadInt32(&hits); n != 2 {
		t.Errorf("one ask in flight per peer: the slow peer was asked %d times", n)
	}
	free()
	hub.wait()
	body = get()
	if !strings.Contains(body, `<td class="freshness" data-label="Data">fresh: answered 0s ago`) || strings.Contains(body, "; refreshing") || strings.Contains(body, ", refreshing") {
		t.Errorf("after the answer the row is fresh:\n%s", body)
	}
	if n := atomic.LoadInt32(&hits); n != 2 {
		t.Errorf("within the TTL nobody is asked again: %d", n)
	}
}

func TestSpendPollingIsAnEstimateNotWaste(t *testing.T) {
	_, h := pollingFixture(t, 8, 3, 2, 0.6) // 36%
	p, html := spendBanners(t, h)
	if p.PollingUSD != 3.6 || p.PollingPct != 36 {
		t.Fatalf("the numbers do not change: %+v", p)
	}
	if len(html) != 1 || !strings.Contains(html[0], "Session-start estimate: $3.60 (36% of spend).") {
		t.Fatalf("the banner names the cohort estimate: %q", html)
	}
	_, body := obsGet(t, h, "/spend")
	if !strings.Contains(body, "These model-priced estimates do not establish wasted work or actual billing. "+PollingHow) {
		t.Error("the separate section explains the heuristic and avoids claiming waste")
	}
	if regexp.MustCompile(`>Polling is \d`).MatchString(body) || strings.Contains(PollingHow, "'") {
		t.Error("no line states the polling share as a measured fact")
	}
}

func TestEveryConsolePageSaysWhenItsDataWasRead(t *testing.T) {
	r, _ := summaryRunner(t)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 7, 9, 4, 5, 0, time.UTC)
	h.(*obsServer).now = func() time.Time { return at }
	hhmmss := asLocal(at).Format("15:04:05")
	for path, reload := range map[string]string{
		"/?project=www&tab=activity": "/?project=www&amp;refresh=1&amp;tab=activity",
		"/tasks":                     "/tasks?refresh=1",
		"/spend?days=7&by=task":      "/spend?by=task&amp;days=7&amp;refresh=1",
		"/settings/projects":         "/settings/projects?refresh=1",
	} {
		code, body := obsGet(t, h, path)
		want := `<p class="asof"><span>As of ` + hhmmss + ` (local)</span><span class="reload-group"><a class="btn" href="` + reload + `">Reload to update</a><span>at most every 2s</span></span></p>`
		if code != 200 || strings.Count(body, `<p class="asof">`) != 1 || !strings.Contains(body, want) {
			t.Errorf("%s (%d): want once %s", path, code, want)
		}
	}
	// a hub with no factory behind it, on its own clock
	hub := NewHub(nil)
	hub.now = func() time.Time { return at }
	alone, err := HubHandler(hub, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, body := obsGet(t, alone, "/all"); !strings.Contains(body, `As of `+hhmmss+` (local)</span><span class="reload-group"><a class="btn" href="/all?refresh=1">Reload to update</a>`) {
		t.Error("the hub page says when its answers were read")
	}
}

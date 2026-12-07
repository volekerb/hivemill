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
	r, s := summaryRunner(t)
	at := func(minAgo int) string {
		return time.Now().UTC().Add(-time.Duration(minAgo) * time.Minute).Format(time.RFC3339)
	}
	writeEvents(t, r.Log.Path,
		ev(at(10), "task.dispatched", "T-9", "G-2", "docs", "", "", nil),
		ev(at(9), "task.dispatched", "T-8", "G-2", "docs", "", "", nil),
		ev(at(1), "pr.merged", "T-8", "G-2", "docs", "", "", nil),
	)
	_ = s.SetCfg("weekly_budget_usd", "500")
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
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

	// unfiltered: the factory's figures, worded as before
	if !strings.Contains(all, "2 things wait for you, and 4 runs are in progress.") {
		t.Errorf("all projects lead:\n%s", shellSection(t, all, `<p class="lead homelead">`, "</p>"))
	}
	if got := []string{homeNum(t, all, "Working"), homeNum(t, all, "In CI"), homeNum(t, all, "Held")}; strings.Join(got, ",") != "2,1,1" {
		t.Errorf("all projects counts: %v", got)
	}
	if shippedWeek(t, all) != "1/1" || !strings.Contains(all, "<dt>Planner</dt>") || strings.Contains(all, "all projects:") {
		t.Errorf("unfiltered Home is unchanged: shipped %s", shippedWeek(t, all))
	}

	// www: its own counts, no merges; the question waits in www
	if !strings.Contains(www, "In www: 2 things wait for you, and 3 runs are in progress.") {
		t.Errorf("www lead:\n%s", shellSection(t, www, `<p class="lead homelead">`, "</p>"))
	}
	if got := []string{homeNum(t, www, "Working"), homeNum(t, www, "In CI"), homeNum(t, www, "Held")}; strings.Join(got, ",") != "1,1,1" {
		t.Errorf("www counts: %v", got)
	}
	if shippedWeek(t, www) != "0/0" {
		t.Errorf("www shipped: %s", shippedWeek(t, www))
	}

	// docs: one working run, one merge today, nothing waits
	if !strings.Contains(docs, "In docs: nothing waits for you, and 1 run is in progress.") {
		t.Errorf("docs lead:\n%s", shellSection(t, docs, `<p class="lead homelead">`, "</p>"))
	}
	if got := []string{homeNum(t, docs, "Working"), homeNum(t, docs, "In CI"), homeNum(t, docs, "Held"), homeNum(t, docs, "Needs you")}; strings.Join(got, ",") != "1,0,0,0" {
		t.Errorf("docs counts: %v", got)
	}
	if shippedWeek(t, docs) != "1/1" {
		t.Errorf("docs shipped: %s", shippedWeek(t, docs))
	}
	if !strings.Contains(docs, `<h2 id="shipped-h">Shipped in docs</h2>`) || !strings.Contains(docs, `working or judging in docs</span>`) {
		t.Error("docs: the shipped and agents panels name the project")
	}
	_, res := obsGet(t, h, "/?project=docs&tab=results")
	if !strings.Contains(res, "In docs: 1 merged today, 0 waiting to merge. All projects: $0 of $500 spent this week.") {
		t.Errorf("docs results line:\n%s", shellSection(t, res, `<p class="summary">`, "</p>"))
	}
	if !regexp.MustCompile(`Results <span class="n" title="merged in the last 30 days">1</span>`).MatchString(res) {
		t.Error("the Results tab counts the project's merges, not the missing all-projects line")
	}

	// what stays factory-wide says so, on either project
	for name, body := range map[string]string{"www": www, "docs": docs} {
		for _, want := range []string{
			"<dt>Planner, all projects</dt>",
			`<span class="n">plan usage: all projects</span>`,
			`<span class="k">Spent today in ` + name + `</span>`,
			"· all projects: ",
			"The boss and the planner serve all projects.",
			`things wait for you in all projects</a>`,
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
	if len(html) != 1 || !strings.Contains(html[0], "Estimated polling is 36% of spend ($3.60). "+PollingHow) {
		t.Fatalf("the banner names an estimate and says how it is made: %q", html)
	}
	_, body := obsGet(t, h, "/spend")
	if !strings.Contains(body, "Polling is an estimate, not measured waste, and is not counted in the waste total. "+PollingHow) {
		t.Error("the Waste panel says polling is an estimate outside the waste total")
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
		"/?project=www&tab=activity": "/?project=www&amp;tab=activity",
		"/tasks":                     "/tasks",
		"/spend?days=7&by=task":      "/spend?by=task&amp;days=7",
		"/settings/projects":         "/settings/projects",
	} {
		code, body := obsGet(t, h, path)
		want := `<p class="asof">As of ` + hhmmss + ` (local) · <a href="` + reload + `">Reload to update</a></p>`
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
	if _, body := obsGet(t, alone, "/all"); !strings.Contains(body, `As of `+hhmmss+` (local) · <a href="/all">Reload to update</a>`) {
		t.Error("the hub page says when its answers were read")
	}
}

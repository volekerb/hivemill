package hm

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func snapshotTime(t *testing.T, body string, want time.Time) {
	t.Helper()
	if !strings.Contains(body, "As of "+asLocal(want).Format("15:04:05")+" (local)") {
		t.Fatalf("snapshot must retain its actual read time %s", want)
	}
}

func TestObsReloadUpdatesHomeAndBoardInsideCacheTTL(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	r, _ := summaryRunnerAt(t, at)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	s := h.(*obsServer)
	clock := at
	s.now = func() time.Time { return clock }
	s.warmUsages()
	waitUsageRefresh(t, s)
	for _, path := range []string{"/?project=www", "/board?project=www", "/board?project=docs"} {
		rawColdGet(t, h, path)
	}
	writeEvents(t, r.Log.Path,
		ev(at.Add(time.Second).Format(time.RFC3339), "task.dispatched", "T-NEW-WWW", "G-1", "www", "", "", nil),
		ev(at.Add(time.Second).Format(time.RFC3339), "task.dispatched", "T-NEW-DOCS", "G-2", "docs", "", "", nil))
	clock = at.Add(3 * time.Second)
	home := rawColdGet(t, h, "/?project=www")
	if homeNum(t, home, "Working") != "1" {
		t.Fatal("ordinary Home should still use its bounded cache")
	}
	snapshotTime(t, home, at)
	board := rawColdGet(t, h, "/board?project=www")
	if strings.Contains(board, "T-NEW-WWW") {
		t.Fatal("ordinary Board unexpectedly bypassed cache")
	}
	snapshotTime(t, board, at)
	loads, builds := loadObsCalls.Load(), summaryBuilds.Load()
	home = rawColdGet(t, h, "/?project=www&theme=dark&refresh=1")
	if homeNum(t, home, "Working") != "2" {
		t.Fatal("explicit Reload did not show runtime change inside TTL")
	}
	snapshotTime(t, home, clock)
	if loadObsCalls.Load()-loads != 1 || summaryBuilds.Load()-builds != 1 {
		t.Fatal("Reload must use one event load and one summary build")
	}
	for _, project := range []string{"www", "docs"} {
		page := rawColdGet(t, h, "/board?project="+project+"&refresh=1")
		if !strings.Contains(page, "T-NEW-"+strings.ToUpper(project)) {
			t.Fatalf("Reload did not refresh Board project %s", project)
		}
		snapshotTime(t, page, clock)
	}
	// An immediate burst retains both snapshots, with the old timestamp and an explicit minimum interval.
	oldBoard := s.boards["www"]
	builds = summaryBuilds.Load()
	clock = clock.Add(time.Second)
	for range 4 {
		home = rawColdGet(t, h, "/?project=www&refresh=1")
		snapshotTime(t, home, at.Add(3*time.Second))
		if !strings.Contains(home, "at most every 2s") {
			t.Fatal("Reload must disclose its minimum interval")
		}
		rawColdGet(t, h, "/board?project=www&refresh=1")
	}
	if summaryBuilds.Load() != builds || s.boards["www"] != oldBoard {
		t.Fatal("Reload burst rebuilt a snapshot inside the minimum interval")
	}
}

func TestObsReloadKeepsContextWithoutPropagatingTheTrigger(t *testing.T) {
	r, _ := summaryRunner(t)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	_, body := obsGet(t, h, "/board?project=www&theme=dark&view=all&t=box-a%2FT-1&refresh=1")
	if !strings.Contains(body, `href="/board?project=www&amp;refresh=1&amp;t=box-a%2FT-1&amp;theme=dark&amp;view=all"`) {
		t.Fatal("Reload lost page context")
	}
	// Reload is the only link that carries the one-shot trigger; detail, theme, scope and form links do not inherit it.
	for _, line := range strings.Split(strings.ReplaceAll(body, "<", "\n<"), "\n") {
		if strings.Contains(line, "refresh=") && !strings.Contains(line, ">Reload") {
			t.Fatalf("one-shot trigger leaked: %s", line)
		}
	}
	s := h.(*obsServer)
	before := s.sum
	req := httptest.NewRequest(http.MethodHead, "/?refresh=1", nil)
	req.Host = "127.0.0.1:7461"
	s.now = func() time.Time { return before.Now.Add(3 * time.Second) }
	h.ServeHTTP(httptest.NewRecorder(), req)
	if s.sum != before {
		t.Fatal("HEAD must not force a refresh")
	}
}

func TestObsReloadDoesNotWaitForOrRestartColdPricing(t *testing.T) {
	h, s, release := coldHomeServer(t, false)
	defer release()
	at := s.now()
	rawColdGet(t, h, "/")
	flight := s.pricing
	builds := summaryBuilds.Load()
	s.now = func() time.Time { return at.Add(3 * time.Second) }
	body := rawColdGet(t, h, "/?refresh=1")
	if !strings.Contains(body, "Calculating") || s.pricing != flight {
		t.Fatal("Reload must keep the same pending pricing flight")
	}
	if summaryBuilds.Load()-builds != 1 {
		t.Fatal("cold Reload must build only once from the pending snapshot")
	}
}

func TestObsReloadLeavesAPICacheAndCurrentTaskEvidenceIndependent(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	r, _ := summaryRunnerAt(t, at)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	srv := h.(*obsServer)
	clock := at
	srv.now = func() time.Time { return clock }
	srv.warmUsages()
	waitUsageRefresh(t, srv)
	rawColdGet(t, h, "/")
	rawColdGet(t, h, "/board?project=www")
	original := srv.sum
	oldBoard := srv.boards["www"]
	writeEvents(t, r.Log.Path, ev(at.Add(time.Second).Format(time.RFC3339), "pr.merged", "T-1", "G-1", "www", "", "", nil))
	clock = at.Add(3 * time.Second)
	var sum Summary
	if err := json.Unmarshal([]byte(rawColdGet(t, h, "/api/obs/v1/summary?refresh=1")), &sum); err != nil {
		t.Fatal(err)
	}
	if !sum.Now.Equal(at) || srv.sum != original {
		t.Fatal("HTML reload trigger changed summary API TTL")
	}
	rawColdGet(t, h, "/api/obs/v1/board?project=www&refresh=1")
	if srv.boards["www"] != oldBoard {
		t.Fatal("HTML reload trigger changed Board API TTL")
	}
	body := rawColdGet(t, h, "/task?k=box-a%2FT-1")
	if !strings.Contains(body, "Merged after") {
		t.Fatal("cached shell summary replaced fresh task evidence")
	}
	snapshotTime(t, body, at) // the combined page still labels the older shell snapshot honestly
	loads, builds := loadObsCalls.Load(), summaryBuilds.Load()
	body = rawColdGet(t, h, "/?machine=box-a&project=www&refresh=1")
	if srv.sum.Counts.Working != 0 {
		t.Fatal("filtered Reload lost the factory summary's runtime update")
	}
	if loadObsCalls.Load()-loads != 1 || summaryBuilds.Load()-builds != 1 {
		t.Fatal("filtered Reload repeated an event load or summary build")
	}
}

func TestObsSnapshotNamesOldestIncludedRead(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Second)
	r, _ := summaryRunnerAt(t, at)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	srv := h.(*obsServer)
	srv.now = func() time.Time { return at }
	srv.warmUsages()
	waitUsageRefresh(t, srv)
	costAt := at.Add(-time.Minute)
	srv.mu.Lock()
	srv.priced = costAt
	srv.priceAttempt = time.Now()
	srv.mu.Unlock()
	snapshotTime(t, rawColdGet(t, h, "/"), costAt)
	peerAt := at.Add(-2 * time.Minute)
	const peer = "http://192.0.2.10:7461"
	hub := NewHub([]string{peer})
	hub.now = func() time.Time { return at }
	hub.quiet = true
	hub.state[peer] = &hubPeerState{sum: peerSum("Other factory", 1, 0, peerAt), okAt: peerAt, triedAt: at}
	srv.hub = hub
	snapshotTime(t, rawColdGet(t, h, "/"), peerAt)
}

func TestObsReloadPinsSpecialSettingsLoaders(t *testing.T) {
	t.Run("machines and invalid POST", func(t *testing.T) {
		c := newConsoleRig(t)
		srv := c.h.(*obsServer)
		at := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
		clock := at
		srv.now = func() time.Time { return clock }
		c.r.Log.Machine = c.r.Machine()
		if err := c.sq.SetCfg("session_machines", "box-b"); err != nil {
			t.Fatal(err)
		}
		sess := c.login()
		srv.warmUsages()
		waitUsageRefresh(t, srv)
		first := rawColdGet(t, c.h, "/settings/machines")
		table := shellSection(t, first, `<table class="smach">`, `</table>`)
		if strings.Contains(table, `<td class="num">1</td>`) {
			t.Fatal("fixture starts with a running session")
		}
		if err := c.sq.PutRun(&Run{Task: "T-1", Project: "www", State: Working}); err != nil {
			t.Fatal(err)
		}
		clock = at.Add(3 * time.Second)
		loads, builds := loadObsCalls.Load(), summaryBuilds.Load()
		page := rawColdGet(t, c.h, "/settings/machines?refresh=1&project=www&theme=dark")
		table = shellSection(t, page, `<table class="smach">`, `</table>`)
		if !strings.Contains(table, `<td class="num">1</td>`) {
			t.Fatal("Reload updated shell but left old machine readings")
		}
		if loadObsCalls.Load()-loads != 1 || summaryBuilds.Load()-builds != 1 {
			t.Fatal("Machines must share one read/build with its shell")
		}
		clock = at.Add(6 * time.Second)
		builds = summaryBuilds.Load()
		bad := c.post("/settings/machines?refresh=1&project=www", url.Values{"csrf": {csrfToken(sess)}, "op": {"cap"}, "max_concurrent": {"two"}}, sess)
		if bad.Code != http.StatusUnprocessableEntity || !strings.Contains(bad.Body.String(), `value="two"`) {
			t.Fatal("invalid machine form lost validation/input")
		}
		if summaryBuilds.Load() != builds {
			t.Fatal("POST trigger forced a snapshot rebuild")
		}
	})
	t.Run("models", func(t *testing.T) {
		c := newConsoleRig(t)
		srv := c.h.(*obsServer)
		at := time.Now().UTC().Truncate(time.Second)
		clock := at
		srv.now = func() time.Time { return clock }
		srv.warmUsages()
		waitUsageRefresh(t, srv)
		rawColdGet(t, c.h, "/settings/models")
		clock = at.Add(3 * time.Second)
		loads, builds := loadObsCalls.Load(), summaryBuilds.Load()
		rawColdGet(t, c.h, "/settings/models?refresh=1&project=www&theme=dark")
		if loadObsCalls.Load()-loads != 1 || summaryBuilds.Load()-builds != 1 {
			t.Fatalf("Models Reload: %d event reads, %d builds", loadObsCalls.Load()-loads, summaryBuilds.Load()-builds)
		}
	})
}

type reloadSlowRunStore struct {
	Store
	entered, release chan struct{}
	once             sync.Once
	calls            atomic.Int32
}

func (s *reloadSlowRunStore) Runs() ([]Run, error) {
	s.calls.Add(1)
	s.once.Do(func() { close(s.entered); <-s.release })
	return s.Store.Runs()
}

func TestObsBoardReloadBurstStartsAtBuildPublication(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Second)
	r, _ := summaryRunnerAt(t, at)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	srv := h.(*obsServer)
	var elapsed atomic.Int64
	srv.now = func() time.Time { return at.Add(time.Duration(elapsed.Load()) * time.Second) }
	o, _, err := srv.load(ObsFilter{})
	if err != nil {
		t.Fatal(err)
	}
	slow := &reloadSlowRunStore{Store: r.Store, entered: make(chan struct{}), release: make(chan struct{})}
	r.Store = slow
	var free sync.Once
	release := func() { free.Do(func() { close(slow.release) }) }
	defer release()
	done := make(chan *Board, 2)
	go func() { done <- srv.boardReload(o, "www", true) }()
	<-slow.entered
	elapsed.Store(3) // the first real build is still blocked, beyond the reload interval
	next := *o
	next.Now = srv.now()
	queued := make(chan struct{})
	go func() { close(queued); done <- srv.boardReload(&next, "www", true) }()
	<-queued
	release()
	receive := func() *Board {
		select {
		case b := <-done:
			return b
		case <-time.After(5 * time.Second):
			t.Fatal("queued Board reload did not finish")
			return nil
		}
	}
	a, b := receive(), receive()
	if a != b || slow.calls.Load() != 1 {
		t.Fatal("queued reload rebuilt immediately after a slow build published")
	}
	if !a.Now.Equal(at) {
		t.Fatal("publication time replaced the actual Board read time")
	}
}

func TestObsFleetSnapshotIncludesDisplayedCostRead(t *testing.T) {
	t.Parallel()
	at := time.Now().UTC().Truncate(time.Second)
	costAt := at.Add(-5 * time.Minute)
	const peer = "http://192.0.2.10:7461"
	sum := peerSum("Other factory", 1, 0, at)
	sum.Spend.TodayUSD, sum.Spend.WeekUSD = 12.5, 42
	sum.Spend.UsageRead = ObsUsageRead{At: costAt.Format(time.RFC3339), Failed: true}
	hub := NewHub([]string{peer})
	hub.now = func() time.Time { return at }
	hub.quiet = true
	hub.state[peer] = &hubPeerState{sum: sum, okAt: at, triedAt: at}
	standalone, err := HubHandler(hub, false)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := summaryRunnerAt(t, at)
	local, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	local.(*obsServer).now = func() time.Time { return at }
	local.(*obsServer).hub = hub
	for _, h := range []http.Handler{standalone, local} {
		_, page := obsGet(t, h, "/all")
		if !strings.Contains(page, "$12.50") {
			t.Fatal("fixture must display the previous priced amount")
		}
		snapshotTime(t, page, costAt)
	}
}

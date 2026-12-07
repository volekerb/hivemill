package hm

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// rawColdGet deliberately bypasses obsGet's completed-data fixture setup.
func rawColdGet(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "127.0.0.1:7461"
		h.ServeHTTP(w, req)
		done <- w
	}()
	select {
	case w := <-done:
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	case <-time.After(5 * time.Second):
		t.Fatalf("%s waited for the blocked transcript reader", path)
		return ""
	}
}

func TestObsUsageColdPagesDoNotWait(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[fail], func(t *testing.T) {
			r := pollingToolFixture(t)
			r.Log.Machine = "box-a"
			now := time.Now().UTC().Format(time.RFC3339)
			e := ev(now, "session.started", "T-0001", "", "p1", "s-one", "task", nil)
			e.Machine = "box-a"
			recorded := ev(now, "session.ended", "T-0001", "", "p1", "s-recorded", "task", nil)
			recorded.Machine = "box-a"
			cost := 14.75
			recorded.CostUSD = &cost
			recorded.Data = map[string]any{"polling_usd": cost}
			writeEvents(t, r.Log.Path, e, recorded)
			if err := r.Store.SetCfg("project_daily_budget_usd", "10000"); err != nil {
				t.Fatal(err)
			}
			h, err := r.ObsHandler()
			if err != nil {
				t.Fatal(err)
			}
			s := h.(*obsServer)
			started, release := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			var once sync.Once
			finish := func() { once.Do(func() { close(release) }) }
			t.Cleanup(func() { finish(); waitUsageRefresh(t, s) })
			s.readUsage = func(ids []string) (map[string]SessUsage, error) {
				if calls.Add(1) == 1 {
					close(started)
				}
				<-release
				if fail && calls.Load() == 1 {
					return nil, errors.New("fixture read failed")
				}
				return readObsUsages(r.Env.UserHome, ids)
			}
			// The same warmup used by serveObs starts before any visitor.
			go s.warmUsages()
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("startup did not start pricing")
			}
			for _, path := range []string{"/", "/spend", "/tasks?sort=cost", "/limits", "/settings/models", "/task?k=box-a/T-0001"} {
				body := rawColdGet(t, h, path)
				if !strings.Contains(body, "Calculating") || strings.Contains(body, "render:") {
					t.Fatalf("%s hides cold state or cannot render", path)
				}
				if path == "/spend" && (strings.Contains(body, `class="v spend-total">$`) || strings.Contains(body, "No tokens in this range")) {
					t.Fatal("cold spend renders incomplete totals/charts as complete")
				}
				if path == "/limits" && strings.Contains(body, "$0.00 spent today") {
					t.Fatal("missing spend shown as zero")
				}
			}
			for _, path := range []string{"/api/obs/now", "/api/obs/spend", "/api/obs/v1/summary", "/api/obs/v1/task?k=box-a/T-0001", "/api/obs/task?k=box-a/T-0001"} {
				body := rawColdGet(t, h, path)
				if !strings.Contains(body, `"incomplete":true`) || !strings.Contains(body, `"refreshing":true`) {
					t.Fatalf("%s lacks explicit incomplete state: %s", path, body)
				}
				if path == "/api/obs/spend" {
					var data struct {
						Spend SpendPage `json:"spend"`
					}
					if err := json.Unmarshal([]byte(body), &data); err != nil {
						t.Fatal(err)
					}
					if data.Spend.Total != cost || len(data.Spend.Banners) != 0 || data.Spend.Limits.Cap.Has || data.Spend.Limits.Cap.Word != "Calculating…" {
						t.Fatalf("recorded cost lost or incomplete cap marked known: %+v", data.Spend)
					}
				}
			}
			if calls.Load() != 1 {
				t.Fatalf("cold visitors started %d scans", calls.Load())
			}
			finish()
			waitUsageRefresh(t, s)
			body := rawColdGet(t, h, "/api/obs/v1/summary")
			var sum Summary
			if err := json.Unmarshal([]byte(body), &sum); err != nil {
				t.Fatal(err)
			}
			if fail {
				if !sum.Spend.UsageRead.Failed || !sum.Spend.UsageRead.Incomplete || sum.Spend.TodayUSD != cost {
					t.Fatalf("cold failure lost recorded costs or metadata: %+v", sum.Spend)
				}
				if body := rawColdGet(t, h, "/spend"); !strings.Contains(body, "unavailable") || strings.Contains(body, `class="v spend-total">$`) {
					t.Fatal("cold failure rendered invented totals")
				}
				if calls.Load() != 1 {
					t.Fatal("failed cold read retried without backoff")
				}
				s.mu.Lock()
				s.priceAttempt = time.Now().Add(-2 * time.Minute)
				s.mu.Unlock()
				rawColdGet(t, h, "/spend")
				waitUsageRefresh(t, s)
				if err := json.Unmarshal([]byte(rawColdGet(t, h, "/api/obs/v1/summary")), &sum); err != nil {
					t.Fatal(err)
				}
				if calls.Load() != 2 || sum.Spend.UsageRead.Failed || sum.Spend.UsageRead.Incomplete || sum.Spend.TodayUSD <= cost {
					t.Fatalf("cold failure did not recover: %+v calls=%d", sum.Spend, calls.Load())
				}
			} else {
				if sum.Spend.UsageRead.Incomplete || sum.Spend.UsageRead.At == "" || sum.Spend.TodayUSD <= cost {
					t.Fatalf("completed read was not published immediately: %+v", sum.Spend)
				}
				if body := rawColdGet(t, h, "/spend"); strings.Contains(body, "Calculating") || !strings.Contains(body, `class="v spend-total">$`) {
					t.Fatal("completed costs did not appear")
				}
			}
		})
	}
}

func TestObsUsageColdRequestStartsOneRead(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	s := &obsServer{readUsage: func(ids []string) (map[string]SessUsage, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return map[string]SessUsage{"known": {USD: 3}}, nil
	}}
	var once sync.Once
	finish := func() { once.Do(func() { close(release) }) }
	t.Cleanup(func() { finish(); waitUsageRefresh(t, s) })
	got, status := s.usages([]string{"known"})
	if len(got) != 0 || !status.Refreshing || !status.Incomplete || status.At != "" {
		t.Fatalf("cold read blocked or pretended complete: %+v %+v", got, status)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("request did not start pricing")
	}
	for range 10 {
		s.usages([]string{"known"})
	}
	if calls.Load() != 1 {
		t.Fatal("duplicate scan")
	}
	finish()
	waitUsageRefresh(t, s)
	got, status = s.usages([]string{"known"})
	if status.Incomplete || got["known"].USD != 3 {
		t.Fatal("completed cold snapshot missing")
	}
}

func TestObsUsageColdPeerTotalsStayUnknown(t *testing.T) {
	r, _ := testRunner(t, "")
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range []struct {
		read ObsUsageRead
		want string
	}{
		{ObsUsageRead{Refreshing: true, Incomplete: true}, "Calculating…"},
		{ObsUsageRead{Failed: true, Incomplete: true}, "Unavailable"},
		{ObsUsageRead{At: "2026-01-01T00:00:00Z"}, "$20.00"},
	} {
		sum := &Summary{Runner: RunnerInfo{Label: "demo-app"}, Spend: SummarySpend{TodayUSD: 20, WeekUSD: 30, UsageRead: state.read}}
		p := &obsPage{Kind: "hub", HubOnly: true, Title: "All factories", HubPg: BuildHubPage([]HubPeer{{URL: "https://example.test", Summary: sum}})}
		w := httptest.NewRecorder()
		renderObs(w, httptest.NewRequest(http.MethodGet, "/all", nil), h.(*obsServer).tmpl, p, http.StatusOK)
		body := w.Body.String()
		if !strings.Contains(body, state.want) || strings.Contains(body, "render:") {
			t.Fatalf("peer freshness not rendered: %s", body)
		}
		if state.read.Pending() && (strings.Contains(body, "$20.00") || strings.Contains(body, "$30.00")) {
			t.Fatal("incomplete peer spend shown as complete")
		}
	}
}

package hm

import (
	"encoding/json"
	"html"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestObsCustomRangeValidation(t *testing.T) {
	t.Parallel()
	_, _, h := insightHandler(t)
	for _, path := range []string{"/spend", "/flow", "/quality", "/changelog", "/tasks", "/api/obs/spend", "/api/obs/flow", "/api/obs/quality", "/api/obs/changelog"} {
		for _, q := range []string{"from=2026-02-01", "to=2026-02-01", "from=wrong&to=2026-02-01", "from=2026-02-30&to=2026-03-01", "from=2026-03-02&to=2026-03-01", "from=2024-01-01&to=2025-01-01", "from=2026-01-01&from=2026-02-01&to=2026-03-01"} {
			code, b := obsGet(t, h, path+"?"+q)
			if code != 400 {
				t.Errorf("%s?%s: %d, want 400", path, q, code)
			}
			if !strings.HasPrefix(path, "/api/") && (!strings.Contains(b, `aria-invalid="true"`) || !strings.Contains(b, "No results loaded") || !strings.Contains(b, `id="range-error"`) || strings.Count(b, `aria-current="page"`) != 1) {
				t.Errorf("%s: no recoverable inline error", path)
			}
		}
		for _, q := range []string{"", "days=7", "from=2024-01-01&to=2024-12-31", "from=2026-02-01&to=2026-02-01"} {
			if code, b := obsGet(t, h, path+"?"+q); code != 200 {
				t.Fatalf("valid %s?%s: %d %s", path, q, code, b)
			}
		}
	}
}

func TestObsCustomRangeCountsAndBoundaries(t *testing.T) {
	t.Parallel()
	var evs []Event
	for _, x := range []struct{ id, at string }{{"before", "2026-01-31T23:59:59.999999999Z"}, {"start", "2026-02-01T00:00:00Z"}, {"end", "2026-02-02T00:59:59.999999999+01:00"}, {"after", "2026-02-02T00:00:00Z"}} {
		evs = append(evs, ev(x.at, "task.dispatched", x.id, "G-1", "demo-app", "", "", nil), ev(x.at, "gate.blocked", x.id, "G-1", "demo-app", "", "", nil), ev(x.at, "pr.merged", x.id, "G-1", "demo-app", "", "", map[string]any{"pr": "https://github.com/example/demo-app/pull/1"}))
		evs = append(evs, ev(x.at, "session.started", x.id, "G-1", "demo-app", x.id, "task", nil))
		e := ev(x.at, "session.ended", x.id, "G-1", "demo-app", x.id, "task", nil)
		v := 2.0
		e.CostUSD = &v
		evs = append(evs, e)
	}
	_, _, h := insightHandler(t, evs...)
	q := "?from=2026-02-01&to=2026-02-01"
	for _, path := range []string{"spend", "flow", "quality", "changelog"} {
		_, b := obsGet(t, h, "/api/obs/"+path+q)
		var x struct {
			Range     map[string]string
			Spend     SpendPage
			Flow      FlowPage
			Quality   QualityPage
			Changelog ChangelogPage
		}
		if err := json.Unmarshal([]byte(b), &x); err != nil {
			t.Fatal(err, b)
		}
		if x.Range["from"] != "2026-02-01" || x.Range["to"] != "2026-02-01" {
			t.Errorf("%s: missing range metadata", path)
		}
		switch path {
		case "spend":
			if x.Spend.Total != 4 || x.Spend.Sessions != 2 || x.Spend.MergedPRs != 2 || len(x.Spend.Daily) != 1 || x.Spend.Daily[0].Day != "2026-02-01" {
				t.Errorf("spend boundary: %+v", x.Spend)
			}
		case "flow":
			if x.Flow.Merged != 2 || len(x.Flow.Tasks) != 2 || len(x.Flow.MergedByDay) != 1 || x.Flow.MergedByDay[0].N != 2 {
				t.Errorf("flow boundary: %+v", x.Flow)
			}
		case "quality":
			if x.Quality.Merged != 2 || x.Quality.Rejections != 2 || x.Quality.NoPrev || len(x.Quality.Weeks) != 12 || x.Quality.Weeks[11].N != 3 {
				t.Errorf("quality selected/prior/context boundaries: %+v", x.Quality)
			}
		case "changelog":
			if x.Changelog.Total != 2 || len(x.Changelog.PerDay) != 1 || x.Changelog.PerDay[0].N != 2 {
				t.Errorf("changelog boundary: %+v", x.Changelog)
			}
		}
	}
	_, b := obsGet(t, h, "/tasks"+q)
	for _, id := range []string{"start", "end"} {
		if !strings.Contains(b, ">"+id+"</a>") {
			t.Errorf("missing selected task %s", id)
		}
	}
	for _, id := range []string{"before", "after"} {
		if strings.Contains(b, ">"+id+"</a>") {
			t.Errorf("outside task %s", id)
		}
	}
}

func TestObsCustomRangeLinksAndControls(t *testing.T) {
	t.Parallel()
	_, _, h := insightHandler(t, qualityTask("2026-01-02", "T-101", "demo-app", true)...)
	for _, path := range []string{"/spend", "/flow", "/quality", "/changelog", "/tasks"} {
		_, b := obsGet(t, h, path+"?from=2026-01-01&to=2026-01-31&theme=light&project=demo-app")
		for _, s := range []string{`name="from" value="2026-01-01"`, `name="to" value="2026-01-31"`, "Last 7 days", "Last 30 days", "Last 90 days", "366 days", "2026-01-01 to 2026-01-31 (UTC)"} {
			if !strings.Contains(b, s) {
				t.Errorf("%s missing %s", path, s)
			}
		}
		for _, m := range regexp.MustCompile(`href="([^"]+)"`).FindAllStringSubmatch(b, -1) {
			u, err := url.Parse(html.UnescapeString(m[1]))
			if err != nil {
				t.Fatal(err)
			}
			q := u.Query()
			if q.Get("days") != "" {
				if q.Has("from") || q.Has("to") {
					t.Errorf("preset still custom: %s", u)
				}
				continue
			}
			if q.Has("sort") || q.Has("by") || q.Has("group") || q.Has("status") || q.Has("k") || q.Get("theme") == "dark" {
				if q.Get("from") != "2026-01-01" || q.Get("to") != "2026-01-31" {
					t.Errorf("lost dates on %s", u)
				}
			}
		}
		if strings.Contains(b, "<script") || strings.Contains(b, " style=") {
			t.Errorf("%s CSP regression", path)
		}
	}
	_, b := obsGet(t, h, "/tasks?from=2026-01-01&to=2026-01-31&q=T-101")
	if !strings.Contains(b, `type="hidden" name="from" value="2026-01-01"`) || !strings.Contains(b, `type="hidden" name="to" value="2026-01-31"`) {
		t.Error("task search drops dates")
	}
}

func TestObsCustomRangeKeepsFullHistoryAndLiveClock(t *testing.T) {
	evs := qualityTask("2026-01-01", "T-old", "demo-app", false, "gate.blocked")
	evs = append(evs, ev("2026-02-01T10:00:00Z", "pr.merged", "T-old", "G-1", "demo-app", "", "", map[string]any{"pr": "https://github.com/example/demo-app/pull/1"}))
	evs = append(evs, qualityTask("2026-03-01", "T-live", "demo-app", false)...)
	o := BuildObs(evs, ObsFilter{}, "box-a", nil, parseTS("2026-03-02T12:00:00Z"))
	rng, err := parseObsRange(url.Values{"from": {"2026-02-01"}, "to": {"2026-02-01"}})
	if err != nil {
		t.Fatal(err)
	}
	o.dateRange = rng
	f := o.BuildFlow(1, "")
	if len(f.Tasks) != 1 || f.Tasks[0].Total < 30*86400 || len(f.Stuck) != 1 || f.Stuck[0].Task != "T-live" || f.Stuck[0].AgeSec != 26*3600 {
		t.Errorf("history or live clock lost: %+v", f)
	}
	if !o.Now.Equal(parseTS("2026-03-02T12:00:00Z")) {
		t.Error("range moved live clock")
	}
}

func TestObsCustomRangePollingEndAndCache(t *testing.T) {
	r, s, h := insightHandler(t)
	putRuns(t, s, &Run{Task: "T-in", State: Merged, Ended: "2026-02-01T23:59:59Z"}, &Run{Task: "T-out", State: Merged, Ended: "2026-02-02T00:00:00Z"})
	a := parseTS("2026-02-01T00:00:00Z")
	b := a.AddDate(0, 0, 1)
	rep, err := r.spendPollingRange(a, b, "", 5)
	if err != nil || rep.Runs != 1 {
		t.Fatalf("polling end: %+v %v", rep, err)
	}
	server := h.(*obsServer)
	x, _ := server.pollingByToolRange(a, b, "")
	if x != nil {
		t.Fatal("cold polling read must be pending")
	}
	waitPollingReads(t, server)
	x, _ = server.pollingByToolRange(a, b, "")
	y, _ := server.pollingByToolRange(a, time.Time{}, "")
	if y != nil {
		t.Fatal("another range must start its own read")
	}
	waitPollingReads(t, server)
	y, _ = server.pollingByToolRange(a, time.Time{}, "")
	if x == nil || y == nil || x.Runs != 1 || y.Runs != 2 {
		t.Errorf("range cache collision: %+v %+v", x, y)
	}
}

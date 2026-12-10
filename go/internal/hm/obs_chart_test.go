package hm

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
)

// spendChart is the Spend chart over the given day totals (task, judge, planner per day), the last day being 2026-11-30.
func spendChart(t *testing.T, days ...[3]float64) (*SpendPage, string) {
	t.Helper()
	o := &Obs{Now: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC), Sessions: map[string]*ObsSession{}, Tasks: map[string]*ObsTask{}}
	for i, d := range days {
		at := o.Now.AddDate(0, 0, i-len(days)+1).Format(time.RFC3339)
		for j, role := range []string{"task", "judge", "planner"} {
			if d[j] > 0 {
				id := fmt.Sprintf("s-%d-%s", i, role)
				o.Sessions[id] = &ObsSession{ID: id, Role: role, Start: at, CostKnown: true, Usage: SessUsage{USD: d[j]}}
			}
		}
	}
	p := o.BuildSpend(30, "", "")
	return p, string(p.Chart)
}

func chartTicks(svg string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`<text class="tick"[^>]*>([^<]*)</text>`).FindAllStringSubmatch(svg, -1) {
		out = append(out, m[1])
	}
	return out
}

func TestObsChartAxisLabels(t *testing.T) {
	// Whole dollars in full below $10,000, never with cents; dates as a person reads them, not on every bar.
	_, svg := spendChart(t, [3]float64{40, 5, 2}, [3]float64{618.41, 100, 10}, [3]float64{0, 0, 0}, [3]float64{130, 0, 9})
	got := strings.Join(chartTicks(svg), "|")
	if want := "$0|$200|$400|$600|$800|18 Nov|20 Nov|22 Nov|24 Nov|26 Nov|28 Nov|30 Nov"; got != want {
		t.Errorf("ticks %s, want %s", got, want)
	}
	if strings.Contains(svg, "11-2") || strings.Contains(svg, ".00<") {
		t.Errorf("an ISO date or cents on an axis:\n%s", svg)
	}
	for name, c := range map[string]struct {
		top  float64
		want string
	}{
		"cents":     {1.6, "$0.00|$0.50|$1.00|$1.50|$2.00"},
		"thousands": {3400, "$0|$1,000|$2,000|$3,000|$4,000"},
		"compact":   {41000, "$0|$20k|$40k|$60k"},
	} {
		_, svg := spendChart(t, [3]float64{c.top, 0, 0})
		if got := strings.Join(chartTicks(svg)[:strings.Count(c.want, "|")+1], "|"); got != c.want {
			t.Errorf("%s: y labels %s, want %s", name, got, c.want)
		}
	}
	// No label is clipped: the widest y label ends left of the plot and starts inside the picture.
	_, svg = spendChart(t, [3]float64{3400, 0, 0})
	m := regexp.MustCompile(`<line class="grid" x1="([0-9.]+)"[^>]*/><text class="tick" x="([0-9.]+)"[^>]*text-anchor="end">\$4,000</text>`).FindStringSubmatch(svg)
	if m == nil {
		t.Fatalf("no $4,000 gridline:\n%s", svg)
	}
	var plot, end float64
	fmt.Sscan(m[1], &plot)
	fmt.Sscan(m[2], &end)
	if end >= plot || end-7*float64(len("$4,000")) < 0 {
		t.Errorf("the label ends at %.1f and the plot starts at %.1f", end, plot)
	}
	// Counts get whole ticks.
	if got := tickStep(3, true); got != 1 {
		t.Errorf("tick step for 3 merges is %v", got)
	}
}

func TestObsChartTakeawayHoverAndTrim(t *testing.T) {
	p, svg := spendChart(t, [3]float64{40, 5, 2}, [3]float64{618.41, 100, 10}, [3]float64{0, 0, 0}, [3]float64{130, 0, 9})
	if got, want := p.Takeaway(), "Task sessions are 86% of the cost; the highest day was 28 Nov at $728.41."; got != want {
		t.Errorf("takeaway %q, want %q", got, want)
	}
	for _, want := range []string{
		"<title>28 Nov 2026: $728.41 (task $618.41, judge $100.00, planner $10.00)</title>",
		"<title>29 Nov 2026: $0.00 (task $0.00, judge $0.00, planner $0.00)</title>",
		`text-anchor="middle">$728</text>`, // the one direct label, on the highest day
	} {
		if !strings.Contains(svg, want) {
			t.Errorf("the chart has no %s", want)
		}
	}
	// Four days of cost in a 30 day range: the chart draws the last 14 days and says what it left out.
	if n := strings.Count(svg, "<title>"); n != chartMinDays || strings.Count(svg, `class="val"`) != 1 {
		t.Errorf("%d days drawn, want %d, with one value label", n, chartMinDays)
	}
	if want := "The chart starts on 17 Nov: the 16 days before it had no cost."; p.ChartNote != want {
		t.Errorf("note %q, want %q", p.ChartNote, want)
	}
	// Each day's hover area is wider than its bar and taller than the plot; stacked segments leave a gap.
	if !regexp.MustCompile(`<g class="day"><title>[^<]+</title><rect class="hit" [^>]*width="44\.0"`).MatchString(svg) {
		t.Errorf("no hit area per day:\n%s", svg)
	}
	if strings.Contains(svg, "<rect class=\"s2\"") || !strings.Contains(svg, `<path class="s2"`) || strings.Contains(svg, "style=") {
		t.Errorf("the top segment is a path with rounded corners, and nothing is styled inline:\n%s", svg)
	}
	if empty, _ := spendChart(t); empty.Chart != "" || empty.Takeaway() != "No cost in this range." {
		t.Errorf("no cost draws no chart: %q %q", empty.Chart, empty.Takeaway())
	}
}

func TestObsSpendGoalAndTaskTitles(t *testing.T) {
	r, s := testRunner(t, "") // its DB has goal G-001 "zz-test goal" with task T-0001 "zz-test task"
	emptyObsTranscripts(t, r)
	r.Log.Machine = "box-a"
	if _, err := s.db.Exec(`ALTER TABLE goals ADD COLUMN intent TEXT`); err != nil { // the test schema is older than goalCols
		t.Fatal(err)
	}
	ts := time.Now().UTC().Format("2006-01-02") + "T00:00:00Z"
	writeEvents(t, r.Log.Path,
		cost(ev(ts, "session.ended", "T-0001", "G-001", "www", "s-own", "task", nil), 3.00, 1, 2),
		cost(ev(ts, "session.ended", "T-9", "G-9", "www", "s-unknown", "task", nil), 1.00, 1, 2),
	)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	for by, title := range map[string]string{"goal": "zz-test goal", "task": "zz-test task"} {
		page, api := spendDesignPage(t, h, "?by="+by)
		if len(api.Rows) != 2 || api.Rows[0].Title != title || api.Rows[1].Title != "" {
			t.Fatalf("by %s: titles in the API: %+v", by, api.Rows)
		}
		row := regexp.MustCompile(`<tr><td><a href="[^"]+">[^<]+</a>(<span class="trace-link"><a href="[^"]+view=investigate">Investigate</a></span>)?</td><td class="title">` + title + `</td>`)
		if !row.MatchString(page) || !strings.Contains(page, `<th scope="col">title</th>`) {
			t.Errorf("by %s: the row shows its title next to its id:\n%s", by, page)
		}
	}
	if page, api := spendDesignPage(t, h, "?by=model"); api.Rows[0].Title != "" || strings.Contains(page, `>title</th>`) {
		t.Errorf("by model: no title column:\n%s", page)
	}
}

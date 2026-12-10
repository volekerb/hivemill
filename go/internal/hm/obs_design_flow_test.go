package hm

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// obsFlowPage renders /flow over testdata/obs_fixture.
func obsFlowPage(t *testing.T) (http.Handler, string) {
	t.Helper()
	h := obsFixtureHandler(t)
	code, body := obsGet(t, h, "/flow")
	if code != 200 {
		t.Fatalf("/flow: %d\n%s", code, body)
	}
	return h, body
}

// obsFlowSection is the page from the heading that starts with title up to the next heading or the footer.
func obsFlowSection(t *testing.T, body, title string) string {
	t.Helper()
	_, rest, ok := strings.Cut(body, "<h2>"+title)
	if !ok {
		t.Fatalf("no heading %q:\n%s", title, body)
	}
	for _, end := range []string{"<h2", "<footer"} {
		rest, _, _ = strings.Cut(rest, end)
	}
	return rest
}

func TestObsFlowDesignSectionOrder(t *testing.T) {
	_, body := obsFlowPage(t)
	var got []string
	for _, m := range regexp.MustCompile(`<h2[^>]*>([^<(]*)`).FindAllStringSubmatch(body, -1) {
		got = append(got, strings.TrimSpace(m[1]))
	}
	if want := "Stuck now|Stage time|Merged per day"; strings.Join(got, "|") != want {
		t.Errorf("headings %q, want %q", got, want)
	}
}

func TestObsFlowDesignStuckLeadsWithTask(t *testing.T) {
	h, _ := obsFlowPage(t)
	// Every run of the fixture has ended or is held, so two runs are left open here for three and five hours.
	ago := func(hours int) string {
		return time.Now().UTC().Add(-time.Duration(hours) * time.Hour).Format(time.RFC3339)
	}
	writeEvents(t, h.(*obsServer).r.Log.Path,
		ev(ago(3), "task.dispatched", "T-901", "G-001", "demo-app", "", "", nil),
		ev(ago(5), "task.dispatched", "T-902", "G-001", "demo-app", "", "", nil))
	_, body := obsGet(t, h, "/flow")
	sec := obsFlowSection(t, body, "Stuck now")
	rows := regexp.MustCompile(`<tr><td[^>]*>.*?</tr>`).FindAllString(sec, -1)
	if len(rows) != 2 {
		t.Fatalf("two stuck rows:\n%s", sec)
	}
	lead := regexp.MustCompile(`^<tr><td><a href="/task\?k=[^"]+">[^<]+</a><span class="trace-link"><a href="/task\?k=[^"&]+&amp;view=investigate">Investigate</a></span></td><td class="num warn">(\d+h \d\dm|\d+m|\d+s)</td>`)
	for _, row := range rows {
		if !lead.MatchString(row) {
			t.Errorf("a stuck row leads with the task link, its Investigate link and the time in stage: %s", row)
		}
	}
	// An empty stuck table ignores the range, so it never blames the range and it says where to look next.
	_, empty := obsGet(t, h, "/flow?project=none-such")
	sec = obsFlowSection(t, empty, "Stuck now")
	if !strings.Contains(sec, "nothing is stuck") || !strings.Contains(sec, "<a href=") || strings.Contains(sec, "range") || strings.Contains(sec, "<table") {
		t.Errorf("empty Stuck now:\n%s", sec)
	}
	for title, want := range map[string]string{"Stage time": "no task in this range", "Merged per day": "no merged PR in this range"} {
		sec = obsFlowSection(t, empty, title)
		if !strings.Contains(sec, want) || !strings.Contains(sec, "days=90") || strings.Contains(sec, "<table") || strings.Contains(sec, "<svg") {
			t.Errorf("empty %s: want %q and a link to a wider range:\n%s", title, want, sec)
		}
	}
}

func TestObsFlowDesignStageMeanings(t *testing.T) {
	h, body := obsFlowPage(t)
	meanings := regexp.MustCompile(`<details id="flow-measured"><summary>How measured</summary>\s*<p class="muted">dispatched: [^<]*gate: [^<]*ci: [^<]*judge: [^<]*merge: [^<]*held: [^<]*</p>`)
	if !meanings.MatchString(body) {
		t.Errorf("the complete stage meanings need a named, closed disclosure:\n%s", body)
	}
	_, timing := obsGet(t, h, "/flow?view=timing")
	sec := obsFlowSection(t, timing, "Task timing history")
	// The rule is the left edge of the colgroup that holds the last two columns: held and total.
	groups := regexp.MustCompile(`<table rules="groups"[^>]*>\s*<colgroup>((?:<col>)*)</colgroup><colgroup class="rule"><col><col></colgroup>`).FindStringSubmatch(sec)
	if groups == nil {
		t.Fatalf("no rule class on a two-column group:\n%s", sec)
	}
	var heads []string
	for _, m := range regexp.MustCompile(`<th scope="col"[^>]*><a[^>]*>([^<]*)</a></th>`).FindAllStringSubmatch(sec, -1) {
		heads = append(heads, m[1])
	}
	before := strings.Count(groups[1], "<col>")
	if len(heads) != before+2 || strings.Join(heads[before:], "|") != "held|total" {
		t.Errorf("columns %q with %d before the rule", heads, before)
	}
}

func TestObsFlowDesignChartAccessible(t *testing.T) {
	_, body := obsFlowPage(t)
	sec := obsFlowSection(t, body, "Merged per day")
	if !regexp.MustCompile(`<svg [^>]*role="img" aria-label="[^"]+"`).MatchString(sec) {
		t.Errorf("the svg has no role and name:\n%s", sec)
	}
	// One series needs no legend: the heading names it.
	if strings.Contains(sec, `class="key"`) || !regexp.MustCompile(`<path class="s0"`).MatchString(sec) {
		t.Error("one series in the first series colour, with no legend")
	}
	summary := regexp.MustCompile(`<p>(\d+) merged in the last 30 days; the most in one day: (\d+) on (\d{4}-\d\d-\d\d)\.</p>`).FindStringSubmatch(sec)
	if summary == nil {
		t.Fatalf("no summary line:\n%s", sec)
	}
	_, table, ok := strings.Cut(sec, "<details><summary>")
	if !ok || !strings.Contains(table, `<th scope="col">day</th><th scope="col" class="num">merged</th>`) {
		t.Fatalf("no details values table with column headers:\n%s", sec)
	}
	var cells []string
	total, top := 0, 0
	for _, m := range regexp.MustCompile(`<tr><th scope="row">([^<]+)</th><td class="num">(\d+)</td></tr>`).FindAllStringSubmatch(table, -1) {
		day, _ := time.Parse("2006-01-02", m[1])
		cells = append(cells, day.Format("2 Jan 2006")+": "+m[2]+" merged")
		n, _ := strconv.Atoi(m[2])
		total += n
		top = max(top, n)
	}
	var bars []string
	for _, m := range regexp.MustCompile(`<g class="day"><title>([^<]+)</title><rect class="hit"`).FindAllStringSubmatch(sec, -1) {
		bars = append(bars, m[1])
	}
	// The table has every day; the chart leaves out the days before the first merge and says so.
	skipped := len(cells) - len(bars)
	if len(cells) != 30 || len(bars) < chartMinDays || strings.Join(cells[skipped:], "|") != strings.Join(bars, "|") {
		t.Errorf("table cells %q do not match the chart %q", cells, bars)
	}
	for _, c := range cells[:skipped] {
		if !strings.HasSuffix(c, ": 0 merged") {
			t.Errorf("the chart left out a day with merges: %s", c)
		}
	}
	if note := fmt.Sprintf("the %d days before it had no merge.</p>", skipped); skipped > 1 && !strings.Contains(sec, note) {
		t.Errorf("no note %q", note)
	}
	peak, _ := time.Parse("2006-01-02", summary[3])
	if total == 0 || summary[1] != strconv.Itoa(total) || summary[2] != strconv.Itoa(top) || !strings.Contains(strings.Join(cells, "|"), peak.Format("2 Jan 2006")+": "+summary[2]+" merged") {
		t.Errorf("summary %q, table total %d and top %d", summary[0], total, top)
	}
}

// Flow takes the Investigate look: every section is a card with a card head, and every row about a task in trouble
// (stuck, long in working, in the timing history) opens that task in Investigate.
func TestObsFlowSectionsAreCardsAndLinkInvestigate(t *testing.T) {
	h, _ := obsFlowPage(t)
	ago := func(hours int) string {
		return time.Now().UTC().Add(-time.Duration(hours) * time.Hour).Format(time.RFC3339)
	}
	writeEvents(t, h.(*obsServer).r.Log.Path, ev(ago(3), "task.dispatched", "T-901", "G-001", "demo-app", "", "", nil))
	_, body := obsGet(t, h, "/flow")
	for id, title := range map[string]string{"flow-stuck": "Stuck now", "flow-stages": "Stage time", "flow-merged": "Merged per day"} {
		if !strings.Contains(body, `<section class="card" id="`+id+`"><div class="card-head"><h2>`+title) {
			t.Errorf("%s is not a card with a card head", title)
		}
	}
	if strings.Contains(body, `class="panel"`) {
		t.Error("Flow draws cards, not panels")
	}
	stuck := obsFlowSection(t, body, "Stuck now")
	if !strings.Contains(stuck, `<a href="/task?k=box-a%2FT-901&amp;view=investigate">Investigate</a>`) {
		t.Errorf("the stuck row does not open T-901 in Investigate:\n%s", stuck)
	}
	_, timing := obsGet(t, h, "/flow?view=timing")
	if !strings.Contains(timing, `<section class="card" id="flow-timing"><div class="card-head"><h2>Task timing history</h2>`) {
		t.Errorf("the timing history is not a card:\n%s", timing)
	}
	rows := regexp.MustCompile(`<tr><td><a href="/task\?k=[^"]+">[^<]+</a>(<span class="trace-link"><a href="/task\?k=[^"&]+&amp;view=investigate">Investigate</a></span>)?</td>`).FindAllStringSubmatch(timing, -1)
	if len(rows) == 0 {
		t.Fatalf("no timing rows:\n%s", timing)
	}
	for _, m := range rows {
		if m[1] == "" {
			t.Errorf("a timing row has no Investigate link: %s", m[0])
		}
	}
}

// Flow's stage columns are the stage machine's phases under their Flow names, so Flow and Investigate list the same
// stages in the same order.
func TestObsFlowStagesComeFromTheStageMachine(t *testing.T) {
	var want []string
	for _, ph := range phaseOrder {
		if ph != "held" {
			want = append(want, flowStage(ph))
		}
	}
	if strings.Join(FlowStages, ",") != strings.Join(want, ",") || strings.Join(FlowStages, ",") != "dispatched,gate,ci,judge,merge" {
		t.Errorf("FlowStages %q, want %q", FlowStages, want)
	}
}

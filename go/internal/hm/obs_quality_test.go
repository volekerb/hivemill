package hm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// insightPage checks what every Quality and Changelog page holds: a 200 in the shell, its sidebar entry as the one
// current entry, no script and no style attribute, and the CSP.
func insightPage(t *testing.T, h http.Handler, target, entry string) string {
	t.Helper()
	code, body := obsGet(t, h, target)
	if code != 200 || !strings.Contains(body, "<!doctype html>") {
		t.Fatalf("%s: %d\n%s", target, code, body)
	}
	current := regexp.MustCompile(`<a [^>]*aria-current="page"[^>]*>([^<]*)</a>`).FindAllStringSubmatch(body, -1)
	if len(current) != 1 || current[0][1] != entry || strings.Count(body, `aria-current="page"`) != 1 {
		t.Errorf("%s: aria-current on %v, want only %s", target, current, entry)
	}
	if !strings.Contains(body, "<h1>"+entry+"</h1>") {
		t.Errorf("%s: the page title is not the sidebar name %q", target, entry)
	}
	if strings.Contains(strings.ToLower(body), "<script") || regexp.MustCompile(`\sstyle=`).MatchString(body) {
		t.Errorf("%s: a script tag or a style attribute", target)
	}
	return body
}

// insightHandler serves a fresh factory whose log is evs, with box-a as this machine.
func insightHandler(t *testing.T, evs ...Event) (*Runner, *SQLite, http.Handler) {
	t.Helper()
	r, sq := testRunner(t, "")
	r.Log.Machine = "box-a"
	if len(evs) > 0 {
		writeEvents(t, r.Log.Path, evs...)
	}
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	return r, sq, h
}

func TestObsQualityFixture(t *testing.T) {
	h := obsFixtureHandler(t)
	body := insightPage(t, h, "/quality", "Quality")
	for _, want := range []string{
		`<dt>Merged without judge rejection</dt><dd><svg class="gauge"`, `aria-label="Merged without judge rejection 67%"`, "4 of 6 merged PRs",
		"Gate + judge activity per merge", "Dispatch to merge, median", "Red CI rounds per merged PR",
		`<h2 id="q-bouncing">Bouncing now</h2><span class="n">1</span>`, `<a href="/task?k=box-a%2FT-107">T-107</a>`,
		`<h2 id="q-weeks">Rejections per week`, `<svg class="chart"`, "Rejections per week as a table",
		`<th scope="row">Gate</th>`, `<th scope="row">CI</th>`, `<th scope="row">Judge</th>`, `<th scope="row">Review</th>`,
		`<h2 id="q-projects">By project</h2>`, "How these numbers are counted", "No waste report yet",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/quality lacks %q", want)
		}
	}
	// The headline figures are one card of facts, as Investigate draws its usage figures; every page section is a card.
	figures := regexp.MustCompile(`(?s)<section class="card" id="q-figures" aria-labelledby="q-figures-h"><div class="card-head"><h2 id="q-figures-h">Delivery and rework</h2>.*?<dl class="facts-grid">(.*?)</dl>`).FindStringSubmatch(body)
	if figures == nil || strings.Count(figures[1], "<dt>") != 4 || strings.Count(figures[1], `<span class="value-lg">`) != 3 {
		t.Errorf("want 4 figures (3 values and the gauge) in a facts card:\n%s", body)
	}
	if strings.Contains(body, `class="stat"`) || strings.Contains(body, `class="panel"`) {
		t.Error("stat tiles and panels are gone: the page uses cards")
	}
	for _, id := range []string{"q-bouncing", "q-sources", "q-weeks", "q-projects", "q-churn"} {
		if !strings.Contains(body, `<section class="card" aria-labelledby="`+id+`">`+"\n"+`<div class="card-head"><h2 id="`+id+`">`) {
			t.Errorf("section %s is not a card with a card head", id)
		}
	}
	// T-107 was sent back twice by the gate and twice by CI, and once by review: its row says so per source.
	if !regexp.MustCompile(`T-107</a><span class="trace-link"><a href="/task\?k=box-a%2FT-107&amp;view=investigate">Investigate</a></span></td><td>demo-app</td><td class="num">2</td><td class="num">2</td><td class="num">0</td><td class="num">1</td>`).MatchString(body) {
		t.Errorf("T-107's counts per source are wrong:\n%s", body)
	}
	code, api := obsGet(t, h, "/api/obs/quality")
	var v struct {
		Quality QualityPage `json:"quality"`
	}
	if code != 200 || json.Unmarshal([]byte(api), &v) != nil || v.Quality.Merged != 6 || len(v.Quality.Bouncing) != 1 || len(v.Quality.Weeks) != 12 {
		t.Errorf("/api/obs/quality: %d %s", code, api)
	}
}

func TestObsQualityEmptyStatesSayWhatNext(t *testing.T) {
	_, _, h := insightHandler(t)
	body := insightPage(t, h, "/quality", "Quality")
	for _, want := range []string{
		`Nothing is bouncing: no open run was sent back twice by the same check. <a href="/board">`,
		`No rejection in the last 12 weeks, so there is no chart. <a href="/quality?days=90">Show the last 90 days</a>`,
		`No project merged or was sent back in the last 30 days. <a href="/quality?days=90">`,
		"No waste report yet", "no merged PR in this range", "comparison unavailable.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("empty /quality lacks %q", want)
		}
	}
	if strings.Contains(body, `<svg class="chart"`) || strings.Contains(body, `class="gauge`) {
		t.Error("an empty page draws no chart and no gauge")
	}
}

// qualityTask is one task of project proj: dispatched, the given rejection events, then merged (or left open).
func qualityTask(day, id, proj string, merged bool, rejections ...string) []Event {
	at := func(m int) string { return day + fmt.Sprintf("T10:%02d:00Z", m) }
	evs := []Event{ev(at(0), "task.dispatched", id, "G-1", proj, "", "", nil)}
	for i, kind := range rejections {
		data := map[string]any{}
		if kind == "judge.verdict" {
			data["verdict"] = "REJECT"
		}
		evs = append(evs, ev(at(1+i), kind, id, "G-1", proj, "", "", data))
	}
	if merged {
		evs = append(evs, ev(at(50), "judge.verdict", id, "G-1", proj, "", "", map[string]any{"verdict": "MERGE"}),
			ev(at(55), "pr.merged", id, "G-1", proj, "", "", map[string]any{"pr": "https://github.com/example/" + proj + "/pull/1"}))
	}
	return evs
}

func TestObsQualityNumbersAndSortLinks(t *testing.T) {
	day := time.Now().UTC().Format("2006-01-02")
	var evs []Event
	evs = append(evs, qualityTask(day, "T-1", "alpha", true)...)
	evs = append(evs, qualityTask(day, "T-2", "alpha", true, "judge.verdict", "gate.blocked")...)
	evs = append(evs, qualityTask(day, "T-3", "beta", true, "ci.red")...)
	evs = append(evs, qualityTask(day, "T-4", "beta", true)...)
	evs = append(evs, qualityTask(day, "T-5", "beta", true)...)
	_, _, h := insightHandler(t, evs...)
	_, api := obsGet(t, h, "/api/obs/quality")
	var v struct {
		Quality QualityPage `json:"quality"`
	}
	if err := json.Unmarshal([]byte(api), &v); err != nil {
		t.Fatal(err)
	}
	q := v.Quality
	if q.Merged != 5 || q.Tiles[0].Value != "80%" || q.Tiles[1].Value != "0.40" || q.Tiles[3].Value != "0.20" {
		t.Errorf("tiles: merged %d, %+v", q.Merged, q.Tiles)
	}
	if len(q.Projects) != 2 || q.Projects[0].Project != "beta" || q.Projects[0].Merged != 3 {
		t.Errorf("default sort is merged, most first: %+v", q.Projects)
	}
	body := insightPage(t, h, "/quality?sort=project&dir=asc", "Quality")
	if !strings.Contains(body, `aria-sort="ascending"><a class="sort" href="/quality?dir=desc&amp;sort=project#q-projects">project</a>`) {
		t.Errorf("the sorted head carries aria-sort and its link flips the direction:\n%s", body)
	}
	if strings.Index(body, `/project?p=alpha`) > strings.Index(body, `/project?p=beta`) {
		t.Error("sort=project&dir=asc lists alpha before beta")
	}
	if strings.Count(body, "aria-sort=") != 1 {
		t.Error("only the sorted column has aria-sort")
	}
	if !strings.Contains(body, `<input type="hidden" name="sort" value="project">`) || !strings.Contains(body, `href="/quality?dir=asc&amp;sort=project&amp;theme=dark"`) {
		t.Error("the filter form and the theme switch keep the sort")
	}
}

func TestObsQualityLinksTheWasteChurn(t *testing.T) {
	day := time.Now().UTC().Format("2006-01-02")
	r, _, h := insightHandler(t, qualityTask(day, "T-9", "alpha", false, "ci.red", "ci.red")...)
	rep := WasteReport{At: time.Now().UTC().Add(-time.Hour).Format(time.RFC3339), Window: "2h", Findings: []WasteFinding{
		{Kind: WasteCIChurn, Subject: "T-9", USD: 4.5, Count: 2, Since: time.Now().UTC().Format(time.RFC3339), Hint: "fix the cause locally"},
		{Kind: WasteIdleWake, Subject: "planner", USD: 1},
	}}
	b, _ := json.Marshal(rep)
	if err := os.WriteFile(r.Env.WastePath(), b, 0o600); err != nil {
		t.Fatal(err)
	}
	body := insightPage(t, h, "/quality", "Quality")
	for _, want := range []string{
		`<a href="#q-churn"><span class="chip warn">CI churn</span></a> $4.50`, // on T-9's bouncing row
		`<a href="#q-churn">1 finding, $4.50</a> <code>ci_churn</code>`,        // on the CI source row
		"fix the cause locally", `<span class="n">1, report 1h 00m old</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/quality lacks %q", want)
		}
	}
	if strings.Contains(body, "planner") {
		t.Error("only churn findings are listed, not idle wakes")
	}
	// The churn row names a task of this factory: it opens that run in Investigate.
	if !regexp.MustCompile(`<td><a href="/task\?k=[^"]+%2FT-9">T-9</a><span class="trace-link"><a href="/task\?k=[^"&]+%2FT-9&amp;view=investigate">Investigate</a></span></td><td class="num">2</td><td class="num">\$4.50</td>`).MatchString(body) {
		t.Errorf("the churn row does not open T-9 in Investigate:\n%s", body)
	}
}

func TestObsChangelogFixture(t *testing.T) {
	h := obsFixtureHandler(t)
	body := insightPage(t, h, "/changelog", "Changelog")
	for _, want := range []string{
		`<svg class="spark"`, `aria-label="Merged PRs per day, last 30 days,`, `<dt>Merged PRs</dt><dd><span class="value-lg">6</span>`,
		`<section class="card" id="cl-figures" aria-labelledby="cl-figures-h"><div class="card-head"><h2 id="cl-figures-h">What shipped</h2>`,
		`<section class="card" aria-labelledby="cl-shipped">` + "\n" + `<div class="card-head"><h2 id="cl-shipped">Shipped by day</h2>`,
		// a merged task's own cost: its row opens the run in Investigate
		`<a href="/task?k=box-b%2FT-106">T-106</a><span class="trace-link"><a href="/task?k=box-b%2FT-106&amp;view=investigate">Investigate</a></span>`,
		`<a href="/task?k=box-b%2FT-106">T-106</a>`, `<a href="https://github.com/example/demo-app/pull/16">#16</a>`,
		`title on box-b`, `<a class="chip" aria-describedby="cl-goal" href="/changelog" aria-current="true">All goals</a>`,
		`id="cl-0">Yesterday <span class="n">· 1 merged, $1.75</span></th>`, `<th scope="col">goal</th>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/changelog lacks %q", want)
		}
	}
	if strings.Count(body, `<th scope="rowgroup"`) < 2 || strings.Count(body, `<th scope="col">merged (UTC)</th>`) != 1 {
		t.Error("entries are grouped by day under one head row")
	}
	// By goal: one panel per goal, newest goal first; the goal filter keeps only that goal's PRs.
	body = insightPage(t, h, "/changelog?group=goal", "Changelog")
	if !strings.Contains(body, `id="cl-0">G-002 <span`) || !strings.Contains(body, `id="cl-1">G-001 <span`) ||
		!strings.Contains(body, `href="/changelog?group=goal" aria-current="true">By goal</a>`) {
		t.Errorf("group by goal:\n%s", body)
	}
	body = insightPage(t, h, "/changelog?goal=G-002", "Changelog")
	if strings.Contains(body, "T-101</a>") || !strings.Contains(body, "T-104</a>") ||
		!strings.Contains(body, `href="/changelog?goal=G-002" aria-current="true">G-002`) {
		t.Errorf("the goal filter:\n%s", body)
	}
	if !strings.Contains(body, `href="/changelog?goal=G-002&amp;theme=light"`) || !strings.Contains(body, `<input type="hidden" name="goal" value="G-002">`) {
		t.Error("the theme switch and the filter form keep the goal")
	}
	if !strings.Contains(body, `<dt>Merged PRs</dt><dd><span class="value-lg">3</span>`) || !strings.Contains(body, "at most 1 a day") {
		t.Error("the tile and its sparkline count the filtered goal")
	}
	body = insightPage(t, h, "/changelog?goal=G-404", "Changelog")
	if !strings.Contains(body, `<b>No merged work for G-404</b>`) || !strings.Contains(body, `<a href="/changelog">Show every goal</a>`) {
		t.Errorf("an unknown goal says so and links to every goal:\n%s", body)
	}
	code, api := obsGet(t, h, "/api/obs/changelog")
	var v struct {
		Changelog ChangelogPage `json:"changelog"`
	}
	if code != 200 || json.Unmarshal([]byte(api), &v) != nil || v.Changelog.Total != 6 || len(v.Changelog.Groups) == 0 {
		t.Errorf("/api/obs/changelog: %d %s", code, api)
	}
}

func TestObsChangelogTitlesEmptyAndPaging(t *testing.T) {
	_, _, h := insightHandler(t)
	body := insightPage(t, h, "/changelog", "Changelog")
	if !strings.Contains(body, `<b>Nothing merged yet</b>`) || !strings.Contains(body, `<a href="/changelog?days=90">Show the last 90 days</a>`) {
		t.Errorf("empty changelog:\n%s", body)
	}
	day := time.Now().UTC().Format("2006-01-02")
	r, sq, _ := insightHandler(t)
	goal := "G-001" // the test DB's goals table predates the intent column, so goal titles are not read here
	id, err := sq.NewTask(goal, "Cache the module downloads", "", "")
	if err != nil {
		t.Fatal(err)
	}
	evs := []Event{ev(day+"T09:00:00Z", "task.dispatched", id, goal, "www", "", "", nil),
		ev(day+"T09:30:00Z", "pr.merged", id, goal, "www", "", "", map[string]any{"pr": "https://github.com/example/alpha/pull/7"})}
	for i := 0; i < changelogPage+5; i++ {
		tid := fmt.Sprintf("T-9%02d", i)
		evs = append(evs, ev(day+"T08:00:00Z", "task.dispatched", tid, "G-9", "beta", "", "", nil),
			ev(day+"T08:10:00Z", "pr.merged", tid, "G-9", "beta", "", "", nil))
	}
	writeEvents(t, r.Log.Path, evs...)
	h, err = r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	body = insightPage(t, h, "/changelog", "Changelog")
	if !strings.Contains(body, "Cache the module downloads") {
		t.Error("a task of this factory shows its title")
	}
	if !strings.Contains(body, `<a href="/changelog?limit=100">Show 6 more</a>`) || !strings.Contains(body, "(50 of 56 shown)") {
		t.Errorf("entries past 50 are behind Show more:\n%s", body)
	}
	body = insightPage(t, h, "/changelog?limit=100", "Changelog")
	if strings.Contains(body, "Show ") && strings.Contains(body, " more</a>") {
		t.Error("limit=100 shows every entry")
	}
}

func TestObsQualityDeltasAgainstThePreviousRange(t *testing.T) {
	now := time.Now().UTC()
	var evs []Event
	evs = append(evs, qualityTask(now.AddDate(0, 0, -40).Format("2006-01-02"), "T-1", "alpha", true, "judge.verdict")...)
	evs = append(evs, qualityTask(now.Format("2006-01-02"), "T-2", "alpha", true)...)
	_, _, h := insightHandler(t, evs...)
	_, api := obsGet(t, h, "/api/obs/quality")
	var v struct {
		Quality QualityPage `json:"quality"`
	}
	if err := json.Unmarshal([]byte(api), &v); err != nil {
		t.Fatal(err)
	}
	tl := v.Quality.Tiles
	if tl[0].Delta != "up 100 pts vs the previous 30 days (1 merged PR)" || tl[1].Delta != "down 1.00 vs the previous 30 days (1 merged PR)" ||
		tl[3].Delta != "same as the previous 30 days (1 merged PR)" {
		t.Errorf("deltas: %+v", tl)
	}
	body := insightPage(t, h, "/quality", "Quality")
	if !strings.Contains(body, " · up 100 pts vs the previous 30 days (1 merged PR)</span>") || strings.Contains(body, "comparison unavailable.") {
		t.Errorf("a measured change is neutral and states the previous sample:\n%s", body)
	}
	if !strings.Contains(body, "1 of 1 merged PRs · no recorded judge REJECT") {
		t.Error("the gauge states its sample and definition")
	}
	// Nothing merged in the previous range: one sentence says so, no tile repeats it.
	_, _, h = insightHandler(t, qualityTask(now.Format("2006-01-02"), "T-3", "alpha", true)...)
	body = insightPage(t, h, "/quality", "Quality")
	if strings.Count(body, "No merges in the previous 30 days; comparison unavailable.") != 1 || strings.Contains(body, "pts vs") {
		t.Errorf("the missing comparison is said once:\n%s", body)
	}
}

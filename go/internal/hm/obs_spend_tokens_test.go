package hm

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// spendWrite writes a fictional JSON file under dir, making its directory.
func spendWrite(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// spendPart is the page from the first from to the next to (or the end).
func spendPart(t *testing.T, page, from, to string) string {
	t.Helper()
	at := strings.Index(page, from)
	if at < 0 {
		t.Fatalf("no %q in the page", from)
	}
	rest := page[at:]
	if end := strings.Index(rest[len(from):], to); to != "" && end >= 0 {
		return rest[:len(from)+end]
	}
	return rest
}

func TestObsSpendTokensOrderAndShell(t *testing.T) {
	h := obsFixtureHandler(t)
	code, page := obsGet(t, h, "/spend")
	if code != 200 {
		t.Fatalf("/spend: %d", code)
	}
	// The page's question first: the limits, then the waste, the totals, cost and tokens per day, the breakdown, and
	// the project-by-model table.
	order := []string{`<h2 id="sp-lim">Limits now</h2>`, `<h2 id="sp-waste">Recorded cost patterns</h2>`, `<span class="v spend-total">`,
		`aria-label="USD per day"`, `aria-label="Tokens per day"`, `<table class="groups">`, `<h2>Cost by project and model</h2>`}
	last := -1
	for _, s := range order {
		at := strings.Index(page, s)
		if at < 0 || at < last {
			t.Fatalf("%q is at %d, after %d: want the order %q", s, at, last, order)
		}
		last = at
	}
	if strings.Count(page, `aria-current="page"`) != 1 || !strings.Contains(page, `aria-current="page">Spend &amp; tokens</a>`) ||
		!strings.Contains(page, "<h1>Spend &amp; tokens</h1>") || !strings.Contains(page, "<title>hivemill obs: Spend &amp; tokens</title>") {
		t.Error("the sidebar entry, the h1 and the title are all Spend & tokens, and the entry is the one current")
	}
	if strings.Contains(strings.ToLower(page), "<script") || regexp.MustCompile(`\sstyle=`).MatchString(page) {
		t.Error("the page has a script or an inline style")
	}
}

func TestObsSpendTokensMetersAndHalt(t *testing.T) {
	h, r := obsFixture(t)
	for k, v := range map[string]string{"max_five_hour_pct": "92", "max_seven_day_pct": "90", "project_daily_budget_usd": "20"} {
		if err := r.Store.SetCfg(k, v); err != nil {
			t.Fatal(err)
		}
	}
	// No reading: the meters say so and the empty state links to Limits.
	_, page := obsGet(t, h, "/spend")
	lim := spendPart(t, page, `<section class="card sp-limits"`, "</section>")
	if !strings.Contains(lim, "No usage reading yet.") || !strings.Contains(lim, `<a href="/limits">Limits</a>`) ||
		!strings.Contains(lim, `<span class="chip warn">no reading</span>`) {
		t.Errorf("no reading: want the empty state and a link to Limits:\n%s", lim)
	}
	now := time.Now()
	spendWrite(t, filepath.Join(r.Env.UserHome, ".claude", "usage-limits.json"), map[string]any{
		"five_hour_pct": 41, "seven_day_pct": 88, "updated_at": now.Add(-3 * time.Minute).Unix(),
		"seven_day_resets_at": now.Add(50 * time.Hour).Unix(), "five_hour_resets_at": now.Add(2 * time.Hour).Unix()})
	_, page = obsGet(t, h, "/spend")
	lim = spendPart(t, page, `<section class="card sp-limits"`, "</section>")
	for _, want := range []string{
		`<span class="n">read 3m ago</span>`,
		`<meter min="0" max="100" low="82" high="92" optimum="0" value="41" aria-label="5-hour usage">41%</meter>`,
		`<span class="chip ok">OK</span>`,
		// weekly: near the 90% stop, with the 90% and the 95% ticks drawn over the bar and named in words
		`<meter min="0" max="100" low="80" high="90" optimum="0" value="88" aria-label="Weekly usage">88%</meter>`,
		`<line class="t-new" x1="90.0" y1="0" x2="90.0" y2="14" vector-effect="non-scaling-stroke"/><line class="t-stop" x1="95.0" y1="0" x2="95.0" y2="14" vector-effect="non-scaling-stroke"/>`,
		`<i class="tk"></i>90% no new tasks · <i class="tk stop"></i>95% full stop · resets `,
		`<span class="chip warn">near the stop</span>`,
		`aria-label="Today, top project"`,
		"The daily cap is $20.00 per project",
	} {
		if !strings.Contains(lim, want) {
			t.Errorf("the limits panel lacks %s:\n%s", want, lim)
		}
	}
	// The 5-hour meter has no full-stop tick: the halt watches weekly usage only.
	five := spendPart(t, lim, `<span class="k">5-hour usage</span>`, `<div class="meter">`)
	if strings.Contains(five, "t-stop") || !strings.Contains(lim, "The full stop watches weekly usage only.") {
		t.Errorf("the 5-hour meter has a full-stop tick:\n%s", five)
	}
	// An override lowers the full stop until its time; a fired halt is trouble in words.
	spendWrite(t, filepath.Join(r.Env.UserHome, ".config", "hivemill", "halt-override.json"), map[string]any{"pct": 20, "until_epoch": now.Add(5 * time.Hour).Unix()})
	spendWrite(t, filepath.Join(r.Env.UserHome, ".local", "state", "hivemill-halt.json"), map[string]any{"halted": true,
		"since": now.Add(-time.Hour).Format("2006-01-02T15:04:05-0700"), "pct": 21, "until": now.Add(5 * time.Hour).Unix()})
	_, page = obsGet(t, h, "/spend")
	lim = spendPart(t, page, `<section class="card sp-limits"`, "</section>")
	for _, want := range []string{
		`<p class="banner is-trouble" role="status">Full stop: the usage halt fired at 21% weekly usage on `,
		`<p class="banner">Today's override: the full stop is at 20% weekly usage until `,
		`<line class="t-stop" x1="20.0"`,
		`<span class="chip bad">full stop</span>`,
	} {
		if !strings.Contains(lim, want) {
			t.Errorf("halted: the limits panel lacks %s:\n%s", want, lim)
		}
	}
	// An override whose time has passed is gone.
	spendWrite(t, filepath.Join(r.Env.UserHome, ".config", "hivemill", "halt-override.json"), map[string]any{"pct": 20, "until_epoch": now.Add(-time.Hour).Unix()})
	_, page = obsGet(t, h, "/spend")
	if strings.Contains(page, "override") || !strings.Contains(page, `<line class="t-stop" x1="95.0"`) {
		t.Error("an expired override still lowers the full stop")
	}
}

func TestObsSpendTokensWaste(t *testing.T) {
	h, r := obsFixture(t)
	_, page := obsGet(t, h, "/spend")
	waste := spendPart(t, page, `<section class="card sp-waste"`, "</section>")
	if !strings.Contains(waste, `<p class="empty">No cost-pattern report yet.`) || !strings.Contains(waste, "<code>hivemill waste --since 24h</code>") {
		t.Errorf("no report: want the empty state with the command:\n%s", waste)
	}
	now := time.Now().UTC()
	rep := WasteReport{At: now.Add(-time.Hour).Format(time.RFC3339), Window: "24h0m0s", SpendUSD: 40, WasteUSD: 9.5, WastePct: 23.8, Outcomes: 3,
		Findings: []WasteFinding{
			{Kind: WasteIdleWake, Subject: "planner", USD: 6.25, Count: 4, Hint: "wake the planner only for a decision"},
			{Kind: WasteCIChurn, Subject: "T-7", USD: 3.25, Count: 1, Hint: "red CI rounds reached ci_rounds_max"},
			{Kind: WasteReviewChurn, Subject: "T-107", USD: 2, Count: 1, Hint: "the judge rejected the same head"},
			{Kind: WasteMainRed, Subject: "main", Soft: true, Hint: "main is red"},
		}}
	spendWrite(t, r.Env.WastePath(), rep)
	_, page = obsGet(t, h, "/spend")
	waste = spendPart(t, page, `<section class="card sp-waste"`, "</section>")
	for _, want := range []string{
		`<span class="n">$9.50 of $40.00 in the 24 h report window (24%)</span>`,
		`<th scope="col">Kind</th><th scope="col" class="num">$ in 24 h</th><th scope="col">Item</th><th scope="col">Suggested action</th>`,
		`<tr><td>idle wake</td><td class="num">$6.25</td><td><code>planner</code> <span class="muted">×4</span></td><td class="hint">wake the planner only for a decision</td></tr>`,
		`<tr><td>ci churn</td><td class="num">$3.25</td><td><code>T-7</code></td>`, // no such task here: no link
		// a task of this factory: the row is that run's cost, so it opens the run in Investigate
		`<td><a href="/task?k=box-a%2FT-107"><code>T-107</code></a><span class="trace-link"><a href="/task?k=box-a%2FT-107&amp;view=investigate">Investigate</a></span></td>`,
		`<tr><td>main red <span class="chip">context</span></td><td class="num"><span class="muted">not counted</span></td>`,
	} {
		if !strings.Contains(waste, want) {
			t.Errorf("the waste panel lacks %s:\n%s", want, waste)
		}
	}
	if strings.Index(waste, "idle wake") > strings.Index(waste, "ci churn") || strings.Index(waste, "ci churn") > strings.Index(waste, "main red") {
		t.Error("waste rows: most $ first, context last")
	}
	rep.WasteUSD, rep.Findings = 0, []WasteFinding{}
	spendWrite(t, r.Env.WastePath(), rep)
	_, page = obsGet(t, h, "/spend")
	waste = spendPart(t, page, `<section class="card sp-waste"`, "</section>")
	if !strings.Contains(waste, `<p class="empty">No cost patterns flagged in the 24 h report window.</p>`) || strings.Contains(waste, `<table class="waste">`) {
		t.Errorf("no waste: want the one empty line:\n%s", waste)
	}
}

func TestObsSpendTokensPerDay(t *testing.T) {
	page, api := spendDesignPage(t, obsFixtureHandler(t), "")
	if api.Tokens.Tokens() == 0 {
		t.Fatal("the fixture has no tokens")
	}
	svg := regexp.MustCompile(`(?s)<svg class="chart"[^>]*role="img" aria-label="Tokens per day">.*?</svg>`).FindString(page)
	if svg == "" {
		t.Fatal("no tokens chart")
	}
	above := page[:strings.Index(page, svg)]
	for i, name := range []string{"cache read", "cache write", "input and output"} {
		if !regexp.MustCompile(fmt.Sprintf(`<li><i class="s%d"></i>%s <span class="n">[0-9.]+[kMB]?</span></li>`, i, name)).MatchString(above) {
			t.Errorf("no legend entry for %s", name)
		}
	}
	if !regexp.MustCompile(`<p class="takeaway">Cache reads are \d+% of the tokens; the highest day was \d+ [A-Z][a-z]+ at [0-9.]+[kMB]? tokens\.</p>`).MatchString(above) {
		t.Error("no takeaway above the tokens chart")
	}
	table := regexp.MustCompile(`(?s)<details class="tokdays">.*?</details>`).FindString(page)
	head := `<th scope="col">day (UTC)</th><th scope="col" class="num">input</th><th scope="col" class="num">output</th><th scope="col" class="num">cache read</th><th scope="col" class="num">cache write</th><th scope="col" class="num">tokens</th><th scope="col" class="num">cost</th>`
	if !strings.Contains(table, head) || strings.Count(table, `<th scope="row">`) != len(api.Daily) {
		t.Errorf("the values table has %d rows for %d days, or lacks its columns:\n%s", strings.Count(table, `<th scope="row">`), len(api.Daily), table)
	}
	var in, cost float64
	for _, d := range api.Daily {
		in += float64(d.Input)
		cost += d.DayUSD()
	}
	if int64(in) != api.Tokens.Input || fmt.Sprintf("%.2f", cost) != fmt.Sprintf("%.2f", api.Total) {
		t.Errorf("the days add to %v input and $%.2f, the range to %d and $%.2f", in, cost, api.Tokens.Input, api.Total)
	}
}

func TestObsSpendTokensBreakdown(t *testing.T) {
	h := obsFixtureHandler(t)
	for _, by := range SpendGroups {
		page, api := spendDesignPage(t, h, "?by="+by)
		table := regexp.MustCompile(`(?s)<table class="groups">.*?</table>`).FindString(page)
		per := strings.Contains(table, `<th scope="col" class="num">$ per merged PR</th>`)
		if want := by != "role" && by != "model"; per != want {
			t.Errorf("by %s: $ per merged PR column %v, want %v", by, per, want)
		}
		var sum float64
		for _, r := range api.Rows {
			sum += r.USD
			if r.Merged > 0 && fmt.Sprintf("%.4f", r.PerMergedUSD) != fmt.Sprintf("%.4f", r.USD/float64(r.Merged)) {
				t.Errorf("by %s, %s: %.4f per merged PR", by, r.Key, r.PerMergedUSD)
			}
		}
		if fmt.Sprintf("%.2f", sum) != fmt.Sprintf("%.2f", api.Total) {
			t.Errorf("by %s: rows add to $%.2f, total $%.2f", by, sum, api.Total)
		}
		if !strings.Contains(page, fmt.Sprintf("<h2>Cost and tokens by %s</h2>", api.GroupLabel(by))) {
			t.Errorf("by %s: no heading", by)
		}
	}
	// agent is the role until an agent identity is recorded; anything else is goal.
	for q, want := range map[string]string{"?by=agent": "role", "?by=nope": "goal"} {
		if _, api := spendDesignPage(t, h, q); api.By != want {
			t.Errorf("%s: by %s, want %s", q, api.By, want)
		}
	}
	_, api := spendDesignPage(t, h, "?by=goal")
	merged := 0
	for _, r := range api.Rows {
		merged += r.Merged
	}
	if merged == 0 || merged > api.MergedPRs {
		t.Errorf("by goal: %d merged over the rows, %d in the range", merged, api.MergedPRs)
	}
	page, api := spendDesignPage(t, h, "")
	if len(api.ProjectModel) == 0 {
		t.Fatal("no project-by-model rows")
	}
	pm := regexp.MustCompile(`(?s)<table class="pm fit">.*?</table>`).FindString(page)
	if strings.Count(pm, "<tr>") != len(api.ProjectModel)+1 {
		t.Errorf("project by model: %d rows for %d:\n%s", strings.Count(pm, "<tr>")-1, len(api.ProjectModel), pm)
	}
}

func TestObsSpendTokensEmpty(t *testing.T) {
	h := obsFixtureHandler(t)
	_, page := obsGet(t, h, "/spend?project=no-such-project&days=7")
	for _, want := range []string{
		`<p class="empty">No cost in this range, so there is no chart. <a href="/spend?days=30&amp;project=no-such-project">Show the last 30 days</a>.</p>`,
		`<p class="empty">No tokens in this range, so there is no chart.`,
		`<td colspan="13" class="muted">No sessions in this range. <a href="/spend?days=30&amp;project=no-such-project">Show the last 30 days</a>.</td>`,
		`<p class="empty">No sessions in this range. <a href="/spend?days=30&amp;project=no-such-project">Show the last 30 days</a>.</p>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the empty page lacks %s", want)
		}
	}
}

// Spend takes the Investigate look: the totals are one card of facts, every section is a card with a card head, and a
// row that is one task's cost (group by task) opens that run in Investigate.
func TestObsSpendSectionsAreCardsAndTaskRowsLinkInvestigate(t *testing.T) {
	h, _ := obsFixture(t)
	_, page := obsGet(t, h, "/spend?by=task")
	if strings.Contains(page, `class="panel`) || strings.Contains(page, `class="stat"`) {
		t.Error("Spend draws cards, not panels or stat tiles")
	}
	for _, head := range []string{
		`<section class="card sp-limits" aria-labelledby="sp-lim">` + "\n" + `<div class="card-head"><h2 id="sp-lim">`,
		`<section class="card sp-estimates" aria-labelledby="sp-estimates">` + "\n" + `<div class="card-head"><h2 id="sp-estimates">`,
		`<section class="card" id="sp-totals" aria-labelledby="sp-totals-h"><div class="card-head"><h2 id="sp-totals-h">Costs and tokens</h2>`,
		`<section class="card" id="sp-daily"><div class="card-head"><h2>Cost per day, by role</h2>`,
		`<section class="card" id="sp-tokens"><div class="card-head"><h2>Tokens per day</h2>`,
		`<section class="card" id="sp-groups"><div class="card-head"><h2>Cost and tokens by task</h2>`,
		`<section class="card" id="sp-models"><div class="card-head"><h2>Cost by project and model</h2>`,
	} {
		if !strings.Contains(page, head) {
			t.Errorf("no card %s", head)
		}
	}
	totals := spendPart(t, page, `<section class="card" id="sp-totals"`, "</section>")
	if strings.Count(totals, "<dt>") != 4 || strings.Count(totals, `<span class="value-lg">`) != 4 || !strings.Contains(totals, `<dl class="facts-grid">`) {
		t.Errorf("the totals are four large values in a facts grid:\n%s", totals)
	}
	groups := spendPart(t, page, `<table class="groups">`, "</table>")
	rows := regexp.MustCompile(`<tr><td><a href="/task\?k=([^"]+)">[^<]+</a>(<span class="trace-link"><a href="/task\?k=([^"&]+)&amp;view=investigate">Investigate</a></span>)?</td>`).FindAllStringSubmatch(groups, -1)
	if len(rows) == 0 {
		t.Fatalf("no task rows:\n%s", groups)
	}
	for _, m := range rows {
		if m[2] == "" || m[3] != m[1] {
			t.Errorf("a task row does not open its own run in Investigate: %s", m[0])
		}
	}
}

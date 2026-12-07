package hm

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"factory/go/internal/tokens"
)

func modelNamed(t *testing.T, v *modelsView, name string) modelRow {
	t.Helper()
	for _, r := range v.Rows {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("no catalog row for %s", name)
	return modelRow{}
}

func TestObsModelsCatalogUsesAgentSettingsAndSpendPrices(t *testing.T) {
	c := newConsoleRig(t)
	if err := c.sq.SetCfg("planner_model", "claude-custom"); err != nil {
		t.Fatal(err)
	}
	s := c.h.(*obsServer)
	v := s.models(&Obs{Now: time.Now(), Sessions: map[string]*ObsSession{}})
	custom := modelNamed(t, v, "claude-custom")
	if len(custom.Roles) != 1 || custom.Roles[0].Name != "Planner" || custom.Roles[0].Href != "/settings/agents#agent-planner" || len(custom.Rates) != 0 {
		t.Fatal("custom model lost its role or invented a price", custom)
	}
	sonnet := modelNamed(t, v, "claude-sonnet-5-5")
	roles := map[string]bool{}
	for _, role := range sonnet.Roles {
		roles[role.Name] = true
	}
	if !roles["Worker"] || !roles["Judge"] {
		t.Fatal("shared worker/judge model missing", roles)
	}
	for _, row := range v.Rows {
		if strings.Contains(row.Name, "fable") {
			t.Fatal("forbidden unused model offered in the catalog")
		}
		if row.Efforts != strings.Join(agentEfforts, ", ") {
			t.Fatal("effort choices differ from Agents", row)
		}
		p, ok := tokens.Prices[row.Name]
		if !ok {
			continue
		}
		for i, want := range []float64{p.Input, p.Output, p.CacheRead, p.CacheWrite5m, p.CacheWrite1h} {
			if row.Rates[i] != fmt.Sprintf("$%.3f", want) {
				t.Fatal("catalog differs from Spend price table", row.Name, i)
			}
		}
	}
	if modelNamed(t, v, "claude-haiku-5-5").Rates[3] != "$0.125" || v.PricesAsOf != tokens.PricesAsOf {
		t.Fatal("price precision or date lost")
	}
}

func TestObsModelsUsesCalendarWeekAndSpendAccounting(t *testing.T) {
	c := newConsoleRig(t)
	s := c.h.(*obsServer)
	for _, at := range []string{"2026-12-06T12:00:00Z", "2026-12-07T12:00:00Z", "2026-12-07T00:30:00+01:00"} {
		t.Run(at, func(t *testing.T) {
			now, err := time.Parse(time.RFC3339, at)
			if err != nil {
				t.Fatal(err)
			}
			monday := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
			days := 7
			if now.UTC().Weekday() == time.Monday {
				monday = monday.AddDate(0, 0, 7)
				days = 1
			}
			o := &Obs{Now: now, Sessions: map[string]*ObsSession{
				"old":        {ID: "old", Model: "claude-sonnet-5-5", Start: monday.Add(-time.Nanosecond).Format(time.RFC3339Nano), Usage: SessUsage{USD: 99, Input: 999}, CostKnown: true},
				"week":       {ID: "week", Model: "claude-sonnet-5-5", Start: monday.Format(time.RFC3339Nano), Usage: SessUsage{USD: 2, Input: 100, Output: 20, CacheRead: 300, CacheWrite: 40}, CostKnown: true},
				"pending":    {ID: "pending", Model: "claude-custom", Start: monday.Format(time.RFC3339), CostKnown: false},
				"historical": {ID: "historical", Model: "claude-fable-5-2", Start: monday.Format(time.RFC3339), Usage: SessUsage{USD: 1}, CostKnown: true},
			}}
			v := s.models(o)
			if v.Week != monday.Format("2 Jan 2006") || v.SpendURL != fmt.Sprintf("/spend?by=model&days=%d", days) {
				t.Fatal("wrong UTC calendar week", v.Week, v.SpendURL)
			}
			for _, want := range o.BuildSpend(days, "", "model").Rows {
				got := modelNamed(t, v, want.Key)
				if got.Usage.USD != want.USD || got.Usage.Sessions != want.Sessions || got.Usage.Pending != want.Pending || got.Tokens() != want.Input+want.Output+want.CacheRead+want.CacheWrite {
					t.Fatal("model row differs from Spend", got, want)
				}
			}
			if got := modelNamed(t, v, "claude-sonnet-5-5"); got.Tokens() != 460 || got.Usage.USD != 2 {
				t.Fatal("previous week leaked into totals", got)
			}
			if got := modelNamed(t, v, "claude-custom"); got.Cost() != "Pending" || len(got.Rates) != 0 {
				t.Fatal("unknown cost shown as free", got)
			}
			if got := modelNamed(t, v, "claude-fable-5-2"); got.Allowed || got.Efforts != "" {
				t.Fatal("historical usage makes a blocked model selectable", got)
			}
		})
	}
}

func TestObsModelsReadOnlyNavigationAndEmptyState(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	sess := c.login()
	for _, theme := range []string{"light", "dark"} {
		for _, session := range []string{"", sess} {
			w := c.do("GET", "/settings/models?theme="+theme, nil, session, nil)
			body := w.Body.String()
			if w.Code != 200 || w.Header().Get("Content-Security-Policy") != obsCSP {
				t.Fatalf("page status/CSP: %d %q", w.Code, w.Header().Get("Content-Security-Policy"))
			}
			for _, want := range []string{`<h1>Models</h1>`, `<a href="/settings/models?theme=` + theme + `" aria-current="true">Models</a>`, `aria-label="Model roles and weekly usage"`, `aria-label="Model prices per million tokens"`, `class="num"`, `tabindex="0"`, "No model activity this week", "Open Tasks", "Not priced", "Reference prices"} {
				if want == "Not priced" {
					continue
				} // defaults all have reference prices
				if !strings.Contains(body, want) {
					t.Errorf("missing %q", want)
				}
			}
			wantForms := 1 // the read-only settings search
			if session != "" {
				wantForms++ // sign out; never a model mutation
				if !strings.Contains(body, `action="/settings/logout?theme=`+theme+`"`) || !strings.Contains(body, "Sign out") {
					t.Error("signed-in Models lost its sign-out control")
				}
			} else if !strings.Contains(body, "hivemill console login") {
				t.Error("signed-out Models lost its sign-in instructions")
			}
			if strings.Count(body, "<form") != wantForms || !strings.Contains(body, "Read-only model catalog") {
				t.Error("Models has an editing form or lost its read-only notice")
			}
			if !strings.Contains(body, `method="get" action="/settings/search" role="search"`) || strings.Contains(body, `method="post" action="/settings/models"`) {
				t.Error("Models must allow settings search without offering a model write")
			}
			for _, bad := range []string{"<script", `style=`, `http-equiv="refresh"`} {
				if strings.Contains(body, bad) {
					t.Errorf("read-only Models includes %q", bad)
				}
			}
			if strings.Count(body, `aria-current="page"`) != 1 {
				t.Error("current sidebar entry is ambiguous")
			}
		}
	}
	if w := c.do("HEAD", "/settings/models", nil, "", nil); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal("HEAD wrote a body or failed", w.Code)
	}
	before := c.sq.Cfg("model")
	w := c.post("/settings/models", url.Values{"csrf": {csrfToken(sess)}, "model": {"claude-opus-5-5"}}, sess)
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" || c.sq.Cfg("model") != before || len(c.changes()) != 0 {
		t.Fatal("Models accepted a write", w.Code)
	}
}

func TestObsModelsEscapesConfiguredNamesAndReportsLoadErrors(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	name := `claude-<script>alert(1)</script>`
	if err := c.sq.SetCfg("planner_model", name); err != nil {
		t.Fatal(err)
	}
	body := c.do("GET", "/settings/models", nil, "", nil).Body.String()
	if strings.Contains(body, name) || !strings.Contains(body, "claude-&lt;script&gt;") || !strings.Contains(body, "Not priced") {
		t.Fatal("configured model was unsafe or assigned an invented price")
	}
	h, err := brokenLogRunner(t).ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	code, body := obsGet(t, h, "/settings/models")
	if code != 500 || !strings.Contains(body, "reload to retry") || strings.Contains(body, "No model activity this week") {
		t.Fatal("load failure looks like empty data", code)
	}
}

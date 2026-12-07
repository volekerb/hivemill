package hm

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"factory/go/internal/tokens"
)

// Models combines the existing Agents choices with Spend's session accounting.
// Prices stay in tokens.Prices; this page never maintains another rate table.
type modelsView struct {
	UsageRead                  ObsUsageRead
	Rows                       []modelRow
	Week, PricesAsOf, SpendURL string
	Sessions                   int
}

type modelRole struct{ Name, Href string }

type modelRow struct {
	Name    string
	Roles   []modelRole
	Allowed bool
	Efforts string
	Rates   []string
	Fast    string
	Usage   SpendRow
}

func (m modelRow) Tokens() int64 {
	return m.Usage.Input + m.Usage.Output + m.Usage.CacheRead + m.Usage.CacheWrite
}

func (m modelRow) Cost() string {
	if m.Usage.Pending > 0 {
		if m.Usage.USD == 0 {
			return "Pending"
		}
		return usd(m.Usage.USD) + " + pending"
	}
	return usd(m.Usage.USD)
}

func (s *obsServer) models(o *Obs) *modelsView {
	// Monday 00:00 UTC through today, using Spend's same session-start window.
	days := (int(o.Now.UTC().Weekday())+6)%7 + 1
	spend := o.BuildSpend(days, "", "model")
	v := &modelsView{UsageRead: o.UsageRead, Week: windowStart(o.Now, days).Add(time.Nanosecond).Format("2 Jan 2006"),
		PricesAsOf: tokens.PricesAsOf, SpendURL: "/spend?by=model&days=" + strconv.Itoa(days), Sessions: spend.Sessions}
	rows := map[string]*modelRow{}
	get := func(name string) *modelRow {
		if rows[name] == nil {
			r := &modelRow{Name: name, Allowed: CheckModel(name) == nil}
			if r.Allowed {
				r.Efforts = strings.Join(agentEfforts, ", ")
			}
			if p, ok := tokens.Prices[name]; ok {
				for _, n := range []float64{p.Input, p.Output, p.CacheRead, p.CacheWrite5m, p.CacheWrite1h} {
					r.Rates = append(r.Rates, fmt.Sprintf("$%.3f", n))
				}
			}
			if n := tokens.FastMultiplier[name]; n > 1 {
				r.Fast = fmt.Sprintf("Fast mode: %g×", n)
			}
			rows[name] = r
		}
		return rows[name]
	}
	for name := range tokens.Prices {
		if CheckModel(name) == nil {
			get(name)
		}
	}
	for _, name := range s.agentModels() {
		get(name)
	}
	for _, role := range s.agentSettings(false, nil, nil).Roles {
		for _, setting := range role.Rows {
			if !strings.HasSuffix(setting.Key, "model") {
				continue
			}
			name := strings.TrimSpace(or(setting.Value, setting.Shown))
			if name == "" || name == "not set" {
				continue
			}
			r := get(name)
			label := role.Name
			if setting.Key == "risk_model" {
				label += " (risky work)"
			}
			r.Roles = append(r.Roles, modelRole{label, "/settings/agents#agent-" + role.ID})
		}
	}
	for _, usage := range spend.Rows {
		get(usage.Key).Usage = usage
	}
	for _, row := range rows {
		v.Rows = append(v.Rows, *row)
	}
	sort.Slice(v.Rows, func(i, j int) bool { return v.Rows[i].Name < v.Rows[j].Name })
	return v
}

func (s *obsServer) getModels(w http.ResponseWriter, req *http.Request, cv *consoleView) {
	o, srcs, err := s.load(ObsFilter{})
	if err != nil {
		s.loadFail(w, req, err)
		return
	}
	cv.Tab, cv.Models = "models", s.models(o)
	sum := s.summaryFromReload(o, srcs, obsReloadRequested(req))
	p := s.consoleShell(w, req, "Models", cv, sum)
	p.includeRead(o.Now)
	p.UsageRead = o.UsageRead
	renderObs(w, req, s.tmpl, p, http.StatusOK)
}

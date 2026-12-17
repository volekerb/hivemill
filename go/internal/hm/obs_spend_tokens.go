package hm

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"
)

// The Spend & tokens page (assets/obs/spend.html): the usage meters and the halt, the last waste report, cost and
// tokens per day, one breakdown table and cost per project and model. BuildSpend (obs_pages.go) sums the sessions;
// this file adds what is read beside the event logs: the usage reading, the halt files and waste.json. Only numbers
// and times are taken from those files, never their raw text.

// usageHaltPct is the weekly usage at which the usage halt stops the whole factory: drain, the runner stopped and
// every session ended, until the weekly reset. The halt itself runs outside hivemill and watches weekly usage only.
const usageHaltPct = 95

// usageNearPts is how far under the "no new tasks" stop a meter turns from OK to "near the stop".
const usageNearPts = 10

// SpendTick is one threshold drawn over a meter.
type SpendTick struct {
	Pct   float64 `json:"pct"`
	Label string  `json:"label"` // "no new tasks", "full stop"
	Stop  bool    `json:"full_stop"`
}

// SpendMeter is one reading against its limits.
type SpendMeter struct {
	Name  string      `json:"name"`
	Has   bool        `json:"has_reading"`
	Value float64     `json:"value"`
	Max   float64     `json:"max"`
	Low   float64     `json:"-"` // the <meter> low and high: under Low is OK, from High it is past the stop
	High  float64     `json:"-"`
	Text  string      `json:"text"`  // the value with its unit: "38%", "$4.20 of $20.00"
	Word  string      `json:"word"`  // OK, near the stop, no new tasks, full stop
	State string      `json:"state"` // ok | warn | bad, for the chip
	Ticks []SpendTick `json:"ticks"`
	Reset string      `json:"reset,omitempty"` // when the window resets, local time
}

// TickX is a tick's place on the 0-100 track of the tick overlay.
func (t SpendTick) TickX(m SpendMeter) string {
	if m.Max <= 0 {
		return "0"
	}
	return strconv.FormatFloat(math.Max(0.5, math.Min(99.5, 100*t.Pct/m.Max)), 'f', 1, 64)
}

// SpendLimits is the first panel: the usage meters, the halt and its override, the daily usage cap and today's spend
// against the daily cap per project.
type SpendLimits struct {
	Read     bool       `json:"has_reading"`
	Age      string     `json:"age,omitempty"` // "4m" since the reading
	Stale    bool       `json:"stale"`         // older than usage_max_age_s: dispatch holds
	FiveHour SpendMeter `json:"five_hour"`
	Week     SpendMeter `json:"seven_day"`
	// The halt: the full-stop share in force (95, or an override's lower one), whether it has fired and until when.
	HaltPct       float64 `json:"halt_pct"`
	Halted        bool    `json:"halted"`
	HaltSince     string  `json:"halt_since,omitempty"`
	HaltUntil     string  `json:"halt_until,omitempty"`
	HaltAt        float64 `json:"halt_at_pct,omitempty"`
	Override      bool    `json:"override"`
	OverridePct   float64 `json:"override_pct,omitempty"`
	OverrideUntil string  `json:"override_until,omitempty"`
	// The daily usage cap (max_day_pct): weekly-usage points used since the day started, against the cap.
	DayOn      bool    `json:"day_cap_on"`
	DayReady   bool    `json:"day_ready"`
	DayPts     float64 `json:"day_points"`
	DayLimit   float64 `json:"day_limit_points"`
	DayProblem string  `json:"day_problem,omitempty"`
	// Today's spend (local day, sessions started today) and the daily cap per project.
	TodayUSD   float64    `json:"today_usd"`
	HasCap     bool       `json:"has_day_cap"`
	CapUSD     float64    `json:"day_cap_usd"`
	TopProject string     `json:"top_project,omitempty"`
	TopUSD     float64    `json:"top_project_usd"`
	Cap        SpendMeter `json:"day_cap"`
}

// haltFile is the usage halt's state file; haltOverride the owner's one-day override. Only these fields are read.
type haltFile struct {
	Halted bool    `json:"halted"`
	Since  string  `json:"since"`
	Pct    float64 `json:"pct"`
	Until  float64 `json:"until"`
}

type haltOverride struct {
	Pct   float64 `json:"pct"`
	Until float64 `json:"until_epoch"`
}

func readJSONFile(path string, v any) bool {
	b, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(b, v) == nil
}

// localWhen writes a time for the page: "Mon 7 Dec 14:00", local time.
func localWhen(t time.Time) string { return t.In(localZone()).Format("Mon 2 Jan 15:04") }

// localZone is this machine's time zone.
func localZone() *time.Location { return time.Now().Location() }

// usageMeter is a usage share against the "no new tasks" stop and, when full > 0, the full stop.
func usageMeter(name string, pct *float64, stop, full float64, reset time.Time, now time.Time) SpendMeter {
	m := SpendMeter{Name: name, Max: 100, Ticks: []SpendTick{{Pct: stop, Label: "no new tasks"}}}
	m.High = stop
	if full > 0 {
		m.Ticks = append(m.Ticks, SpendTick{Pct: full, Label: "full stop", Stop: true})
		m.High = math.Min(stop, full)
	}
	m.Low = math.Max(0, m.High-usageNearPts)
	if !reset.IsZero() && reset.After(now) {
		m.Reset = localWhen(reset)
	}
	if pct == nil {
		m.Word, m.State, m.Text = "no reading", "warn", "no reading"
		return m
	}
	m.Has, m.Value, m.Text = true, *pct, fmt.Sprintf("%.0f%%", *pct)
	switch {
	case full > 0 && *pct >= full:
		m.Word, m.State = "full stop", "bad"
	case *pct >= stop:
		m.Word, m.State = "no new tasks", "bad"
	case *pct >= m.Low:
		m.Word, m.State = "near the stop", "warn"
	default:
		m.Word, m.State = "OK", "ok"
	}
	return m
}

// spendLimits reads the usage, the halt files and today's spend. project limits today's spend to one project.
func (r *Runner) spendLimits(o *Obs, project string) *SpendLimits {
	now := o.Now
	readings := r.usageReadings(now)
	u := readings[len(readings)-1]
	l := &SpendLimits{HaltPct: usageHaltPct}
	var ov haltOverride
	if readJSONFile(filepath.Join(r.Env.UserHome, ".config", "hivemill", "halt-override.json"), &ov) && ov.Pct > 0 &&
		float64(now.Unix()) < ov.Until {
		l.Override, l.OverridePct, l.OverrideUntil = true, ov.Pct, localWhen(time.Unix(int64(ov.Until), 0))
		l.HaltPct = math.Min(l.HaltPct, ov.Pct)
	}
	var h haltFile
	if readJSONFile(filepath.Join(r.Env.UserHome, ".local", "state", "hivemill-halt.json"), &h) && h.Halted {
		l.Halted, l.HaltAt = true, h.Pct
		if t, err := time.Parse("2006-01-02T15:04:05-0700", h.Since); err == nil {
			l.HaltSince = localWhen(t)
		}
		if h.Until > 0 {
			l.HaltUntil = localWhen(time.Unix(int64(h.Until), 0))
		}
	}
	l.Read = u.Found && (u.FiveHour != nil || u.SevenDay != nil)
	if l.Read && u.AgeS >= 0 {
		l.Age = dur(int64(u.AgeS))
		l.Stale = u.AgeS > cfgInt(r.Store, "usage_max_age_s")
	}
	l.FiveHour = usageMeter("5-hour usage", u.FiveHour, float64(cfgInt(r.Store, "max_five_hour_pct")), 0, u.FiveHourReset, now)
	l.Week = usageMeter("Weekly usage", u.SevenDay, float64(cfgInt(r.Store, "max_seven_day_pct")), l.HaltPct, u.SevenDayReset, now)
	if l.Halted { // the halt has fired: the meter says so whatever the reading
		l.Week.Word, l.Week.State = "full stop", "bad"
	}
	d := usageAt(r.Store, now, readings...)
	l.DayOn, l.DayReady, l.DayLimit, l.DayProblem = d.limit > 0 || d.problem != "", d.limit > 0 && d.Ready, d.limit, d.problem
	if l.DayReady {
		l.DayPts = d.points()
	}
	// Today's spend: sessions that started since local midnight, as the daily cap per project counts them.
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, localZone())
	per := map[string]float64{}
	for _, s := range o.Sessions {
		if parseTS(s.Start).Before(day) || !projectMatches(project, s.Project) {
			continue
		}
		l.TodayUSD += s.Usage.USD
		per[or(s.Project, NoProject)] += s.Usage.USD
	}
	for p, v := range per {
		if v > l.TopUSD || v == l.TopUSD && p < l.TopProject {
			l.TopProject, l.TopUSD = p, v
		}
	}
	l.CapUSD, l.HasCap = cfgFloat(r.Store, "project_daily_budget_usd")
	l.Cap = SpendMeter{Name: "Today, top project", Value: l.TopUSD, Max: l.CapUSD, Has: l.HasCap}
	if l.HasCap {
		l.Cap.Low, l.Cap.High = 0.8*l.CapUSD, l.CapUSD
		l.Cap.Text = usd(l.TopUSD) + " of " + usd(l.CapUSD)
		switch {
		case o.UsageRead.Pending():
			l.Cap.Has, l.Cap.Value, l.Cap.Text = false, 0, ""
			l.Cap.Word, l.Cap.State = o.UsageRead.Waiting(), "warn"
		case l.TopUSD >= l.CapUSD:
			l.Cap.Word, l.Cap.State = "cap reached", "bad"
		case l.TopUSD >= l.Cap.Low:
			l.Cap.Word, l.Cap.State = "near the cap", "warn"
		default:
			l.Cap.Word, l.Cap.State = "OK", "ok"
		}
	}
	return l
}

// SpendPM is the cost and tokens of one project on one model.
type SpendPM struct {
	Project  string  `json:"project"`
	Model    string  `json:"model"`
	Sessions int     `json:"sessions"`
	USD      float64 `json:"usd"`
	Tokens   int64   `json:"tokens"`
}

func spendPMList(m map[[2]string]*SpendPM) []SpendPM {
	out := []SpendPM{}
	for _, v := range m {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].USD != out[j].USD {
			return out[i].USD > out[j].USD
		}
		if out[i].Project != out[j].Project {
			return out[i].Project < out[j].Project
		}
		return out[i].Model < out[j].Model
	})
	return out
}

// spendTaskKey is the breakdown row a task's merged PR counts in; "" for groupings a PR does not belong to.
func spendTaskKey(by string, t *ObsTask) string {
	switch by {
	case "goal":
		return or(t.Goal, "(no goal)")
	case "task":
		return t.Key
	case "machine":
		return or(t.Machine, "(unknown)")
	case "project":
		return or(t.Project, NoProject)
	}
	return ""
}

func spendAddUsage(a, b SessUsage) SessUsage {
	a.USD += b.USD
	a.Input += b.Input
	a.Output += b.Output
	a.CacheRead += b.CacheRead
	a.CacheWrite += b.CacheWrite
	a.PollingUSD += b.PollingUSD
	return a
}

// tokenText is a token count with a short unit: 950, 12k, 3.4M, 1.2B.
func tokenText(n float64) string {
	switch {
	case n >= 1e9:
		return strconv.FormatFloat(math.Round(n/1e8)/10, 'f', -1, 64) + "B"
	case n >= 1e6:
		return strconv.FormatFloat(math.Round(n/1e5)/10, 'f', -1, 64) + "M"
	case n >= 1e3:
		return strconv.FormatFloat(math.Round(n/1e3), 'f', -1, 64) + "k"
	}
	return strconv.FormatFloat(n, 'f', 0, 64)
}

// tokenChartSpec is the tokens-per-day chart: cache read, cache write, and input plus output, stacked.
var tokenChartSpec = chartSpec{Name: "Tokens per day", Whole: true,
	// A unit letter is wider than the 7px the chart's margin counts per character: a no-break space before it buys
	// the room, so "6M" is never clipped at the left edge.
	Tick: func(v, _, _ float64) string {
		t := tokenText(v)
		if n := len(t); n > 1 && (t[n-1] == 'k' || t[n-1] == 'M' || t[n-1] == 'B') {
			t = t[:n-1] + "\u00a0" + t[n-1:]
		}
		return t
	},
	Peak: tokenText,
	Tip: func(b chartBar) string {
		return fmt.Sprintf("%s tokens (cache read %s, cache write %s, input and output %s)", tokenText(b.Vals[0]+b.Vals[1]+b.Vals[2]),
			tokenText(b.Vals[0]), tokenText(b.Vals[1]), tokenText(b.Vals[2]))
	}}

// TokenKey is the tokens chart's legend, in series order.
func (p *SpendPage) TokenKey() []SpendTokKey {
	return []SpendTokKey{{"cache read", 0, p.Tokens.CacheRead}, {"cache write", 1, p.Tokens.CacheWrite},
		{"input and output", 2, p.Tokens.Input + p.Tokens.Output}}
}

// SpendTokKey is one legend entry of the tokens chart.
type SpendTokKey struct {
	Name string
	N    int
	Tok  int64
}

// TokenTakeaway is the tokens chart in one sentence: the cache read share and the highest day.
func (p *SpendPage) TokenTakeaway() string {
	var day string
	var top int64
	for _, d := range p.Daily {
		if n := d.Input + d.Output + d.CacheRead + d.CacheWrite; n > top {
			day, top = d.Day, n
		}
	}
	if day == "" {
		return "No tokens in this range."
	}
	return fmt.Sprintf("Cache reads are %s of the tokens; the highest day was %s at %s tokens.", p.CacheShare(),
		dayText(day, "2 Jan"), tokenText(float64(top)))
}

// CacheShare is the cache-read tokens as a share of all tokens: "91%", or "none" with no tokens.
func (p *SpendPage) CacheShare() string {
	all := p.Tokens.Tokens()
	if all == 0 {
		return "none"
	}
	return fmt.Sprintf("%.0f%%", 100*float64(p.Tokens.CacheRead)/float64(all))
}

// Share is a row's tokens as a share of the range's: "12%", "0.4%".
func (p *SpendPage) Share(r SpendRow) string {
	all := p.Tokens.Tokens()
	if all == 0 {
		return "-"
	}
	v := 100 * float64(r.Input+r.Output+r.CacheRead+r.CacheWrite) / float64(all)
	if v < 10 {
		return fmt.Sprintf("%.1f%%", v)
	}
	return fmt.Sprintf("%.0f%%", v)
}

// RowTokens is every token of a row.
func (r SpendRow) RowTokens() int64 { return r.Input + r.Output + r.CacheRead + r.CacheWrite }

// DayTokens is every token of a day.
func (d SpendDay) DayTokens() int64 { return d.Input + d.Output + d.CacheRead + d.CacheWrite }

// DayUSD is a day's cost over every role.
func (d SpendDay) DayUSD() float64 { return d.Task + d.Judge + d.Planner }

// PerMergedApplies reports whether a PR belongs to one row of the current grouping.
func (p *SpendPage) PerMergedApplies() bool { return p.By != "role" && p.By != "model" }

// GroupLabel is the name of a grouping on the segmented control.
func (p *SpendPage) GroupLabel(by string) string {
	if by == "role" {
		return "agent role"
	}
	return by
}

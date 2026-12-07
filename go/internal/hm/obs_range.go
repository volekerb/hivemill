package hm

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// obsDateRange is an inclusive pair of UTC calendar dates. The zero value keeps
// the existing trailing-day presets. Do not truncate task histories to apply it.
type obsDateRange struct {
	From       string    `json:"from,omitempty"`
	To         string    `json:"to,omitempty"`
	start, end time.Time // inclusive start, exclusive end
}

func parseObsRange(q url.Values) (obsDateRange, error) {
	r := obsDateRange{From: q.Get("from"), To: q.Get("to")}
	if r.From == "" && r.To == "" {
		return r, nil
	}
	if len(q["from"]) > 1 || len(q["to"]) > 1 {
		return r, fmt.Errorf("Use one From date and one To date.")
	}
	if r.From == "" || r.To == "" {
		return r, fmt.Errorf("Enter both From and To dates, or choose a preset.")
	}
	a, ae := time.Parse("2006-01-02", r.From)
	b, be := time.Parse("2006-01-02", r.To)
	if ae != nil || be != nil {
		return r, fmt.Errorf("Enter valid dates in YYYY-MM-DD format.")
	}
	if a.After(b) {
		return r, fmt.Errorf("From must be on or before To.")
	}
	if b.After(a.AddDate(0, 0, 365)) {
		return r, fmt.Errorf("Choose a range of 366 days or fewer, including both dates.")
	}
	r.start, r.end = a, b.AddDate(0, 0, 1)
	return r, nil
}
func (r obsDateRange) Custom() bool { return !r.end.IsZero() }
func (r obsDateRange) days() int    { return int(r.end.Sub(r.start).Hours() / 24) }
func (o *Obs) rangeStart(days int) time.Time {
	if o.dateRange.Custom() {
		return o.dateRange.start.Add(-time.Nanosecond)
	}
	return windowStart(o.Now, days)
}
func (o *Obs) rangeDay() time.Time {
	if o.dateRange.Custom() {
		return o.dateRange.end.Add(-time.Nanosecond)
	}
	return o.Now
}
func (o *Obs) beforeRangeEnd(at time.Time) bool {
	return !o.dateRange.Custom() || at.Before(o.dateRange.end)
}
func (o *Obs) inRange(at time.Time, days int) bool {
	return at.After(o.rangeStart(days)) && o.beforeRangeEnd(at)
}
func rangePage(path string) bool {
	switch strings.TrimPrefix(path, "/api/obs") {
	case "/spend", "/flow", "/quality", "/changelog", "/tasks":
		return true
	}
	return false
}
func (p *obsPage) DateFilters() bool { return rangePage(p.path) }
func (p *obsPage) RangeText() string {
	if p.RangeErr != "" {
		return "Invalid date range"
	}
	if p.Range.Custom() {
		return p.Range.From + " to " + p.Range.To + " (UTC)"
	}
	if p.path == "/tasks" && p.Sel.Get("days") == "" {
		return "All activity"
	}
	return fmt.Sprintf("Last %d days", p.Days)
}
func (p *obsPage) RangeOn() bool {
	return p.Range.From != "" || p.Range.To != "" || p.Days != 30 || p.path == "/tasks" && p.Sel.Get("days") != ""
}
func (p *obsPage) PresetQ(days int) string {
	extra := []string{"days", strconv.Itoa(days)}
	for _, k := range append([]string{"by", "g", "status", "q", "view", "stage"}, insightKeys...) {
		if v := p.Sel.Get(k); v != "" {
			extra = append(extra, k, v)
		}
	}
	u, _ := url.Parse(p.Q(p.path, extra...))
	if days == 0 {
		q := u.Query()
		q.Del("days")
		u.RawQuery = q.Encode()
	}
	return u.String()
}
func (p *obsPage) PresetDays() string {
	if p.Range.Custom() || p.RangeErr != "" || p.path == "/tasks" && p.Sel.Get("days") == "" {
		return ""
	}
	return strconv.Itoa(p.Days)
}

func (p *obsPage) RangePeriod() string {
	if p.Range.Custom() {
		return p.RangeText()
	}
	return fmt.Sprintf("the last %d days", p.Days)
}

func (p *obsPage) RangeErrorKeep() []hiddenField {
	if p.RangeErr == "" {
		return nil
	}
	var out []hiddenField
	for _, k := range []string{"by", "g", "status", "q", "sort", "dir", "group", "goal"} {
		if v := p.Sel.Get(k); v != "" {
			out = append(out, hiddenField{k, v})
		}
	}
	return out
}

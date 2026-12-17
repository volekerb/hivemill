package hm

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

func checkDailyUsageCfg(key, value string) error {
	switch key {
	case "max_day_pct":
		if strings.TrimSpace(value) == "" {
			return nil
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || v > 100 {
			return fmt.Errorf("max_day_pct requires a number in (0,100], or empty to disable")
		}
	case "day_start_hour":
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 || n > 23 {
			return fmt.Errorf("day_start_hour requires an hour from 0 to 23")
		}
	}
	return nil
}

// A peak is tied to a provider window, independently of local daily accounting.
// A missing reset can increase the peak, but never proves the old window ended.
type usagePeak struct {
	Pct   float64 `json:"pct"`
	Reset int64   `json:"reset"`
}

type dailyUsage struct {
	Start   string     `json:"start"`
	Base    float64    `json:"base"`
	Peak    float64    `json:"peak"`
	Ready   bool       `json:"ready"`
	Carried float64    `json:"carried,omitempty"` // points spent before a weekly reset in this local day
	Short   *usagePeak `json:"five_hour,omitempty"`
	Week    *usagePeak `json:"seven_day,omitempty"`
	limit   float64
	problem string
}

func (d dailyUsage) points() float64 { return d.Carried + (d.Peak - d.Base) }

func (d dailyUsage) valid() bool {
	for _, p := range []*usagePeak{d.Short, d.Week} {
		if p != nil && (p.Pct < 0 || p.Pct > 100 || p.Reset < 0) {
			return false
		}
	}
	if !d.Ready {
		return (d.Short != nil || d.Week != nil) && d.Start == "" && d.Base == 0 && d.Peak == 0 && d.Carried == 0
	}
	_, err := time.Parse(time.RFC3339, d.Start)
	return err == nil && d.Base >= 0 && d.Peak <= 100 && d.Peak >= d.Base && d.Carried >= 0
}

// A stale observation of a known window can raise the peak. Only a fresh
// observation from after the previous reset can open another window.
func (p *usagePeak) observe(value float64, reset, sampledAt time.Time, fresh bool) (*usagePeak, bool) {
	var end int64
	if !reset.IsZero() {
		end = reset.Unix()
	}
	if !fresh && (end == 0 || p != nil && p.Reset != end) {
		return p, false
	}
	if p == nil || (p.Reset != 0 && sampledAt.Unix() >= p.Reset && end > p.Reset) {
		return &usagePeak{Pct: value, Reset: end}, p != nil
	}
	if p.Reset == 0 {
		p.Reset = end
	}
	p.Pct = max(p.Pct, value)
	return p, false
}

// usageAt is pure: report and obs must never change quota accounting.
// Process all dated readings from oldest to newest, independently per window.
func usageAt(s Store, now time.Time, readings ...Usage) dailyUsage {
	var d dailyUsage
	raw, err := s.CfgErr("meta:daily_usage")
	if err != nil || (raw != "" && (json.Unmarshal([]byte(raw), &d) != nil || !d.valid())) {
		return dailyUsage{problem: "invalid saved quota accounting"}
	}
	var start time.Time
	if strings.TrimSpace(s.Cfg("max_day_pct")) != "" {
		for _, key := range []string{"max_day_pct", "day_start_hour"} {
			if err := checkDailyUsageCfg(key, s.Cfg(key)); err != nil {
				d.problem = err.Error()
				return d
			}
		}
		d.limit, _ = strconv.ParseFloat(strings.TrimSpace(s.Cfg("max_day_pct")), 64)
		start = time.Date(now.Year(), now.Month(), now.Day(), cfgInt(s, "day_start_hour"), 0, 0, 0, now.Location())
		if now.Before(start) {
			start = start.AddDate(0, 0, -1)
		}
		if d.Start != start.Format(time.RFC3339) {
			d.Start, d.Ready, d.Base, d.Peak, d.Carried = "", false, 0, 0, 0
		}
	}
	maxAge := cfgInt(s, "usage_max_age_s")
	for _, reading := range readings {
		if !reading.Found || reading.AgeS < 0 {
			continue
		}
		fresh := reading.AgeS <= maxAge
		at := now.Add(-time.Duration(reading.AgeS) * time.Second)
		if pct := reading.FiveHour; pct != nil && (reading.FiveHourReset.IsZero() || reading.FiveHourReset.After(now)) {
			if *pct < 0 || *pct > 100 {
				d.problem = "invalid five-hour usage percentage"
				return d
			}
			d.Short, _ = d.Short.observe(*pct, reading.FiveHourReset, at, fresh)
		}
		if reading.SevenDay == nil || (!reading.SevenDayReset.IsZero() && !reading.SevenDayReset.After(now)) {
			continue
		}
		cur := *reading.SevenDay
		if math.IsNaN(cur) || math.IsInf(cur, 0) || cur < 0 || cur > 100 {
			d.problem = "invalid weekly usage percentage"
			return d
		}
		var reset bool
		d.Week, reset = d.Week.observe(cur, reading.SevenDayReset, at, fresh)
		if d.limit == 0 || at.Before(start) || d.Week == nil || (!fresh && !d.Ready) {
			continue
		}
		if !d.Ready {
			d.Start, d.Ready, d.Base, d.Peak = start.Format(time.RFC3339), true, d.Week.Pct, d.Week.Pct
		} else if reset {
			d.Carried, d.Base, d.Peak = d.points(), 0, d.Week.Pct
		} else {
			d.Peak = max(d.Peak, d.Week.Pct)
		}
	}
	return d
}

func (d dailyUsage) block() string {
	if d.problem != "" {
		return "daily usage: " + d.problem
	}
	if d.limit > 0 && d.Ready && d.points() > d.limit {
		return fmt.Sprintf("daily usage: %.1f percentage points since %s exceeds max_day_pct %.1f", d.points(), d.Start, d.limit)
	}
	return ""
}

// Only operational passes and starts persist the peaks, serialized across channels.
func (r *Runner) recordDailyUsage(now time.Time) error {
	l, err := r.lockErr("daily-usage", false)
	if err != nil {
		return err
	}
	defer l.Close()
	readings := r.usageReadings(now)
	d := usageAt(r.Store, now, readings...)
	if d.problem != "" {
		return fmt.Errorf("daily usage: %s", d.problem)
	}
	if !d.Ready && d.Short == nil && d.Week == nil {
		return nil
	}
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	if string(b) == r.Store.Meta("daily_usage") {
		return nil
	}
	return r.Store.SetMeta("daily_usage", string(b))
}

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

type dailyUsage struct {
	Start   string  `json:"start"`
	Base    float64 `json:"base"`
	Peak    float64 `json:"peak"`
	Ready   bool    `json:"ready"`
	limit   float64
	problem string
}

// dailyUsageAt is pure: report and obs must never change quota accounting.
func dailyUsageAt(s Store, u Usage, now time.Time) dailyUsage {
	var d dailyUsage
	if strings.TrimSpace(s.Cfg("max_day_pct")) == "" {
		return d
	}
	for _, key := range []string{"max_day_pct", "day_start_hour"} {
		if err := checkDailyUsageCfg(key, s.Cfg(key)); err != nil {
			d.problem = err.Error()
			return d
		}
	}
	d.limit, _ = strconv.ParseFloat(strings.TrimSpace(s.Cfg("max_day_pct")), 64)
	start := time.Date(now.Year(), now.Month(), now.Day(), cfgInt(s, "day_start_hour"), 0, 0, 0, now.Location())
	if now.Before(start) {
		start = start.AddDate(0, 0, -1)
	}
	d.Start = start.Format(time.RFC3339)
	raw := s.Meta("daily_usage")
	if raw != "" {
		var saved dailyUsage
		err := json.Unmarshal([]byte(raw), &saved)
		_, startErr := time.Parse(time.RFC3339, saved.Start)
		if err != nil || startErr != nil || !saved.Ready || saved.Base < 0 || saved.Peak > 100 || saved.Peak < saved.Base {
			d.problem = "invalid saved daily usage baseline"
			return d
		}
		if saved.Start == d.Start {
			d.Base, d.Peak, d.Ready = saved.Base, saved.Peak, saved.Ready
		}
	}
	// An otherwise fresh pre-boundary sample cannot establish today's baseline.
	if u.Found && u.SevenDay != nil && u.AgeS >= 0 && u.AgeS <= cfgInt(s, "usage_max_age_s") &&
		!now.Add(-time.Duration(u.AgeS)*time.Second).Before(start) {
		cur := *u.SevenDay
		if math.IsNaN(cur) || math.IsInf(cur, 0) || cur < 0 || cur > 100 {
			d.problem = "invalid weekly usage percentage"
			return d
		}
		if !d.Ready || cur < d.Base {
			d.Base, d.Peak, d.Ready = cur, cur, true
		}
		d.Peak = max(d.Peak, cur)
	}
	return d
}

func (d dailyUsage) block() string {
	if d.problem != "" {
		return "daily usage: " + d.problem
	}
	if d.limit > 0 && d.Ready && d.Peak-d.Base > d.limit {
		return fmt.Sprintf("daily usage: %.1f percentage points since %s exceeds max_day_pct %.1f", d.Peak-d.Base, d.Start, d.limit)
	}
	return ""
}

// Only operational passes and starts persist a baseline, serialized across channels.
func (r *Runner) recordDailyUsage(now time.Time) error {
	if strings.TrimSpace(r.Store.Cfg("max_day_pct")) == "" {
		return nil
	}
	l, err := r.lockErr("daily-usage", false)
	if err != nil {
		return err
	}
	defer l.Close()
	d := dailyUsageAt(r.Store, r.newestUsage(now), now)
	if d.problem != "" {
		return fmt.Errorf("daily usage: %s", d.problem)
	}
	if !d.Ready {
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

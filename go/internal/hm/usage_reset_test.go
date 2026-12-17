package hm

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestUsageAfterWeeklyReset(t *testing.T) {
	// Exercise the usage reset independently of host memory pressure.
	oldMem := MemAvailableMB
	MemAvailableMB = func() int { return 4096 }
	t.Cleanup(func() { MemAvailableMB = oldMem })
	r, s := testRunner(t, "")
	_ = s.SetCfg("usage_require_5h", "off")
	_ = s.SetCfg("max_seven_day_pct", "90")
	dir := filepath.Join(r.Env.UserHome, ".claude")
	_ = os.MkdirAll(dir, 0o700)
	now := time.Now()
	write := func(resetAt int64) {
		b := `{"five_hour_pct": "", "seven_day_pct": "94", "seven_day_resets_at": "` + strconv.FormatInt(resetAt, 10) +
			`", "updated_at": ` + strconv.FormatInt(now.Add(-76*time.Hour).Unix(), 10) + `}`
		_ = os.WriteFile(filepath.Join(dir, "usage-limits.json"), []byte(b), 0o600)
	}
	// the reset is still ahead: 94% over the 90% cap keeps dispatch held, no probe
	write(now.Add(time.Hour).Unix())
	c := r.ReadCaps(now)
	if why := c.DispatchBlock(s, "www"); why == "" || c.Probe {
		t.Fatalf("before reset: want held without probe, got %q probe %v", why, c.Probe)
	}
	// the weekly window reset since the reading: the old 94% no longer counts and one probe run may refresh it
	write(now.Add(-time.Hour).Unix())
	c = r.ReadCaps(now)
	if why := c.DispatchBlock(s, "www"); why != "" || !c.Probe {
		t.Fatalf("after reset: want one probe run, got %q probe %v", why, c.Probe)
	}
}

func quotaReport(at, weeklyReset, shortReset time.Time, week, short int) []byte {
	return []byte(fmt.Sprintf(`{"updated_at":%d,"seven_day_pct":%d,"seven_day_resets_at":%d,"five_hour_pct":%d,"five_hour_resets_at":%d}`,
		at.Unix(), week, weeklyReset.Unix(), short, shortReset.Unix()))
}

func quotaSample(t *testing.T, r *Runner, now time.Time, data []byte) Caps {
	t.Helper()
	dir := filepath.Join(r.Env.UserHome, ".claude")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "usage-limits.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.recordDailyUsage(now); err != nil {
		t.Fatal(err)
	}
	return r.ReadCaps(now)
}

func TestQuotaWindowRegression(t *testing.T) {
	withLocalMem(t, 8192)
	now := time.Date(2026, 12, 15, 23, 58, 0, 0, time.UTC)
	week, short := now.Add(48*time.Hour), now.Add(3*time.Hour)
	for _, tc := range []struct {
		name, key, limit, reason string
		drop                     int
	}{
		{"weekly with daily disabled", "max_seven_day_pct", "25", "7d at 27%", 17},
		{"five hour at equality", "max_five_hour_pct", "27", "5h at 27%", 17},
		{"daily above baseline", "max_day_pct", "10", "max_day_pct", 17},
		{"daily below baseline", "max_day_pct", "10", "max_day_pct", 15},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, s := testRunner(t, "")
			if err := s.SetCfg(tc.key, tc.limit); err != nil {
				t.Fatal(err)
			}
			record := func(at time.Time, p int) Caps {
				return quotaSample(t, r, at, quotaReport(at, week, short, p, p))
			}
			c := record(now, 16)
			if why := c.DispatchBlock(s, "www"); why != "" {
				t.Fatal(why)
			}
			c = record(now.Add(time.Minute), 27)
			if why := c.DispatchBlock(s, "www"); !strings.Contains(why, tc.reason) {
				t.Fatalf("no hold at peak: %q", why)
			}
			// A new runner with only the saved state sees a lower sample at midnight.
			r = &Runner{Env: r.Env, Store: s}
			c = record(now.Add(2*time.Minute), tc.drop)
			if why := c.DispatchBlock(s, "www"); !strings.Contains(why, tc.reason) || c.Probe {
				t.Fatalf("lower reading released hold: %q probe=%v", why, c.Probe)
			}
			c = r.ReadCaps(now.Add(time.Hour))
			if why := c.DispatchBlock(s, "www"); why == "" || c.Probe {
				t.Fatalf("stale reading released hold: %q probe=%v", why, c.Probe)
			}
		})
	}
}

func TestQuotaWindowRequiresFreshReset(t *testing.T) {
	withLocalMem(t, 8192)
	r, s := testRunner(t, "")
	if err := s.SetCfg("max_seven_day_pct", "27"); err != nil {
		t.Fatal(err)
	}
	end := time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC)
	next := end.Add(7 * 24 * time.Hour)
	check := func(at, sampled, reset time.Time, pct int, hold bool) {
		t.Helper()
		c := quotaSample(t, r, at, quotaReport(sampled, reset, end.Add(4*time.Hour), pct, 1))
		if why := c.DispatchBlock(s, "www"); c.Probe || (why != "") != hold {
			t.Fatalf("at %v with %v reset %v: got %q probe=%v, want hold=%v", at, sampled, reset, why, c.Probe, hold)
		}
	}
	before, after := end.Add(-time.Minute), end.Add(time.Minute)
	check(before, before, end, 27, true)
	check(before, before, next, 17, true)
	check(after, before, end, 27, true)
	check(after, before, next, 17, true)
	check(after, after, time.Time{}, 17, true)
	check(end.Add(time.Hour), after, next, 17, true)
	check(end.Add(time.Hour), end.Add(time.Hour), next, 17, false)
}

func TestQuotaWindowAcrossMachines(t *testing.T) {
	withLocalMem(t, 8192)
	r, s := testRunner(t, "")
	if err := s.SetCfg("max_seven_day_pct", "25"); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	week, short := now.Add(72*time.Hour), now.Add(time.Hour)
	c := quotaSample(t, r, now, quotaReport(now, week, short, 17, 1))
	if why := c.DispatchBlock(s, "www"); why != "" {
		t.Fatal(why)
	}
	before := s.Meta("daily_usage")
	r.usageRead = true
	r.usageFiles = [][]byte{quotaReport(now.Add(-time.Minute), week, short, 27, 1), quotaReport(now.Add(-time.Hour), week, short, 28, 1)}
	c = r.ReadCaps(now)
	if why := c.DispatchBlock(s, "www"); !strings.Contains(why, "7d at 28%") || c.Usage.AgeS != 0 || *c.Usage.SevenDay != 17 {
		t.Fatalf("lost older peak or changed latest reading: %q %+v", why, c.Usage)
	}
	if s.Meta("daily_usage") != before {
		t.Fatal("read persisted a peak")
	}
	if err := r.recordDailyUsage(now); err != nil {
		t.Fatal(err)
	}
	r.usageFiles = nil
	c = r.ReadCaps(now)
	if why := c.DispatchBlock(s, "www"); !strings.Contains(why, "7d at 28%") {
		t.Fatalf("lost persisted peak: %q", why)
	}
}

func TestQuotaWindowExpiredReading(t *testing.T) {
	withLocalMem(t, 8192)
	r, s := testRunner(t, "")
	if err := s.SetCfg("max_day_pct", "10"); err != nil {
		t.Fatal(err)
	}
	end := time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC)
	now := end.Add(time.Minute)
	c := quotaSample(t, r, now, quotaReport(end.Add(-time.Minute), end, end.Add(4*time.Hour), 99, 1))
	if why := c.DispatchBlock(s, "www"); why == "" || c.Probe || c.daily.Ready || *c.Usage.SevenDay != 99 {
		t.Fatalf("expired report became a fresh zero: %q %+v", why, c)
	}
	c = r.ReadCaps(now.Add(time.Hour))
	if why := c.DispatchBlock(s, "www"); why != "" || !c.Probe || c.daily.Ready {
		t.Fatalf("expected the idle stale probe with no saved hold: %q %+v", why, c)
	}
}

func TestQuotaWindowRejectsInvalidPercentage(t *testing.T) {
	r, s := testRunner(t, "")
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	dir := filepath.Join(r.Env.UserHome, ".claude")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{
		quotaReport(now, time.Time{}, time.Time{}, -1, 5),
		quotaReport(now, time.Time{}, time.Time{}, 5, 101),
	} {
		if err := os.WriteFile(filepath.Join(dir, "usage-limits.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		c := r.ReadCaps(now)
		if why := c.DispatchBlock(s, "www"); !strings.Contains(why, "invalid") || c.Probe {
			t.Fatalf("malformed percentage admitted: %q", why)
		}
		if err := r.recordDailyUsage(now); err == nil || s.Meta("daily_usage") != "" {
			t.Fatal("invalid percentage persisted")
		}
	}
}

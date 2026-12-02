package hm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDailyUsageCapNativeLifecycle(t *testing.T) {
	r, s := testRunner(t, "")
	if err := s.SetCfg("max_day_pct", "10"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCfg("day_start_hour", "8"); err != nil {
		t.Fatal(err)
	}
	_ = s.SetCfg("mem_floor_mb", "0")
	now := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	dir := filepath.Join(r.Env.UserHome, ".claude")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(p float64, age time.Duration) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"five_hour_pct": 1, "seven_day_pct": p, "updated_at": now.Add(-age).Unix()})
		if err := os.WriteFile(filepath.Join(dir, "usage-limits.json"), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	sample := func() Caps {
		t.Helper()
		if err := r.recordDailyUsage(now); err != nil {
			t.Fatal(err)
		}
		return r.ReadCaps(now)
	}
	write(20, 0)
	before := s.Meta("daily_usage")
	c := r.ReadCaps(now)
	_ = c.DispatchBlock(s, "www")
	if s.Meta("daily_usage") != before {
		t.Fatal("observability mutated daily accounting")
	}
	c = sample()
	write(30, 0)
	c = sample()
	if why := c.DispatchBlock(s, "www"); why != "" {
		t.Fatalf("exact threshold: %s", why)
	}
	write(31, 0)
	c = sample()
	if why := c.DispatchBlock(s, "www"); !strings.Contains(why, "max_day_pct") {
		t.Fatalf("cap not enforced: %s", why)
	}
	write(31, time.Hour)
	c = sample()
	if why := c.DispatchBlock(s, "www"); !strings.Contains(why, "max_day_pct") || c.Probe {
		t.Fatalf("stale reading reopened cap: %s probe=%v", why, c.Probe)
	}
	if !strings.Contains(c.Header(s), "daily usage") {
		t.Fatal(c.Header(s))
	}
	now = now.AddDate(0, 0, 1)
	write(35, 0)
	c = sample()
	if why := c.DispatchBlock(s, "www"); why != "" {
		t.Fatal(why)
	}
	write(2, 0)
	c = sample()
	write(13, 0)
	c = sample()
	if why := c.DispatchBlock(s, "www"); !strings.Contains(why, "max_day_pct") {
		t.Fatal(why)
	}
}

func TestDailyUsageBoundaryAndPersistenceFailure(t *testing.T) {
	r, s := testRunner(t, "")
	if err := s.SetCfg("max_day_pct", "10"); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 2, 8, 1, 0, 0, time.UTC)
	pct := 20.0
	u := Usage{Found: true, SevenDay: &pct, AgeS: 120}
	if d := dailyUsageAt(s, u, now); d.Ready {
		t.Fatal("pre-boundary sample became baseline")
	}
	u.AgeS = 0
	d := dailyUsageAt(s, u, now)
	if !d.Ready {
		t.Fatal("fresh sample missing")
	}
	raw, _ := json.Marshal(d)
	if err := s.SetMeta("daily_usage", string(raw)); err != nil {
		t.Fatal(err)
	}
	// An obs read can see an increase without persisting it.
	pct = 31
	c := Caps{daily: dailyUsageAt(s, u, now), Usage: u}
	if why := c.DispatchBlock(s, ""); !strings.Contains(why, "max_day_pct") {
		t.Fatal(why)
	}
	if s.Meta("daily_usage") != string(raw) {
		t.Fatal("read modified baseline")
	}
	dir := filepath.Join(r.Env.UserHome, ".claude")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"seven_day_pct": 31, "updated_at": now.Unix()})
	if err := os.WriteFile(filepath.Join(dir, "usage-limits.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER reject_daily BEFORE INSERT ON hm_config WHEN NEW.key='meta:daily_usage' BEGIN SELECT RAISE(ABORT,'write refused'); END`); err != nil {
		t.Fatal(err)
	}
	if err := r.recordDailyUsage(now); err == nil {
		t.Fatal("lost accounting write went unreported")
	}
	if err := s.SetMeta("daily_usage", "bad"); err == nil {
		t.Fatal("fixture trigger did not reject update")
	}
}

func TestDailyUsageConfigValidation(t *testing.T) {
	_, s := testRunner(t, "")
	for _, v := range []string{"NaN", "Inf", "-1", "0", "101", "bad"} {
		if err := s.SetCfg("max_day_pct", v); err == nil {
			t.Fatalf("accepted %q", v)
		}
	}
	for _, v := range []string{"", "0.5", "100"} {
		if err := s.SetCfg("max_day_pct", v); err != nil {
			t.Fatal(err)
		}
	}
	for _, v := range []string{"-1", "24", "8.5", ""} {
		if err := s.SetCfg("day_start_hour", v); err == nil {
			t.Fatalf("accepted hour %q", v)
		}
	}
	if err := s.SetCfg("max_day_pct", "10"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta("daily_usage", "not-json"); err != nil {
		t.Fatal(err)
	}
	d := dailyUsageAt(s, Usage{}, time.Now())
	if d.block() == "" {
		t.Fatal("corrupt accounting failed open")
	}
}

func TestDailyUsageRecordedBeforeDispatchCapacity(t *testing.T) {
	r, s := testRunner(t, "")
	addDrainProject(t, r, s)
	if err := s.SetCfg("max_day_pct", "10"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCfg("day_start_hour", "0"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCfg("max_concurrent", "1"); err != nil {
		t.Fatal(err)
	}
	putRuns(t, s, &Run{Task: "T-0001", Project: "www", State: Working})
	if err := r.Start("T-0002"); err == nil {
		t.Fatal("full runner started task")
	}
	if s.Meta("daily_usage") == "" {
		t.Fatal("capacity check prevented baseline capture")
	}
	if err := s.SetMeta("daily_usage", ""); err != nil {
		t.Fatal(err)
	}
	if err := r.Pass(false); err != nil {
		t.Fatal(err)
	}
	if s.Meta("daily_usage") == "" {
		t.Fatal("non-dispatch pass did not sample usage")
	}
	l, err := r.lockErr("daily-usage", false)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := r.recordDailyUsage(time.Now()); err == nil {
		t.Fatal("concurrent accounting bypassed lock")
	}
}

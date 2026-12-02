package hm

import (
	"os"
	"path/filepath"
	"strconv"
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

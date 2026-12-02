package hm

import (
	"encoding/json"
	"math"
	"os"
	"strings"
	"testing"
	"time"
)

func warningFixture(t *testing.T) (*Runner, *SQLite, func(int64)) {
	t.Helper()
	r, s := testRunner(t, "")
	r.Tools.Sh = nil // never notify the real desktop
	tallyExec(t, s, `CREATE TABLE owner_alert_feed (id INTEGER PRIMARY KEY AUTOINCREMENT, org TEXT NOT NULL, kind TEXT NOT NULL, ref TEXT NOT NULL, since TEXT NOT NULL, link TEXT NOT NULL, first_seen TEXT NOT NULL, closed TEXT, sent TEXT);
 CREATE UNIQUE INDEX warning_open ON owner_alert_feed(kind,ref) WHERE closed IS NULL`)
	return r, s, func(used int64) {
		t.Helper()
		b, err := json.Marshal(GoalTokenSnapshot{ComputedAt: time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC), Goals: map[string]GoalTokens{"G-001": {Input: used, CacheRead: 1000000}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetMeta("goal_token_snapshot", string(b)); err != nil {
			t.Fatal(err)
		}
	}
}
func warningLog(t *testing.T, r *Runner) string {
	t.Helper()
	b, err := os.ReadFile(r.Env.AlertLog())
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestGoalTokenWarningThresholdDedupAndNewLimit(t *testing.T) {
	r, s, put := warningFixture(t)
	if err := r.SetGoalTokenLimit("G-001", 1000); err != nil {
		t.Fatal(err)
	}
	tallyExec(t, s, "UPDATE goals SET title='private-title-marker' WHERE id='G-001'")
	now := time.Now()
	put(799)
	if err := r.WarnGoalTokens(now); err != nil {
		t.Fatal(err)
	}
	if warningLog(t, r) != "" {
		t.Fatal("below threshold warned (or cache reads counted)")
	}
	put(800)
	for i := 0; i < 2; i++ {
		if err := r.WarnGoalTokens(now); err != nil {
			t.Fatal(err)
		}
	}
	log := warningLog(t, r)
	if strings.Count(log, goalBudgetAlert) != 1 || !strings.Contains(log, "800 tokens of limit 1000 (80%)") || !strings.Contains(log, "Cached local transcripts at") || strings.Contains(log, "private-title-marker") {
		t.Fatal(log)
	}
	if err := r.SetGoalTokenLimit("G-001", 2000); err != nil {
		t.Fatal(err)
	}
	put(1500)
	if err := r.WarnGoalTokens(now); err != nil {
		t.Fatal(err)
	}
	if strings.Count(warningLog(t, r), goalBudgetAlert) != 1 {
		t.Fatal("new limit warned early")
	}
	put(1600)
	if err := r.WarnGoalTokens(now); err != nil {
		t.Fatal(err)
	}
	if strings.Count(warningLog(t, r), goalBudgetAlert) != 2 {
		t.Fatal("new limit not armed")
	}
	// Returning to a previously delivered goal/limit pair remains deduplicated.
	if err := r.SetGoalTokenLimit("G-001", 1000); err != nil {
		t.Fatal(err)
	}
	if err := r.WarnGoalTokens(now); err != nil {
		t.Fatal(err)
	}
	if strings.Count(warningLog(t, r), goalBudgetAlert) != 2 {
		t.Fatal("old pair redelivered")
	}
}

func TestGoalTokenWarningRetriesFailedDelivery(t *testing.T) {
	r, s, put := warningFixture(t)
	put(85)
	if err := r.SetGoalTokenLimit("G-001", 100); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCfg("alert_cmd", "test-alert"); err != nil {
		t.Fatal(err)
	}
	attempts := 0
	fail := true
	r.Tools.Sh = func(_ string, _ time.Duration, _ []string, _ ...string) (int, string) {
		attempts++
		if fail {
			return 1, "failed"
		}
		return 0, ""
	}
	now := time.Now()
	for i := 0; i < 2; i++ {
		if err := r.WarnGoalTokens(now); err == nil {
			t.Fatal("delivery error lost")
		}
	}
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM hm_config WHERE key LIKE 'meta:goal_token_warn:%'").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if err := s.db.QueryRow("SELECT count(*) FROM events WHERE action='goal-token-warn-failed'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if err := s.db.QueryRow("SELECT count(*) FROM owner_alert_feed").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	fail = false
	if err := r.WarnGoalTokens(now); err != nil {
		t.Fatal(err)
	}
	if err := r.WarnGoalTokens(now); err != nil {
		t.Fatal(err)
	}
	if attempts != 3 {
		t.Fatal("failed delivery not retried or successful delivery repeated", attempts)
	}
}

func TestGoalTokenWarningExclusionsAndOverflowBoundary(t *testing.T) {
	for _, state := range []string{"no-limit", "no-cache", "cursor", "done", "closed", "cancelled"} {
		t.Run(state, func(t *testing.T) {
			r, s, put := warningFixture(t)
			put(100000)
			if state != "no-limit" {
				if err := r.SetGoalTokenLimit("G-001", 100); err != nil {
					t.Fatal(err)
				}
			}
			switch state {
			case "no-cache":
				tallyExec(t, s, "DELETE FROM hm_config WHERE key='meta:goal_token_snapshot'")
			case "cursor":
				tallyExec(t, s, "ALTER TABLE goals ADD COLUMN org TEXT DEFAULT 'claude'; UPDATE goals SET org='cursor'")
			case "done", "closed", "cancelled":
				tallyExec(t, s, "UPDATE goals SET status=?", state)
			}
			if err := r.WarnGoalTokens(time.Now()); err != nil {
				t.Fatal(err)
			}
			if warningLog(t, r) != "" {
				t.Fatal("excluded goal warned")
			}
		})
	}
	r, _, put := warningFixture(t)
	if err := r.SetGoalTokenLimit("G-001", math.MaxInt64); err != nil {
		t.Fatal(err)
	}
	threshold := int64(math.MaxInt64) - int64(math.MaxInt64)/5
	put(threshold - 1)
	if err := r.WarnGoalTokens(time.Now()); err != nil {
		t.Fatal(err)
	}
	if warningLog(t, r) != "" {
		t.Fatal("threshold overflow")
	}
	put(threshold)
	if err := r.WarnGoalTokens(time.Now()); err != nil {
		t.Fatal(err)
	}
	if warningLog(t, r) == "" {
		t.Fatal("exact threshold missed")
	}
}

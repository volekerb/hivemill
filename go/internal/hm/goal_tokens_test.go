package hm

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func tallyTranscript(t *testing.T, r *Runner, sid string, inp int) string {
	t.Helper()
	p := filepath.Join(r.Env.UserHome, ".claude", "projects", "project", sid+".jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(map[string]any{"type": "assistant", "timestamp": "2026-11-01T10:00:00Z", "requestId": sid,
		"message": map[string]any{"id": sid, "model": "claude-sonnet-5-5", "usage": map[string]any{"input_tokens": inp, "output_tokens": 20, "cache_read_input_tokens": 5000, "cache_creation_input_tokens": 10, "cache_creation": map[string]int{"ephemeral_5m_input_tokens": 7, "ephemeral_1h_input_tokens": 3}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append(b, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}
func tallyExec(t *testing.T, s *SQLite, query string, args ...any) {
	t.Helper()
	if _, err := s.db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}
func tallyEnable(t *testing.T, s *SQLite) {
	t.Helper()
	if err := s.SetCfg("goal_token_tally_s", "600"); err != nil {
		t.Fatal(err)
	}
}
func tallyNative(t *testing.T, s *SQLite, sid string) {
	t.Helper()
	if err := s.AddSession(Session{SID: sid, Task: "T-0001", Role: "task", Started: time.Now().Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
}

func TestGoalTokensNativeHistoricalAndUnattributed(t *testing.T) {
	r, s := testRunner(t, "")
	tallyEnable(t, s)
	tallyNative(t, s, "native")
	tallyTranscript(t, r, "native", 100)
	tallyTranscript(t, r, "historical", 1)
	tallyTranscript(t, r, "unknown", 40)
	tallyExec(t, s, "INSERT INTO agents(name,role,status,session_id,goal_id) VALUES('legacy','coder','done','historical','G-001'),('wrong','coder','done','native','G-999')")
	now := time.Now().UTC()
	if err := r.RefreshGoalTokens(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	snap, err := s.CachedGoalTokens()
	if err != nil || snap == nil {
		t.Fatal(snap, err)
	}
	got := snap.Goals["G-001"]
	if got.Input != 101 || got.Output != 40 || got.CacheRead != 10000 || got.CacheWrite5m != 14 || got.CacheWrite1h != 6 || got.Tally() != 161 || got.Cost <= 0 || snap.Unattributed.Tally() != 70 {
		t.Fatalf("bad totals: %+v", snap)
	}
	// Cached reads survive transcript removal and don't silently recompute zero.
	if err := os.RemoveAll(filepath.Join(r.Env.UserHome, ".claude")); err != nil {
		t.Fatal(err)
	}
	again, err := s.CachedGoalTokens()
	if err != nil || !reflect.DeepEqual(snap, again) {
		t.Fatal(again, err)
	}
	if err := r.RefreshGoalTokens(context.Background(), now.Add(time.Minute)); err != nil {
		t.Fatal("retried before interval", err)
	}
}

func TestGoalTokensDefaultOffAndMissingCache(t *testing.T) {
	r, s := testRunner(t, "")
	if s.Cfg("goal_token_tally_s") != "0" {
		t.Fatal("not default off")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.RefreshGoalTokens(ctx, time.Now()); err != nil {
		t.Fatal("disabled scanned", err)
	}
	snap, err := s.CachedGoalTokens()
	if err != nil || snap != nil || s.Meta("goal_token_attempt") != "" {
		t.Fatal(snap, err)
	}
	tallyEnable(t, s)
	if err := r.RefreshGoalTokens(context.Background(), time.Now()); err == nil {
		t.Fatal("missing transcript root counted as zero")
	}
	snap, err = s.CachedGoalTokens()
	if err != nil || snap != nil {
		t.Fatal(snap, err)
	}
}

func TestGoalTokensFailuresRetainCacheAndThrottle(t *testing.T) {
	r, s := testRunner(t, "")
	tallyEnable(t, s)
	tallyNative(t, s, "native")
	p := tallyTranscript(t, r, "native", 5)
	now := time.Now().UTC()
	if err := r.RefreshGoalTokens(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	old, err := s.CachedGoalTokens()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{unfinished"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, minutes := range []int{11, 22} {
		if err := r.RefreshGoalTokens(context.Background(), now.Add(time.Duration(minutes)*time.Minute)); err == nil {
			t.Fatal("bad scan accepted")
		}
	}
	got, err := s.CachedGoalTokens()
	if err != nil || !reflect.DeepEqual(old, got) {
		t.Fatal("old snapshot overwritten", got, err)
	}
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM events WHERE action='goal-token-tally-failed'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	tallyTranscript(t, r, "native", 50)
	if err := r.RefreshGoalTokens(context.Background(), now.Add(23*time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, _ = s.CachedGoalTokens()
	if !reflect.DeepEqual(old, got) {
		t.Fatal("attempt clock did not throttle retry")
	}
	if err := r.RefreshGoalTokens(context.Background(), now.Add(33*time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, _ = s.CachedGoalTokens()
	if got.Goals["G-001"].Input != 50 {
		t.Fatal(got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.RefreshGoalTokens(ctx, now.Add(44*time.Minute)); err == nil {
		t.Fatal("cancelled scan accepted")
	}
	after, _ := s.CachedGoalTokens()
	if !reflect.DeepEqual(got, after) {
		t.Fatal("cancel overwrote cache")
	}
}

func TestGoalTokensRejectMissingNativeAndFailedCommit(t *testing.T) {
	r, s := testRunner(t, "")
	tallyEnable(t, s)
	tallyNative(t, s, "native")
	tallyTranscript(t, r, "unrelated", 1)
	now := time.Now()
	if err := r.RefreshGoalTokens(context.Background(), now); err == nil || !strings.Contains(err.Error(), "no transcript") {
		t.Fatal(err)
	}
	tallyTranscript(t, r, "native", 10)
	tallyExec(t, s, "CREATE TRIGGER reject_snapshot BEFORE INSERT ON hm_config WHEN NEW.key='meta:goal_token_snapshot' BEGIN SELECT RAISE(ABORT,'storage unavailable'); END")
	if err := r.RefreshGoalTokens(context.Background(), now.Add(time.Hour)); err == nil {
		t.Fatal("write failure ignored")
	}
	snap, err := s.CachedGoalTokens()
	if err != nil || snap != nil {
		t.Fatal(snap, err)
	}
}

func TestGoalTokensCursorAndAmbiguousLegacyAttribution(t *testing.T) {
	r, s := testRunner(t, "")
	tallyEnable(t, s)
	tallyExec(t, s, "ALTER TABLE goals ADD COLUMN org TEXT DEFAULT 'claude'")
	tallyExec(t, s, "INSERT INTO goals(id,title,org) VALUES('G-002','legacy','cursor')")
	tallyExec(t, s, "INSERT INTO agents(name,role,status,session_id,goal_id) VALUES('one','coder','done','ambiguous','G-001'),('two','coder','done','ambiguous','G-002'),('three','coder','done','ambiguous','G-001'),('four','coder','done','cursor','G-002')")
	tallyTranscript(t, r, "ambiguous", 10)
	tallyTranscript(t, r, "cursor", 10)
	if err := r.RefreshGoalTokens(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	snap, err := s.CachedGoalTokens()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := snap.Goals["G-002"]; ok {
		t.Fatal("cursor tally manufactured")
	}
	if snap.Goals["G-001"].Tally() != 0 || snap.Unattributed.Tally() != 80 {
		t.Fatal(snap)
	}
	if org, err := s.GoalTokenOrg("G-002"); org != "cursor" || err != nil {
		t.Fatal(org, err)
	}
	if _, err := s.GoalTokenOrg("G-999"); err == nil {
		t.Fatal("unknown goal accepted")
	}
}

func TestGoalTokensDrainsLargeTranscript(t *testing.T) {
	r, s := testRunner(t, "")
	tallyEnable(t, s)
	tallyNative(t, s, "native")
	path := tallyTranscript(t, r, "native", 1)
	line, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	const count = 10000
	for i := 0; i < count; i++ {
		log.WriteString(strings.ReplaceAll(string(line), "native", fmt.Sprintf("request-%d", i)))
	}
	if log.Len() <= 1<<20 {
		t.Fatal("fixture did not exceed the reader buffer")
	}
	if err := os.WriteFile(path, []byte(log.String()), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.RefreshGoalTokens(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	snap, err := s.CachedGoalTokens()
	if err != nil {
		t.Fatal(err)
	}
	got := snap.Goals["G-001"]
	if got.Input != count || got.Output != 20*count || got.Tally() != 31*count || got.CacheRead != 5000*count {
		t.Fatalf("partial transcript tally: %+v", got)
	}
}

func TestGoalTokensSumsTaskSessions(t *testing.T) {
	r, s := testRunner(t, "")
	got, err := r.GoalSessionCost("G-001")
	if err != nil || got.Priced != 0 || got.USD != 0 {
		t.Fatalf("no session yet: %+v %v", got, err)
	}
	tallyExec(t, s, "INSERT INTO tasks(id,goal_id,title,spec,acceptance,status) VALUES('T-0002','G-001','zz-test task','spec','1. x - cmd:true => 0','todo')")
	for _, x := range []Session{{SID: "coder", Task: "T-0001", Role: "task"}, {SID: "judge", Task: "T-0001", Role: "judge"},
		{SID: "gate", Task: "T-0002", Role: "task"}, {SID: "lost", Task: "T-0002", Role: "task"}, {SID: "other", Task: "T-9999", Role: "task"}} {
		x.Started = time.Now().Format(time.RFC3339)
		if err := s.AddSession(x); err != nil {
			t.Fatal(err)
		}
	}
	// "lost" has only an empty transcript: it is not priced, so the goal has no tally while no other session is priced.
	empty := filepath.Join(r.Env.UserHome, ".claude", "projects", "project", "lost.jsonl")
	if err := os.MkdirAll(filepath.Dir(empty), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err = r.GoalSessionCost("G-001"); err != nil || got.Priced != 0 || got.USD != 0 || len(got.Tasks) != 2 {
		t.Fatalf("an empty transcript is not priced: %+v %v", got, err)
	}
	for _, sid := range []string{"coder", "judge", "gate", "other"} {
		tallyTranscript(t, r, sid, 100)
	}
	// "remote" ran elsewhere: only its session.ended event (cumulative, last line wins) is here.
	if err := s.AddSession(Session{SID: "remote", Task: "T-0002", Role: "judge", Started: time.Now().Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	for _, usd := range []float64{0.5, 1.25} {
		if err := r.Log.Emit("session.ended", &Run{Task: "T-0002", Goal: "G-001"}, Event{Session: "remote", CostUSD: &usd}); err != nil {
			t.Fatal(err)
		}
	}
	// "evonly" is in the event log only (no hm_sessions row); "coder" logged 5 but its transcript wins, as on the scoreboard.
	for _, x := range []struct {
		sid string
		usd float64
	}{{"evonly", 0.75}, {"coder", 5}} {
		usd := x.usd
		if err := r.Log.Emit("session.ended", &Run{Task: "T-0001", Goal: "G-001"}, Event{Session: x.sid, CostUSD: &usd}); err != nil {
			t.Fatal(err)
		}
	}
	got, err = r.GoalSessionCost("G-001")
	if err != nil {
		t.Fatal(err)
	}
	one := SessionCosts(r.Env.UserHome, []string{"judge"})["judge"]
	if one <= 0 || one >= 5 || got.Priced != 5 || len(got.Tasks) != 2 {
		t.Fatalf("bad sum: %+v", got)
	}
	a, b := got.Tasks[0], got.Tasks[1]
	if a.Task != "T-0001" || a.Priced != 3 || a.Total != 3 || b.Task != "T-0002" || b.Priced != 2 || b.Total != 3 {
		t.Fatalf("bad per-task lines: %+v", got.Tasks)
	}
	near := func(x, y float64) bool { return x-y < 1e-9 && y-x < 1e-9 }
	if !near(a.USD, 2*one+0.75) || !near(b.USD, one+1.25) || !near(a.USD+b.USD, got.USD) {
		t.Fatalf("total %+v", got)
	}
}

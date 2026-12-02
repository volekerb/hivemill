package hm

import "testing"

func TestGoalTokenLimitPermissionsAndAudit(t *testing.T) {
	r, s := testRunner(t, "")
	if got, err := s.GoalTokenLimit("G-001"); err != nil || got != 0 {
		t.Fatal("older schema migration", got, err)
	}
	for _, role := range []string{"boss", "director", "lead", "task", "planner"} {
		if _, err := s.db.Exec("INSERT INTO agents(name,role,status) VALUES(?,?,'live')", role, role); err != nil {
			t.Fatal(err)
		}
		r.Env.Actor = role
		err := r.SetGoalTokenLimit("G-001", 5000)
		if (err == nil) != (role == "boss" || role == "director") {
			t.Fatalf("role %s err %v", role, err)
		}
	}
	if err := addGoalTokenLimit(s.db); err != nil {
		t.Fatal(err)
	}
	r.Env.Actor = "owner"
	r.Env.AgentSession = true
	if err := r.SetGoalTokenLimit("G-001", 999); err == nil {
		t.Fatal("agent claimed owner")
	}
	r.Env.Actor = ""
	if err := r.SetGoalTokenLimit("G-001", 999); err == nil {
		t.Fatal("unknown session became owner")
	}
	r.Env.AgentSession = false
	if err := r.SetGoalTokenLimit("G-001", -1); err == nil {
		t.Fatal("negative limit")
	}
	if err := r.SetGoalTokenLimit("G-999", 1); err == nil {
		t.Fatal("unknown goal")
	}
	if got, err := s.GoalTokenLimit("G-001"); err != nil || got != 5000 {
		t.Fatal(got, err)
	}
	if _, err := s.db.Exec("CREATE TRIGGER reject_limit BEFORE INSERT ON events WHEN NEW.action='token-limit' BEGIN SELECT RAISE(ABORT,'audit unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	if err := r.SetGoalTokenLimit("G-001", 6000); err == nil {
		t.Fatal("audit failure committed")
	}
	if got, err := s.GoalTokenLimit("G-001"); err != nil || got != 5000 {
		t.Fatal(got, err)
	}
	if _, err := s.db.Exec("DROP TRIGGER reject_limit"); err != nil {
		t.Fatal(err)
	}
	if err := r.SetGoalTokenLimit("G-001", 0); err != nil {
		t.Fatal(err)
	}
	var cleared bool
	if err := s.db.QueryRow("SELECT token_limit IS NULL FROM goals WHERE id='G-001'").Scan(&cleared); err != nil || !cleared {
		t.Fatal(cleared, err)
	}
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM events WHERE entity='goal' AND entity_id='G-001' AND action='token-limit'").Scan(&n); err != nil || n != 3 {
		t.Fatal(n, err)
	}
}

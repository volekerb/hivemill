package hm

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func standingFixture(t *testing.T) (*Runner, *SQLite) {
	t.Helper()
	r, s := testRunner(t, "")
	for _, q := range []string{
		"INSERT INTO goals(id,project_id,title) VALUES('G-002','www','zz-test other goal')",
		"INSERT INTO tasks(id,goal_id,title,spec,acceptance,status) VALUES('T-0002','G-001','b','spec','1. x - cmd:true => 0','todo')",
		"INSERT INTO tasks(id,goal_id,title,spec,acceptance,status) VALUES('T-0003','G-001','c','spec','1. x - cmd:true => 0','todo')",
		"INSERT INTO tasks(id,goal_id,title,spec,acceptance,status) VALUES('T-0010','G-002','d','spec','1. x - cmd:true => 0','todo')",
		"INSERT INTO agents(name,role,status) VALUES('boss','boss','live')",
		"INSERT INTO agents(name,role,status) VALUES('planner','planner','live')",
		"INSERT INTO agents(name,role,status) VALUES('claude-coder-t-0002','task','live')",
		"INSERT INTO agents(name,role,status) VALUES('director','director','live')",
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	return r, s
}

func standingCount(t *testing.T, s *SQLite) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM hm_standing_approvals").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestStandingApprovalRecord(t *testing.T) {
	r, s := standingFixture(t)
	words := "approve the G-001 chain T-0001 and T-0002 once"
	sa, err := r.RecordStandingApproval("g-001", []string{"t-0001", " T-0002", "T-0001"}, words)
	if err != nil {
		t.Fatal(err)
	}
	if sa.Goal != "G-001" || !slices.Equal(sa.Tasks, []string{"T-0001", "T-0002"}) || sa.OwnerWords != words || sa.By != "owner" || sa.At == "" {
		t.Fatalf("recorded %+v", sa)
	}
	list, err := s.StandingApprovals("G-001")
	if err != nil || len(list) != 1 || list[0].ID != sa.ID || list[0].OwnerWords != words || !slices.Equal(list[0].Tasks, sa.Tasks) || list[0].By != "owner" {
		t.Fatalf("stored %+v %v", list, err)
	}
	for _, id := range []string{"T-0001", "t-0002"} {
		if got, err := s.StandingApprovalFor(id); err != nil || got == nil || got.ID != sa.ID {
			t.Fatalf("%s: %+v %v", id, got, err)
		}
	}
	for _, id := range []string{"T-0003", "T-0010", "T-000", "T-00012", "bad"} {
		if got, err := s.StandingApprovalFor(id); err != nil || got != nil {
			t.Fatalf("%s is not listed: %+v %v", id, got, err)
		}
	}
	// the owner is told, like other approvals
	if b, err := os.ReadFile(r.Env.AlertLog()); err != nil || !strings.Contains(string(b), "hivemill-standing-approval") || !strings.Contains(string(b), words) {
		t.Fatalf("alert: %q %v", b, err)
	}
	var ev int
	if err := s.db.QueryRow("SELECT count(*) FROM events WHERE entity='goal' AND entity_id='G-001' AND action='standing-approval'").Scan(&ev); err != nil || ev != 1 {
		t.Fatal(ev, err)
	}

	// the boss records one with the owner's quoted words: the owner's whole latest message, which approves and names
	// the goal and every task
	r.Env.Actor = "boss"
	said := func(texts ...string) {
		t.Helper()
		var recs []ownerSaid
		for _, x := range texts {
			recs = append(recs, ownerSaid{SID: "sid-1", TS: "2026-12-07T00:00:00Z", SHA256: "x", Text: x})
		}
		b, _ := json.Marshal(recs)
		if err := s.SetMeta("boss_said", string(b)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetMeta("boss_sid", "sid-1"); err != nil {
		t.Fatal(err)
	}
	said("yes, approve G-001 T-0003")
	r.OwnerWords = "yes, approve G-001 T-0003"
	boss, err := r.RecordStandingApproval("G-001", []string{"T-0003"}, r.OwnerWords)
	if err != nil || boss.By != "owner (via boss)" || boss.OwnerWords != r.OwnerWords {
		t.Fatalf("boss: %+v %v", boss, err)
	}
	if got, _ := s.StandingApprovalFor("T-0003"); got == nil || got.ID != boss.ID {
		t.Fatalf("T-0003: %+v", got)
	}
	// the record keeps what the owner typed, never the boss's differently cased copy
	r.OwnerWords = "YES, APPROVE g-001 t-0003"
	if again, err := r.RecordStandingApproval("G-001", []string{"T-0003"}, r.OwnerWords); err != nil || again.OwnerWords != "yes, approve G-001 T-0003" {
		t.Fatalf("boss copy: %+v %v", again, err)
	}
	for _, c := range []struct{ prompt, quote, words string }{
		{"approve G-001 T-0003", "approve G-001 T-0003", "approve G-001 T-0003 T-0002"},                                                                                    // --words differ from the quote
		{"approve G-001 T-0003", "approve G-001 T-0003", ""},                                                                                                               // no words
		{"approve G-001 and T-0003 but not yet", "approve G-001 and T-0003 but not yet", "approve G-001 and T-0003 but not yet"},                                           // defers
		{"G-001 T-0003 looks fine", "G-001 T-0003 looks fine", "G-001 T-0003 looks fine"},                                                                                  // does not approve
		{"approve G-001", "approve G-001", "approve G-001"},                                                                                                                // the task is not named
		{"do not approve G-001 T-0003", "approve G-001 T-0003", "approve G-001 T-0003"},                                                                                    // a piece that drops the "do not"
		{"approve G-001 T-0003, don’t merge", "approve G-001 T-0003, don’t merge", "approve G-001 T-0003, don’t merge"},                                                    // curly apostrophe
		{"should I approve G-001 T-0003?", "should I approve G-001 T-0003?", "should I approve G-001 T-0003?"},                                                             // a question
		{"approve G-001 T-0003 if CI is green", "approve G-001 T-0003 if CI is green", "approve G-001 T-0003 if CI is green"},                                              // a condition
		{"approve G-001 T-0003 T-0002 except T-0002", "approve G-001 T-0003 T-0002 except T-0002", "approve G-001 T-0003 T-0002 except T-0002"},                            // an exclusion
		{"should I approve G-001 T-0003", "should I approve G-001 T-0003", "should I approve G-001 T-0003"},                                                                // a question without "?"
		{"the planner wants me to approve G-001 T-0003", "the planner wants me to approve G-001 T-0003", "the planner wants me to approve G-001 T-0003"},                   // reported speech
		{"approve G-001 T-0003 once CI is green", "approve G-001 T-0003 once CI is green", "approve G-001 T-0003 once CI is green"},                                        // a condition word not on any list
		{"approve G-001 T-0003 T-0002, drop T-0002", "approve G-001 T-0003 T-0002, drop T-0002", "approve G-001 T-0003 T-0002, drop T-0002"},                               // a dropped task
		{"approve G-001 T-0003 nevermind", "approve G-001 T-0003 nevermind", "approve G-001 T-0003 nevermind"},                                                             // a retraction
		{"\"approve G-001 T-0003\" is what the planner wants", "\"approve G-001 T-0003\" is what the planner wants", "\"approve G-001 T-0003\" is what the planner wants"}, // a quote of someone else
		{"> approve G-001 T-0003", "> approve G-001 T-0003", "> approve G-001 T-0003"},                                                                                     // a quoted line
		{"approve G-001 T-0003 as a chain", "approve G-001 T-0003 as a chain", "approve G-001 T-0003 as a chain"},                                                          // anything beyond the ids
	} {
		said(c.prompt)
		r.OwnerWords = c.quote
		if _, err := r.RecordStandingApproval("G-001", []string{"T-0003"}, c.words); !errors.Is(err, ErrRefused) {
			t.Fatalf("boss prompt %q quote %q words %q: %v", c.prompt, c.quote, c.words, err)
		}
	}
	// a quote of an earlier message the owner has since followed up on
	said("approve G-001 T-0003", "stop, hold everything")
	r.OwnerWords = "approve G-001 T-0003"
	if _, err := r.RecordStandingApproval("G-001", []string{"T-0003"}, r.OwnerWords); !errors.Is(err, ErrRefused) {
		t.Fatalf("an earlier message: %v", err)
	}
	r.OwnerWords = ""
	if _, err := r.RecordStandingApproval("G-001", []string{"T-0003"}, "approve G-001 T-0003"); !errors.Is(err, ErrRefused) {
		t.Fatalf("boss without --owner-words: %v", err)
	}

	// the owner's record is checked against the goal's tasks
	r.Env.Actor = ""
	for _, tasks := range [][]string{{"T-0010"}, {"T-9999"}, {""}, {"X-1"}} {
		if _, err := r.RecordStandingApproval("G-001", tasks, "approve"); !errors.Is(err, ErrRefused) {
			t.Fatalf("tasks %v: %v", tasks, err)
		}
	}
	if _, err := r.RecordStandingApproval("G-404", []string{"T-0001"}, "approve"); !errors.Is(err, ErrRefused) {
		t.Fatalf("unknown goal: %v", err)
	}
	// finished work is never approved
	if _, err := s.db.Exec("INSERT INTO tasks(id,goal_id,title,spec,acceptance,status) VALUES('T-0004','G-001','e','spec','1. x - cmd:true => 0','done')"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.RecordStandingApproval("G-001", []string{"T-0004"}, "approve"); !errors.Is(err, ErrRefused) {
		t.Fatalf("done task: %v", err)
	}
	if _, err := s.db.Exec("UPDATE goals SET status='done' WHERE id='G-002'"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.RecordStandingApproval("G-002", []string{"T-0010"}, "approve"); !errors.Is(err, ErrRefused) {
		t.Fatalf("done goal: %v", err)
	}
	if n := standingCount(t, s); n != 3 {
		t.Fatalf("records %d", n)
	}
	// a newer owner record of the same task is the one that covers it
	newer, err := r.RecordStandingApproval("G-001", []string{"T-0002"}, "approve T-0002 again")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := s.StandingApprovalFor("T-0002"); got == nil || got.ID != newer.ID {
		t.Fatalf("newest: %+v", got)
	}
	// a record stops applying when its task leaves the goal or the goal closes
	if _, err := s.db.Exec("UPDATE tasks SET goal_id='G-002' WHERE id='T-0002'"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.StandingApprovalFor("T-0002"); err != nil || got != nil {
		t.Fatalf("moved task: %+v %v", got, err)
	}
	if got, _ := s.StandingApprovalFor("T-0001"); got == nil {
		t.Fatal("T-0001 lost its record")
	}
	if _, err := s.db.Exec("UPDATE goals SET status='cancelled' WHERE id='G-001'"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.StandingApprovalFor("T-0001"); err != nil || got != nil {
		t.Fatalf("cancelled goal: %+v %v", got, err)
	}
}

func TestStandingApprovalOwnerOnly(t *testing.T) {
	r, s := standingFixture(t)
	for _, actor := range []string{"planner", "claude-coder-t-0002", "director", "zz-unknown"} {
		r.Env.Actor = actor
		r.OwnerWords = "approve G-001 T-0001" // even a quote does not make a non-boss role the owner
		_, err := r.RecordStandingApproval("G-001", []string{"T-0001"}, "approve G-001 T-0001")
		if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "owner's alone") {
			t.Fatalf("%s: %v", actor, err)
		}
	}
	// an agent session without FACTORY_AGENT is not the owner either
	r.Env.Actor, r.Env.AgentSession, r.OwnerWords = "", true, ""
	if _, err := r.RecordStandingApproval("G-001", []string{"T-0001"}, "approve"); !errors.Is(err, ErrRefused) {
		t.Fatalf("agent session: %v", err)
	}
	if n := standingCount(t, s); n != 0 {
		t.Fatalf("a refused caller wrote %d records", n)
	}
	if got, err := s.StandingApprovalFor("T-0001"); err != nil || got != nil {
		t.Fatalf("%+v %v", got, err)
	}
}

// Exercise the real prompt recorder and quote verifier: a retained prefix is
// not the whole owner message when a later condition was truncated.
func TestStandingApprovalTruncatedOwnerPrompt(t *testing.T) {
	for name, padding := range map[string]string{"ASCII": " ", "Unicode": "\u2003"} {
		t.Run(name, func(t *testing.T) {
			r, s := standingFixture(t)
			r.Env.Actor = "boss"
			if err := s.SetMeta("boss_sid", "standing-session"); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			quote := "approve G-001 T-0003"
			prompt := quote + strings.Repeat(padding, ownerSaidMax-len(quote)) + "but do not approve yet"
			r.recordOwnerSaid("standing-session", prompt, now)
			if err := r.AcceptOwnerWords(quote, now); err != nil {
				t.Fatal(err)
			}
			if _, err := r.RecordStandingApproval("G-001", []string{"T-0003"}, quote); !errors.Is(err, ErrRefused) {
				t.Fatalf("truncated approval should be refused, got %v", err)
			}
			if n := standingCount(t, s); n != 0 {
				t.Fatalf("recorded %d approvals", n)
			}
		})
	}
}

func TestStandingApprovalWholeRecordedOwnerPrompt(t *testing.T) {
	r, s := standingFixture(t)
	r.Env.Actor = "boss"
	if err := s.SetMeta("boss_sid", "standing-session"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	words := "approve G-001 T-0003"
	r.recordOwnerSaid("standing-session", words, now)
	if err := r.AcceptOwnerWords(words, now); err != nil {
		t.Fatal(err)
	}
	if _, err := r.RecordStandingApproval("G-001", []string{"T-0003"}, words); err != nil {
		t.Fatal(err)
	}
	if n := standingCount(t, s); n != 1 {
		t.Fatalf("recorded %d approvals", n)
	}
}

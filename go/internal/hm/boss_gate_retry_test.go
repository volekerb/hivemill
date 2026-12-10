package hm

import (
	"errors"
	"strings"
	"testing"
)

// headN is the head of a new coding round.
var headN = strings.Repeat("e", 40)

// bossGateFake is a run held on a timed-out gate at headA, its PR open at that head, and the boss as the actor with no
// owner words.
func bossGateFake(t *testing.T) *localCIFake {
	t.Helper()
	f, _ := jobFake(t)
	for _, a := range [][2]string{{"boss", BossName}, {"planner", "planner"}, {"claude-coder-t-0001-a7", "coder"}, {"task-1", "task"}} {
		if _, err := f.s.db.Exec("INSERT INTO agents(name,role,status) VALUES(?,?,'live')", a[0], a[1]); err != nil {
			t.Fatal(err)
		}
	}
	holdAt(t, f, headA)
	f.r.Env.Actor, f.r.OwnerWords, f.r.OwnerWordsSHA, f.r.BossReason = "boss", "", "", "gate runner was out of disk"
	return f
}

// holdAt puts the run back on a held gate timeout at head, with its PR open there.
func holdAt(t *testing.T, f *localCIFake, head string) {
	t.Helper()
	f.run.State, f.run.LocalCI, f.prHead = Held, &LocalCI{Head: head, TimedOut: true}, head
	if err := f.s.PutRun(f.run); err != nil {
		t.Fatal(err)
	}
}

func refusedWith(t *testing.T, err error, want ...string) {
	t.Helper()
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("not refused: %v", err)
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Fatalf("refusal %q does not say %q", err, w)
		}
	}
}

func runState(t *testing.T, f *localCIFake) string {
	t.Helper()
	run, err := f.s.Run(f.run.Task)
	if err != nil || run == nil {
		t.Fatalf("run: %v", err)
	}
	return run.State
}

func TestBossGateRetryOncePerHead(t *testing.T) {
	f := bossGateFake(t)
	noASCEnv(t)
	t.Setenv("ASC_KEY_ID", "EXAMPLEKEYID")
	f.r.BossReason = "gate runner was out of disk, key EXAMPLEKEYID"
	if err := f.r.RetryGate(f.run.Task); err != nil {
		t.Fatalf("first boss retry: %v", err)
	}
	if s := runState(t, f); s != Gated {
		t.Fatalf("first boss retry left the run %s", s)
	}
	got := f.r.Store.LastEvent(f.run.Task, "boss-gate-retry")
	if !strings.Contains(got, "out of disk") || strings.Contains(got, "EXAMPLEKEYID") {
		t.Fatalf("task event without the scrubbed reason: %q", got)
	}
	var stored string
	if err := f.s.db.QueryRow(`SELECT reason FROM hm_boss_gate_retry WHERE task=? AND head=?`, f.run.Task, headA).Scan(&stored); err != nil || strings.Contains(stored, "EXAMPLEKEYID") {
		t.Fatalf("stored reason %q: %v", stored, err)
	}
	var decisions int
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM events WHERE action='boss-decision' AND entity_id=?`, f.run.Task).Scan(&decisions); err != nil || decisions != 1 {
		t.Fatalf("boss decisions recorded: %d %v", decisions, err)
	}
	// the gate failed the same way again at the same head: the boss's one retry of it is spent, also for a new runner
	holdAt(t, f, headA)
	f.r.BossReason = "try once more"
	refusedWith(t, f.r.RetryGate(f.run.Task), "already retried", `the owner can still say "gate retry T-0001"`)
	if s := runState(t, f); s != Held {
		t.Fatalf("a refused retry changed the run: %s", s)
	}
	// a new coding round pushed a new head: the boss may retry that one once
	holdAt(t, f, headN)
	if err := f.r.RetryGate(f.run.Task); err != nil {
		t.Fatalf("boss retry of a new head: %v", err)
	}
	if s := runState(t, f); s != Gated {
		t.Fatalf("boss retry of a new head left the run %s", s)
	}
	// the owner may still retry the spent head
	holdAt(t, f, headA)
	f.r.Env.Actor, f.r.BossReason = "owner", ""
	if err := f.r.RetryGate(f.run.Task); err != nil {
		t.Fatalf("owner retry: %v", err)
	}
}

func TestBossGateRetryRefusedOnRedMain(t *testing.T) {
	f := bossGateFake(t)
	if err := f.s.SetRedMain("zz-test/www", map[string]any{"run": "1"}); err != nil {
		t.Fatal(err)
	}
	refusedWith(t, f.r.RetryGate(f.run.Task), "main of zz-test/www is red", `"gate retry T-0001"`)
	if s := runState(t, f); s != Held {
		t.Fatalf("a refused retry changed the run: %s", s)
	}
	// the refusal did not spend the head: once main is green the boss retries it
	if err := f.s.SetRedMain("zz-test/www", nil); err != nil {
		t.Fatal(err)
	}
	if err := f.r.RetryGate(f.run.Task); err != nil {
		t.Fatalf("boss retry on green main: %v", err)
	}
}

func TestBossGateRetryNeedsReason(t *testing.T) {
	f := bossGateFake(t)
	for _, reason := range []string{"", "  ", "line one\nline two"} {
		f.r.BossReason = reason
		refusedWith(t, f.r.RetryGate(f.run.Task), "--reason", `"gate retry T-0001"`)
	}
	if s := runState(t, f); s != Held {
		t.Fatalf("a refused retry changed the run: %s", s)
	}
	// a reserved task stays the owner's, also with a reason
	f.r.BossReason = "gate host rebooted"
	if err := f.s.SetMeta(reservePrefix+f.run.Task, "done by hand"); err != nil {
		t.Fatal(err)
	}
	refusedWith(t, f.r.RetryGate(f.run.Task), "reserved")
	if err := f.s.SetMeta(reservePrefix+f.run.Task, ""); err != nil {
		t.Fatal(err)
	}
	// a run not held on a gate failure, or a PR moved on, is refused
	f.run.LocalCI = nil
	if err := f.s.PutRun(f.run); err != nil {
		t.Fatal(err)
	}
	refusedWith(t, f.r.RetryGate(f.run.Task), "held gate infrastructure")
	holdAt(t, f, headA)
	f.prHead = headC
	refusedWith(t, f.r.RetryGate(f.run.Task), "open at the timed-out head")
	f.prHead = headA
	if err := f.r.RetryGate(f.run.Task); err != nil {
		t.Fatalf("boss retry with a reason: %v", err)
	}
}

// TestGateRetryRefusesOtherActors: without owner words, the planner, a task session and a coder are refused even with
// a reason; only the boss's own path takes one.
func TestGateRetryRefusesOtherActors(t *testing.T) {
	f := bossGateFake(t)
	for _, actor := range []string{"planner", "task-1", "claude-coder-t-0001-a7"} {
		f.r.Env.Actor = actor
		refusedWith(t, f.r.RetryGate(f.run.Task), "owner-only")
	}
	if s := runState(t, f); s != Held {
		t.Fatalf("a refused retry changed the run: %s", s)
	}
}

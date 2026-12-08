package hm

import (
	"errors"
	"strings"
	"testing"
)

func TestDispatchRefusesPreviouslyFiledLiteralDollar(t *testing.T) {
	r, s, _ := queueFixture(t)
	bad := `1. headings - cmd: grep -c -E '^## Runs$' report.md => exit 0`
	if err := s.UpdateTask("T-0001", map[string]any{"acceptance": bad}); err != nil {
		t.Fatal(err)
	}
	ready, blocked, err := r.Queue([]string{"www"})
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range ready {
		if task.ID == "T-0001" {
			t.Fatal("unexecutable proof reached dispatch queue")
		}
	}
	found := false
	for _, task := range blocked {
		if task.Task.ID == "T-0001" {
			found = task.Kind == BlockedLint && strings.Contains(task.Reason, "literal dollar")
		}
	}
	if !found {
		t.Fatalf("missing actionable lint reason: %+v", blocked)
	}
	if err := r.Start("T-0001"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "literal dollar") {
		t.Fatalf("Start: %v", err)
	}
	if run, err := s.Run("T-0001"); err != nil || run != nil {
		t.Fatalf("refusal created run: %+v, %v", run, err)
	}
	if err := s.UpdateTask("T-0001", map[string]any{"acceptance": `1. headings - cmd: grep -xF '## Runs' report.md => exit 0`}); err != nil {
		t.Fatal(err)
	}
	ready, _, err = r.Queue([]string{"www"})
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range ready {
		if task.ID == "T-0001" {
			return
		}
	}
	t.Fatal("repaired proof did not become startable")
}

func TestDispatchKeepsValidLegacyFullModuleProof(t *testing.T) {
	r, s, _ := queueFixture(t)
	if err := s.UpdateTask("T-0001", map[string]any{"acceptance": `1. tests - cmd: cd go && go test ./... => exit 0`}); err != nil {
		t.Fatal(err)
	}
	ready, _, err := r.Queue([]string{"www"})
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range ready {
		if task.ID == "T-0001" {
			return
		}
	}
	t.Fatal("filing-only cost rule blocked a valid existing task")
}

func TestDispatchProofRefusalAlsoCoversRetryAndEval(t *testing.T) {
	r, s, _ := queueFixture(t)
	if err := s.UpdateTask("T-0001", map[string]any{"acceptance": `1. headings - cmd: grep '^## Runs$' report.md => exit 0`}); err != nil {
		t.Fatal(err)
	}
	if err := r.EvalStart("T-0001", EvalFull); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "literal dollar") {
		t.Fatalf("eval: %v", err)
	}
	failRun(t, r, s, "T-0001", "2026-11-27T01:00:00Z", "stalled: idle")
	if _, err := r.Retry("T-0001", "retry old proof"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "spec gate") {
		t.Fatalf("retry: %v", err)
	}
	run, err := s.Run("T-0001")
	if err != nil || run == nil || run.State != Failed {
		t.Fatalf("retry changed failed run: %+v, %v", run, err)
	}
}

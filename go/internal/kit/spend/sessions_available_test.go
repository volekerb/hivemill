package spend

import (
	"context"
	"os"
	"testing"
)

func TestSessionCostsAvailableLeavesMissingPending(t *testing.T) {
	root := t.TempDir()
	writeSession(t, root, "project", "known", entry(req{id: "known", model: "claude-sonnet-5-5", at: t0, in: 10}))
	got, err := SessionCostsAvailable(context.Background(), root, []string{"known", "missing"})
	if err != nil || len(got) != 1 || got["known"].Input != 10 {
		t.Fatalf("available costs: %+v %v", got, err)
	}
	if _, ok := got["missing"]; ok {
		t.Fatal("missing transcript reported as zero")
	}
	if _, err := SessionCostsComplete(context.Background(), root, []string{"known", "missing"}); err == nil {
		t.Fatal("accounting scan accepted a missing transcript")
	}
}

func TestSessionCostsAvailableRejectsIncompleteRead(t *testing.T) {
	root := t.TempDir()
	p := writeSession(t, root, "project", "known", entry(req{id: "known", model: "claude-sonnet-5-5", at: t0, in: 10}))
	if err := os.WriteFile(p, []byte("not JSON\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := SessionCostsAvailable(context.Background(), root, []string{"known"}); err == nil || got != nil {
		t.Fatalf("partial read accepted: %+v %v", got, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := SessionCostsAvailable(ctx, root, []string{"known"}); err == nil || got != nil {
		t.Fatal("cancelled read accepted")
	}
}

package hm

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPollingReadErrorsAreNotZeroSpend(t *testing.T) {
	r := pollingToolFixture(t)
	p := filepath.Join(r.Env.UserHome, ".claude", "projects", "p", "s-one.jsonl")
	if err := os.WriteFile(p, []byte("not valid JSON\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SpendPolling(time.Now().Add(-time.Hour), "", 10); err == nil {
		t.Fatal("corrupt transcript silently reported as complete spend")
	}
}
func TestPollingRefreshingTableIsMarkedStale(t *testing.T) {
	r := pollingToolFixture(t)
	since := time.Now().UTC().Truncate(time.Hour)
	old := &PollingReport{Requests: 12}
	s := &obsServer{r: r, polls: map[string]*pollRead{since.Format(time.RFC3339) + " ": {rep: old, at: time.Now(), done: make(chan struct{})}}}
	got, note := s.pollingByTool(since, "")
	if got != old || !strings.Contains(note, "earlier read") {
		t.Fatalf("refresh returned %p note %q", got, note)
	}
}

func TestPollingUnknownModelIsUnpriced(t *testing.T) {
	r := pollingToolFixture(t)
	p := filepath.Join(r.Env.UserHome, ".claude", "projects", "p", "s-one.jsonl")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(p, []byte(strings.ReplaceAll(string(b), "claude-sonnet-5-5", "unknown-model")), 0600); err != nil {
		t.Fatal(err)
	}
	rep, err := r.SpendPolling(time.Now().Add(-time.Hour), "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Estimated || rep.UnpricedRequests != 4 || rep.Requests != 6 {
		t.Fatalf("unpriced requests hidden: %+v", rep)
	}
	var out strings.Builder
	if err = PrintPolling(&out, rep, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "unknown model prices") || !strings.Contains(out.String(), "estimated") {
		t.Fatal(out.String())
	}
}

func TestPollingCacheIsBoundedWhileScanRuns(t *testing.T) {
	r := pollingToolFixture(t)
	s := &obsServer{r: r, polls: map[string]*pollRead{}}
	for i := 0; i < 16; i++ {
		s.polls[fmt.Sprint(i)] = &pollRead{at: time.Now(), rep: &PollingReport{}}
	}
	active := &pollRead{at: time.Now().Add(-time.Hour), done: make(chan struct{})}
	s.polls["0"] = active
	s.pollScan.Lock()
	defer s.pollScan.Unlock()
	for i := 0; i < 30; i++ {
		s.pollingByTool(time.Now(), fmt.Sprint(i))
	}
	if len(s.polls) > 16 || s.polls["0"] != active {
		t.Fatalf("cache size %d, active retained %v", len(s.polls), s.polls["0"] == active)
	}
}

func TestPollingCacheDoesNotEvictInFlightReads(t *testing.T) {
	s := &obsServer{polls: map[string]*pollRead{}}
	for i := 0; i < 16; i++ {
		s.polls[fmt.Sprint(i)] = &pollRead{done: make(chan struct{})}
	}
	rep, note := s.pollingByTool(time.Now(), "new")
	if len(s.polls) != 16 || rep != nil || note == "" {
		t.Fatalf("cache grew while full: %d %v %q", len(s.polls), rep, note)
	}
}

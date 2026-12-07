package hm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func primeObsUsage(t *testing.T, s *obsServer, ids []string) map[string]SessUsage {
	t.Helper()
	s.usages(ids)
	waitUsageRefresh(t, s)
	usage, status := s.usages(ids)
	if status.Failed || status.At == "" {
		t.Fatalf("fixture pricing failed: %+v", status)
	}
	return usage
}

func waitUsageRefresh(t *testing.T, s *obsServer) {
	t.Helper()
	s.mu.Lock()
	done := s.pricing
	s.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("fixture usage refresh did not finish")
		}
	}
}

func TestObsUsageRefreshFailureRetainsCostsAndAge(t *testing.T) {
	t.Parallel()
	r := pollingToolFixture(t)
	r.Log.Machine = "box-a"
	e := ev(time.Now().UTC().Format(time.RFC3339), "session.started", "T-0001", "", "p1", "s-one", "task", nil)
	e.Machine = "box-a"
	writeEvents(t, r.Log.Path, e)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	s := h.(*obsServer)
	t.Cleanup(func() { waitUsageRefresh(t, s) })
	before := primeObsUsage(t, s, []string{"s-one"})
	oldAt := time.Now().Add(-2 * time.Minute)
	s.priced, s.priceAttempt = oldAt, oldAt
	p := filepath.Join(r.Env.UserHome, ".claude", "projects", "p", "s-one.jsonl")
	if err := os.WriteFile(p, []byte("not valid JSON\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s.usages([]string{"s-one"})
	waitUsageRefresh(t, s)
	got, status := s.usages([]string{"s-one"})
	if got["s-one"] != before["s-one"] || !status.Failed || status.Refreshing || status.AgeSec < 120 || status.At != oldAt.UTC().Format(time.RFC3339) {
		t.Fatalf("failed refresh replaced successful snapshot: %+v %+v", got, status)
	}
	for _, path := range []string{"/", "/tasks", "/api/obs/now", "/api/obs/v1/summary"} {
		code, body := obsGet(t, h, path)
		if code != 200 {
			t.Fatalf("%s: %d", path, code)
		}
		if strings.HasPrefix(path, "/api/") {
			var data map[string]json.RawMessage
			if err := json.Unmarshal([]byte(body), &data); err != nil {
				t.Fatal(err)
			}
			if path == "/api/obs/v1/summary" {
				if err := json.Unmarshal(data["spend"], &data); err != nil {
					t.Fatal(err)
				}
			}
			var read ObsUsageRead
			if err := json.Unmarshal(data["usage_read"], &read); err != nil || !read.Failed || read.AgeSec < 120 || read.At != status.At {
				t.Fatalf("%s missing failed snapshot age: %+v %v", path, read, err)
			}
		} else if !strings.Contains(body, "Local transcript costs read 2m") || !strings.Contains(body, "Refresh failed; keeping the earlier read") {
			t.Fatalf("%s hides the earlier read's age or failure", path)
		}
		if strings.Contains(body, "not valid JSON") || strings.Contains(body, r.Env.UserHome) {
			t.Fatal("raw transcript error leaked into page")
		}
	}
	if err := os.WriteFile(p, []byte(pollTurn("recovered", 1500, "", "")), 0600); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.priceAttempt = time.Now().Add(-2 * time.Minute)
	s.mu.Unlock()
	s.usages([]string{"s-one"})
	waitUsageRefresh(t, s)
	after, recovered := s.usages([]string{"s-one"})
	if recovered.Failed || recovered.At == status.At || after["s-one"] == before["s-one"] {
		t.Fatal("successful retry did not replace the earlier read")
	}
}

func TestObsUsageRefreshKeepsPreviousRead(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(map[bool]string{false: "expired", true: "new-session"}[missing], func(t *testing.T) {
			r := pollingToolFixture(t)
			s := &obsServer{r: r}
			t.Cleanup(func() { waitUsageRefresh(t, s) })
			ids := []string{"s-one"}
			before := primeObsUsage(t, s, ids)
			if before["s-one"].USD <= 0 {
				t.Fatal("initial request did not populate session costs")
			}
			p := filepath.Join(r.Env.UserHome, ".claude", "projects", "p", "s-one.jsonl")
			if err := os.WriteFile(p, []byte(pollTurn("updated", 1500, "", "")), 0600); err != nil {
				t.Fatal(err)
			}
			s.priced = time.Now().Add(-2 * time.Minute)
			if missing {
				ids = append(ids, "s-two")
				s.priced = time.Now().Add(-11 * time.Second)
			}
			s.priceAttempt = s.priced
			got, status := s.usages(ids)
			if !status.Refreshing || got["s-one"] != before["s-one"] {
				t.Fatal("request waited for refreshed costs instead of using the previous read")
			}
			if missing {
				if _, ok := got["s-two"]; ok {
					t.Fatal("new session should stay pending in the earlier read")
				}
			}
			waitUsageRefresh(t, s)
			after, _ := s.usages(ids)
			want := SessionUsages(r.Env.UserHome, ids)
			if after["s-one"] != want["s-one"] || after["s-one"] == before["s-one"] {
				t.Fatalf("background read did not publish new costs: %+v", after)
			}
			if missing && after["s-two"] != want["s-two"] {
				t.Fatal("new session was not priced by the completed read")
			}
			if got["s-one"] != before["s-one"] {
				t.Fatal("refresh mutated the map held by an earlier page")
			}
		})
	}
}

func TestObsUsageRefreshReusesOneInFlightRead(t *testing.T) {
	done := make(chan struct{})
	defer close(done)
	old := SessUsage{USD: 7.25, Input: 123}
	s := &obsServer{usage: map[string]SessUsage{"known": old}, priced: time.Now().Add(-time.Hour), pricing: done}
	for i := 0; i < 10; i++ {
		got, _ := s.usages([]string{"known", "new"})
		if got["known"] != old || s.pricing != done {
			t.Fatal("request replaced the in-flight refresh or lost the completed costs")
		}
	}
}

func TestObsUsageRefreshRetainsPrunedSession(t *testing.T) {
	r := pollingToolFixture(t)
	s := &obsServer{r: r}
	t.Cleanup(func() { waitUsageRefresh(t, s) })
	before := primeObsUsage(t, s, []string{"s-one"})
	oldAt := time.Now().Add(-2 * time.Minute)
	s.priced, s.priceAttempt = oldAt, oldAt
	path := filepath.Join(r.Env.UserHome, ".claude", "projects", "p", "s-one")
	if err := os.Remove(path + ".jsonl"); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	ids := []string{"s-one", "s-two"}
	s.usages(ids)
	waitUsageRefresh(t, s)
	after, status := s.usages(ids)
	if status.Failed || status.At == oldAt.UTC().Format(time.RFC3339) || after["s-one"] != before["s-one"] || after["s-two"].USD <= 0 {
		t.Fatalf("retention blocked refresh or dropped known costs: %+v %+v", after, status)
	}
	if len(before) != 1 {
		t.Fatal("refresh mutated the previous snapshot")
	}
}

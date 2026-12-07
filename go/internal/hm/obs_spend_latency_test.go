package hm

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Wait only in tests that need the completed optional estimate. HTTP requests
// must never use this wait: the scan can take minutes on a real transcript tree.
func waitPollingReads(t *testing.T, s *obsServer) {
	t.Helper()
	s.pollMu.Lock()
	var reads []chan struct{}
	for _, p := range s.polls {
		if p.done != nil {
			reads = append(reads, p.done)
		}
	}
	s.pollMu.Unlock()
	for _, done := range reads {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("fixture polling scan did not finish")
		}
	}
}

func TestObsSpendDoesNotWaitForPolling(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		rep  *PollingReport
		err  error
		note string
	}{
		{"cold", nil, nil, "Still reading the transcripts"},
		{"refresh", &PollingReport{Estimated: true, Requests: 12, USD: 7.25}, nil, "This is an earlier read"},
		{"retry", nil, errors.New("previous read failed"), "Still reading the transcripts"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, h := insightHandler(t)
			s := h.(*obsServer)
			done := make(chan struct{}) // deliberately unfinished, independent of CPU speed
			s.polls = map[string]*pollRead{
				"custom 2026-02-01T00:00:00Z 2026-02-02T00:00:00Z ": {rep: tc.rep, err: tc.err, done: done},
			}
			for _, path := range []string{"/spend", "/api/obs/spend"} {
				w := httptest.NewRecorder()
				finished := make(chan struct{})
				go func() {
					h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost"+path+"?from=2026-02-01&to=2026-02-01", nil))
					close(finished)
				}()
				select {
				case <-finished:
				case <-time.After(time.Second):
					close(done)
					<-finished // let the old implementation finish before fixture cleanup
					t.Fatal("Spend waited for the optional transcript scan")
				}
				body := w.Body.String()
				if w.Code != 200 || !strings.Contains(body, tc.note) {
					t.Fatalf("%s: %d, missing %q", path, w.Code, tc.note)
				}
				if tc.rep != nil && !strings.Contains(body, "7.25") {
					t.Fatalf("%s discarded the previous estimate", path)
				}
				if tc.rep == nil && (strings.Contains(body, "No short-output requests") || strings.Contains(body, `"polling":{`)) {
					t.Fatalf("%s presented pending analysis as a completed zero estimate", path)
				}
			}
			close(done)
		})
	}
}

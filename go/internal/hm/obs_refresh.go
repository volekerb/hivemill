package hm

import (
	"net/http"
	"net/url"
	"time"
)

// Explicit reloads may bypass the ordinary TTL, but bursts share the latest build.
const obsReloadMin = 2 * time.Second

func obsReloadRequested(req *http.Request) bool {
	return req.Method == http.MethodGet && req.URL.Query().Get("refresh") == "1"
}

// The reload trigger is not reading context and must not follow navigation or forms.
func obsReadingQuery(req *http.Request) url.Values {
	q := req.URL.Query()
	q.Del("refresh")
	return q
}

func (p *obsPage) includeRead(times ...time.Time) {
	for _, at := range times {
		if !at.IsZero() && (p.AsOf.IsZero() || at.Before(p.AsOf)) {
			p.AsOf = at
		}
	}
}

// pageSummary pins the page's summary so a published usage scan cannot cause a
// second build midway through rendering. A later request observes that publication.
func (s *obsServer) pageSummary(p *obsPage) (*Summary, error) {
	if p.snapshot != nil || p.snapshotRead {
		return p.snapshot, nil
	}
	sum, err := s.summaryReload(p.reload)
	p.snapshot, p.snapshotRead = sum, true
	return sum, err
}

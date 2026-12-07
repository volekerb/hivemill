package hm

import (
	"context"
	"math"
	"net/url"
	"path/filepath"
	"time"

	"factory/go/internal/kit/spend"
)

// ObsUsageRead describes the local transcript-cost snapshot used by a response.
// A failed refresh never advances At or overwrites the last successful values.
type ObsUsageRead struct {
	Incomplete bool   `json:"incomplete"`
	At         string `json:"at,omitempty"`
	AgeSec     int64  `json:"age_sec"`
	Refreshing bool   `json:"refreshing"`
	Failed     bool   `json:"failed"`
	gen        uint64 // obsServer.usageGen when this status was read: which published scan the costs come from
}

func (u ObsUsageRead) Note() string {
	if u.At == "" {
		if u.Failed {
			return "Local transcript costs unavailable. Recorded costs are kept; other costs stay pending. Reload in a minute to retry."
		}
		if u.Refreshing {
			return "Calculating local transcript costs in the background. Cost and token totals, charts and cost ordering are incomplete. Reload for updated costs."
		}
		return ""
	}
	note := "Local transcript costs read " + dur(u.AgeSec) + " ago."
	if u.Failed {
		return note + " Refresh failed; keeping the earlier read. Reload in a minute to retry."
	}
	if u.Refreshing {
		return note + " Refreshing in the background; reload for updated costs."
	}
	return note
}

// Pending distinguishes an unfinished first read from a completed zero-cost read.
func (u ObsUsageRead) Pending() bool { return u.At == "" && (u.Refreshing || u.Failed) }

func (u ObsUsageRead) Waiting() string {
	if u.Failed {
		return "Unavailable"
	}
	return "Calculating…"
}

func (u ObsUsageRead) Cost(v float64) string {
	if u.Pending() {
		return u.Waiting()
	}
	return usd(v)
}

func (u ObsUsageRead) Tokens(v int64) string {
	if u.Pending() {
		return u.Waiting()
	}
	return obsFuncs["tokens"].(func(int64) string)(v)
}

func obsUsageIDs(evs []Event, me string) []string {
	ids := []string{}
	for _, e := range evs {
		if e.Session != "" && e.Machine == me {
			ids = append(ids, e.Session)
		}
	}
	return uniq(ids)
}

// AsOfText is the time the pages data was read, on the servers local clock: "14:03:22". The shell shows it on every
// page as "As of 14:03:22 (local) · Reload to update", so a live label or count is never read as newer than it is.
func (p *obsPage) AsOfText() string { return asLocal(p.AsOf).Format("15:04:05") }

// asLocal is t in the server's own time zone (time.Unix answers in it).
func asLocal(t time.Time) time.Time { return time.Unix(0, t.UnixNano()) }

// ReloadQ keeps the current view, including its grouping, search and sort.
func (p *obsPage) ReloadQ() string {
	q := url.Values{}
	for k, values := range p.Sel {
		q[k] = append([]string(nil), values...)
	}
	q.Set("refresh", "1")
	return p.Path() + "?" + q.Encode()
}

// warmUsages starts pricing before the first visitor. Reading the small event
// index does not wait for transcript pricing; requests share the same flight.
func (s *obsServer) warmUsages() {
	evs, _, err := loadObs(s.r.ObsSources(true))
	if err == nil {
		s.usages(obsUsageIDs(evs, s.r.Machine()))
	}
}

func readObsUsages(userHome string, ids []string) (map[string]SessUsage, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	buckets, err := spend.SessionCostsAvailable(ctx, filepath.Join(userHome, ".claude", "projects"), ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]SessUsage, len(buckets))
	for k, b := range buckets {
		out[k] = SessUsage{USD: math.Round(b.Cost*10000) / 10000, PollingUSD: math.Round(b.PollingCost*10000) / 10000,
			Input: b.Input, Output: b.Output, CacheRead: b.CacheRead, CacheWrite: b.CacheWrite, WorkflowAgents: b.WorkflowAgents}
	}
	return out, nil
}

// usages always returns immediately, including the first read. Missing
// transcripts stay absent; completed immutable snapshots replace the old map.
func (s *obsServer) usages(ids []string) (map[string]SessUsage, ObsUsageRead) {
	s.mu.Lock()
	defer s.mu.Unlock()
	publish := func(usage map[string]SessUsage, err error) {
		if err == nil {
			for _, id := range ids {
				if previous, known := s.usage[id]; known {
					if _, present := usage[id]; !present {
						// Retention removes old transcripts deliberately. Keep their
						// known costs without stopping updates to sessions still present.
						usage[id] = previous
					}
				}
			}
		}
		s.priceAttempt, s.priceFailed = time.Now(), err != nil
		s.usageGen++ // a cached summary built from the earlier state is now stale, after a failure too
		if err == nil {
			s.usage, s.priced = usage, s.priceAttempt
		} else {
			s.r.printf("obs: session costs: %v\n", err)
			if s.usage == nil {
				s.usage = map[string]SessUsage{}
			}
		}
	}
	missing := false
	for _, id := range ids {
		if _, ok := s.usage[id]; !ok {
			missing = true
			break
		}
	}
	age := time.Since(s.priceAttempt)
	if s.pricing == nil && (s.priceAttempt.IsZero() || age > time.Minute || (!s.priceFailed && missing && age > 10*time.Second)) {
		s.pricing = make(chan struct{})
		ids = append([]string(nil), ids...)
		read := s.readUsage
		if read == nil {
			read = func(ids []string) (map[string]SessUsage, error) { return readObsUsages(s.r.Env.UserHome, ids) }
		}
		go func() {
			usage, err := read(ids)
			s.mu.Lock()
			defer s.mu.Unlock()
			publish(usage, err)
			close(s.pricing)
			s.pricing = nil
		}()
	}
	status := ObsUsageRead{Refreshing: s.pricing != nil, Failed: s.priceFailed, gen: s.usageGen}
	if !s.priced.IsZero() {
		status.At = s.priced.UTC().Format(time.RFC3339)
		status.AgeSec = max(0, int64(time.Since(s.priced).Seconds()))
	}
	status.Incomplete = status.Pending()
	return s.usage, status
}

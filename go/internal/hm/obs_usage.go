package hm

import (
	"context"
	"math"
	"path/filepath"
	"time"

	"factory/go/internal/kit/spend"
)

// ObsUsageRead describes the local transcript-cost snapshot used by a response.
// A failed refresh never advances At or overwrites the last successful values.
type ObsUsageRead struct {
	At         string `json:"at,omitempty"`
	AgeSec     int64  `json:"age_sec"`
	Refreshing bool   `json:"refreshing"`
	Failed     bool   `json:"failed"`
}

func (u ObsUsageRead) Note() string {
	if u.At == "" {
		if u.Failed {
			return "Local transcript costs unavailable. Recorded costs are kept; other costs stay pending. Reload in a minute to retry."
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

// usages fills the initial cache synchronously, then keeps its immutable maps
// available during a single background refresh. Missing transcripts stay absent.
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
		if err == nil {
			s.usage, s.priced = usage, s.priceAttempt
		} else {
			s.r.printf("obs: session costs: %v\n", err)
			if s.usage == nil {
				s.usage = map[string]SessUsage{}
			}
		}
	}
	if s.usage == nil {
		publish(readObsUsages(s.r.Env.UserHome, ids))
	} else {
		missing := false
		for _, id := range ids {
			if _, ok := s.usage[id]; !ok {
				missing = true
				break
			}
		}
		age := time.Since(s.priceAttempt)
		if s.pricing == nil && (age > time.Minute || (!s.priceFailed && missing && age > 10*time.Second)) {
			s.pricing = make(chan struct{})
			ids = append([]string(nil), ids...)
			go func() {
				usage, err := readObsUsages(s.r.Env.UserHome, ids)
				s.mu.Lock()
				defer s.mu.Unlock()
				publish(usage, err)
				close(s.pricing)
				s.pricing = nil
			}()
		}
	}
	status := ObsUsageRead{Refreshing: s.pricing != nil, Failed: s.priceFailed}
	if !s.priced.IsZero() {
		status.At = s.priced.UTC().Format(time.RFC3339)
		status.AgeSec = max(0, int64(time.Since(s.priced).Seconds()))
	}
	return s.usage, status
}

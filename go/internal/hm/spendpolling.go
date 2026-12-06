package hm

// Polling spend by the tool call that causes it: `hivemill spend polling` and the same table on the obs Spend page.
// A tiny-output request re-reads the whole cached context to say very little; the table says which calls those are.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"factory/go/internal/kit/spend"
)

const pollingTopSessions = 3

// PollingSession is one session's share of a tool's polling cost.
type PollingSession struct {
	Session string  `json:"session"`
	Task    string  `json:"task"`
	Role    string  `json:"role"`
	Count   int     `json:"count"`
	USD     float64 `json:"usd"`
}

// PollingTool is the polling cost of one tool call label ("Bash gh", "Read", "(no tool)").
type PollingTool struct {
	Tool  string           `json:"tool"`
	Count int              `json:"count"`
	USD   float64          `json:"usd"`
	Share float64          `json:"share_pct"` // of all polling $
	Top   []PollingSession `json:"top_sessions"`
}

// PollingReport covers the sessions of the runs that ended since Since. Requests and USD are totals over every tool,
// also those a --top cut leaves out of Tools.
type PollingReport struct {
	Estimated        bool          `json:"estimated"`
	UnpricedRequests int           `json:"unpriced_requests"`
	Since            string        `json:"since"`
	Runs             int           `json:"runs"`
	Sessions         int           `json:"sessions"`
	Requests         int           `json:"requests"`
	USD              float64       `json:"usd"`
	Tools            []PollingTool `json:"tools"`
}

// SpendPolling attributes the polling $ of the runs that ended since since (project "" = every project) to tool
// calls, most expensive first; top > 0 keeps that many tools.
func (r *Runner) SpendPolling(since time.Time, project string, top int) (*PollingReport, error) {
	return r.spendPollingRange(since, time.Time{}, project, top)
}

func (r *Runner) spendPollingRange(since, until time.Time, project string, top int) (*PollingReport, error) {
	runs, err := r.Store.Runs()
	if err != nil {
		return nil, err
	}
	rep := &PollingReport{Estimated: true, Since: since.UTC().Format(time.RFC3339), Tools: []PollingTool{}}
	sessions := map[string]Session{}
	var ids []string
	for i := range runs {
		run := &runs[i]
		at := parseTS(or(run.Ended, run.Merged))
		if Active(run.State) || run.State == Held || at.Before(since) || !until.IsZero() && !at.Before(until) || !projectMatches(project, run.Project) {
			continue
		}
		sess, err := r.Store.Sessions(run.Task)
		if err != nil {
			return nil, err
		}
		rep.Runs++
		for _, s := range sess {
			sessions[s.SID] = s
			ids = append(ids, s.SID)
		}
	}
	if len(ids) == 0 {
		return rep, nil
	}
	rep.Sessions = len(sessions)
	tools := map[string]*PollingTool{}
	bySession := map[string]map[string]*PollingSession{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	calls, err := spend.PollingCalls(ctx, filepath.Join(r.Env.UserHome, ".claude", "projects"), ids)
	if err != nil {
		return nil, err
	}
	for _, c := range calls {
		if c.Unpriced {
			rep.UnpricedRequests++
		}
		t := tools[c.Tool]
		if t == nil {
			t = &PollingTool{Tool: c.Tool}
			tools[c.Tool], bySession[c.Tool] = t, map[string]*PollingSession{}
		}
		s := bySession[c.Tool][c.Session]
		if s == nil {
			s = &PollingSession{Session: c.Session, Task: sessions[c.Session].Task, Role: sessions[c.Session].Role}
			bySession[c.Tool][c.Session] = s
		}
		t.Count, t.USD = t.Count+1, t.USD+c.USD
		s.Count, s.USD = s.Count+1, s.USD+c.USD
		rep.Requests, rep.USD = rep.Requests+1, rep.USD+c.USD
	}
	round := func(v float64) float64 { return math.Round(v*10000) / 10000 }
	for name, t := range tools {
		for _, s := range bySession[name] {
			t.Top = append(t.Top, *s)
		}
		slices.SortFunc(t.Top, func(a, b PollingSession) int {
			return cmp.Or(cmp.Compare(b.USD, a.USD), strings.Compare(a.Session, b.Session))
		})
		t.Top = t.Top[:min(len(t.Top), pollingTopSessions)]
		for i := range t.Top {
			t.Top[i].USD = round(t.Top[i].USD)
		}
		if rep.USD > 0 {
			t.Share = math.Round(1000*t.USD/rep.USD) / 10
		}
		t.USD = round(t.USD)
		rep.Tools = append(rep.Tools, *t)
	}
	rep.USD = round(rep.USD)
	slices.SortFunc(rep.Tools, func(a, b PollingTool) int {
		return cmp.Or(cmp.Compare(b.USD, a.USD), cmp.Compare(b.Count, a.Count), strings.Compare(a.Tool, b.Tool))
	})
	if top > 0 {
		rep.Tools = rep.Tools[:min(len(rep.Tools), top)]
	}
	return rep, nil
}

const (
	pollingTools = 10              // rows of the obs table
	pollingTTL   = 5 * time.Minute // one read of the transcripts serves the page this long
	pollingWait  = 5 * time.Second // a request waits this long for a read, then serves what it has
)

// pollRead is the cached table of one window and project, and the read that refreshes it.
type pollRead struct {
	rep  *PollingReport // the last successful read
	err  error          // of the last read
	at   time.Time      // when the last read ended
	done chan struct{}  // closed when the running read ends; nil when none runs
}

// pollingByTool is SpendPolling for the page: reading a month of transcripts can take minutes, so it runs in the
// background, one at a time, and a request that cannot wait gets the previous table. The note says why there is no
// table, or why the table is an earlier read.
func (s *obsServer) pollingByTool(since time.Time, project string) (*PollingReport, string) {
	return s.pollingByToolRange(since, time.Time{}, project)
}

func (s *obsServer) pollingByToolRange(since, until time.Time, project string) (*PollingReport, string) {
	key := since.UTC().Format(time.RFC3339) + " " + project
	if !until.IsZero() {
		key = "custom " + since.UTC().Format(time.RFC3339Nano) + " " + until.UTC().Format(time.RFC3339Nano) + " " + project
	}
	s.pollMu.Lock()
	if s.polls == nil {
		s.polls = map[string]*pollRead{}
	}
	p := s.polls[key]
	if p == nil {
		for k, old := range s.polls { // the window moves every day: drop what no page asks for any more
			if old.done == nil && time.Since(old.at) > 24*time.Hour {
				delete(s.polls, k)
			}
		}
		// Arbitrary filters must not accumulate a day's worth of cached reports in memory.
		if len(s.polls) >= 16 {
			oldestKey := ""
			var oldest *pollRead
			for k, old := range s.polls {
				if old.done == nil && (oldest == nil || old.at.Before(oldest.at)) {
					oldestKey, oldest = k, old
				}
			}
			if oldest == nil {
				s.pollMu.Unlock()
				return nil, "Another read of the transcripts is running. Reload in a minute."
			}
			delete(s.polls, oldestKey)
		}
		p = &pollRead{}
		s.polls[key] = p
	}
	// One scan at a time and none queued: query values pick the key, so a queue could grow without bound.
	stale := p.done == nil && time.Since(p.at) > pollingTTL
	busy := stale && !s.pollScan.TryLock() // another window or project is being read
	if stale && !busy {
		done := make(chan struct{})
		p.done = done
		go func() {
			rep, err := s.r.spendPollingRange(since, until, project, pollingTools)
			s.pollScan.Unlock()
			s.pollMu.Lock()
			defer s.pollMu.Unlock()
			if err == nil {
				p.rep = rep
			} else {
				s.r.printf("obs: polling by tool: %v\n", err)
			}
			p.err, p.at = err, time.Now() // a failed read waits the same TTL before the next one
			p.done = nil
			close(done)
		}()
	}
	done := p.done
	s.pollMu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-time.After(pollingWait):
		}
	}
	s.pollMu.Lock()
	defer s.pollMu.Unlock()
	switch {
	case p.done != nil && p.rep != nil:
		return p.rep, "This is an earlier read: refreshing the transcript estimates."
	case busy && p.rep != nil:
		return p.rep, "This is an earlier read: another read of the transcripts is running. Reload in a minute."
	case busy:
		return nil, "Another read of the transcripts is running. Reload in a minute."
	case p.rep != nil && p.err != nil:
		return p.rep, "Could not refresh: this is an earlier read. The server log has the error."
	case p.rep != nil:
		return p.rep, ""
	case p.err != nil:
		return nil, "Could not read the polling data; the server log has the error."
	}
	return nil, "Still reading the transcripts. Reload in a minute."
}

// PrintPolling writes the report as JSON or as one line per tool with its most expensive sessions.
func PrintPolling(w io.Writer, rep *PollingReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	fmt.Fprintf(w, "estimated polling since %s: $%.2f in %d tiny-output requests (%d ended runs, %d sessions)\n",
		rep.Since, rep.USD, rep.Requests, rep.Runs, rep.Sessions)
	if rep.UnpricedRequests > 0 {
		fmt.Fprintf(w, "%d requests have unknown model prices and are excluded from the dollar estimate.\n", rep.UnpricedRequests)
	}
	if len(rep.Tools) == 0 {
		return nil
	}
	fmt.Fprintf(w, "  %-24s %7s %9s %6s  %s\n", "tool", "count", "$", "share", "most expensive sessions")
	for _, t := range rep.Tools {
		var top []string
		for _, s := range t.Top {
			top = append(top, fmt.Sprintf("%.8s %s %s $%.2f", s.Session, s.Task, s.Role, s.USD))
		}
		fmt.Fprintf(w, "  %-24s %7d %9.2f %5.1f%%  %s\n", t.Tool, t.Count, t.USD, t.Share, strings.Join(top, "; "))
	}
	return nil
}

package hm

import (
	"strings"
	"time"
)

// GateBlock is one gate.blocked event of a run: when, and what the gate named.
type GateBlock struct {
	TS       string
	Problems []string
}

// LastGateBlock returns the newest gate block of run, nil when it has none. A retried task keeps its id, so a block
// older than the run's dispatch belongs to an earlier attempt.
func (r *Runner) LastGateBlock(run *Run) (*GateBlock, error) {
	events, err := r.Log.Read()
	if err != nil {
		return nil, err
	}
	since, _ := time.Parse(time.RFC3339, run.Dispatched)
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		if e.Event != "gate.blocked" || e.TaskID != run.Task {
			continue
		}
		if at, err := time.Parse(time.RFC3339, e.TS); err == nil && at.Before(since) {
			continue
		}
		b := &GateBlock{TS: e.TS}
		list, _ := e.Data["problems"].([]any)
		for _, p := range list {
			if s, ok := p.(string); ok && strings.TrimSpace(s) != "" {
				b.Problems = append(b.Problems, s)
			}
		}
		return b, nil
	}
	return nil, nil
}

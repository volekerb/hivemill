package hm

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// FlowReport is `hivemill report flow`: the first-try merge rate (FirstTryRate, the number Home and Quality show) and
// where held runs waited, by hold reason. It reads the event log only.
type FlowReport struct {
	Days       int          `json:"days"`
	Project    string       `json:"project,omitempty"`
	FirstTry   FirstTry     `json:"first_try"`
	Rate       string       `json:"first_try_rate"` // FirstTry.Text: "88%", "-" when nothing merged
	Definition string       `json:"definition"`
	Holds      []HoldReason `json:"holds"`
}

// HoldReason is the holds of one reason: the hold text before its first colon ("T3 hard limits").
type HoldReason struct {
	Reason      string  `json:"reason"`
	Count       int     `json:"count"`
	Open        int     `json:"open"` // still held: counted up to now
	Hours       float64 `json:"hours"`
	MedianHours float64 `json:"median_hours"`
}

// holdEnds are the events that end a hold of the same run: the owner's approval, the merge, a cancel or a failure.
var holdEnds = map[string]bool{"run.approved": true, "pr.merged": true, "task.cancelled": true, "task.failed": true}

// holdReason is the hold text before its first colon, the part that names the kind of hold.
func holdReason(why string) string {
	head, _, _ := strings.Cut(baseHold(why), ":")
	if head = strings.TrimSpace(head); head == "" {
		return "(no reason)"
	}
	return head
}

// FlowReport counts the PRs merged and the holds started in the last days days of one project (empty = all). A hold
// runs from its run.held to the run's next holdEnds event, or to now while open; a run.held while the run is already
// held (held again before any release) continues that hold under its first reason, so no hour counts twice.
func (o *Obs) FlowReport(days int, project string) FlowReport {
	ft := o.FirstTryRate(days, project)
	rep := FlowReport{Days: days, Project: project, FirstTry: ft, Rate: ft.Text(), Definition: FirstTryDefinition, Holds: []HoldReason{}}
	hours := map[string][]float64{}
	by := map[string]*HoldReason{}
	add := func(why string, from, to time.Time, open bool) {
		if !o.inRange(from, days) {
			return
		}
		k := holdReason(why)
		h := by[k]
		if h == nil {
			h = &HoldReason{Reason: k}
			by[k] = h
		}
		d := max(0, to.Sub(from).Hours())
		h.Count++
		h.Hours += d
		hours[k] = append(hours[k], d)
		if open {
			h.Open++
		}
	}
	for _, t := range o.Tasks {
		if !projectMatches(project, t.Project) {
			continue
		}
		var why string
		var from time.Time
		for _, e := range t.Events {
			switch {
			case e.Event == "run.held" && from.IsZero():
				why, _ = e.Data["why"].(string)
				from = evTime(e)
			case holdEnds[e.Event] && !from.IsZero():
				add(why, from, evTime(e), false)
				from = time.Time{}
			}
		}
		if !from.IsZero() {
			add(why, from, o.Now, true)
		}
	}
	for k, h := range by {
		h.MedianHours = *median(hours[k])
		rep.Holds = append(rep.Holds, *h)
	}
	sort.Slice(rep.Holds, func(i, j int) bool {
		a, b := rep.Holds[i], rep.Holds[j]
		if a.Hours != b.Hours {
			return a.Hours > b.Hours
		}
		return a.Reason < b.Reason
	})
	return rep
}

// FlowReport loads every log (this machine's and the pulled ones, as the pages do) and reports the last days days.
func (r *Runner) FlowReport(days int, project string, now time.Time) (FlowReport, error) {
	o, err := r.LoadObs(ObsFilter{}, true, now)
	if err != nil {
		return FlowReport{}, err
	}
	return o.FlowReport(days, project), nil
}

// PrintFlowReport writes the report as JSON or as a rate line and a table, longest total hold first.
func PrintFlowReport(w io.Writer, rep FlowReport, asJSON bool) error {
	if asJSON {
		b, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(w, string(b))
		return err
	}
	scope := "all projects"
	if rep.Project != "" {
		scope = "project " + rep.Project
	}
	fmt.Fprintf(w, "last %d days, %s\nfirst-try merge rate %s (%d of %d merged PRs): %s\n", rep.Days, scope, rep.Rate,
		rep.FirstTry.First, rep.FirstTry.Merged, rep.Definition)
	if len(rep.Holds) == 0 {
		_, err := fmt.Fprintln(w, "no holds")
		return err
	}
	fmt.Fprintf(w, "%-40s %5s %5s %9s %9s\n", "hold reason", "count", "open", "total h", "median h")
	for _, h := range rep.Holds {
		fmt.Fprintf(w, "%-40s %5d %5d %9.1f %9.1f\n", h.Reason, h.Count, h.Open, h.Hours, h.MedianHours)
	}
	return nil
}

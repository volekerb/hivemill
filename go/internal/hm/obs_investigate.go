package hm

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

// Investigation is a read-only projection of the already-redacted task trace.
// IDs identify recorded content, never mutable positions in the trace.
type Investigation struct {
	Steps              []InvestigationStep
	Selected           *InvestigationStep
	Lanes              []InvestigationLane
	Missing            bool
	Total, First, Last int
	Previous, Next     string
	Start, End         string
	TimingNote         string
	Known, Sessions    int
	USD                float64
}

type InvestigationStep struct {
	ID, Href, Text, Phase, SessionHref string
	Tone                               string
	Attempt                            int
	Bad, Active                        bool
	TraceStep
	Prompt *TracePrompt
}

type InvestigationSpan struct {
	X, Width    int
	Href, Label string
}
type InvestigationLane struct {
	Name, Class string
	Sec         int64
	Spans       []InvestigationSpan
}

func investigationID(st TraceStep) string {
	b, _ := json.Marshal(st)
	return fmt.Sprintf("%x", sha256.Sum256(b))[:24]
}

func (p *obsPage) InvestigateQ(id string) string {
	kv := []string{"k", p.Task.Key, "view", "investigate"}
	if id != "" {
		kv = append(kv, "step", id)
	}
	return p.EvidenceQ("/task", kv...)
}

func buildInvestigation(p *obsPage, tr *TraceV1, now time.Time) *Investigation {
	v := &Investigation{Total: len(tr.Steps), Sessions: len(p.Sessions)}
	seen := map[string]bool{}
	for _, s := range p.Sessions {
		if !seen[s.ID] && s.CostKnown && !tr.UsageRead.Pending() {
			v.Known++
			v.USD += s.Usage.USD
		}
		seen[s.ID] = true
	}
	selected, chosen, attempt := p.Sel.Get("step"), -1, 0
	steps := make([]InvestigationStep, 0, len(tr.Steps))
	for i, st := range tr.Steps {
		if i == 0 || st.Kind == "task.dispatched" || promptKind(st) == "resume" {
			attempt++
		}
		row := InvestigationStep{ID: investigationID(st), Text: stepText(st), Phase: phaseNames[phaseOf(st)], Attempt: attempt, Bad: badStep(st), TraceStep: st, Prompt: tr.Prompts[i]}
		if st.Kind == "run.held" {
			row.Phase = "Held"
			row.Tone = "warn"
		}
		if row.Bad && row.Tone == "" {
			row.Tone = "bad"
		}
		row.Href = p.InvestigateQ(row.ID)
		if u, err := url.Parse(st.Links.Session); err == nil && u.Path == "/session" && u.Query().Get("s") != "" {
			row.SessionHref = p.EvidenceQ("/session", "s", u.Query().Get("s"))
		}
		if selected != "" && row.ID == selected {
			chosen = i
		}
		steps = append(steps, row)
	}
	if selected == "" && len(steps) > 0 {
		chosen = len(steps) - 1
		for i := len(steps) - 1; i >= 0; i-- {
			if steps[i].Bad {
				chosen = i
				break
			}
		}
	}
	v.Missing = selected != "" && chosen < 0
	if chosen >= 0 {
		steps[chosen].Active = true
		v.Selected = &steps[chosen]
	}
	const size = 60
	start := max(0, len(steps)-size)
	if chosen >= 0 {
		start = (chosen / size) * size
	}
	if offset, err := strconv.Atoi(p.Sel.Get("offset")); err == nil && offset >= 0 {
		start = min(offset, max(0, len(steps)-size))
	}
	end := min(start+size, len(steps))
	v.Steps = steps[start:end]
	if len(steps) > 0 {
		v.First = start + 1
		v.Last = end
	}
	pageLink := func(offset int) string {
		return p.EvidenceQ("/task", "k", p.Task.Key, "view", "investigate", "step", selected, "offset", strconv.Itoa(offset))
	}
	if start > 0 {
		v.Previous = pageLink(max(0, start-size))
	}
	if end < len(steps) {
		v.Next = pageLink(end)
	}
	investigationTiming(v, steps, now)
	return v
}

// This is stage residence, not tool execution or inferred parent/child spans.
// Broken clocks disable the chart rather than manufacture an ordering.
func investigationTiming(v *Investigation, steps []InvestigationStep, now time.Time) {
	if len(steps) == 0 {
		v.TimingNote = "No recorded steps yet."
		return
	}
	ts := make([]time.Time, len(steps))
	for i, s := range steps {
		var err error
		ts[i], err = time.Parse(time.RFC3339, s.TS)
		if err != nil || ts[i].After(now) || (i > 0 && ts[i].Before(ts[i-1])) {
			v.TimingNote = "Timing unavailable: missing or inconsistent event timestamps. Recorded steps remain below."
			return
		}
	}
	from, to := ts[0], ts[len(ts)-1]
	stage := ""
	for _, s := range steps {
		stage = stageAfter(s.TraceStep, stage)
	}
	if stage != "" {
		to = now
	}
	v.Start = from.Format(time.RFC3339)
	v.End = to.Format(time.RFC3339)
	total := to.Sub(from).Seconds()
	if total <= 0 {
		v.TimingNote = "Not enough elapsed time to draw stage intervals."
		return
	}
	type interval struct {
		start, end time.Time
		stage      string
		step       int
	}
	intervals := []interval{}
	stage = ""
	began := from
	at := 0
	for i, s := range steps {
		next := stageAfter(s.TraceStep, stage)
		// Dispatch/resume are attempt boundaries even when the phase stays Build.
		boundary := s.Kind == "task.dispatched" || promptKind(s.TraceStep) == "resume"
		if next != stage || boundary {
			if stage != "" && ts[i].After(began) {
				intervals = append(intervals, interval{began, ts[i], stage, at})
			}
			stage, began, at = next, ts[i], i
		}
	}
	if stage != "" && to.After(began) {
		intervals = append(intervals, interval{began, to, stage, at})
	}
	v.TimingNote = "Stage residence from recorded transitions. CI includes waiting and repairs; these are not agent execution spans."
	if len(intervals) > 120 {
		intervals = intervals[len(intervals)-120:]
		v.TimingNote += " Showing the latest 120 intervals."
	}
	for _, key := range phaseOrder {
		lane := InvestigationLane{Name: phaseNames[key], Class: key}
		for _, in := range intervals {
			if in.stage != key {
				continue
			}
			x := int(in.start.Sub(from).Seconds() / total * 1000)
			width := int(in.end.Sub(in.start).Seconds() / total * 1000)
			lane.Sec += int64(in.end.Sub(in.start).Seconds())
			lane.Spans = append(lane.Spans, InvestigationSpan{X: x, Width: max(1, min(width, 1000-x)), Href: steps[in.step].Href, Label: fmt.Sprintf("%s · %s · attempt %d", lane.Name, dur(int64(in.end.Sub(in.start).Seconds())), steps[in.step].Attempt)})
		}
		if len(lane.Spans) > 0 {
			v.Lanes = append(v.Lanes, lane)
		}
	}
}

package hm

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// The Waste panel of the Spend & tokens page: the last waste.json, as a table of findings. It replaced the banner
// lines the page used to print for the same report.

// SpendWaste is the last `hivemill waste` report, as the page shows it.
type SpendWaste struct {
	WindowEnd string         `json:"-"` // validated report end, independent of the page range
	Found     bool           `json:"found"`
	Age       string         `json:"age,omitempty"`
	Old       bool           `json:"old"`    // written more than a day ago
	Hours     string         `json:"window"` // "24 h"
	WasteUSD  float64        `json:"waste_usd"`
	SpendUSD  float64        `json:"spend_usd"`
	WastePct  float64        `json:"waste_pct"`
	Outcomes  int            `json:"outcomes"`
	Findings  []WasteFinding `json:"findings"` // waste first, most $ first; then the context findings
	Context   int            `json:"context"`  // soft findings: not counted in the waste $
}

// spendWaste reads waste.json. A missing or unreadable file is "not found", never an empty report.
func (r *Runner) spendWaste(now time.Time) *SpendWaste {
	rep := r.Env.LoadWaste()
	if rep == nil {
		return &SpendWaste{Findings: []WasteFinding{}}
	}
	w := &SpendWaste{Found: true, WasteUSD: rep.WasteUSD, SpendUSD: rep.SpendUSD, WastePct: rep.WastePct, Outcomes: rep.Outcomes,
		Hours: rep.Window, Findings: []WasteFinding{}}
	if d, err := time.ParseDuration(rep.Window); err == nil {
		w.Hours = strconv.FormatFloat(d.Hours(), 'f', -1, 64) + " h"
	}
	if at, err := time.Parse(time.RFC3339, rep.At); err == nil {
		w.WindowEnd = at.UTC().Format(time.RFC3339)
		w.Age = dur(int64(math.Max(0, now.Sub(at).Seconds())))
		w.Old = now.Sub(at) > 24*time.Hour
	}
	for _, f := range rep.Findings {
		if !f.Soft && f.USD > 0 {
			w.Findings = append(w.Findings, f)
		}
	}
	for _, f := range rep.Findings {
		if f.Soft {
			w.Findings = append(w.Findings, f)
			w.Context++
		}
	}
	return w
}

// KindText is a finding's kind in words: "idle wake".
func (f WasteFinding) KindText() string { return strings.ReplaceAll(f.Kind, "_", " ") }

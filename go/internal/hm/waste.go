package hm

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Waste detector: deterministic checks over the event log, the run store and the priced transcripts that find spend
// without an outcome (idle planner wakes, redelivered work, CI and review churn, held runs that keep waking the
// planner, a red main, tasks over budget, windows with money and no merge). It costs no LLM tokens and wakes nobody.
// The daemon runs it every waste_every_min and writes state/hivemill/waste.json (WastePass); `hivemill waste` and the
// obs Spend page read the same report. $ figures are estimates: a session's total cost is spread over its lifetime.

func init() {
	Defaults["waste_every_min"] = "15" // the daemon computes the waste report this often; 0 = off
	Defaults["waste_window_h"] = "2"   // the daemon's report covers this many hours; also the rolling no-outcome window
	Defaults["waste_held_h"] = "4"     // a run held longer than this is a held_waiting finding
	Defaults["waste_window_usd"] = "3" // a window with this much factory spend and no outcome is a no_outcome finding
	Defaults["waste_alert_usd"] = "5"  // owner alert when waste $ in the window passes this and nothing merged
	Defaults["waste_alert_pct"] = "40" // ... or when waste is more than this percent of the window's spend
	Defaults["usd_per_pct"] = "16.5"   // API-priced $ that one percent of the weekly usage meter is worth
}

// Waste finding kinds.
const (
	WasteIdleWake    = "idle_wake"
	WasteRedelivery  = "redelivery"
	WasteCIChurn     = "ci_churn"
	WasteReviewChurn = "review_churn"
	WasteGateChurn   = "gate_churn"
	WasteHeld        = "held_waiting"
	WasteMainRed     = "main_red"
	WasteNoOutcome   = "no_outcome"
	WasteUnattrib    = "unattributed"
)

// WasteFinding is one detected pattern. Soft findings are context (a red main, the meter gap) and do not count in the
// waste total or the alert.
type WasteFinding struct {
	Kind    string  `json:"kind"`
	Subject string  `json:"subject"` // a task, session, machine or "planner"
	USD     float64 `json:"usd"`
	Since   string  `json:"since"`
	Count   int     `json:"count"`
	Hint    string  `json:"hint"`
	Soft    bool    `json:"soft,omitempty"`
}

// Key identifies a finding across reports.
func (f WasteFinding) Key() string { return f.Kind + "|" + f.Subject }

// WasteMeter compares the weekly usage meter with the transcript $ over the window.
type WasteMeter struct {
	Pct         float64  `json:"seven_day_pct"`
	DeltaPct    *float64 `json:"delta_pct,omitempty"` // over the window; nil without an older sample
	ImpliedUSD  float64  `json:"implied_usd"`         // DeltaPct x usd_per_pct
	TranscriptD float64  `json:"transcript_usd"`      // priced transcripts in the window
}

type wasteSample struct {
	At  int64   `json:"at"`
	Pct float64 `json:"pct"`
}

// WasteReport is the result of Waste; the daemon stores it as waste.json.
type WasteReport struct {
	At       string         `json:"at"`
	Window   string         `json:"window"`
	From     string         `json:"from"`
	SpendUSD float64        `json:"spend_usd"` // every session's $ in the window
	WasteUSD float64        `json:"waste_usd"` // the non-soft findings
	WastePct float64        `json:"waste_pct"`
	Outcomes int            `json:"outcomes"` // merged PRs, closed goals and the like in the window
	Findings []WasteFinding `json:"findings"`
	Meter    *WasteMeter    `json:"meter,omitempty"`
	Samples  []wasteSample  `json:"meter_samples,omitempty"`
}

// WastePath is state/hivemill/waste.json.
func (e Env) WastePath() string { return filepath.Join(e.StateDir(), "waste.json") }

func wasteF(s Store, key string) float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(s.Cfg(key)), 64)
	if err != nil {
		f, _ = strconv.ParseFloat(Defaults[key], 64)
	}
	return f
}

// LoadWaste reads waste.json (nil when there is none or it is unreadable).
func (e Env) LoadWaste() *WasteReport {
	b, err := os.ReadFile(e.WastePath())
	if err != nil {
		return nil
	}
	var rep WasteReport
	if json.Unmarshal(b, &rep) != nil {
		return nil
	}
	return &rep
}

// outcomeEvents are the events that count as an outcome of the spend.
var outcomeEvents = map[string]bool{"pr.merged": true, "run.merged": true, "task.merged": true, "goal.closed": true}

// Waste builds the report for [now-window, now]. It only reads: the event log, the run store and the transcripts.
func (r *Runner) Waste(now time.Time, window time.Duration) (WasteReport, error) {
	from := now.Add(-window)
	rep := WasteReport{At: now.Format(time.RFC3339), Window: window.String(), From: from.Format(time.RFC3339), Findings: []WasteFinding{}}
	evs, err := r.Log.Read()
	if err != nil {
		return rep, err
	}
	for i := range evs {
		if evs[i].Machine == "" { // lines from before the machine field belong to this machine
			evs[i].Machine = r.Machine()
		}
	}
	sort.SliceStable(evs, func(i, j int) bool { return evTime(evs[i]).Before(evTime(evs[j])) })
	// price the sessions that had a line in the window, plus the planner sessions (their wakes share one session's $)
	var ids []string
	for _, e := range evs {
		if e.Session != "" && (!evTime(e).Before(from) || e.Role == "planner") && e.Machine == r.Machine() {
			ids = append(ids, e.Session)
		}
	}
	o := BuildObs(evs, ObsFilter{}, r.Machine(), SessionUsages(r.Env.UserHome, uniq(ids)), now)
	w := newWasteCtx(r, o, evs, now, from)
	for _, e := range evs {
		if outcomeEvents[e.Event] && !evTime(e).Before(from) {
			w.outcomes++
		}
	}
	rep.Outcomes = w.outcomes
	rep.SpendUSD = round2(o.spendBetween(nil, from, now))
	var fs []WasteFinding
	for _, sig := range []func() []WasteFinding{w.heldWaiting, w.redelivery, w.idleWakes, w.ciChurn, w.reviewChurn, w.gateChurn,
		w.mainRed, w.noOutcome} {
		fs = append(fs, sig()...)
	}
	// TODO(cache_rewrite): cache-write $ after idle gaps and the average context per session need per-request
	// timestamps; the token rows are per (session, model, day) only, so that signal is not computed yet.
	prev := r.Env.LoadWaste()
	if prev != nil {
		rep.Samples = prev.Samples
	}
	rep.Meter, rep.Samples = r.wasteMeter(now, from, rep.SpendUSD, rep.Samples)
	if m := rep.Meter; m != nil && m.DeltaPct != nil && *m.DeltaPct > 0 {
		fs = append(fs, WasteFinding{Kind: WasteUnattrib, Subject: "weekly meter", USD: round2(math.Max(0, m.ImpliedUSD-m.TranscriptD)),
			Since: rep.From, Count: 1, Soft: true,
			Hint: fmt.Sprintf("the meter rose %.1f points (about $%.0f) while transcripts priced $%.2f; the gap is spend outside this runner's transcripts",
				*m.DeltaPct, m.ImpliedUSD, m.TranscriptD)})
	}
	// A wake is priced at its planner session's lifetime average, a window's spend by time: when the findings add up to
	// more than the window spent, they are scaled down to it so the report never claims more than was spent.
	var sum float64
	for _, f := range fs {
		if !f.Soft {
			sum += f.USD
		}
	}
	if sum > rep.SpendUSD && sum > 0 {
		for i := range fs {
			if !fs[i].Soft {
				fs[i].USD *= rep.SpendUSD / sum
			}
		}
	}
	sort.SliceStable(fs, func(i, j int) bool { return fs[i].USD > fs[j].USD })
	for _, f := range fs {
		f.USD = round2(f.USD)
		if !f.Soft {
			rep.WasteUSD += f.USD
		}
		rep.Findings = append(rep.Findings, f)
	}
	rep.WasteUSD = round2(rep.WasteUSD)
	if rep.SpendUSD > 0 {
		rep.WastePct = math.Round(1000*math.Min(rep.WasteUSD, rep.SpendUSD)/rep.SpendUSD) / 10
	}
	return rep, nil
}

// wasteMeter reads the weekly usage meter and appends a sample. DeltaPct is against the oldest sample in the window.
func (r *Runner) wasteMeter(now, from time.Time, transcript float64, samples []wasteSample) (*WasteMeter, []wasteSample) {
	b, err := os.ReadFile(filepath.Join(r.Env.UserHome, ".claude", "usage-limits.json"))
	if err != nil {
		return nil, samples
	}
	var raw struct {
		Seven any `json:"seven_day_pct"`
	}
	if json.Unmarshal(b, &raw) != nil {
		return nil, samples
	}
	var pct float64
	switch v := raw.Seven.(type) {
	case float64:
		pct = v
	case string:
		p, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return nil, samples
		}
		pct = p
	default:
		return nil, samples
	}
	m := &WasteMeter{Pct: pct, TranscriptD: transcript}
	for _, s := range samples { // oldest first
		if s.At >= from.Unix() {
			if d := pct - s.Pct; d >= 0 { // a drop is a weekly reset: no delta
				m.DeltaPct = &d
				m.ImpliedUSD = round2(d * wasteF(r.Store, "usd_per_pct"))
			}
			break
		}
	}
	keep := now.Add(-7 * 24 * time.Hour).Unix()
	out := samples[:0:0]
	for _, s := range samples {
		if s.At >= keep && s.At != now.Unix() {
			out = append(out, s)
		}
	}
	return m, append(out, wasteSample{At: now.Unix(), Pct: pct})
}

// WastePass is the daemon's turn: at most every waste_every_min it writes waste.json, logs waste.detected for each new
// finding and alerts the owner. It never fails the pass.
func (r *Runner) WastePass(now time.Time) {
	every := cfgInt(r.Store, "waste_every_min")
	if every <= 0 {
		return
	}
	if fi, err := os.Stat(r.Env.WastePath()); err == nil && now.Sub(fi.ModTime()) < time.Duration(every)*time.Minute {
		return
	}
	window := time.Duration(wasteF(r.Store, "waste_window_h") * float64(time.Hour))
	prev := r.Env.LoadWaste()
	rep, err := r.Waste(now, window)
	if err != nil {
		r.printf("waste: %v\n", err)
		return
	}
	if err := r.writeWaste(rep); err != nil {
		r.printf("waste: %v\n", err)
		return
	}
	known := map[string]bool{}
	if prev != nil {
		for _, f := range prev.Findings {
			known[f.Key()] = true
		}
	}
	for _, f := range rep.Findings {
		if !known[f.Key()] && f.USD > 0 {
			_ = r.Log.Emit("waste.detected", nil, Event{Data: map[string]any{"kind": f.Kind, "subject": f.Subject, "usd": f.USD, "count": f.Count, "hint": f.Hint}})
		}
	}
	r.WasteAlert(now, rep)
}

func (r *Runner) writeWaste(rep WasteReport) error {
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(r.Env.WastePath()), 0o700); err != nil {
		return err
	}
	tmp := r.Env.WastePath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, r.Env.WastePath())
}

// WasteAlert tells the owner when the window spent more than waste_alert_usd (or waste_alert_pct percent) on findings
// and nothing merged: one alert per kind per alert_every_s. It returns the kinds alerted.
func (r *Runner) WasteAlert(now time.Time, rep WasteReport) []string {
	if rep.Outcomes > 0 || (rep.WasteUSD <= wasteF(r.Store, "waste_alert_usd") && rep.WastePct <= wasteF(r.Store, "waste_alert_pct")) {
		return nil
	}
	by := map[string]*WasteFinding{}
	var kinds []string
	for _, f := range rep.Findings {
		if f.Soft || f.USD <= 0 {
			continue
		}
		if by[f.Kind] == nil {
			c := f
			by[f.Kind] = &c
			kinds = append(kinds, f.Kind)
		} else {
			by[f.Kind].USD += f.USD
			by[f.Kind].Count += f.Count
		}
	}
	var sent []string
	for _, k := range kinds {
		key := "waste_alerted_" + k
		if ts, err := strconv.ParseInt(r.Store.Meta(key), 10, 64); err == nil &&
			now.Sub(time.Unix(ts, 0)) < time.Duration(cfgInt(r.Store, "alert_every_s"))*time.Second {
			continue
		}
		f := by[k]
		text := fmt.Sprintf("%s: about $%.2f in the last %s with no merge (%d). %s Run `hivemill waste --since 24h`.",
			k, f.USD, rep.Window, f.Count, f.Hint)
		r.ownerAlert("hivemill waste "+k, text)
		_ = r.Log.Emit("owner.alert", nil, Event{Data: map[string]any{"kind": "hivemill-waste-" + k, "text": truncate(text, 500)}})
		_ = r.Store.SetMeta(key, strconv.FormatInt(now.Unix(), 10))
		sent = append(sent, k)
	}
	return sent
}

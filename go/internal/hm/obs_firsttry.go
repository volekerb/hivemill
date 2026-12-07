package hm

import (
	"math"
	"strconv"
	"time"
)

// The first-try merge rate is one number with one definition, shown on Home ("Shipped") and Quality (the gauge). Both
// pages call FirstTryRate, so the same range and project give the same value on both. The definition is the one the
// Quality page documents ("How these numbers are counted"): a merged PR counts in the range its PR merged in,
// evaluation runs are left out, and a PR merged first try is one the judge never answered REJECT. It is not the
// report's "2+ rounds" share (judge verdicts of any kind plus red CI rounds, over tasks last active in the range): that
// is a different number, shown under its own name on the portfolio table.

// FirstTryDefinition is the definition in words, shown on both pages next to the number.
const FirstTryDefinition = "share of PRs merged in the range that the judge never answered REJECT"

// FirstTry is the count behind the rate: PRs merged first try out of all PRs merged.
type FirstTry struct {
	First  int `json:"first_try"`
	Merged int `json:"merged"`
}

// Rate is the share in percent, unrounded; nil when nothing merged.
func (f FirstTry) Rate() *float64 {
	if f.Merged == 0 {
		return nil
	}
	v := 100 * float64(f.First) / float64(f.Merged)
	return &v
}

// Whole is the rate rounded half away from zero to a whole percent, the one rounding both pages show; -1 for none.
func (f FirstTry) Whole() int {
	r := f.Rate()
	if r == nil {
		return -1
	}
	return int(math.Round(*r))
}

// Text is the rate as shown, "88%", or "-" when nothing merged.
func (f FirstTry) Text() string {
	if f.Merged == 0 {
		return "-"
	}
	return strconv.Itoa(f.Whole()) + "%"
}

// mergedFirstTry reports whether a task's PR, once merged, went through without a judge REJECT.
func mergedFirstTry(t *ObsTask) bool {
	for _, e := range t.Events {
		if rejectionOf(e) == "judge" {
			return false
		}
	}
	return true
}

// firstTryWhere counts the merged PRs of one project (empty = all) whose merge time in keeps, eval runs left out.
func (o *Obs) firstTryWhere(project string, in func(time.Time) bool) FirstTry {
	var f FirstTry
	for _, t := range o.Tasks {
		if t.Row.Eval || !projectMatches(project, t.Project) {
			continue
		}
		m := mergedAt(t)
		if m.IsZero() || !in(m) {
			continue
		}
		f.Merged++
		if mergedFirstTry(t) {
			f.First++
		}
	}
	return f
}

// FirstTryRate is the first-try merge rate of the PRs merged in the page's range (the last days days, or the custom
// range) of one project (empty = all).
func (o *Obs) FirstTryRate(days int, project string) FirstTry {
	return o.firstTryWhere(project, func(m time.Time) bool { return o.inRange(m, days) })
}

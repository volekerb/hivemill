package hm

import (
	"fmt"
	"html/template"
	"math"
	"strconv"
	"strings"
	"time"
)

// The per-day bar chart of the Spend and Flow pages, drawn on the server as SVG. The rules it keeps are in
// docs/design/obs-ui.md, "Charts". No script and no inline style: classes carry the colours, attributes the geometry.

// chartBar is one day: one value per series, stacked from the baseline up.
type chartBar struct {
	Day  string // 2006-01-02
	Vals []float64
}

// chartSpec is what differs between two charts: the name and how a number is written in each place.
type chartSpec struct {
	Name  string                            // the SVG's accessible name
	Whole bool                              // counts: the y ticks are whole numbers, and of equal highest days the latest is labelled
	Tick  func(v, step, top float64) string // a y axis label
	Peak  func(v float64) string            // the label on the highest bar
	Tip   func(b chartBar) string           // a day's hover text, after its date
}

// chartMinDays is the fewest days a chart draws, so a short history still reads as a run of days.
const chartMinDays = 14

// dayText writes a 2006-01-02 day in another layout ("2 Jan"); a value that is not a day comes back as it is.
func dayText(day, layout string) string {
	t, err := time.Parse("2006-01-02", day)
	if err != nil {
		return day
	}
	return t.Format(layout)
}

// commas groups the digits of n in threes: 1234567 is 1,234,567.
func commas(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// usd is an amount with cents: $1,234.50.
func usd(f float64) string {
	cents := int64(math.Round(math.Abs(f) * 100))
	sign := ""
	if f < 0 && cents > 0 {
		sign = "-"
	}
	return fmt.Sprintf("%s$%s.%02d", sign, commas(cents/100), cents%100)
}

// usdShort drops the cents from $100 up, for a label that has little room.
func usdShort(f float64) string {
	if f >= 100 {
		return "$" + commas(int64(math.Round(f)))
	}
	return usd(f)
}

// usdTick is a y axis label, one style per axis: cents when the steps need them, whole dollars in full below
// $10,000, and thousands as "k" on an axis that reaches it.
func usdTick(v, step, top float64) string {
	switch {
	case step != math.Trunc(step):
		return usd(v)
	case top >= 10000 && v > 0:
		return "$" + strconv.FormatFloat(v/1000, 'f', -1, 64) + "k"
	}
	return "$" + commas(int64(v))
}

// tickStep is the distance between y ticks: 1, 2, 2.5 or 5 times a power of ten, at most four steps up to max.
func tickStep(max float64, whole bool) float64 {
	raw := max / 4
	if raw <= 0 {
		return 1
	}
	e := math.Pow(10, math.Floor(math.Log10(raw)))
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if s := m * e; s >= raw*(1-1e-9) && !(whole && s != math.Trunc(s)) {
			return s
		}
	}
	return 10 * e
}

// barChart draws the days as thin stacked bars and reports how many leading days it left out. Days before the first
// value are not drawn (never fewer than chartMinDays), and a short run keeps its bars close instead of spreading them
// over the full width. With no value at all there is no chart: the page says so in a sentence.
func barChart(bars []chartBar, c chartSpec) (template.HTML, int) {
	sums := make([]float64, len(bars))
	first, peak := -1, 0
	for i, b := range bars {
		for _, v := range b.Vals {
			sums[i] += math.Max(v, 0)
		}
		if sums[i] > 0 && first < 0 {
			first = i
		}
		if sums[i] > sums[peak] || c.Whole && sums[i] == sums[peak] {
			peak = i
		}
	}
	if first < 0 {
		return "", 0
	}
	skip := max(0, min(first, len(bars)-chartMinDays))
	bars, sums, peak = bars[skip:], sums[skip:], peak-skip
	n := len(bars)
	step := tickStep(sums[peak], c.Whole)
	top := math.Ceil(sums[peak]/step-1e-9) * step
	var ticks []string
	wide := 0
	for v := 0.0; v <= top+step/2; v += step {
		ticks = append(ticks, c.Tick(v, step, top))
		wide = max(wide, len(ticks[len(ticks)-1]))
	}
	// 12px text: a character is about 7px wide. The left margin fits the widest y label, so none is clipped.
	const full, mt, mb, char = 760.0, 24.0, 26.0, 7.0
	ph := math.Max(84, 42*float64(len(ticks)-1)) // 42px per tick step: an axis of 0 and 1 is not a tall block
	ml := 10 + char*float64(wide)
	slot := math.Min((full-ml-24)/float64(n), 44)
	mr := math.Max(8, 24-slot/2) // half of the last date label
	w, h, base := ml+slot*float64(n)+mr, mt+ph+mb, mt+ph
	bw := math.Max(1, math.Min(24, math.Floor(slot*0.6)))
	esc := template.HTMLEscapeString
	var sb strings.Builder
	fmt.Fprintf(&sb, `<div class="chartbox" tabindex="0" role="region" aria-label="%s chart">`, esc(c.Name))
	fmt.Fprintf(&sb, `<svg class="chart" width="%.0f" height="%.0f" viewBox="0 0 %.0f %.0f" role="img" aria-label="%s">`, w, h, w, h, esc(c.Name))
	for i, label := range ticks {
		y := base - ph*float64(i)*step/top
		class := "grid"
		if i == 0 {
			class = "base"
		}
		fmt.Fprintf(&sb, `<line class="%s" x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f"/><text class="tick" x="%.1f" y="%.1f" text-anchor="end">%s</text>`,
			class, ml, y, w-mr, y, ml-8, y+4, esc(label))
	}
	every := int(math.Ceil(56 / slot)) // a date label needs about 56px
	layout := "2 Jan"
	if n > 366 {
		layout = "Jan 2006"
	}
	for i, b := range bars {
		x := ml + slot*float64(i)
		fmt.Fprintf(&sb, `<g class="day"><title>%s: %s</title><rect class="hit" x="%.1f" y="%.1f" width="%.1f" height="%.1f"/>`,
			esc(dayText(b.Day, "2 Jan 2006")), esc(c.Tip(b)), x, mt-18, slot, ph+18)
		x += (slot - bw) / 2
		last := -1
		for j, v := range b.Vals {
			if v > 0 {
				last = j
			}
		}
		y := base
		for j, v := range b.Vals {
			if v <= 0 {
				continue
			}
			up := y - ph*v/top
			low := y
			if y < base { // a 2px gap of the page's colour between stacked segments
				low = math.Max(up+1, y-2)
			}
			up = math.Min(up, low-1)
			if j < last {
				fmt.Fprintf(&sb, `<rect class="s%d" x="%.1f" y="%.1f" width="%.1f" height="%.1f"/>`, j, x, up, bw, low-up)
			} else { // the data end: rounded top corners, square at the bottom
				r := math.Min(4, math.Min(bw/2, low-up))
				fmt.Fprintf(&sb, `<path class="s%d" d="M%.1f %.1fV%.1fQ%.1f %.1f %.1f %.1fH%.1fQ%.1f %.1f %.1f %.1fV%.1fZ"/>`,
					j, x, low, up+r, x, up, x+r, up, x+bw-r, x+bw, up, x+bw, up+r, low)
			}
			y -= ph * v / top
		}
		sb.WriteString(`</g>`)
		if (n-1-i)%every == 0 {
			fmt.Fprintf(&sb, `<text class="tick" x="%.1f" y="%.1f" text-anchor="middle">%s</text>`, x+bw/2, base+18, esc(dayText(b.Day, layout)))
		}
	}
	// One direct label, on the highest day; the axis, the hover text and the table carry the other values.
	label := c.Peak(sums[peak])
	half := char * float64(len(label)) / 2
	cx := math.Max(ml+half, math.Min(w-2-half, ml+slot*(float64(peak)+0.5)))
	fmt.Fprintf(&sb, `<text class="val" x="%.1f" y="%.1f" text-anchor="middle">%s</text>`, cx, base-ph*sums[peak]/top-6, esc(label))
	sb.WriteString(`</svg></div>`)
	return template.HTML(sb.String()), skip
}

// chartNote says which days a chart left out; empty when it drew them all.
func chartNote(days []string, skip int, what string) string {
	if skip <= 0 || skip >= len(days) {
		return ""
	}
	before := fmt.Sprintf("the %d days before it", skip)
	if skip == 1 {
		before = "the day before it"
	}
	return fmt.Sprintf("The chart starts on %s: %s had no %s.", dayText(days[skip], "2 Jan"), before, what)
}

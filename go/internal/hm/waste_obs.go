package hm

import (
	"fmt"
	"time"
)

// wasteBanners are the Spend page lines for the last waste.json: one headline and up to wasteBannerRows findings, as
// small text rows. Nothing when there is no report, it is older than a day, or it found no waste.
const wasteBannerRows = 5

func (r *Runner) wasteBanners(now time.Time) []string {
	rep := r.Env.LoadWaste()
	if rep == nil || rep.WasteUSD <= 0 {
		return nil
	}
	if at, err := time.Parse(time.RFC3339, rep.At); err != nil || now.Sub(at) > 24*time.Hour {
		return nil
	}
	out := []string{fmt.Sprintf("Waste in the last %s: $%.2f of $%.2f spend (%.0f%%), %d outcomes. Action: run hivemill waste --since 24h.",
		rep.Window, rep.WasteUSD, rep.SpendUSD, rep.WastePct, rep.Outcomes)}
	for _, f := range rep.Findings {
		if f.Soft || f.USD <= 0 || len(out) > wasteBannerRows {
			continue
		}
		out = append(out, fmt.Sprintf("%s  %s  $%.2f  x%d  since %.16s  %s", f.Kind, f.Subject, f.USD, f.Count, f.Since, f.Hint))
	}
	return out
}

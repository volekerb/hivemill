package hm

// The Limits page of `hivemill obs` (assets/obs/limits.html): the answer of /api/obs/v1/limits as one table per
// group. Read only: each row shows the command that changes the setting, and the page has no control.

// limitNearPct is the share of a limit from which its reading is marked as near.
const limitNearPct = 80

// Near is the warning beside a reading that is close to its limit or at it, and "" otherwise.
func (l Setting) Near() string {
	switch {
	case l.Pct == nil:
		return ""
	case *l.Pct >= 100:
		return "limit reached"
	case *l.Pct >= limitNearPct:
		return "near the limit"
	}
	return ""
}

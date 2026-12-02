package guard

import "strings"

// T-0336 extends ref-write restrictions to worker roles outside the read-only
// allow-list. Keep that stricter allow-list and its diagnostics unchanged.
var refMoveCommands = set("commit", "merge", "rebase", "cherry-pick", "revert", "am", "pull", "reset", "update-ref", "symbolic-ref", "stash")

func (a *Analyzer) gitRefMove(rest []string) error {
	if a.HQ || a.Role == "" || a.Role == "coder" || a.noPush() {
		return nil
	}
	deny := func() error {
		return blockf(a.Role + " may not create commits or move refs with this git command (T-0336); inspect a merged tree with merge-tree and factory src")
	}
	i := 0
	for i < len(rest) && strings.HasPrefix(rest[i], "-") {
		opt := rest[i]
		if IsDynamic(opt, true) {
			return deny()
		}
		if in(GitValueOpts, opt) {
			if i+1 >= len(rest) || IsDynamic(rest[i+1], true) {
				return deny()
			}
			i += 2
		} else {
			i++
		}
	}
	if i >= len(rest) {
		return nil
	}
	sub := rest[i]
	if IsDynamic(sub, true) || strings.ContainsAny(sub, "*?[{") {
		return deny()
	}
	// Retain the pre-existing judge commit and judge/cleaner rebase contracts.
	// Subsequent public-text, shared-checkout and command-runner checks still apply.
	if sub == "commit" && a.Role == "judge" {
		return nil
	}
	if sub == "rebase" && (a.Role == "judge" || a.Role == "cleaner") {
		return nil
	}
	if in(refMoveCommands, sub) {
		return deny()
	}
	return nil
}

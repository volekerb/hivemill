package hm

import (
	"slices"
	"strings"
)

// The refresh slot (refreshHolder) also holds merges that need no refresh: a refreshed head is re-checked (CI, gate,
// judge) against the base it merged, and a merge under it could make it stale again. A merge that shares no file with
// the refreshing run, and changes no workflow file, cannot: behindOK, the same rule that let this run merge behind main,
// lets the refreshed head merge behind it too, without another refresh. Such a merge goes on beside the refresh
// (2026-12-10: 13 of 15 waiting PRs needed no refresh and waited behind one refresh's CI). Anything that shares a file,
// has an unknown file list on either side, or meets a strict base (stale_policy=strict, strict protection) still waits.

// firstShared is the merge train's rule as a reason: the first file both lists change, or "" when they share none. An
// empty list is unknown and shares everything.
func firstShared(a, b []string) (string, bool) {
	if len(a) == 0 || len(b) == 0 {
		return "", true
	}
	for _, f := range a {
		if slices.Contains(b, f) {
			return f, true
		}
	}
	return "", false
}

// besideRefresh is the hold of a run whose merge decision is merge while holder (a task) holds the refresh slot: "" when
// it may merge beside the refresh, else the hold text.
func (r *Runner) besideRefresh(run *Run, in MergeInput, holder string) string {
	wait := "hold: waiting for " + holder + " to merge (one refresh at a time per repo)"
	if strings.EqualFold(r.Store.FactoryCfg("stale_policy"), "strict") || len(in.Files) == 0 {
		return wait
	}
	for _, f := range in.Files {
		if strings.HasPrefix(f, ".github/workflows/") {
			return "hold: changes " + f + " while " + holder + "'s refresh is re-checked (one refresh at a time per repo)"
		}
	}
	h, err := r.Store.Run(holder)
	if err != nil || h == nil || h.Branch == "" || !strings.EqualFold(h.Repo, run.Repo) || h.Base != run.Base {
		return wait
	}
	files, ok := r.refreshFiles(run, h)
	if !ok {
		return wait
	}
	if f, shared := firstShared(in.Files, files); shared {
		if f == "" {
			return wait
		}
		return "hold: shares " + f + " with " + holder + "'s refresh (one refresh at a time per repo)"
	}
	// last: GitHub must take the holder's head behind this merge without a refresh
	if !r.protectionNotStrict(run.Repo, run.Base) {
		return wait
	}
	_ = r.Log.Emit("merge.beside_refresh", run, Event{Data: map[string]any{"holder": holder, "files": in.Files, "holder_files": files, "pr": run.PRURL}})
	return ""
}

// refreshFiles are the files the refreshing run's branch changes against its merge base with origin/<base>, read in
// this run's clone. Any git failure is unknown (false).
func (r *Runner) refreshFiles(run, holder *Run) ([]string, bool) {
	wt, g := run.coordWT(), r.Tools.Git
	if rc, _, _ := g(wt, "fetch", "-q", "origin", holder.Branch); rc != 0 {
		return nil, false
	}
	rc, head, _ := g(wt, "rev-parse", "refs/remotes/origin/"+holder.Branch)
	if head = strings.TrimSpace(head); rc != 0 || head == "" {
		return nil, false
	}
	rc, out, _ := g(wt, "diff", "--name-only", "--no-renames", "origin/"+run.Base+"..."+head)
	if rc != 0 || len(strings.Fields(out)) == 0 {
		return nil, false
	}
	return strings.Fields(out), true
}

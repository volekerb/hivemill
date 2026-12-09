package hm

import (
	"fmt"
	"strings"
)

// The boss's own decisions of the owner's second 2026-12-09 decision ("the boss decides these itself, alerting the
// owner, not asking"): finish-by-hand reservations, an equivalent-evidence amendment of a `manual:` criterion and new
// required checks. Each needs the boss's --reason (r.BossReason) and is recorded by bossDecision. Everything else these
// commands can do stays as it was: the owner's, or the boss's with the owner's words.

// IsBoss reports whether the command runs in the boss session.
func (r *Runner) IsBoss() bool { return r.isBoss() }

// bossOwnReason is the boss's --reason of a decision it takes on its own (ok false when the command does not run in
// the boss session); a boss command without one is refused.
func (r *Runner) bossOwnReason(what string) (reason string, boss bool, err error) {
	if !r.isBoss() {
		return "", false, nil
	}
	reason = strings.TrimSpace(ScrubSecrets(r.BossReason))
	if reason == "" {
		return "", true, fmt.Errorf("%w: %s from the boss is its own decision: give --reason 'WHY' (the owner is told it)", ErrRefused, what)
	}
	return reason, true, nil
}

// bossReserved records a boss reservation (reserve = the reservation's text) or, with reserve "", the end of one (was).
func (r *Runner) bossReserved(id, reason, reserve, was string) {
	if reserve != "" {
		r.bossDecision(nil, "task update --reserve", reason, fmt.Sprintf("boss reserved %s to be finished by hand (%s): %s", id, reserve, reason),
			map[string]any{"task": id, "reserve": reserve})
		return
	}
	r.bossDecision(nil, "task update --unreserve", reason, fmt.Sprintf("boss gave %s back to the factory (was reserved: %s): %s", id, was, reason),
		map[string]any{"task": id, "was": was})
}

// critChange is one criterion a boss amendment changes.
type critChange struct {
	ID       int
	Old, New string
}

// acceptanceFrame is what Criteria drops from acceptance text, with its form: the preamble before the first numbered
// item, or the lines that are not `- `/`* ` items. An amendment must leave it as it was, so nothing rides along unseen.
func acceptanceFrame(acceptance string) string {
	text := strings.TrimSpace(acceptance)
	if marks := itemMarks(text); len(marks) > 0 {
		return "numbered:" + strings.Join(strings.Fields(text[:marks[0][0]]), " ")
	}
	var rest []string
	items := 0
	for _, ln := range strings.Split(text, "\n") {
		ln = strings.TrimSpace(ln)
		if strings.HasPrefix(ln, "- ") || strings.HasPrefix(ln, "* ") {
			items++
			continue
		}
		rest = append(rest, strings.Join(strings.Fields(ln), " "))
	}
	if items == 0 {
		return "whole:"
	}
	return "items:" + strings.Join(rest, "\n")
}

// manualAmendment says why newAcc is not an equivalent-evidence amendment of oldAcc ("" = it is): the same criteria
// with the same numbers in the same order and the same text around them, where only `manual:` criteria change and stay
// `manual:`. It returns the changed criteria.
func manualAmendment(oldAcc, newAcc string) ([]critChange, string) {
	oc, nc := Criteria(oldAcc), Criteria(newAcc)
	if len(oc) != len(nc) {
		return nil, fmt.Sprintf("it has %d criteria, not %d: adding or removing a criterion is the owner's (a new criterion goes in a follow-up task)", len(nc), len(oc))
	}
	if acceptanceFrame(oldAcc) != acceptanceFrame(newAcc) {
		return nil, "it changes the text around the criteria: only the text of a manual: criterion may change"
	}
	var out []critChange
	for i := range oc {
		o, n := oc[i], nc[i]
		if o.ID != n.ID {
			return nil, fmt.Sprintf("criterion %d becomes %d: renumbering is the owner's", o.ID, n.ID)
		}
		if o.Text == n.Text {
			continue
		}
		if o.Kind != "manual" {
			return nil, fmt.Sprintf("criterion %d is %s:, not manual:: an automatic criterion is the owner's", o.ID, or(o.Kind, "without a proof"))
		}
		if n.Kind != "manual" {
			return nil, fmt.Sprintf("criterion %d would be %s:: an amended criterion stays manual:", o.ID, or(n.Kind, "without a proof"))
		}
		out = append(out, critChange{ID: o.ID, Old: o.Text, New: n.Text})
	}
	if len(out) == 0 {
		return nil, "it changes no manual: criterion"
	}
	return out, ""
}

// BossAmendAcceptance is the boss's `hivemill task update T --acceptance NEW --reason WHY` without the owner's words,
// on a task that has a run: an amendment of `manual:` criteria a headless session cannot produce, to accept equivalent
// evidence (manualAmendment). It is refused while a run works on the task; the boss then sends the run back (a retry
// with a note, or an answer to its hold with what to fix), so the gate reruns every criterion on the new head. The
// event records the old and the new text of each changed criterion.
func (r *Runner) BossAmendAcceptance(id, oldAcc, newAcc string) error {
	reason, boss, err := r.bossOwnReason("an acceptance amendment")
	if err != nil {
		return err
	}
	if !boss {
		return fmt.Errorf("%w: an acceptance amendment without the owner's words is the boss's own decision", ErrRefused)
	}
	l := r.lock(id, false)
	if l == nil {
		return fmt.Errorf("%w: %s is locked by another hivemill process; try again", ErrRefused, id)
	}
	defer l.Close()
	t, err := r.Store.Task(id)
	if err != nil {
		return err
	}
	if t.Acceptance != oldAcc {
		return fmt.Errorf("%w: %s: its acceptance changed meanwhile; read it again", ErrRefused, id)
	}
	run, err := r.Store.Run(id)
	if err != nil {
		return err
	}
	if run != nil && Active(run.State) {
		return fmt.Errorf("%w: %s has an active run (%s): amend its criteria once it is held or failed, then send it back", ErrRefused, id, run.State)
	}
	changes, why := manualAmendment(oldAcc, newAcc)
	if why != "" {
		return fmt.Errorf("%w: %s: the boss amends only manual: criteria on its own: %s; anything else needs the owner's words", ErrRefused, id, why)
	}
	s, err := r.sq()
	if err != nil {
		return err
	}
	if err := s.UpdateTask(id, map[string]any{"acceptance": newAcc}); err != nil {
		return err
	}
	var ids []string
	var crit []map[string]any
	for _, c := range changes {
		ids = append(ids, fmt.Sprint(c.ID))
		crit = append(crit, map[string]any{"id": c.ID, "old": c.Old, "new": c.New})
	}
	alert := fmt.Sprintf("boss amended manual criterion %s of %s to accept equivalent evidence: %s", strings.Join(ids, ", "), id, reason)
	r.bossDecision(run, "task update --acceptance", reason, alert, map[string]any{"task": id, "criteria": crit})
	return nil
}

// bossAddsChecks says why next is not an addition to the required checks old ("" = it is): every current check stays
// and at least one is new. repoFile reports a committed required-checks file, which a config list would replace.
func bossAddsChecks(old, next []string, repoFile bool, repoErr error) string {
	have := map[string]bool{}
	for _, c := range next {
		have[c] = true
	}
	for _, c := range old {
		if !have[c] {
			return fmt.Sprintf("it drops %q: removing or replacing a required check is the owner's", c)
		}
	}
	was := map[string]bool{}
	for _, c := range old {
		was[c] = true
	}
	added := false
	for _, c := range next {
		added = added || !was[c]
	}
	if !added {
		return "it adds no check"
	}
	if len(old) == 0 {
		switch {
		case repoErr != nil:
			return "cannot read the committed " + requiredChecksFile + ": " + repoErr.Error()
		case repoFile:
			return "the project has a committed " + requiredChecksFile + ", which a config list would replace: that is the owner's"
		}
	}
	return ""
}

// repoChecksFile reports whether the project's base branch has a committed required-checks file with checks.
func (r *Runner) repoChecksFile(project string) (bool, error) {
	s, err := r.sq()
	if err != nil {
		return false, err
	}
	ps, err := s.Projects()
	if err != nil {
		return false, err
	}
	for _, p := range ps {
		if p.ID != project {
			continue
		}
		base := or(p.Base, "main")
		rc, listed, errs := r.Tools.Git(p.RepoPath, "ls-tree", "--name-only", "origin/"+base, "--", requiredChecksFile)
		if rc != 0 {
			return false, fmt.Errorf("git ls-tree origin/%s: %s", base, firstLine(errs))
		}
		if strings.TrimSpace(listed) == "" {
			return false, nil
		}
		rc, text, errs := r.Tools.Git(p.RepoPath, "show", "origin/"+base+":"+requiredChecksFile)
		if rc != 0 {
			return false, fmt.Errorf("git show origin/%s: %s", base, firstLine(errs))
		}
		return len(parseRequiredChecks(text)) > 0, nil
	}
	return false, fmt.Errorf("no project %s", project)
}

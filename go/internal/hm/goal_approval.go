package hm

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// A standing approval is the owner's one approval of a planned chain of T3 tasks (owner 2026-12-07: "I don't want to
// merge any prs manually"). The owner stays the decider: they approve the chain once instead of each PR.
//
// It is an owner answer to a question filed for the goal (`hivemill ask add --goal G-NNN ...`) that starts with
//
//	standing approval G-NNN T-1,T-2
//
// It is stored as that answered question: who recorded it (the owner, or the boss with the owner's quoted words), when,
// the owner's words verbatim, the goal and the task list. An answered question is never answered again, so nobody can
// widen or renew it afterwards; a wider chain is a new owner answer. Only an answer recorded as the owner's counts: the
// owner's own (`ask answer`, the obs console), or the boss's with --owner-words under the rules of a T3 hard limit
// answer (the quoted words approve) and the quote names the goal. A planner or boss answer of its own is never one.
//
// At a T3 tier hold of a listed task it stands in for the owner's per-PR approval only when the judge said MERGE on the
// current head and every file of the PR's own diff (against its merge base) is on the task spec's FILES: line. It never
// covers a judge HOLD or REJECT, a T3 hard limit, a release (release build N stays its own owner answer), or a task that
// is not listed. Each use is a run.approved event that names the approval and the owner's words, and an owner alert.
type StandingApproval struct {
	Ask        int64    // the answered question that holds it
	Goal       string   // G-NNN
	Tasks      []string // T-NNNN, upper case
	OwnerWords string   // the owner's words verbatim
	By         string   // "owner" or "owner (via boss)"
	At         string   // when it was answered (RFC 3339)
}

// standingRe is the whole answer: nothing may follow the task list but a full stop, so an answer that goes on to take
// part of it back is not one.
var standingRe = regexp.MustCompile(`(?i)^\s*standing approval\s+(G-\d+)\s*:?\s+(T-\d+(?:\s*,\s*T-\d+)*)\s*\.?\s*$`)

// standingNoRe finds owner words that refuse or defer: they never approve a chain, whatever else they say.
var standingNoRe = regexp.MustCompile(`(?i)\b(not|no|never|don'?t|do not|won'?t|wait|hold|stop|revoke[sd]?|cancel(?:led)?)\b|n't\b`)

// ParseStandingApproval reads a standing approval from an answered question, ok false when it holds none.
func ParseStandingApproval(a Ask) (StandingApproval, bool) {
	if a.Status != "answered" || a.AnsweredBy != "owner" {
		return StandingApproval{}, false // the planner and the boss cannot create one alone
	}
	words, body, viaBoss := splitViaBoss(a.Answer)
	m := standingRe.FindStringSubmatch(body)
	if m == nil {
		return StandingApproval{}, false
	}
	goal := strings.ToUpper(m[1])
	if !strings.EqualFold(strings.TrimSpace(a.Goal), goal) {
		return StandingApproval{}, false // the question is filed for the goal it approves
	}
	sa := StandingApproval{Ask: a.ID, Goal: goal, OwnerWords: strings.TrimSpace(a.Answer), By: "owner", At: a.Answered}
	for _, id := range strings.Split(m[2], ",") {
		if id = strings.ToUpper(strings.TrimSpace(id)); !slices.Contains(sa.Tasks, id) {
			sa.Tasks = append(sa.Tasks, id)
		}
	}
	if viaBoss {
		// a T3 hard-limit answer's rule (viaBossUnapproved), the owner's own words name the goal and every listed task,
		// and they neither refuse nor defer: the boss never adds a task the owner did not name
		if !ownerWordsApprove(words) || standingNoRe.MatchString(words) || !wordRe(goal).MatchString(words) {
			return StandingApproval{}, false
		}
		for _, id := range sa.Tasks {
			if !wordRe(id).MatchString(words) {
				return StandingApproval{}, false
			}
		}
		sa.OwnerWords, sa.By = words, "owner (via boss)"
	}
	return sa, true
}

func wordRe(id string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(id) + `\b`)
}

// StandingApprovals lists the standing approvals on record for goal, oldest first.
func (s *SQLite) StandingApprovals(goal string) ([]StandingApproval, error) {
	asks, err := s.Asks("answered")
	if err != nil {
		return nil, err
	}
	var out []StandingApproval
	for _, a := range asks {
		if sa, ok := ParseStandingApproval(a); ok && strings.EqualFold(sa.Goal, goal) {
			out = append(out, sa)
		}
	}
	return out, nil
}

// standingCovers returns the standing approval that lets a judged T3 head of run merge, with files the PR's own diff
// against its merge base: the task is a listed coding task of the approval's goal and every file is on its FILES: line.
// why says what is missing when none does ("" when no approval names the task at all).
func (r *Runner) standingCovers(run *Run, files []string) (sa *StandingApproval, why string) {
	s, err := r.sq()
	if err != nil {
		return nil, ""
	}
	t, err := r.Store.Task(run.Task)
	if err != nil || t == nil || t.Kind == KindRelease || t.Goal == "" {
		return nil, "" // a release is never covered: release build N is its own owner answer
	}
	list, err := s.StandingApprovals(t.Goal)
	if err != nil {
		return nil, ""
	}
	var named *StandingApproval
	for i := range list {
		if slices.Contains(list[i].Tasks, strings.ToUpper(t.ID)) {
			named = &list[i]
		}
	}
	if named == nil {
		return nil, ""
	}
	if changed := s.Meta(specChangedKey(t.ID)); changed != "" && !specBefore(changed, named.At) {
		return nil, "the task spec changed after standing approval #" + fmt.Sprint(named.Ask) + ": its FILES: line is not the one the owner approved"
	}
	sc := DeclaredScope(t)
	switch {
	case len(sc.Files) == 0:
		return nil, "the task spec has no FILES: line"
	case len(sc.Bad) > 0:
		return nil, "the task scope cannot be read: " + strings.Join(sc.Bad, "; ")
	case len(files) == 0:
		return nil, "the PR's own diff cannot be read"
	}
	if out := sc.OutOfScope(files); len(out) > 0 {
		return nil, "outside the task's FILES: " + strings.Join(out, ", ")
	}
	return named, ""
}

// specBefore reports whether the spec change at changed came strictly before the approval answered at at (unreadable
// times never do).
func specBefore(changed, at string) bool {
	c, err1 := time.Parse(time.RFC3339, changed)
	a, err2 := time.Parse(time.RFC3339, at)
	return err1 == nil && err2 == nil && c.Before(a)
}

// ownFiles lists the files of the PR's own diff at head against its merge base with origin/<base>.
func (r *Runner) ownFiles(run *Run, head string) []string {
	// a held run's clone is not refreshed by gatherMerge: a stale base would put main's own changes in the PR's diff
	base := or(run.Base, "main")
	r.Tools.Git(run.coordWT(), "fetch", "-q", "origin", base, run.Branch)
	rc, out, _ := r.Tools.Git(run.coordWT(), "diff", "--name-only", "--no-renames", "origin/"+base+"..."+head)
	if rc != 0 {
		return nil
	}
	return strings.Fields(out)
}

// useStanding records a standing approval's use at head: the tier approval of that head, a run.approved event naming
// the approval and the owner's words, and an owner alert. It lifts the tier hold only; the T3 hard limits still apply.
func (r *Runner) useStanding(run *Run, head string, sa *StandingApproval) {
	run.TierApproved = head
	why := fmt.Sprintf("tier hold approved by standing approval #%d for %s (%s, %s): %q", sa.Ask, sa.Goal, sa.By, sa.At, sa.OwnerWords)
	_ = r.Store.Event(r.actor(), "task", run.Task, "run-approved", why)
	_ = r.Log.Emit("run.approved", run, Event{Data: map[string]any{"head": head, "pr": run.PRURL, "standing": sa.Ask,
		"goal": sa.Goal, "owner_words": sa.OwnerWords, "by": sa.By}})
	// the tier hold only: the T3 hard limits and every other merge gate still run after this, and a hold they make
	// alerts the owner on its own, so the alert does not say the PR merged
	r.ownerAlert("hivemill-standing-approval", fmt.Sprintf("%s: your standing approval #%d for %s (%q) lifts its tier hold at %.12s (judge MERGE, diff inside FILES); it merges unless a T3 hard limit or another gate holds it. PR %s",
		run.Task, sa.Ask, sa.Goal, sa.OwnerWords, head, or(run.PRURL, "-")))
}

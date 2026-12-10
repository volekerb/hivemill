package hm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"text/tabwriter"
	"time"
)

// `hivemill branches prune` deletes the branches that `branches audit` calls DELETABLE and nothing else. It is a dry
// run unless --apply is given, and --apply is for the owner and the coordinator only. Safety design: docs/clean-remote-branch.md.

const (
	pruneDelete  = "delete"
	pruneKeep    = "keep"
	pruneOwner   = "owner"
	pruneDeleted = "deleted"
	pruneRefused = "refused"
)

// PruneOptions: Remote and Local pick the places to prune; both false means both.
type PruneOptions struct {
	Project  string
	Apply    bool
	Remote   bool
	Branches bool // the local branches (--local)
}

// PruneRow is what prune does, or did, to one branch in one place.
type PruneRow struct {
	Project  string `json:"project"`
	Name     string `json:"name"`
	Location string `json:"location"`
	Head     string `json:"head"`
	Action   string `json:"action"` // delete (dry run) | deleted | refused | keep | owner
	Reason   string `json:"reason"`
}

type PruneReport struct {
	Apply  bool           `json:"apply"`
	Rows   []PruneRow     `json:"rows"`
	Before map[string]int `json:"before"`
	After  map[string]int `json:"after"`
}

// ErrPruneOwnerOnly is why a session that is not the owner or the coordinator may not apply.
var ErrPruneOwnerOnly = errors.New("--apply is for the owner or the coordinator")

var pruneName = regexp.MustCompile(`^[A-Za-z0-9._/@+-]+$`)

// mayPrune reports whether the actor may run prune --apply: the owner and the coordinator (director, boss). A task,
// planner or any other session, and any actor the factory does not know, may not.
func (r *Runner) mayPrune() bool {
	actor := r.actor()
	if actor == "owner" {
		return true
	}
	sq, err := r.sq()
	if err != nil {
		return false
	}
	switch sq.AgentRole(actor) {
	case "director", "boss":
		return true
	}
	return false
}

// BranchesPrune audits, then deletes (with Apply) the DELETABLE branches, re-checking each at delete time.
func (r *Runner) BranchesPrune(ctx context.Context, o PruneOptions, now time.Time) (*PruneReport, error) {
	if o.Apply && !r.mayPrune() {
		return nil, fmt.Errorf("%w, not %s", ErrPruneOwnerOnly, r.actor())
	}
	if !o.Remote && !o.Branches {
		o.Remote, o.Branches = true, true
	}
	audit, err := r.BranchesAudit(ctx, o.Project, now)
	if err != nil {
		return nil, err
	}
	rep := &PruneReport{Apply: o.Apply, Rows: []PruneRow{}, Before: audit.Locations, After: audit.Locations}
	plan := map[int]BranchRow{} // index in rep.Rows -> the audited row
	for _, row := range audit.Rows {
		pr := PruneRow{Project: row.Project, Name: row.Name, Location: row.Location, Head: row.Head, Reason: row.Reason}
		switch {
		case row.Class == BranchOwner:
			pr.Action = pruneOwner
		case row.Class == BranchDeletable && row.Location == atWorktree:
			pr.Action, pr.Reason = pruneKeep, "a worktree stays with hivemill clean: "+row.Reason
		case row.Class == BranchDeletable && ((row.Location == atRemote && !o.Remote) || (row.Location == atLocal && !o.Branches)):
			pr.Action, pr.Reason = pruneKeep, "not in the places chosen: "+row.Reason
		case row.Class == BranchDeletable:
			pr.Action = pruneDelete
			plan[len(rep.Rows)] = row
		default:
			pr.Action = pruneKeep
		}
		rep.Rows = append(rep.Rows, pr)
	}
	if !o.Apply || len(plan) == 0 {
		return rep, nil
	}

	// the second look, right before the first delete: what was DELETABLE must still be, at the same head
	fresh, err := r.BranchesAudit(ctx, o.Project, time.Now())
	if err != nil {
		return nil, fmt.Errorf("re-check: %w", err)
	}
	still := map[string]BranchRow{}
	for _, row := range fresh.Rows {
		still[row.Project+"\x00"+row.Location+"\x00"+row.Name] = row
	}
	sq, err := r.sq()
	if err != nil {
		return nil, err
	}
	projects, err := sq.Projects()
	if err != nil {
		return nil, err
	}
	byID := map[string]Project{}
	for _, p := range projects {
		byID[p.ID] = p
	}
	defaults := map[string]string{} // repository -> default branch of origin
	for i := range rep.Rows {
		row, ok := plan[i]
		if !ok {
			continue
		}
		pr := &rep.Rows[i]
		reason := ""
		p, known := byID[row.Project]
		cur := still[row.Project+"\x00"+row.Location+"\x00"+row.Name]
		switch {
		case !known:
			reason = "project " + row.Project + " is gone"
		case cur.Class != BranchDeletable || cur.Head != row.Head:
			reason = fmt.Sprintf("changed since the audit: %q %s at %s", cur.Class, cur.Reason, abbrev(cur.Head))
		default:
			def, ok := defaults[p.RepoPath]
			if !ok {
				var derr error
				if def, derr = r.originDefault(p.RepoPath); derr != nil {
					reason = derr.Error()
				}
				defaults[p.RepoPath] = def
			}
			if reason == "" && def == "" {
				reason = "origin's default branch is unknown"
			}
			if reason == "" && row.Location == atRemote {
				reason = r.pruneRemote(p, row, def)
			} else if reason == "" {
				reason = r.pruneLocal(p, row, def)
			}
		}
		action, detail := "branch-deleted", map[string]any{"name": row.Name, "location": row.Location, "head": row.Head,
			"pr": row.PR, "pr_state": row.PRState, "why": row.Reason}
		if reason == "" {
			pr.Action = pruneDeleted
		} else {
			pr.Action, pr.Reason = pruneRefused, reason
			action, detail = "branch-delete-refused", map[string]any{"name": row.Name, "location": row.Location, "head": row.Head, "reason": reason}
		}
		if err := r.Store.Event(r.actor(), "branch", row.Name, action, detail); err != nil {
			pr.Reason = strings.TrimSpace(pr.Reason + " (event not recorded: " + err.Error() + ")")
		}
	}
	if after, err := r.BranchesAudit(ctx, o.Project, time.Now()); err == nil {
		rep.After = after.Locations
	} else {
		rep.After = nil // unknown: not the same as unchanged
	}
	return rep, nil
}

func (r *Runner) originDefault(repo string) (string, error) {
	rc, out, errs := r.Tools.Git(repo, "ls-remote", "--symref", "origin", "HEAD")
	if rc != 0 {
		return "", fmt.Errorf("git ls-remote: %s", firstLine(errs))
	}
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) == 3 && f[0] == "ref:" {
			return strings.TrimPrefix(f[1], "refs/heads/"), nil
		}
	}
	return "", errors.New("origin has no default branch")
}

// pruneRemote deletes one remote branch with the head pinned by a lease; it returns why it did not, or "".
func (r *Runner) pruneRemote(p Project, row BranchRow, def string) string {
	name, head := row.Name, row.Head
	if name == "" || !pruneName.MatchString(name) || strings.HasPrefix(name, "-") || strings.Contains(name, "..") ||
		name == "main" || name == def || name == p.Base {
		return "not a branch prune may delete: " + name
	}
	if rc, _, _ := r.Tools.Git(p.RepoPath, "check-ref-format", "refs/heads/"+name); rc != 0 {
		return "not a valid branch name"
	}
	rc, out, errs := r.Tools.Git(p.RepoPath, "ls-remote", "origin", "refs/heads/"+name)
	if rc != 0 {
		return "git ls-remote: " + firstLine(errs)
	}
	if f := strings.Fields(out); len(f) != 2 || f[0] != head || f[1] != "refs/heads/"+name {
		return fmt.Sprintf("origin head is not the audited head %s", abbrev(head))
	}
	// a PR is the proof unless the branch has no unique commits: its pull ref must still hold the head
	if row.PR != 0 && row.Unique != 0 {
		ref := fmt.Sprintf("refs/pull/%d/head", row.PR)
		rc, out, errs := r.Tools.Git(p.RepoPath, "ls-remote", "origin", ref)
		if rc != 0 {
			return "git ls-remote: " + firstLine(errs)
		}
		if f := strings.Fields(out); len(f) != 2 || f[0] != head {
			return ref + " is not the audited head, so the content would not stay recoverable"
		}
	}
	rc, out, errs = r.Tools.Git(p.RepoPath, "push", "--porcelain",
		"--force-with-lease=refs/heads/"+name+":"+head, "origin", ":refs/heads/"+name)
	if rc != 0 || !strings.Contains(out, "[deleted]") {
		return "push failed: " + firstLine(errs+"\n"+out)
	}
	return ""
}

// pruneLocal deletes one local branch that no worktree has checked out.
func (r *Runner) pruneLocal(p Project, row BranchRow, def string) string {
	name := row.Name
	if name == "" || !pruneName.MatchString(name) || strings.HasPrefix(name, "-") || name == "main" || name == def || name == p.Base {
		return "not a branch prune may delete: " + name
	}
	// a PR is the proof unless the branch has no unique commits: its pull ref must still hold the commits
	if row.PR != 0 && row.Unique != 0 {
		ref := fmt.Sprintf("refs/pull/%d/head", row.PR)
		rc, out, errs := r.Tools.Git(p.RepoPath, "ls-remote", "origin", ref)
		if rc != 0 {
			return "git ls-remote: " + firstLine(errs)
		}
		if f := strings.Fields(out); len(f) != 2 || f[0] != row.Head {
			return ref + " is not the audited head, so the content would not stay recoverable"
		}
	}
	rc, out, errs := r.Tools.Git(p.RepoPath, "worktree", "list", "--porcelain")
	if rc != 0 {
		return "git worktree list: " + firstLine(errs)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "branch refs/heads/"+name {
			return "a worktree has it checked out"
		}
	}
	rc, out, errs = r.Tools.Git(p.RepoPath, "rev-parse", "--verify", "-q", "refs/heads/"+name)
	if rc != 0 || strings.TrimSpace(out) != row.Head {
		return fmt.Sprintf("the local head is not the audited head %s", abbrev(row.Head))
	}
	if rc, _, errs = r.Tools.Git(p.RepoPath, "branch", "-D", name); rc != 0 {
		return "git branch -D: " + firstLine(errs)
	}
	return ""
}

// Print writes what prune would do or did, the OWNER list and the counts.
func (p *PruneReport) Print(w io.Writer) {
	if !p.Apply {
		fmt.Fprintln(w, "dry run: nothing is changed, run with --apply (owner only) to delete")
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "PROJECT\tNAME\tLOCATION\tHEAD\tACTION\tREASON")
	counts := map[string]int{}
	for _, row := range p.Rows {
		counts[row.Action]++
		if row.Action == pruneOwner {
			continue
		}
		action := row.Action
		if action == pruneDelete {
			action = "would delete"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%.9s\t%s\t%s\n", row.Project, row.Name, row.Location, row.Head, action, firstLine(row.Reason))
	}
	_ = tw.Flush()
	fmt.Fprintf(w, "delete %d, deleted %d, refused %d, keep %d, owner %d\n", counts[pruneDelete], counts[pruneDeleted],
		counts[pruneRefused], counts[pruneKeep], counts[pruneOwner])
	fmt.Fprintf(w, "before: %d remote branches, %d local branches, %d worktrees\n", p.Before[atRemote], p.Before[atLocal], p.Before[atWorktree])
	if p.After == nil {
		fmt.Fprintln(w, "after:  unknown (the final audit failed)")
	} else {
		fmt.Fprintf(w, "after:  %d remote branches, %d local branches, %d worktrees\n", p.After[atRemote], p.After[atLocal], p.After[atWorktree])
	}
	fmt.Fprintln(w, "OWNER list (unmerged commits and no PR for this head; never deleted by prune):")
	n := 0
	for _, row := range p.Rows {
		if row.Action == pruneOwner {
			n++
			fmt.Fprintf(w, "  %s %s %.9s: %s\n", row.Location, row.Name, row.Head, firstLine(row.Reason))
		}
	}
	if n == 0 {
		fmt.Fprintln(w, "  (none)")
	}
}

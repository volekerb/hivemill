package hm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"factory/go/internal/gitx"
)

// `hivemill branches audit` reports every branch and worktree of a project repository with its PR state and why it
// must stay or may go. It reads only: no push, no delete, no prune and no ref is written. Its one write is the objects
// of origin heads the repository does not have yet, which are needed to compare them with the base branch.

const (
	BranchKeep      = "KEEP"
	BranchDeletable = "DELETABLE"
	BranchOwner     = "OWNER"

	atRemote   = "remote"
	atLocal    = "local"
	atWorktree = "worktree"

	auditPRLimit = 100000
)

// BranchRow is one branch in one place. Unique is the number of commits whose patch is not on the base branch,
// -1 when it could not be counted.
type BranchRow struct {
	Project  string `json:"project"`
	Name     string `json:"name"` // "" for a detached worktree
	Location string `json:"location"`
	Path     string `json:"path,omitempty"` // the worktree
	Head     string `json:"head"`
	PR       int    `json:"pr,omitempty"`
	PRState  string `json:"pr_state,omitempty"`
	Unique   int    `json:"unique"`
	Class    string `json:"class"`
	Reason   string `json:"reason"`
}

type BranchAudit struct {
	Rows      []BranchRow    `json:"rows"`
	Classes   map[string]int `json:"classes"`
	Locations map[string]int `json:"locations"`
}

type auditPR struct {
	Number            int    `json:"number"`
	State             string `json:"state"`
	HeadRefName       string `json:"headRefName"`
	HeadRefOid        string `json:"headRefOid"`
	IsCrossRepository bool   `json:"isCrossRepository"`
}

// BranchesAudit audits the repository of project, or of every project that has one when project is "". Anything that
// cannot be listed (origin, the PRs, the runs) fails the audit: a partial list would call live work deletable.
func (r *Runner) BranchesAudit(ctx context.Context, project string, now time.Time) (*BranchAudit, error) {
	sq, err := r.sq()
	if err != nil {
		return nil, err
	}
	all, err := sq.Projects()
	if err != nil {
		return nil, err
	}
	var projects []Project
	for _, p := range all {
		if project != "" && p.ID != project {
			continue
		}
		if p.RepoPath == "" || p.GHRepo == "" {
			if project != "" {
				return nil, fmt.Errorf("project %s has no repository path or GitHub repository", p.ID)
			}
			continue
		}
		projects = append(projects, p)
	}
	if len(projects) == 0 {
		if project != "" {
			return nil, fmt.Errorf("no project %s", project)
		}
		return nil, errors.New("no project has a repository to audit")
	}
	// clean's own decision, as a dry run: it removes and records nothing
	clean := &CleanReport{DryRun: true}
	if err := r.cleanWorktreeDirs(ctx, clean, now); err != nil {
		return nil, fmt.Errorf("worktrees: %w", err)
	}
	out := &BranchAudit{Rows: []BranchRow{}, Classes: map[string]int{BranchKeep: 0, BranchDeletable: 0, BranchOwner: 0},
		Locations: map[string]int{atRemote: 0, atLocal: 0, atWorktree: 0}}
	for _, p := range projects {
		rows, err := r.auditProject(ctx, sq, p, clean)
		if err != nil {
			return nil, fmt.Errorf("project %s: %w", p.ID, err)
		}
		for _, row := range rows {
			out.Classes[row.Class]++
			out.Locations[row.Location]++
		}
		out.Rows = append(out.Rows, rows...)
	}
	return out, nil
}

func (r *Runner) auditProject(ctx context.Context, sq *SQLite, p Project, clean *CleanReport) ([]BranchRow, error) {
	git := func(args ...string) (string, error) {
		rc, out, errs := r.Tools.Git(p.RepoPath, args...)
		if rc != 0 {
			return "", fmt.Errorf("git %s: %s", args[0], firstLine(errs))
		}
		return out, nil
	}

	// origin
	out, err := git("ls-remote", "--heads", "origin")
	if err != nil {
		return nil, err
	}
	var rows []BranchRow
	remote := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			name := strings.TrimPrefix(f[1], "refs/heads/")
			remote[name] = f[0]
			rows = append(rows, BranchRow{Name: name, Location: atRemote, Head: f[0]})
		}
	}
	keepName := map[string]string{"main": "main branch"}
	if out, err = git("ls-remote", "--symref", "origin", "HEAD"); err != nil {
		return nil, err
	}
	base := p.Base
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) == 3 && f[0] == "ref:" {
			def := strings.TrimPrefix(f[1], "refs/heads/")
			keepName[def] = "default branch"
			if base == "" {
				base = def
			}
		}
	}
	keepName[base] = "base branch"
	baseHead := remote[base]
	if baseHead == "" {
		return nil, fmt.Errorf("origin has no base branch %q", base)
	}
	if err := r.fetchHeads(p.RepoPath, remote); err != nil {
		return nil, err
	}

	// local branches
	if out, err = git("for-each-ref", "--format=%(objectname) %(refname)", "refs/heads"); err != nil {
		return nil, err
	}
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			rows = append(rows, BranchRow{Name: strings.TrimPrefix(f[1], "refs/heads/"), Location: atLocal, Head: f[0]})
		}
	}

	wts, keepPath, err := r.auditWorktrees(sq, p, clean, keepName)
	if err != nil {
		return nil, err
	}
	rows = append(rows, wts...)

	prs, err := r.auditPRs(p.GHRepo)
	if err != nil {
		return nil, err
	}
	if err := r.auditTaskKeeps(sq, p, keepName); err != nil {
		return nil, err
	}

	cmp := &mainCompare{r: r, base: baseHead, counted: map[string]int{}}
	for i := range rows {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		row := &rows[i]
		row.Project = p.ID
		dir := p.RepoPath
		if row.Location == atWorktree { // a clone's own commits are only in the clone
			if _, err := os.Stat(row.Path); err == nil {
				dir = row.Path
			}
		}
		var uerr error
		row.Unique, uerr = cmp.unique(dir, row.Head)
		classify(row, prs[row.Name], keepName[row.Name], keepPath[row.Path], uerr)
	}
	slices.SortStableFunc(rows, func(a, b BranchRow) int { return strings.Compare(a.Name, b.Name) })
	return rows, nil
}

// classify fills the PR, class and reason of one row. prs are the same-repository PRs of the branch name.
func classify(row *BranchRow, prs []auditPR, keptName, keptPath string, uerr error) {
	var shown, open, ended *auditPR
	for i := range prs {
		pr := &prs[i]
		if shown == nil || pr.Number > shown.Number {
			shown = pr
		}
		if pr.State == "OPEN" && (open == nil || pr.Number > open.Number) {
			open = pr
		}
		if (pr.State == "MERGED" || pr.State == "CLOSED") && pr.HeadRefOid == row.Head &&
			(ended == nil || pr.Number > ended.Number) {
			ended = pr
		}
	}
	if open != nil {
		shown = open
	} else if ended != nil {
		shown = ended
	}
	if shown != nil {
		row.PR, row.PRState = shown.Number, shown.State
	}
	switch {
	case keptName != "":
		row.Class, row.Reason = BranchKeep, keptName
	case open != nil:
		row.Class, row.Reason = BranchKeep, fmt.Sprintf("open PR #%d", open.Number)
	case keptPath != "":
		row.Class, row.Reason = BranchKeep, keptPath
	case ended != nil:
		row.Class, row.Reason = BranchDeletable, fmt.Sprintf("PR #%d %s at this head", ended.Number, strings.ToLower(ended.State))
	case uerr != nil:
		row.Class, row.Reason = BranchOwner, "cannot compare with the base branch: "+uerr.Error()
	case row.Unique == 0:
		row.Class, row.Reason = BranchDeletable, "no unique commits vs the base branch"
	case shown != nil:
		row.Class, row.Reason = BranchOwner, fmt.Sprintf("unique commits and the head is not the head of PR #%d", shown.Number)
	default:
		row.Class, row.Reason = BranchOwner, "unique commits and no PR"
	}
}

// fetchHeads brings in the objects of the origin heads that the repository does not have, without writing any ref:
// the empty refmap stops the update of the tracking refs.
func (r *Runner) fetchHeads(repo string, heads map[string]string) error {
	var missing []string
	for name, sha := range heads {
		if rc, _, _ := r.Tools.Git(repo, "cat-file", "-e", sha+"^{commit}"); rc != 0 {
			missing = append(missing, "refs/heads/"+name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	slices.Sort(missing)
	args := []string{"fetch", "--quiet", "--no-tags", "--no-prune", "--no-write-fetch-head", "--no-auto-maintenance",
		"--no-recurse-submodules", "--refmap=", "origin"}
	if rc, _, errs := r.Tools.Git(repo, append(args, missing...)...); rc != 0 {
		return fmt.Errorf("git fetch: %s", firstLine(errs))
	}
	return nil
}

// auditWorktrees lists the repository's worktrees and the runner's clones of the project's tasks. A worktree that
// clean keeps, or never removes because it is not its own, keeps its branch (keepName) or itself (the returned map).
func (r *Runner) auditWorktrees(sq *SQLite, p Project, clean *CleanReport, keepName map[string]string) ([]BranchRow, map[string]string, error) {
	real := func(path string) string {
		if got, err := filepath.EvalSymlinks(path); err == nil {
			return got
		}
		return path
	}
	var rows []BranchRow
	keepPath := map[string]string{}
	seen := map[string]bool{}
	keep := func(row BranchRow, why string) {
		keepPath[row.Path] = why
		if row.Name != "" && keepName[row.Name] == "" {
			keepName[row.Name] = why
		}
	}

	tasks, err := sq.Tasks("", "")
	if err != nil {
		return nil, nil, err
	}
	byID := map[string]*Task{}
	for i := range tasks {
		byID[tasks[i].ID] = &tasks[i]
	}
	kept := map[string]string{}
	for _, it := range clean.Kept {
		kept[it.Path] = it.Reason
	}
	managed := map[string]bool{}
	for _, it := range clean.Removed {
		managed[it.Path] = true
	}
	dirs := slices.Clone(clean.Removed)
	dirs = append(dirs, clean.Kept...)
	for _, it := range dirs {
		m := worktreeName.FindStringSubmatch(filepath.Base(it.Path))
		if m == nil {
			continue
		}
		t := byID[m[2]]
		if t != nil && t.Project != p.ID {
			continue
		}
		row := BranchRow{Location: atWorktree, Path: it.Path}
		if rc, head, _ := r.Tools.Git(it.Path, "rev-parse", "--verify", "-q", "HEAD"); rc == 0 {
			row.Head = head
		}
		if rc, name, _ := r.Tools.Git(it.Path, "symbolic-ref", "-q", "--short", "HEAD"); rc == 0 {
			row.Name = name
		}
		if why, ok := kept[it.Path]; ok {
			why = "hivemill clean keeps worktree " + m[0] + ": " + why
			keep(row, why)
			if t != nil && keepName[taskBranch(t)] == "" {
				keepName[taskBranch(t)] = why
			}
		}
		seen[it.Path] = true
		rows = append(rows, row)
	}

	rc, out, errs := r.Tools.Git(p.RepoPath, "worktree", "list", "--porcelain")
	if rc != 0 {
		return nil, nil, fmt.Errorf("git worktree list: %s", firstLine(errs))
	}
	for _, block := range strings.Split(out, "\n\n") {
		row := BranchRow{Location: atWorktree}
		bare := false
		for _, line := range strings.Split(block, "\n") {
			key, val, _ := strings.Cut(line, " ")
			switch key {
			case "worktree":
				row.Path = val
			case "HEAD":
				row.Head = val
			case "branch":
				row.Name = strings.TrimPrefix(val, "refs/heads/")
			case "bare":
				bare = true
			}
		}
		if row.Path == "" || bare || seen[real(row.Path)] {
			continue
		}
		if !managed[real(row.Path)] {
			keep(row, "worktree "+filepath.Base(row.Path)+" is not one hivemill clean removes")
		}
		rows = append(rows, row)
	}
	return rows, keepPath, nil
}

// auditTaskKeeps keeps the branches of reserved tasks and of tasks whose run is not over. These reasons replace a
// worktree's: they say more.
func (r *Runner) auditTaskKeeps(sq *SQLite, p Project, keepName map[string]string) error {
	tasks, err := sq.Tasks("", "")
	if err != nil {
		return err
	}
	runs, err := sq.Runs()
	if err != nil {
		return err
	}
	open, err := sq.OpenRuns()
	if err != nil {
		return err
	}
	branches := map[string][]string{}
	for _, run := range runs {
		branches[run.Task] = append(branches[run.Task], run.Branch)
	}
	state := map[string]string{}
	for _, run := range open {
		state[run.Task] = run.State
	}
	for i := range tasks {
		t := &tasks[i]
		if t.Project != p.ID && t.GHRepo != p.GHRepo {
			continue
		}
		var why string
		if s := state[t.ID]; s != "" {
			why = "task " + t.ID + " has a run that is not over (" + s + ")"
		} else if held := r.reservedWork(t.ID); held != "" {
			why = "task " + t.ID + ": " + firstLine(held)
		} else {
			continue
		}
		for _, b := range append(branches[t.ID], taskBranch(t), "factory/"+strings.ToLower(t.ID)) {
			if b != "" && b != p.Base && b != "main" {
				keepName[b] = why
			}
		}
	}
	return nil
}

// auditPRs is one list of every PR of repo, by head branch. PRs from forks are not about this repository's branches.
func (r *Runner) auditPRs(repo string) (map[string][]auditPR, error) {
	rc, out, errs := r.Tools.GH("", "pr", "list", "--repo", repo, "--state", "all",
		"--json", "number,state,headRefName,headRefOid,isCrossRepository", "--limit", strconv.Itoa(auditPRLimit))
	if rc != 0 {
		return nil, fmt.Errorf("gh pr list: %s", firstLine(errs))
	}
	var list []auditPR
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return nil, fmt.Errorf("gh pr list: %w", err)
	}
	if len(list) >= auditPRLimit {
		return nil, fmt.Errorf("gh pr list: more than %d PRs, the list is not complete", auditPRLimit-1)
	}
	byHead := map[string][]auditPR{}
	for _, pr := range list {
		if !pr.IsCrossRepository {
			byHead[pr.HeadRefName] = append(byHead[pr.HeadRefName], pr)
		}
	}
	return byHead, nil
}

// mainCompare counts the commits of a head whose patch is not on the base branch. PRs are squash-merged, so beside each
// commit's patch-id the patch of the whole branch is looked up too.
type mainCompare struct {
	r       *Runner
	base    string
	counted map[string]int
	onBase  map[string][]string // patch-id -> the base commits with that patch
}

var diffArgs = []string{"--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", "--full-index"}

func (c *mainCompare) git(dir string, args ...string) (string, error) {
	rc, out, errs := c.r.Tools.Git(dir, args...)
	if rc != 0 {
		return "", fmt.Errorf("git %s: %s", args[0], firstLine(errs))
	}
	return out, nil
}

// patchIDs maps each commit of a `log -p` text (a plain diff counts as one commit) to its patch-id.
func (c *mainCompare) patchIDs(dir, patch string) (map[string]string, error) {
	ids := map[string]string{}
	if patch == "" {
		return ids, nil
	}
	o := gitOptions(c.r.Env)
	o.Input = patch + "\n"
	rc, out, errs := gitx.RC(dir, o, "patch-id", "--stable")
	if rc != 0 {
		return nil, fmt.Errorf("git patch-id: %s", firstLine(errs))
	}
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			ids[f[1]] = f[0]
		}
	}
	return ids, nil
}

func (c *mainCompare) log(dir, revs string) (map[string]string, error) {
	args := append([]string{"log", "-p", "--no-merges", "--no-show-signature", "--format=commit %H"}, diffArgs...)
	out, err := c.git(dir, append(args, revs, "--")...)
	if err != nil {
		return nil, err
	}
	return c.patchIDs(dir, out)
}

func (c *mainCompare) unique(dir, head string) (int, error) {
	if n, ok := c.counted[head]; ok {
		return n, nil
	}
	n, err := c.count(dir, head)
	if err != nil {
		return -1, err
	}
	c.counted[head] = n
	return n, nil
}

func (c *mainCompare) count(dir, head string) (int, error) {
	if head == "" {
		return 0, errors.New("no head commit")
	}
	ahead, err := c.git(dir, "rev-list", "--parents", c.base+".."+head)
	if err != nil || ahead == "" {
		return 0, err
	}
	commits := strings.Split(ahead, "\n")
	rc, fork, errs := c.r.Tools.Git(dir, "merge-base", c.base, head)
	if rc == 1 { // no common history
		return len(commits), nil
	}
	if rc != 0 {
		return 0, fmt.Errorf("git merge-base: %s", firstLine(errs))
	}
	// only a patch that the base got and the head does not have counts: a change made again after a revert is new work
	out, err := c.git(dir, "rev-list", head+".."+c.base)
	if err != nil {
		return 0, err
	}
	behind := map[string]bool{}
	for _, sha := range strings.Fields(out) {
		behind[sha] = true
	}
	if c.onBase == nil {
		ids, err := c.log(dir, c.base)
		if err != nil {
			return 0, err
		}
		c.onBase = map[string][]string{}
		for sha, id := range ids {
			c.onBase[id] = append(c.onBase[id], sha)
		}
	}
	landed := func(id string) bool {
		return slices.ContainsFunc(c.onBase[id], func(sha string) bool { return behind[sha] })
	}
	whole, err := c.git(dir, append(append([]string{"diff"}, diffArgs...), fork, head, "--")...)
	if err != nil {
		return 0, err
	}
	ids, err := c.patchIDs(dir, whole)
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if landed(id) {
			return 0, nil
		}
	}
	if ids, err = c.log(dir, c.base+".."+head); err != nil {
		return 0, err
	}
	unique, merges := 0, 0
	for _, line := range commits {
		switch f := strings.Fields(line); {
		case len(f) > 2:
			merges++
		case !landed(ids[f[0]]):
			unique++
		}
	}
	if unique == 0 && whole != "" { // what a merge commit itself changed has no patch-id to look up
		unique = merges
	}
	return unique, nil
}

// Print writes the table and the totals.
func (a *BranchAudit) Print(w io.Writer) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "PROJECT\tNAME\tLOCATION\tHEAD\tPR\tUNIQUE\tCLASS\tREASON")
	for _, row := range a.Rows {
		name, pr, unique := row.Name, "-", "?"
		if name == "" {
			name = "(detached " + filepath.Base(row.Path) + ")"
		}
		if row.PR != 0 {
			pr = fmt.Sprintf("#%d %s", row.PR, row.PRState)
		}
		if row.Unique >= 0 {
			unique = strconv.Itoa(row.Unique)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%.9s\t%s\t%s\t%s\t%s\n", row.Project, name, row.Location, row.Head, pr, unique,
			row.Class, firstLine(row.Reason))
	}
	_ = tw.Flush()
	fmt.Fprintf(w, "by class: %s %d, %s %d, %s %d\n", BranchKeep, a.Classes[BranchKeep], BranchDeletable,
		a.Classes[BranchDeletable], BranchOwner, a.Classes[BranchOwner])
	fmt.Fprintf(w, "by location: %s %d, %s %d, %s %d\n", atRemote, a.Locations[atRemote], atLocal, a.Locations[atLocal],
		atWorktree, a.Locations[atWorktree])
}

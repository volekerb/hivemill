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
	BaseRefName       string `json:"baseRefName"`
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
	clean := &CleanReport{DryRun: true, noLock: true}
	if err := r.cleanWorktreeDirs(ctx, clean, now); err != nil {
		return nil, fmt.Errorf("worktrees: %w", err)
	}
	out := &BranchAudit{Rows: []BranchRow{}, Classes: map[string]int{BranchKeep: 0, BranchDeletable: 0, BranchOwner: 0},
		Locations: map[string]int{atRemote: 0, atLocal: 0, atWorktree: 0}}
	audited := map[[2]string]bool{}
	for _, p := range projects {
		repo := [2]string{p.GHRepo, p.RepoPath}
		if audited[repo] { // two projects on one repository: its branches are listed once
			continue
		}
		audited[repo] = true
		var bases []string
		for _, other := range all {
			if other.GHRepo == p.GHRepo {
				bases = append(bases, other.Base) // "" is the default branch of origin
			}
		}
		rows, err := r.auditProject(ctx, sq, p, bases, clean)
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

func (r *Runner) auditProject(ctx context.Context, sq *SQLite, p Project, bases []string, clean *CleanReport) ([]BranchRow, error) {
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
	base, def := p.Base, ""
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) == 3 && f[0] == "ref:" {
			def = strings.TrimPrefix(f[1], "refs/heads/")
			keepName[def] = "default branch"
			if base == "" {
				base = def
			}
		}
	}
	for i, b := range bases {
		if b == "" {
			bases[i] = def
		}
	}
	for _, b := range append(bases, base) {
		if b != "" {
			keepName[b] = "base branch"
		}
	}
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

	prs, targets, err := r.auditPRs(p.GHRepo)
	if err != nil {
		return nil, err
	}
	for name, pr := range targets {
		if keepName[name] == "" {
			keepName[name] = fmt.Sprintf("open PR #%d targets it", pr)
		}
	}
	if err := r.auditTaskKeeps(sq, p, keepName); err != nil {
		return nil, err
	}

	// two projects on one repository may have different bases: a branch is counted against each, and the highest
	// count stands, so work that one base lacks is never reported as landed
	cmps := []*mainCompare{{r: r, base: baseHead, counted: map[string]int{}, ids: map[string]string{}}}
	seen := map[string]bool{baseHead: true}
	for _, b := range bases {
		if h := remote[b]; h != "" && !seen[h] {
			seen[h] = true
			cmps = append(cmps, &mainCompare{r: r, base: h, counted: map[string]int{}, ids: map[string]string{}})
		}
	}
	for i := range rows {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		row := &rows[i]
		row.Project = p.ID
		dir := p.RepoPath
		var uerr error
		// a clone's own commits may be only in the clone, but the clone may not have the newest base commit:
		// compare in the repository when it has the head, else in the clone when it has the base
		if row.Location == atWorktree && row.Head != "" && !r.hasCommit(p.RepoPath, row.Head) {
			if _, err := os.Stat(row.Path); err != nil {
				uerr = fmt.Errorf("head %s is not in the repository and the worktree is missing", abbrev(row.Head))
			} else {
				dir = row.Path
				for _, cmp := range cmps {
					if !r.hasCommit(row.Path, cmp.base) {
						uerr = fmt.Errorf("head %s is only in the worktree, which does not have the base commit %s",
							abbrev(row.Head), abbrev(cmp.base))
						break
					}
				}
			}
		}
		row.Unique = -1
		if uerr == nil {
			row.Unique = 0
			for _, cmp := range cmps {
				n, err := cmp.unique(dir, row.Head)
				if err != nil {
					row.Unique, uerr = -1, err
					break
				}
				row.Unique = max(row.Unique, n)
			}
		}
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

// hasCommit reports whether the repository at dir has the commit sha.
func (r *Runner) hasCommit(dir, sha string) bool {
	rc, _, _ := r.Tools.Git(dir, "cat-file", "-e", sha+"^{commit}")
	return rc == 0
}

// fetchHeads brings in the objects of the origin heads that the repository does not have, without writing any ref:
// the empty refmap stops the update of the tracking refs.
func (r *Runner) fetchHeads(repo string, heads map[string]string) error {
	var missing []string
	for name, sha := range heads {
		if !r.hasCommit(repo, sha) {
			missing = append(missing, "refs/heads/"+name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	slices.Sort(missing)
	args := []string{"fetch", "--quiet", "--no-tags", "--no-prune", "--no-write-fetch-head", "--no-auto-maintenance",
		"--no-recurse-submodules", "--refmap=", "origin"}
	for try := 0; ; try++ {
		rc, _, errs := r.Tools.Git(repo, append(args, missing...)...)
		if rc == 0 {
			return nil
		}
		if try == 2 {
			return fmt.Errorf("git fetch: %s", firstLine(errs))
		}
		// a branch deleted on origin since the listing fails the whole fetch: fetch again the ones still there; the
		// row of a gone branch keeps its listed head, which then cannot be compared and is never deletable
		rc, out, lerrs := r.Tools.Git(repo, "ls-remote", "--heads", "origin")
		if rc != 0 {
			return fmt.Errorf("git ls-remote: %s", firstLine(lerrs))
		}
		still := map[string]bool{}
		for _, line := range strings.Split(out, "\n") {
			if f := strings.Fields(line); len(f) == 2 {
				still[f[1]] = true
			}
		}
		missing = slices.DeleteFunc(missing, func(ref string) bool { return !still[ref] })
		if len(missing) == 0 { // a fetch with no refspec would update the tracking refs
			return nil
		}
	}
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
		kept[it.Path] = "hivemill clean keeps worktree " + filepath.Base(it.Path) + ": " + it.Reason
	}
	managed := map[string]bool{}
	for _, it := range clean.Removed {
		managed[it.Path] = true
		if it.Kind == cleanAttic { // it holds work that is nowhere else
			kept[it.Path] = "worktree " + filepath.Base(it.Path) + " holds unsaved work: " + it.Reason
		}
	}
	origin := func(dir string) string {
		_, url, _ := r.Tools.Git(dir, "config", "--get", "remote.origin.url")
		return url
	}
	dirs := slices.Clone(clean.Removed)
	dirs = append(dirs, clean.Kept...)
	for _, it := range dirs {
		m := worktreeName.FindStringSubmatch(filepath.Base(it.Path))
		if m == nil {
			continue
		}
		t := byID[m[2]]
		if t != nil && t.Project != p.ID && t.GHRepo != p.GHRepo {
			continue
		}
		if t == nil && origin(it.Path) != origin(p.RepoPath) { // no task: the clone's origin says whose it is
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

// auditTaskKeeps keeps the branches of reserved tasks, of tasks whose run is not over and of unfinished tasks (a retry
// continues on the branch). A failed task is finished here, as it is for clean. A run or a reservation replaces a
// worktree's reason, because it says more; a task's status does not.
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
	last := map[string]*Run{}
	for i, run := range runs {
		branches[run.Task] = append(branches[run.Task], run.Branch)
		last[run.Task] = &runs[i]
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
		unfinished := false
		if s := state[t.ID]; s != "" {
			why = "task " + t.ID + " has a run that is not over (" + s + ")"
		} else if held := r.reservedWork(t.ID); held != "" {
			why = "task " + t.ID + ": " + firstLine(held)
		} else {
			status, _, err := r.Store.TaskState(t.ID)
			if err != nil {
				return err
			}
			if status == "done" || status == "cancelled" || failedTask(status, last[t.ID]) {
				continue
			}
			why, unfinished = "task "+t.ID+" is "+status, true
		}
		for _, b := range append(branches[t.ID], taskBranch(t), "factory/"+strings.ToLower(t.ID)) {
			if b != "" && b != p.Base && b != "main" && (!unfinished || keepName[b] == "") {
				keepName[b] = why
			}
		}
	}
	return nil
}

// auditPRs is one list of every PR of repo, by head branch, and the branches that an open PR targets (with its number).
// The head of a PR from a fork is not about this repository's branches; its base is.
func (r *Runner) auditPRs(repo string) (map[string][]auditPR, map[string]int, error) {
	rc, out, errs := r.Tools.GH("", "pr", "list", "--repo", repo, "--state", "all",
		"--json", "number,state,headRefName,headRefOid,baseRefName,isCrossRepository", "--limit", strconv.Itoa(auditPRLimit))
	if rc != 0 {
		return nil, nil, fmt.Errorf("gh pr list: %s", firstLine(errs))
	}
	var list []auditPR
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return nil, nil, fmt.Errorf("gh pr list: %w", err)
	}
	if len(list) >= auditPRLimit {
		return nil, nil, fmt.Errorf("gh pr list: more than %d PRs, the list is not complete", auditPRLimit-1)
	}
	byHead := map[string][]auditPR{}
	targets := map[string]int{}
	for _, pr := range list {
		if pr.State == "OPEN" {
			targets[pr.BaseRefName] = max(targets[pr.BaseRefName], pr.Number)
		}
		if !pr.IsCrossRepository {
			byHead[pr.HeadRefName] = append(byHead[pr.HeadRefName], pr)
		}
	}
	return byHead, targets, nil
}

// mainCompare counts the commits of a head whose patch is not on the base branch. PRs are squash-merged, so beside each
// commit's patch-id the patch of the whole branch is looked up too.
type mainCompare struct {
	r       *Runner
	base    string
	counted map[string]int
	ids     map[string]string // base commit -> its patch-id ("" = a merge or empty), read when a head first needs it
}

// --no-prefix gives a reversed diff the same file names as the commit that reverts it.
var diffArgs = []string{"--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-prefix", "--full-index"}

var logArgs = append([]string{"log", "-p", "--no-merges", "--no-show-signature", "--format=commit %H"}, diffArgs...)

func (c *mainCompare) git(dir string, args ...string) (string, error) {
	rc, out, errs := c.r.Tools.Git(dir, args...)
	if rc != 0 {
		return "", fmt.Errorf("git %s: %s", args[0], firstLine(errs))
	}
	return out, nil
}

// patchIDs maps each commit of the patch text that args print (a plain diff counts as one commit) to its patch-id.
// The text is not trimmed and the ids are verbatim: a change of indentation only is another change.
func (c *mainCompare) patchIDs(dir, input string, args ...string) (map[string]string, error) {
	o := gitOptions(c.r.Env)
	o.Input = input
	patch, err := gitx.Run(dir, o, args...)
	if err == nil && patch.ExitCode != 0 {
		err = errors.New(firstLine(patch.Stderr))
	}
	if err != nil {
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	ids := map[string]string{}
	if patch.Stdout == "" {
		return ids, nil
	}
	o.Input = patch.Stdout
	rc, out, errs := gitx.RC(dir, o, "patch-id", "--verbatim")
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

// basePatches is the set of patch-ids of the given base commits.
func (c *mainCompare) basePatches(dir string, commits []string) (map[string]bool, error) {
	var missing []string
	for _, sha := range commits {
		if _, ok := c.ids[sha]; !ok {
			missing = append(missing, sha)
		}
	}
	for batch := range slices.Chunk(missing, 200) { // each call stays well inside the git timeout
		ids, err := c.patchIDs(dir, strings.Join(batch, "\n")+"\n", append(slices.Clone(logArgs), "--no-walk", "--stdin")...)
		if err != nil {
			return nil, err
		}
		for _, sha := range batch {
			c.ids[sha] = ids[sha]
		}
	}
	set := map[string]bool{}
	for _, sha := range commits {
		set[c.ids[sha]] = true
	}
	delete(set, "")
	return set, nil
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
	onBase, err := c.basePatches(dir, strings.Fields(out))
	if err != nil {
		return 0, err
	}
	// landed: the base has the patch and not its reverse (a change taken back is not on the base)
	landed := func(id, reverse string) bool { return onBase[id] && !onBase[reverse] }
	one := func(from, to string) (string, error) {
		ids, err := c.patchIDs(dir, "", append(append([]string{"diff"}, diffArgs...), from, to, "--")...)
		for _, id := range ids {
			return id, err
		}
		return "", err
	}
	whole, err := one(fork, head)
	if err != nil {
		return 0, err
	}
	reverse, err := one(head, fork)
	if err != nil {
		return 0, err
	}
	if landed(whole, reverse) {
		return 0, nil
	}
	ids, err := c.patchIDs(dir, "", append(slices.Clone(logArgs), c.base+".."+head, "--")...)
	if err != nil {
		return 0, err
	}
	reversed, err := c.patchIDs(dir, "", append(slices.Clone(logArgs), "-R", c.base+".."+head, "--")...)
	if err != nil {
		return 0, err
	}
	unique, merges := 0, 0
	for _, line := range commits {
		switch f := strings.Fields(line); {
		case len(f) > 2:
			merges++
		case !landed(ids[f[0]], reversed[f[0]]):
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

// abbrev shortens a commit hash for a reason text.
func abbrev(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

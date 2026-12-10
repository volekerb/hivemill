package hm

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// A re-filed task (`task add --refile-of`) continues the old task's branch and PR, and a PR that no task will finish
// is closed with the reason. The branch is always kept.

const (
	prLock      = "prs"            // taken to adopt or close a PR
	prDropGrace = 30 * time.Minute // how long a failed run waits for a re-file before its PR is closed
	prSweepCap  = 10               // PRs looked at in one pass: the gh rate limit is shared
	prClosedKey = "pr_closed:"     // + URL: when the runner closed this PR, so a run that continues it may reopen it
	prTriedKey  = "pr_tried:"      // + task: when closing its PR last failed; the next try waits prDropGrace
	prSweptKey  = "pr_swept:"      // + task: the Dispatched of the run whose PR is settled
)

var factoryBranch = regexp.MustCompile(`^factory/(t-[0-9]+)$`)

// Automation requires explicit same-repository ownership; missing metadata is
// not evidence that a PR belongs to this task's branch.
func ownedContinuationPR(pr *PR, repo, branch string) bool {
	if pr.IsCrossRepository == nil || *pr.IsCrossRepository || pr.HeadRefName != branch {
		return false
	}
	u, err := url.Parse(pr.URL)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" {
		return false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	return len(parts) == 4 && parts[2] == "pull" && strings.EqualFold(parts[0]+"/"+parts[1], repo)
}

// refileOrigins maps each re-filed task to the task it files again: the --refile-of flag, else the title marker.
func refileOrigins(tasks []refileRow) map[string]string {
	project, flagged := map[string]string{}, map[string]bool{}
	for _, t := range tasks {
		project[t.id] = t.project
		flagged[t.of] = true
	}
	origin := map[string]string{}
	for _, t := range tasks {
		of := t.of
		// The flag beats titles, also when its task is dead: on a split, only the flagged piece takes over.
		if m := refileTitle.FindStringSubmatch(t.title); of == "" && m != nil {
			if id := fmt.Sprintf("T-%04d", taskNum(strings.ToUpper(m[1]))); !flagged[id] {
				of = id
			}
		}
		// only a later id of the same project re-files an earlier one, so the chains cannot loop
		if of != "" && project[of] == t.project && taskNum(t.id) > taskNum(of) {
			origin[t.id] = of
		}
	}
	return origin
}

// refileChain lists the tasks that task files again, the nearest first.
func (r *Runner) refileChain(task string) []string {
	s, err := r.sq()
	if err != nil {
		return nil
	}
	rows, err := s.refileRows()
	if err != nil {
		r.printf("re-files of %s: %v\n", task, err)
		return nil
	}
	origin := refileOrigins(rows)
	var out []string
	for o := origin[task]; o != ""; o = origin[o] {
		out = append(out, o)
	}
	return out
}

// continuedTask is the lower-case id of the older task whose branch the run continues; "" for a run on its own branch.
// Start fixes it on the run: a later edit of a title or a re-file link cannot move a live session's push.
func (r *Runner) continuedTask(run *Run) string { return run.Continues }

// continuesFrom is Run.Continues of a new run of task on branch.
func (r *Runner) continuesFrom(task, branch string) string {
	m := factoryBranch.FindStringSubmatch(branch)
	if m == nil || m[1] == strings.ToLower(task) {
		return ""
	}
	for _, o := range r.refileChain(task) {
		if strings.ToLower(o) == m[1] {
			return m[1]
		}
	}
	return ""
}

// branchUser is another task whose unended (or owner-held) run works on the branch or on the PR; "" = none.
func (r *Runner) branchUser(task, repo, branch, url string) (string, error) {
	runs, err := r.Store.Runs()
	if err != nil {
		return "", err
	}
	for _, x := range runs {
		if x.Task != task && (Active(x.State) || heldForOwner(&x)) && x.Repo == repo &&
			(x.Branch == branch || (url != "" && x.PRURL == url)) {
			return x.Task, nil
		}
	}
	return "", nil
}

// continuable: no other run works on the branch or its PR, and its PR (with none recorded, any PR of the branch) is not
// merged. An unreadable PR is an error:
// the start waits for a later pass instead of pushing to a branch that may have landed.
func (r *Runner) continuable(t *Task, branch, url string) (bool, error) {
	user, err := r.branchUser(t.ID, t.GHRepo, branch, url)
	if err != nil || user != "" {
		return false, err
	}
	if url == "" {
		rc, out, errs := r.listPR(t.GHRepo, branch, "merged")
		if rc != 0 {
			return false, fmt.Errorf("find a merged PR of %s: %s", branch, firstLine(errs))
		}
		return strings.TrimSpace(out) == "", nil
	}
	pr, err := PRView(r.Tools, url)
	if err != nil {
		return false, err
	}
	return ownedContinuationPR(pr, t.GHRepo, branch) && pr.State != "MERGED", nil
}

// refiledBranch is the branch of the task that t files again, when t can continue it; "" = none.
func (r *Runner) refiledBranch(t *Task) (string, error) {
	for _, o := range r.refileChain(t.ID) {
		old, err := r.Store.Task(o)
		if err != nil {
			return "", err
		}
		branch, url := old.Branch, old.PRURL
		run, err := r.Store.Run(o)
		if err != nil {
			return "", err
		}
		if run != nil {
			if run.Eval {
				continue
			}
			branch, url = or(run.Branch, branch), or(run.PRURL, url)
			if run.State == Merged {
				break
			}
		}
		if branch == "" {
			continue // it never ran: the one before it
		}
		if !factoryBranch.MatchString(branch) {
			break // the worker guard allows a push to factory/t-N only
		}
		if r.Store.Meta(FreshBranchKey+t.ID) != "" { // asked for: the old PR need not be readable, nor the branch free
			return "", r.Store.SetMeta(freshSourceKey+t.ID, branch)
		}
		if ok, err := r.continuable(t, branch, url); err != nil || !ok {
			return "", err
		}
		if fresh, err := r.needsFreshBranch(t, branch, url); err != nil || fresh {
			return "", err
		}
		return branch, nil
	}
	return "", nil
}

// FreshBranchKey + task: the planner asked (`task add --refile-of T --fresh-branch`) for the re-file to start on its own
// branch from the base, whatever the old branch holds.
const FreshBranchKey = "refile_fresh:"

// needsFreshBranch says that the re-file t must not continue the old branch (and PR): the planner asked for a fresh
// one, a commit of the old branch is refused by the public-text guard (removing it needs a force-push, which no worker
// may do), or its PR was closed by a person. The old branch is never changed: the re-file reads files from it.
func (r *Runner) needsFreshBranch(t *Task, branch, url string) (bool, error) {
	fresh := r.Store.Meta(FreshBranchKey+t.ID) != ""
	if !fresh && url != "" {
		// a close the runner made itself (a split) is continued and reopened; one that cannot be read is not a person's,
		// nor is one an older runner recorded without its close event
		if pr, err := PRView(r.Tools, url); err == nil && pr.State == "CLOSED" {
			own, err := r.verifiedPRClose(url, pr)
			rec := r.Store.Meta(prClosedKey + url)
			legacy := rec != "" && !strings.HasPrefix(rec, "event:")
			fresh = err == nil && !own && !legacy
		}
	}
	// scanned on every start, a continued branch too: a scan that could not run, or an owner term added since, must
	// not keep the re-file on a branch the gate refuses for good
	if !fresh {
		fresh = r.branchFlagged(t, branch)
	}
	if !fresh {
		return false, nil
	}
	// the decision is kept: a start refused after the switch drops the old PR link, which the next check would need
	if err := r.Store.SetMeta(FreshBranchKey+t.ID, "1"); err != nil {
		return false, err
	}
	return true, r.Store.SetMeta(freshSourceKey+t.ID, branch)
}

// freshSourceKey + task: the old branch a re-file that started on its own branch reads from.
const freshSourceKey = "refile_fresh_src:"

// branchFlagged runs the public-text guard over the commits of the old branch past the base. A branch that cannot be
// fetched or a guard that cannot run is not flagged: the guard then still stops the push itself.
func (r *Runner) branchFlagged(t *Task, branch string) bool {
	g := r.Tools.Git
	ref := "refs/remotes/origin/" + branch
	base := "refs/remotes/origin/" + t.Base
	if rc, _, _ := g(t.RepoPath, "fetch", "-q", "origin", "+refs/heads/"+branch+":"+ref, "+refs/heads/"+t.Base+":"+base); rc != 0 {
		return false
	}
	_, _, hit := r.publicTextAt(t.GHRepo, t.RepoPath, t.Base, ref, nil)
	return hit
}

// startBranch is the branch of a new run: the one recorded for the task, else the branch of the task it files again,
// else factory/<id>. A continued branch is checked again on every start; an own branch that another run continues
// refuses the start.
func (r *Runner) startBranch(t *Task) (string, error) {
	own := "factory/" + strings.ToLower(t.ID)
	switch {
	case t.Branch == "":
		if branch, err := r.refiledBranch(t); err != nil || branch != "" {
			return branch, err
		}
	case t.Branch != own:
		if !factoryBranch.MatchString(t.Branch) {
			return t.Branch, nil
		}
		if r.continuesFrom(t.ID, t.Branch) == "" {
			break // the re-file link is gone: the guard would refuse a push there
		}
		ok, err := r.continuable(t, t.Branch, t.PRURL)
		if err != nil {
			return t.Branch, err
		}
		if ok {
			fresh, err := r.needsFreshBranch(t, t.Branch, t.PRURL)
			if err != nil {
				return "", err
			}
			if !fresh {
				return t.Branch, nil
			}
		}
		if ok { // off the continued branch: its PR is not the fresh run's, which adoptPR would refuse
			if err := r.Store.TaskPR(t.ID, "", ""); err != nil {
				return "", err
			}
		}
	}
	user, err := r.branchUser(t.ID, t.GHRepo, own, "")
	if err != nil {
		return "", err
	}
	if user != "" {
		return "", fmt.Errorf("%w: %s: the run of %s works on %s", ErrRefused, t.ID, user, own)
	}
	return own, nil
}

func refileNote(task, old string) string {
	return fmt.Sprintf("Re-filed as %s: it continues the branch and PR of %s.", task, strings.ToUpper(old))
}

func withNote(body, note string) string {
	if strings.Contains(body, note) {
		return body
	}
	return strings.TrimRight(body, "\n") + "\n\n" + note + "\n"
}

// freshNote tells the session of a re-file that starts on its own branch where the old work is.
func freshNote(old, branch string) string {
	return fmt.Sprintf("\n\nThis task files %s again but starts on its own fresh branch from the base: the old branch %s is kept "+
		"unchanged as a read-only source. Read it with `git fetch origin %s` and `git show origin/%s:<path>`; bring over only the "+
		"final file contents you need, never its commits, and never push to it.", strings.ToUpper(old), branch, branch, branch)
}

// freshRetryBrief is the retry brief of a re-file whose earlier attempt worked on the old branch and which now starts on
// its own fresh branch: that branch does not hold the earlier commits.
func freshRetryBrief(attempt int, old *Run, branch, note string) string {
	b := fmt.Sprintf("\n\nThis is attempt %d of this task. The previous attempt worked on %s and ended: %s\nThis attempt starts "+
		"on its own fresh branch %s from the base, which does not hold that attempt's commits: bring over the final file "+
		"contents you need as the note below says, push to %s and open a new PR.\n", attempt, old.Branch,
		truncate(or(priorFail(old), "not failed"), 600), branch, branch)
	if old.NotStarted != "" && old.Unsent != "" {
		b += "An earlier session did not receive this message (its .hivemill files are gone): " + old.Unsent + "\n"
	}
	if note != "" {
		b += "Planner note: " + note + "\n"
	}
	return b
}

// freshSource is the old task and branch a re-file that started on its own branch reads from; "" = none.
func (r *Runner) freshSource(run *Run) (string, string) {
	b := r.Store.Meta(freshSourceKey + run.Task)
	m := factoryBranch.FindStringSubmatch(b)
	if run.Continues != "" || m == nil || b == run.Branch {
		return "", ""
	}
	return strings.ToUpper(m[1]), b
}

// continuedNote tells the session of a re-filed task where its work goes.
func continuedNote(run *Run, old string) string {
	pr := "has no open PR yet"
	if run.PRURL != "" {
		pr = "has the open PR " + run.PRURL
	}
	return fmt.Sprintf("\n\nThis task files %s again and continues its branch %s, which %s. Build on the commits there, push with "+
		"`git push origin HEAD:%s`, and run `hivemill pr create` as usual: it updates that PR instead of opening a second one.",
		strings.ToUpper(old), run.Branch, pr, run.Branch)
}

// Reopening requires the recorded close event to remain the latest transition.
// Legacy timestamp records cannot establish that identity.
func (r *Runner) closedByUs(url string, pr *PR) bool {
	own, _ := r.verifiedPRClose(url, pr)
	return own
}

func (r *Runner) verifiedPRClose(url string, pr *PR) (bool, error) {
	saved, ok := strings.CutPrefix(r.Store.Meta(prClosedKey+url), "event:")
	if !ok || saved == "" || pr.State != "CLOSED" {
		return false, nil
	}
	current, err := readPRTransition(r.Tools, url)
	if err != nil {
		return false, err
	}
	return current.State == "CLOSED" && len(current.Timeline.Nodes) == 1 && current.Timeline.Nodes[0].ID == saved, nil
}

func (r *Runner) rememberPRClose(url, repo, branch string, before *prTransition) error {
	pr, err := PRView(r.Tools, url)
	if err != nil {
		return err
	}
	if pr.State != "CLOSED" || !ownedContinuationPR(pr, repo, branch) {
		return fmt.Errorf("PR close ownership could not be confirmed")
	}
	after, err := readPRTransition(r.Tools, url)
	if err != nil {
		return err
	}
	if !after.oneCloseAfter(before) {
		return fmt.Errorf("PR transitions changed during closure; automatic reopening disabled")
	}
	return r.Store.SetMeta(prClosedKey+url, "event:"+after.Timeline.Nodes[0].ID)
}

// adoptPR records on a new run the PR it continues: the open one of the re-filed branch, or one the runner closed
// itself, which it reopens. A PR somebody else closed stays closed, and the task forgets it. A PR it cannot read or
// reopen is an error: the start waits, instead of opening a second PR.
func (r *Runner) adoptPR(run *Run, t *Task) error {
	old := r.continuedTask(run)
	var urls []string
	add := func(task string) {
		if x, err := r.Store.Run(task); err == nil && x != nil {
			urls = append(urls, x.PRURL)
		}
		if x, err := r.Store.Task(task); err == nil {
			urls = append(urls, x.PRURL)
		}
	}
	add(t.ID)
	if old != "" {
		for _, o := range r.refileChain(t.ID) {
			add(o)
		}
		urls = append(urls, r.openPR(run))
	}
	seen := map[string]bool{"": true}
	for _, url := range urls {
		if seen[url] || (old == "" && r.Store.Meta(prClosedKey+url) == "") {
			continue
		}
		seen[url] = true
		pr, err := PRView(r.Tools, url)
		if err != nil {
			return err
		}
		if !ownedContinuationPR(pr, run.Repo, run.Branch) {
			_, source := r.freshSource(run)
			if old == "" && source != "" && ownedContinuationPR(pr, run.Repo, source) {
				continue // an earlier attempt's PR on a branch this run left for a fresh one
			}
			return fmt.Errorf("%w: PR ownership does not match the continued branch", ErrRefused)
		}
		ownClose, closeErr := r.verifiedPRClose(url, pr)
		if closeErr != nil {
			return closeErr
		}
		if pr.State == "CLOSED" && ownClose {
			if rc, _, errs := r.Tools.GH("", "pr", "reopen", url); rc != 0 {
				return fmt.Errorf("%s: reopen %s: %s", t.ID, url, firstLine(errs))
			}
		} else if pr.State != "OPEN" {
			continue
		}
		if err := r.Store.TaskPR(t.ID, url, ""); err != nil {
			return err
		}
		if err := r.Store.SetMeta(prClosedKey+url, ""); err != nil {
			return err
		}
		run.PRURL, run.RescuedHead = url, pr.HeadRefOid // the old head is not this run's work to rescue
		if old != "" {
			title, err := PRTitle(t.ID, t.ID, t.Title)
			if err != nil {
				return err
			}
			body := withNote(pr.Body, refileNote(t.ID, old))
			if title != pr.Title || body != pr.Body {
				public, err := r.publicTextRepo(run.Repo)
				if err != nil {
					return err
				}
				if public {
					if why := r.prTextHits(title, body, run.Branch); why != "" {
						return fmt.Errorf("%w: continued PR text refused: %s", ErrRefused, why)
					}
				}
				if rc, _, errs := r.Tools.GH(ScrubSecrets(body), "pr", "edit", url, "--title", ScrubSecrets(title), "--body-file", "-"); rc != 0 {
					return fmt.Errorf("%s: update continued PR: %s", t.ID, firstLine(errs))
				}
			}
		}
		return nil
	}
	// the gate prefers the task's recorded PR: a closed one, or one of another branch, would fail the new run
	if t.PRURL == "" {
		return nil
	}
	pr, err := PRView(r.Tools, t.PRURL)
	if err != nil {
		return err
	}
	if pr.State == "CLOSED" || (pr.HeadRefName != "" && pr.HeadRefName != run.Branch) {
		return r.Store.TaskPR(t.ID, "", "")
	}
	return nil
}

// prSweep is one reading of the tasks, runs and re-files.
type prSweep struct {
	runs      map[string]*Run
	status    map[string]string
	refiledBy map[string][]string
	specGrace time.Duration        // spec_defect_grace: how long a spec-defect failure keeps its PR; 0 = prDropGrace
	openAsk   map[string]int64     // task: its oldest open ask, which keeps the PR of its failed run open (a deliberate hold)
	askClosed map[string]time.Time // task: when its last answered or withdrawn ask closed; the drop grace counts from then
	prAsk     map[string]askHold   // PR url or branch: the open ask of a task with that PR; a re-file shares its origin's PR
	prClosed  map[string]time.Time // PR url or branch: when the last ask of a task with that PR closed
	prHeldTo  map[string]time.Time // PR url or branch: when the grace after that close ends, in its task's own grace
	taskPR    map[string]string    // task: its recorded PR url, for a run that has none (as closePR finds it)
}

// askHold is an open ask that keeps a PR from the failed-run sweep.
type askHold struct {
	task string
	id   int64
}

func (r *Runner) readSweep() (*prSweep, error) {
	s, err := r.sq()
	if err != nil {
		return nil, err
	}
	rows, err := s.refileRows()
	if err != nil {
		return nil, err
	}
	runs, err := s.Runs()
	if err != nil {
		return nil, err
	}
	w := &prSweep{runs: map[string]*Run{}, status: map[string]string{}, refiledBy: map[string][]string{},
		specGrace: specDefectGrace(r.Store), openAsk: map[string]int64{}, askClosed: map[string]time.Time{},
		prAsk: map[string]askHold{}, prClosed: map[string]time.Time{}, prHeldTo: map[string]time.Time{}, taskPR: map[string]string{}}
	if err := s.sweepAsks(w); err != nil {
		return nil, err
	}
	for i := range runs {
		w.runs[runs[i].Task] = &runs[i]
	}
	origin := refileOrigins(rows)
	for _, t := range rows {
		w.status[t.id] = t.status
		if o := origin[t.id]; o != "" {
			w.refiledBy[o] = append(w.refiledBy[o], t.id)
		}
	}
	for task := range w.runs {
		// a cancelled task's PR closes anyway, and a merged or reverted one's work is done: their asks hold no PR
		if run := w.runs[task]; w.status[task] == "cancelled" || run.State == Merged || run.State == Reverted {
			continue
		}
		for _, key := range w.prKeys(task) {
			if id := w.openAsk[task]; id != 0 {
				if h, ok := w.prAsk[key]; !ok || id < h.id {
					w.prAsk[key] = askHold{task, id}
				}
			}
			if at := w.askClosed[task]; at.After(w.prClosed[key]) {
				w.prClosed[key] = at
			}
			if to := w.askClosed[task].Add(w.dropGrace(w.runs[task])); to.After(w.prHeldTo[key]) {
				w.prHeldTo[key] = to
			}
		}
	}
	return w, nil
}

// specDefectFail: the run failed on a proof that cannot pass as written, so the planner repairs the acceptance and retries
// the task on the same PR. Only the reason kind fail records counts: the words "spec defect:" in a reason can come from
// proof output or from a classification the head has moved past, and runs saved before the kind existed have none.
func specDefectFail(run *Run) bool {
	return run != nil && run.State == Failed && run.FailKind == reasonSpecDefect
}

// specDefectGrace is spec_defect_grace in hours: off is 0, and more than a year is a year (no Duration overflow).
func specDefectGrace(s Store) time.Duration {
	if strings.EqualFold(strings.TrimSpace(s.Cfg("spec_defect_grace")), "off") {
		return 0
	}
	return time.Duration(min(cfgInt(s, "spec_defect_grace"), 8760)) * time.Hour
}

// dropGrace is how long the failed run waits for a re-file or retry before its PR is closed: spec_defect_grace for a
// spec-defect failure (never less than prDropGrace), else prDropGrace.
func (w *prSweep) dropGrace(run *Run) time.Duration {
	if w.specGrace > 0 && specDefectFail(run) {
		return max(w.specGrace, prDropGrace)
	}
	return prDropGrace
}

// sweepAsks reads, in one query, each task's oldest open ask and when its last closed ask closed. The close times
// carry the local offset of when they were written, so they are compared as instants, not as text. It also reads
// the PR url recorded on each task, which a run without one shares.
func (s *SQLite) sweepAsks(w *prSweep) error {
	prs, err := s.db.Query(`SELECT id, pr_url FROM tasks WHERE COALESCE(pr_url,'')!=''`)
	if err != nil {
		return err
	}
	defer prs.Close()
	for prs.Next() {
		var task, url string
		if err := prs.Scan(&task, &url); err != nil {
			return err
		}
		w.taskPR[task] = url
	}
	if err := prs.Err(); err != nil {
		return err
	}
	rows, err := s.db.Query(`SELECT task, id, status, answered FROM hm_asks WHERE task!='' AND (status='open' OR answered!='')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var task, status, closed string
		var id int64
		if err := rows.Scan(&task, &id, &status, &closed); err != nil {
			return err
		}
		if status == "open" {
			if old := w.openAsk[task]; old == 0 || id < old {
				w.openAsk[task] = id
			}
		} else if at, err := time.Parse(time.RFC3339, closed); err == nil && at.After(w.askClosed[task]) {
			w.askClosed[task] = at
		}
	}
	return rows.Err()
}

// gone: nothing will finish this task: it is cancelled, or its run failed longer ago than the grace and no open ask
// on the task holds it.
func (w *prSweep) gone(task string) bool {
	return w.ended(task) && (w.status[task] == "cancelled" || w.hold(task).id == 0)
}

// hold is the open ask that keeps the task's PR: one on the task, else one on a task whose run has the same PR, as a
// re-file and its origin do (zero: none).
func (w *prSweep) hold(task string) askHold {
	if id := w.openAsk[task]; id != 0 {
		return askHold{task, id}
	}
	for _, key := range w.prKeys(task) {
		if h := w.prAsk[key]; h.id != 0 {
			return h
		}
	}
	return askHold{}
}

// prKeys name the PR closePR would close for the task: its url (prOf) and its run's branch, on which closePR looks
// the PR up when the url is missing or stale, so a re-file that has not recorded the PR it shares still holds it.
func (w *prSweep) prKeys(task string) []string {
	var keys []string
	if url := w.prOf(task); url != "" {
		keys = append(keys, url)
	}
	if run := w.runs[task]; run != nil && run.Branch != "" {
		keys = append(keys, branchKey(run.Repo, run.Branch))
	}
	return keys
}

func branchKey(repo, branch string) string { return "branch:" + repo + ":" + branch }

// heldPR: an open ask holds url, the PR closePR found for the task, which may not be the one the task records, or
// one that closed within the grace.
// The task's own keys count too: a holder that never recorded the PR url is keyed by the branch.
func (w *prSweep) heldPR(task, url string) bool {
	if w.status[task] == "cancelled" {
		return false
	}
	for _, key := range append(w.prKeys(task), url) {
		if w.prAsk[key].id != 0 || time.Now().Before(w.prHeldTo[key]) {
			return true
		}
	}
	return false
}

// prOf is the task's PR url: its run's, else the one recorded on the task, as closePR finds it.
func (w *prSweep) prOf(task string) string {
	if run := w.runs[task]; run != nil && run.PRURL != "" {
		return run.PRURL
	}
	return w.taskPR[task]
}

// askClosedAt is when the last ask holding the task's PR closed: one on the task, or one on a task sharing its PR.
func (w *prSweep) askClosedAt(task string) time.Time {
	at := w.askClosed[task]
	for _, key := range w.prKeys(task) {
		if w.prClosed[key].After(at) {
			at = w.prClosed[key]
		}
	}
	return at
}

// ended is gone without the ask hold: an open ask keeps its own PR, not a separate PR of the task it re-files.
func (w *prSweep) ended(task string) bool {
	run := w.runs[task]
	if w.status[task] == "cancelled" {
		return run == nil || !Active(run.State)
	}
	return w.dropDue(task)
}

// dropDue: the task's failed run has waited out its grace, counted from when it ended or when the task's last ask
// closed (or one on a task sharing its PR), whichever is later, so a long hold does not close the PR the moment its ask
// is answered.
func (w *prSweep) dropDue(task string) bool {
	run := w.runs[task]
	if run == nil || run.State != Failed || heldForOwner(run) || w.status[task] != "blocked" {
		return false
	}
	ended, err := time.Parse(time.RFC3339, run.Ended)
	if err != nil {
		return false
	}
	if closed := w.askClosedAt(task); closed.After(ended) {
		ended = closed
	}
	for _, key := range w.prKeys(task) { // a task sharing the PR whose ask closed keeps it for that task's own grace
		if time.Now().Before(w.prHeldTo[key]) {
			return false
		}
	}
	return time.Since(ended) >= w.dropGrace(run)
}

// carried: a re-file of the task, or a re-file of that one, may still finish the work.
func (w *prSweep) carried(task string) bool {
	return slices.ContainsFunc(w.refiledBy[task], func(id string) bool { return !w.ended(id) || w.carried(id) })
}

// landed is the merged run of a re-file of the task; nil = none.
func (w *prSweep) landed(task string) *Run {
	for _, id := range w.refiledBy[task] {
		if run := w.runs[id]; run != nil && run.State == Merged && !run.Eval {
			return run
		}
		if run := w.landed(id); run != nil {
			return run
		}
	}
	return nil
}

// sweepPRs closes the PRs of cancelled tasks, of failed runs that nobody re-filed in time, and of tasks that a landed
// re-file superseded. A gh error leaves the task for a later pass.
func (r *Runner) sweepPRs() {
	w, err := r.readSweep()
	if err != nil {
		r.printf("close dead PRs: %v\n", err)
		return
	}
	var ids []string
	for id := range w.runs {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int { return taskNum(b) - taskNum(a) }) // new ones first: an old failure starves nothing
	left := prSweepCap
	for _, id := range ids {
		run := w.runs[id]
		if run.Eval || run.RepairPending || run.State == Merged || Active(run.State) || r.Store.Meta(prSweptKey+id) == run.Dispatched || r.reservedWork(id) != "" {
			continue
		}
		if tried, err := time.Parse(time.RFC3339, r.Store.Meta(prTriedKey+id)); err == nil && time.Since(tried) < prDropGrace {
			continue
		}
		// a failed auto-revert is the owner's to finish: the base may be broken until its PR merges
		if run.Kind == "revert" && w.status[id] != "cancelled" {
			continue
		}
		var why, landedPR string
		// a run held for the owner is theirs to decide: only their cancel closes its PR
		if next := w.landed(id); next != nil && (!heldForOwner(run) || w.status[id] == "cancelled") {
			why, landedPR = supersededBy(next.PRURL), next.PRURL
		} else if w.gone(id) && !w.carried(id) && w.status[id] != "cancelled" && budgetFailed(run) {
			// a budget failure keeps its PR, as a draft with the spend: the work and its review history stay
			if r.keepBudgetPR(run) {
				if left--; left == 0 {
					return
				}
			}
			continue
		} else if w.gone(id) && !w.carried(id) {
			if w.status[id] == "cancelled" {
				why = id + " was cancelled."
			} else {
				since := ""
				if ended, err := time.Parse(time.RFC3339, run.Ended); err == nil && w.askClosedAt(id).After(ended) {
					since = " after the last ask holding this PR closed"
				}
				why = fmt.Sprintf("the run of %s failed and no re-file took it over within %d minutes%s.\n\nReason: %s", id,
					int(prDropGrace.Minutes()), since, truncate(firstLine(run.FailReason), 300))
				if g := w.dropGrace(run); g != prDropGrace {
					why = fmt.Sprintf("the run of %s failed on a spec defect and no retry or re-file took it over within %d hours%s.\n\nReason: %s",
						id, int(g.Hours()), since, truncate(firstLine(run.FailReason), 300))
				}
			}
		} else {
			if h := w.hold(id); h.id != 0 && w.prOf(id) != "" && w.status[id] != "cancelled" && w.dropDue(id) && !w.carried(id) {
				r.printf("%s: kept its PR: open ask #%d on %s holds it from the failed-run sweep\n", id, h.id, h.task)
			}
			continue
		}
		if called, _, _ := r.closePR(run, why, landedPR); called {
			if left--; left == 0 {
				return
			}
		}
	}
}

func supersededBy(url string) string {
	return "superseded by #" + url[strings.LastIndexByte(url, '/')+1:]
}

// closeSuperseded closes the PRs of the tasks that the landed run filed again. The run is not saved as merged yet, so
// this does not read it from the store; sweepPRs retries what fails here.
func (r *Runner) closeSuperseded(landed *Run) {
	if landed.Eval || landed.PRURL == "" {
		return
	}
	for _, o := range r.refileChain(landed.Task) {
		run, err := r.Store.Run(o)
		if err != nil || run == nil || run.Eval || run.RepairPending || run.State == Merged || Active(run.State) || heldForOwner(run) {
			continue
		}
		r.closePR(run, supersededBy(landed.PRURL), landed.PRURL)
	}
}

// closePR closes the open PR of an ended run with why as the comment, and keeps the branch. It reports whether it
// called gh, which is what the sweep's cap counts, the PR it closed ("": none) and why a gh call failed.
func (r *Runner) closePR(run *Run, why, landedPR string) (called bool, closed string, err error) {
	settled := func() { _ = r.Store.SetMeta(prSweptKey+run.Task, run.Dispatched) }
	failed := func(format string, a ...any) {
		err = fmt.Errorf(format, a...)
		r.printf("%s: %v\n", run.Task, err)
		_ = r.Store.SetMeta(prTriedKey+run.Task, nowISO())
	}
	// no start of the task while its PR closes; the run may have started again since the caller read it
	own := r.lock(run.Task, false)
	if own == nil {
		return
	}
	defer own.Close()
	if cur, rerr := r.Store.Run(run.Task); rerr != nil || cur == nil || Active(cur.State) || cur.Dispatched != run.Dispatched {
		return false, "", rerr
	} else {
		run = cur
	}
	url := run.PRURL
	if t, err := r.Store.Task(run.Task); err == nil && url == "" {
		url = t.PRURL
	}
	if url == "" {
		called = true
		rc, out, errs := r.listOpenPR(run.Repo, run.Branch)
		if rc != 0 {
			failed("find its PR: %s", firstLine(errs))
			return
		}
		url = strings.TrimSpace(out)
	}
	if url == "" || url == landedPR {
		settled()
		return
	}
	// a start holds this from adopting a PR until its run is saved, so branchUser sees every adopter
	l := r.lock(prLock, true)
	if l == nil {
		return
	}
	defer l.Close()
	if user, uerr := r.branchUser(run.Task, run.Repo, run.Branch, url); uerr != nil || user != "" {
		if called {
			_ = r.Store.SetMeta(prTriedKey+run.Task, nowISO()) // found by branch: do not look again every pass
		}
		return called, "", uerr // another run works on it: look again later
	}
	if by, kerr := r.reservedPR(run.Task, run.Repo, run.Branch, url); kerr != nil || by != "" {
		if by != "" {
			r.printf("%s: kept its PR: %s is reserved for an outside owner\n", run.Task, by)
		}
		if called {
			_ = r.Store.SetMeta(prTriedKey+run.Task, nowISO())
		}
		return called, "", kerr
	}
	called = true
	pr, perr := PRView(r.Tools, url)
	if perr != nil {
		failed("%v", perr)
		return
	}
	if pr.State != "OPEN" || (pr.HeadRefName != "" && pr.HeadRefName != run.Branch) {
		// when a person closed the recorded PR of this branch, another open one on the branch may be theirs: leave it
		byPerson := pr.State == "CLOSED" && (pr.HeadRefName == "" || pr.HeadRefName == run.Branch) && !r.closedByUs(url, pr)
		other := ""
		if !byPerson { // the recorded PR may be stale: the branch may have another open one
			rc, out, errs := r.listOpenPR(run.Repo, run.Branch)
			if rc != 0 {
				failed("find its PR: %s", firstLine(errs))
				return
			}
			other = strings.TrimSpace(out)
		}
		if other == "" || other == url || other == landedPR {
			// a held PR closed before the cancel: end the run, or the next pass would block the cancelled task
			if t, terr := r.Store.Task(run.Task); terr == nil && t.Status == "cancelled" && pr.State == "CLOSED" && heldForOwner(run) {
				r.endHeld(run)
			}
			settled()
			return
		}
		if user, uerr := r.branchUser(run.Task, run.Repo, run.Branch, other); uerr != nil || user != "" {
			return called, "", uerr
		}
		url = other
		if by, err := r.reservedPR(run.Task, run.Repo, run.Branch, url); err != nil || by != "" {
			return called, "", err
		}
		if pr, perr = PRView(r.Tools, url); perr != nil {
			failed("%v", perr)
			return
		}
		if pr.State != "OPEN" {
			return
		}
	}
	if !ownedContinuationPR(pr, run.Repo, run.Branch) {
		return called, "", nil
	}
	// a PR found by its branch only: recorded, so that a re-file or a retry finds and reopens it
	if err := r.Store.TaskPR(run.Task, url, ""); err != nil {
		return called, "", err
	}
	comment := "hivemill closed this PR: " + why
	// the fail reason is free text: a public repo gets it only when the public-text check passes
	if public, err := r.publicTextRepo(run.Repo); err != nil || (public && r.prTextHits(comment, "", run.Branch) != "") {
		comment, _, _ = strings.Cut(comment, "\n\nReason:")
	}
	comment = ScrubSecrets(comment) + "\n\nThe branch `" + run.Branch + "` is kept."
	// Remote reads and public-text checks can take long enough for an owner to
	// requeue or re-file this task. Do not act on the sweep's old snapshot.
	if landedPR == "" {
		fresh, readErr := r.readSweep()
		if readErr != nil {
			return called, "", readErr
		}
		if !fresh.gone(run.Task) || fresh.carried(run.Task) {
			return called, "", nil
		}
		if fresh.heldPR(run.Task, url) {
			_ = r.Store.SetMeta(prTriedKey+run.Task, nowISO()) // an ask holds the PR found by branch: look again later
			return called, "", nil
		}
	}
	before, transitionErr := readPRTransition(r.Tools, url)
	if transitionErr != nil {
		return called, "", transitionErr
	}
	if before.State != "OPEN" {
		return called, "", nil
	}
	if err := r.Store.SetMeta(prClosedKey+url, ""); err != nil {
		return called, "", err
	}
	if rc, _, errs := r.Tools.GH("", "pr", "close", url, "--comment", comment); rc != 0 {
		failed("close %s: %s", url, firstLine(errs))
		return
	}
	settled()
	closed = url
	if rememberErr := r.rememberPRClose(url, run.Repo, run.Branch, before); rememberErr != nil {
		err = rememberErr
		r.printf("%s: close recorded remotely but recovery metadata failed: %v\n", run.Task, rememberErr)
	}
	if heldForOwner(run) { // else the next pass would read the close as the owner's and block the task again
		r.endHeld(run)
	}
	r.printf("%s: closed %s\n", run.Task, url)
	_ = r.Log.Emit("pr.closed", run, Event{Data: map[string]any{"pr": url, "why": truncate(why, 900)}})
	return
}

// endHeld ends a run held for the owner as cancelled, as Stop does.
func (r *Runner) endHeld(run *Run) {
	r.closeSessions(run)
	r.endCIWait(run)
	if run.Flow != nil {
		r.enterFlow(run, "", "")
	}
	run.State, run.Outcome, run.Ended = Cancelled, "cancelled", nowISO()
	r.endSessions(run)
	_ = r.Log.Emit("task.cancelled", run, Event{})
	if err := r.Store.PutRun(run); err != nil {
		r.printf("%s: %v\n", run.Task, err)
	} else {
		r.reapRun(run, "cancelled") // an unsaved cancel leaves the run active: its processes stay
	}
}

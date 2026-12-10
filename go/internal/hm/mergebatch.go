package hm

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Merge batches (docs/pr-flow.md, "Merge batch"): on a ci_gate none project only one refresh per repo is in flight, and
// each refresh re-runs the local gate (up to 45 min), so a repo merged about two PRs an hour while approved PRs waited
// behind the slot (2026-12-10: ten behind one). When the run that takes the free slot needs a refresh and other runs
// wait for the slot, it takes up to merge_batch_max of them in queue order, as long as no two change the same file (the
// merge train's rule), and builds one combined commit: origin/<base> and each PR head merged in, in that order. A member
// that does not merge cleanly is left out. gate_cmd runs once on the combined commit. Green: the members merge one by one
// through the normal merge path at their own judged heads, each only when main is exactly where the batch left it, and
// each squash merge must give main the tree the batch computed for it (the last one: the tested tree). Red, a member that
// leaves the merge step, main moved by another hand, an unexpected tree or an expired batch: the batch stops and its
// members go back to the one-refresh-at-a-time path for good at those heads. A batch of fewer than two is never formed,
// and merge_batch_max 1 turns batches off.

const (
	batchTesting = "testing" // the combined gate job is queued or running
	batchGreen   = "green"   // the members merge in order
	batchRed     = "red"     // the combined gate failed
	batchStopped = "stopped" // given up; the members refresh one at a time
	batchDone    = "done"    // every member merged and main holds the tested tree
)

// batchWaitTTL bounds how old a waiting run's registration may be when a batch is formed.
const batchWaitTTL = 15 * time.Minute

// batchWaitWhy starts the batchWhy of a current member that only has to wait a pass (GitHub has not decided yet).
const batchWaitWhy = "wait: "

type batchMember struct {
	Task   string   `json:"task"`
	PR     string   `json:"pr"`
	Head   string   `json:"head"`
	Files  []string `json:"files"`
	Commit string   `json:"commit"`           // the combined commit after this member
	Tree   string   `json:"tree"`             // its tree: main's tree once this member merged
	Merged string   `json:"merged,omitempty"` // the member's squash commit on the base
}

type mergeBatch struct {
	ID       string        `json:"id"`
	Project  string        `json:"project"`
	Repo     string        `json:"repo"`
	Base     string        `json:"base"`
	Clone    string        `json:"clone"` // the project clone that holds the combined commits and runs the job
	Main     string        `json:"main"`  // origin/<base> the batch was built on
	MainTree string        `json:"main_tree"`
	Members  []batchMember `json:"members"`
	Dropped  []string      `json:"dropped,omitempty"` // waiting runs left out: a conflict or a branch that moved
	State    string        `json:"state"`
	Job      string        `json:"job"` // the ci job's key
	RC       int           `json:"rc"`
	Why      string        `json:"why,omitempty"`
	Started  time.Time     `json:"started"`
	Expires  time.Time     `json:"expires"` // the batch holds the repo's refresh slot until then at most
}

// batchCand is a run waiting for the refresh slot that could merge as soon as its head is covered.
type batchCand struct {
	Head   string    `json:"head"`
	Branch string    `json:"branch"`
	Base   string    `json:"base"`
	PR     string    `json:"pr"`
	Files  []string  `json:"files"`
	At     time.Time `json:"at"`
}

func batchKey(repo string) string     { return "merge_batch:" + strings.ToLower(repo) }
func batchWaitKey(repo string) string { return "merge_batch_wait:" + strings.ToLower(repo) }
func batchSkipKey(repo string) string { return "merge_batch_skip:" + strings.ToLower(repo) }
func batchRef(id string) string       { return "refs/hivemill/batch/" + id }

func (b *mergeBatch) open() bool {
	return b != nil && (b.State == batchTesting || b.State == batchGreen)
}

func (b *mergeBatch) member(task string) int {
	return slices.IndexFunc(b.Members, func(m batchMember) bool { return m.Task == task })
}

// next is the member that merges next, -1 when all have.
func (b *mergeBatch) next() int {
	return slices.IndexFunc(b.Members, func(m batchMember) bool { return m.Merged == "" })
}

// names lists the members other than but.
func (b *mergeBatch) names(but string) string {
	var out []string
	for _, m := range b.Members {
		if m.Task != but {
			out = append(out, m.Task)
		}
	}
	return strings.Join(out, ", ")
}

func (b *mergeBatch) combined() string { return b.Members[len(b.Members)-1].Commit }

// batchMax is merge_batch_max; 1 or less (or unreadable as a number below 1) turns batches off.
func (r *Runner) batchMax() int { return cfgInt(r.Store, "merge_batch_max") }

func (r *Runner) loadBatch(repo string) *mergeBatch {
	v := r.Store.Meta(batchKey(repo))
	if v == "" {
		return nil
	}
	b := &mergeBatch{}
	if json.Unmarshal([]byte(v), b) != nil || len(b.Members) == 0 {
		return nil
	}
	return b
}

func (r *Runner) saveBatch(b *mergeBatch) error {
	v, err := json.Marshal(b)
	if err == nil {
		err = r.Store.SetMeta(batchKey(b.Repo), string(v))
	}
	if err != nil {
		r.printf("merge batch %s: %v\n", b.ID, err)
	}
	return err
}

// liveBatch is the repo's open batch, nil when there is none. An open batch that expired, or whose unmerged member left
// the merge step, is stopped here.
func (r *Runner) liveBatch(repo string) *mergeBatch {
	b := r.loadBatch(repo)
	if !b.open() {
		return nil
	}
	why := ""
	if time.Now().After(b.Expires) {
		why = "the batch expired in state " + b.State
	}
	for _, m := range b.Members {
		if why != "" {
			break
		}
		if m.Merged != "" {
			continue
		}
		x, err := r.Store.Run(m.Task)
		if err != nil {
			return b // unread: nothing says it left
		}
		if x == nil || x.State != Merging {
			state := "gone"
			if x != nil {
				state = x.State
			}
			why = m.Task + " left the merge step (" + state + ")"
		}
	}
	if why != "" {
		r.stopBatch(b, batchStopped, why)
		return nil
	}
	return b
}

// batchSkipped: task was in a batch at head that went red or stopped; it refreshes alone from now on at that head.
func (r *Runner) batchSkipped(repo, task, head string) bool {
	return slices.Contains(strings.Fields(r.Store.Meta(batchSkipKey(repo))), task+"@"+head)
}

// stopBatch ends a batch that will not merge (more): its job is dropped, its unmerged members are not batched again at
// these heads, and the event says why.
func (r *Runner) stopBatch(b *mergeBatch, state, why string) {
	wasTesting := b.State == batchTesting
	b.State, b.Why = state, why
	skip := strings.Fields(r.Store.Meta(batchSkipKey(b.Repo)))
	for _, m := range b.Members {
		if m.Merged == "" && !slices.Contains(skip, m.Task+"@"+m.Head) {
			skip = append(skip, m.Task+"@"+m.Head)
		}
	}
	if len(skip) > 100 {
		skip = skip[len(skip)-100:]
	}
	_ = r.Store.SetMeta(batchSkipKey(b.Repo), strings.Join(skip, " "))
	_ = r.saveBatch(b)
	if wasTesting {
		r.dropBatchJob(b)
	}
	r.Tools.Git(b.Clone, "update-ref", "-d", batchRef(b.ID))
	r.printf("merge batch %s (%s): %s: %s\n", b.ID, b.names(""), state, why)
	r.batchEvent(b)
}

func (r *Runner) dropBatchJob(b *mergeBatch) {
	l := r.lock("localci", true)
	if l == nil {
		return // sweepLocalCI drops a job whose batch is no longer testing
	}
	defer l.Close()
	for _, j := range r.ciJobs() {
		if j.key() == b.Job {
			r.dropCIJob(j)
		}
	}
}

func (r *Runner) batchEvent(b *mergeBatch) {
	var tasks, merged []string
	for _, m := range b.Members {
		tasks = append(tasks, m.Task)
		if m.Merged != "" {
			merged = append(merged, m.Merged)
		}
	}
	data := map[string]any{"id": b.ID, "state": b.State, "repo": b.Repo, "members": tasks, "combined": b.combined(), "main": b.Main}
	if b.State != batchTesting {
		data["rc"] = b.RC
	}
	if len(merged) > 0 {
		data["merged"] = merged
	}
	if len(b.Dropped) > 0 {
		data["dropped"] = b.Dropped
	}
	if b.Why != "" {
		data["why"] = b.Why
	}
	_ = r.Log.Emit("merge.batch", nil, Event{Project: b.Project, Data: data})
}

// batchReady reports whether a run that waits for a refresh would merge once a batch covers its head: everything but
// the refresh passes Decide, the T3 guard has no limit the owner did not approve at this head, GitHub calls the PR
// mergeable and its own head is green.
func (r *Runner) batchReady(run *Run, in MergeInput) bool {
	if in.Mergeable != "MERGEABLE" || in.CI != "green" || (in.Behind && !in.MergeClean) || len(in.Files) == 0 {
		return false
	}
	sim := in
	sim.Batch = "check"
	d := Decide(sim)
	if d.Action != "merge" {
		return false
	}
	_, limits, wait := r.t3Guard(run, sim, d)
	return wait == "" && (len(limits) == 0 || approvedHold(run, in.Head, limits))
}

// batchRegister records a run that waits for the refresh slot to refresh as a batch candidate when ready says it could
// merge once covered, or withdraws it. Only runs that need a refresh register: one that may merge behind main saves no
// CI run in a batch and would take a place. With batches off nothing is read or written.
func (r *Runner) batchRegister(run *Run, in MergeInput, ready func() bool) {
	if r.batchMax() < 2 || !r.ciNone(run.Project) {
		return
	}
	key := batchWaitKey(run.Repo)
	m := map[string]batchCand{}
	_ = json.Unmarshal([]byte(r.Store.Meta(key)), &m)
	ok := !r.batchSkipped(run.Repo, run.Task, in.Head) && ready()
	if _, had := m[run.Task]; !ok && !had {
		return
	}
	delete(m, run.Task)
	if ok {
		m[run.Task] = batchCand{Head: in.Head, Branch: run.Branch, Base: run.Base, PR: run.PRURL, Files: in.Files, At: time.Now()}
	}
	for t, c := range m {
		if time.Since(c.At) > batchWaitTTL {
			delete(m, t)
		}
	}
	if v, err := json.Marshal(m); err == nil {
		_ = r.Store.SetMeta(key, string(v))
	}
}

// sharesFile is the merge train's rule: two changes that touch one file, or one whose file list is unknown, do not go
// together.
func sharesFile(a, b []string) bool {
	return len(a) == 0 || len(b) == 0 || slices.ContainsFunc(a, func(f string) bool { return slices.Contains(b, f) })
}

// formBatch is called by the run that holds the refresh slot and needs a refresh. With at least one other candidate it
// forms a batch, queues the combined gate job and reports true; otherwise nothing is written and the run refreshes alone.
func (r *Runner) formBatch(run *Run, in MergeInput) bool {
	max := r.batchMax()
	if max < 2 || !r.ciNone(run.Project) || strings.EqualFold(r.Store.FactoryCfg("stale_policy"), "strict") {
		return false
	}
	// never a second batch beside an open one (the red-main fix task gets past it), and a red main merges alone
	if r.loadBatch(run.Repo).open() {
		return false
	}
	if _, red := r.Store.RedMain(strings.ToLower(run.Repo)); red && r.Store.FactoryCfg("red_main_freeze") == "1" {
		return false
	}
	if r.batchSkipped(run.Repo, run.Task, in.Head) || !r.batchReady(run, in) {
		return false
	}
	cands := map[string]batchCand{}
	_ = json.Unmarshal([]byte(r.Store.Meta(batchWaitKey(run.Repo))), &cands)
	type pick struct {
		task string
		c    batchCand
		at   time.Time
	}
	var picks []pick
	for task, c := range cands {
		if task == run.Task || time.Since(c.At) > batchWaitTTL || c.Base != run.Base || r.batchSkipped(run.Repo, task, c.Head) {
			continue
		}
		x, err := r.Store.Run(task)
		if err != nil || x == nil || x.State != Merging || !strings.EqualFold(x.Repo, run.Repo) || x.PRURL != c.PR || x.Branch != c.Branch {
			continue
		}
		picks = append(picks, pick{task, c, judgedAt(*x)})
	}
	if len(picks) == 0 {
		return false
	}
	slices.SortStableFunc(picks, func(a, b pick) int { // the merge queue's order: judged first, then by task
		switch {
		case a.at.IsZero() != b.at.IsZero():
			if a.at.IsZero() {
				return 1
			}
			return -1
		case !a.at.Equal(b.at):
			return a.at.Compare(b.at)
		}
		return strings.Compare(a.task, b.task)
	})
	// GitHub must accept a squash merge of a head behind the base
	if !r.protectionNotStrict(run.Repo, run.Base) {
		return false
	}
	t, err := r.Store.Task(run.Task)
	if err != nil || t == nil || t.RepoPath == "" {
		return false
	}
	cmd, limit, err := r.readPRGate(run.Project)
	if err != nil || strings.TrimSpace(cmd) == "" {
		return false
	}
	clone, g := t.RepoPath, r.Tools.Git
	at := func(branch string) string {
		if rc, _, _ := g(clone, "fetch", "-q", "origin", branch); rc != 0 {
			return ""
		}
		rc, sha, _ := g(clone, "rev-parse", "refs/remotes/origin/"+branch)
		if rc != 0 {
			return ""
		}
		return strings.TrimSpace(sha)
	}
	main := at(run.Base)
	if main == "" || at(run.Branch) != in.Head {
		return false
	}
	rc, mainTree, _ := g(clone, "rev-parse", main+"^{tree}")
	if rc != 0 || firstLine(mainTree) == "" {
		return false
	}
	b := &mergeBatch{ID: fmt.Sprintf("%s-%d", run.Task, time.Now().Unix()), Project: run.Project, Repo: run.Repo, Base: run.Base,
		Clone: clone, Main: main, MainTree: firstLine(mainTree)}
	want := []batchMember{{Task: run.Task, PR: run.PRURL, Head: in.Head, Files: in.Files}}
	for _, p := range picks {
		if len(want) >= max {
			break
		}
		if slices.ContainsFunc(want, func(m batchMember) bool { return sharesFile(m.Files, p.c.Files) }) {
			continue
		}
		if at(p.c.Branch) != p.c.Head {
			b.Dropped = append(b.Dropped, p.task)
			continue
		}
		want = append(want, batchMember{Task: p.task, PR: p.c.PR, Head: p.c.Head, Files: p.c.Files})
	}
	if len(want) < 2 {
		return false
	}
	email := r.Store.FactoryCfg("noreply_email")
	cur := main
	for i, m := range want {
		rc, out, _ := g(clone, "merge-tree", "--write-tree", "--no-messages", cur, m.Head)
		tree := firstLine(out)
		if rc != 0 || tree == "" {
			if i == 0 {
				return false
			}
			b.Dropped = append(b.Dropped, m.Task) // a conflict: it refreshes on its own
			continue
		}
		rc, c, _ := g(clone, "-c", "user.name="+nameOf(email), "-c", "user.email="+email, "-c", "commit.gpgsign=false",
			"commit-tree", tree, "-p", cur, "-p", m.Head, "-m", "hivemill merge batch "+b.ID+": "+m.Task)
		if c = firstLine(c); rc != 0 || c == "" {
			if i == 0 {
				return false
			}
			b.Dropped = append(b.Dropped, m.Task)
			continue
		}
		m.Commit, m.Tree, cur = c, tree, c
		b.Members = append(b.Members, m)
	}
	if len(b.Members) < 2 {
		return false
	}
	// the ref keeps the combined commits from git gc until the batch ends; it is never pushed
	if rc, _, _ := g(clone, "update-ref", batchRef(b.ID), cur); rc != 0 {
		return false
	}
	now := time.Now()
	order := judgedAt(*run)
	if order.IsZero() {
		order = now
	}
	j := &ciJob{Task: "batch-" + run.Task, Batch: strings.ToLower(run.Repo), Head: cur, Clone: clone, Cmd: cmd,
		LimitS: int(limit / time.Second), Queued: now, Rank: 0, Order: order}
	j.Dir = filepath.Join(r.Env.StateDir(), "mergebatch", b.ID)
	b.Job, b.State, b.Started = j.key(), batchTesting, now
	// a timed-out first run is queued once more, and the job may wait for a slot: the batch holds the repo that long
	b.Expires = now.Add(2*limit + 30*time.Minute)
	l := r.lock("localci", true)
	if l == nil {
		g(clone, "update-ref", "-d", batchRef(b.ID))
		return false
	}
	if err := r.saveBatch(b); err != nil {
		l.Close()
		g(clone, "update-ref", "-d", batchRef(b.ID))
		return false
	}
	if err := r.saveCIJob(j); err != nil {
		l.Close()
		r.stopBatch(b, batchStopped, "cannot queue the combined gate job: "+err.Error())
		return false
	}
	for _, err := range r.scheduleCIJobs() {
		r.printf("local CI: %v\n", err)
	}
	l.Close()
	// the members wait in the batch now, not for the slot
	m := map[string]batchCand{}
	_ = json.Unmarshal([]byte(r.Store.Meta(batchWaitKey(run.Repo))), &m)
	for _, x := range b.Members {
		delete(m, x.Task)
	}
	if v, err := json.Marshal(m); err == nil {
		_ = r.Store.SetMeta(batchWaitKey(run.Repo), string(v))
	}
	r.printf("%s: merge batch %s with %s: gate_cmd on the combined commit %.12s\n", run.Task, b.ID, b.names(run.Task), cur)
	r.batchEvent(b)
	r.pollBatch(b)
	switch b.State {
	case batchTesting:
		run.MergeHold = fmt.Sprintf("hold: in merge batch with %s (combined CI on %.12s running)", b.names(run.Task), cur)
	case batchGreen:
		run.MergeHold = fmt.Sprintf("hold: in merge batch with %s (combined CI green; the merges start on the next pass)", b.names(run.Task))
	default:
		return false // red at once: this run refreshes alone now
	}
	return true
}

// pollBatch reads the combined gate job of a testing batch and moves the batch to green, red or stopped.
func (r *Runner) pollBatch(b *mergeBatch) {
	if b.State != batchTesting {
		return
	}
	l := r.lock("localci", true)
	if l == nil {
		return
	}
	state, why, rc := "", "", 0
	i := slices.IndexFunc(r.ciJobs(), func(j *ciJob) bool { return j.key() == b.Job })
	if i < 0 {
		state, why = batchStopped, "the combined gate job record is gone"
	} else {
		j := r.ciJobs()[i]
		st, code, err := r.ciJobState(j)
		switch {
		case err != nil: // unknown: look again next pass
		case st == jobFailed:
			state, why = batchRed, "the combined gate job could not run: "+j.Failed
		case st == jobDone && !r.requeueTimedOut(j, code):
			rc, state = code, batchGreen
			if code != 0 {
				state, why = batchRed, fmt.Sprintf("gate_cmd exit %d on the combined commit", code)
			}
		}
		if state != "" {
			r.dropCIJob(j) // the log stays in the batch's directory
		}
	}
	l.Close()
	switch state {
	case "":
		return
	case batchGreen:
		b.State, b.RC = batchGreen, 0
		b.Expires = time.Now().Add(refreshSlotTTL)
		_ = r.saveBatch(b)
		r.printf("merge batch %s (%s): combined CI green on %.12s\n", b.ID, b.names(""), b.combined())
		r.batchEvent(b)
	default:
		b.RC = rc
		r.stopBatch(b, state, why)
	}
}

// batchCovers is the merge input of a run that is the next member of a green batch: the batch id when its PR head is
// the batched head and main is exactly where the batch left it (the SHA and the tree the batch computed), else why not.
// A why that starts with batchWaitWhy is a wait of one pass, any other stops the batch.
func (r *Runner) batchCovers(run *Run, pr *PR, wt, mainHead string) (string, string) {
	b := r.loadBatch(run.Repo)
	if b == nil || b.State != batchGreen || b.Base != run.Base {
		return "", ""
	}
	i := b.member(run.Task)
	if i < 0 || i != b.next() {
		return "", ""
	}
	m := b.Members[i]
	wantSHA, wantTree := b.Main, b.MainTree
	if i > 0 {
		wantSHA, wantTree = b.Members[i-1].Merged, b.Members[i-1].Tree
	}
	if pr.HeadRefOid != m.Head {
		return "", fmt.Sprintf("the PR head %.12s is not the batched head %.12s", pr.HeadRefOid, m.Head)
	}
	if mainHead != wantSHA {
		return "", fmt.Sprintf("%s moved outside the batch: it is at %.12s, not %.12s", run.Base, mainHead, wantSHA)
	}
	if rc, tree, _ := r.Tools.Git(wt, "rev-parse", mainHead+"^{tree}"); rc != 0 || firstLine(tree) != wantTree {
		return "", fmt.Sprintf("the tree of %s %.12s is not the tree the batch tested", run.Base, mainHead)
	}
	if pr.Mergeable != "MERGEABLE" {
		return "", batchWaitWhy + "GitHub has not called the PR mergeable yet (" + pr.Mergeable + ")"
	}
	return b.ID, ""
}

// batchStep is the batch's part of a merge pass of a run that may refresh or merge (it holds the slot or is a member).
// It reports true when the run waits in its batch this pass; false lets the normal refresh or merge go on (no batch,
// the run's turn with a covered head, or a batch that just stopped).
func (r *Runner) batchStep(run *Run, in MergeInput) bool {
	b := r.liveBatch(run.Repo)
	if in.Batch != "" && (b == nil || b.ID != in.Batch || b.State != batchGreen) {
		// the batch that covered this head ended during this pass: no merge on it; the next pass decides afresh
		run.MergeHold = "hold: the merge batch " + in.Batch + " ended; deciding again on the next pass"
		return true
	}
	if b == nil {
		return false
	}
	i := b.member(run.Task)
	if i < 0 {
		return false
	}
	polled := b.State == batchTesting
	r.pollBatch(b)
	switch b.State {
	case batchTesting:
		run.MergeHold = fmt.Sprintf("hold: in merge batch with %s (combined CI on %.12s running)", b.names(run.Task), b.combined())
		return true
	case batchGreen:
	default:
		return false // red or stopped: one refresh at a time again
	}
	k := b.next()
	switch {
	case polled:
		run.MergeHold = fmt.Sprintf("hold: in merge batch with %s (combined CI green; the merges start on the next pass)", b.names(run.Task))
		return true
	case k != i:
		run.MergeHold = fmt.Sprintf("hold: in merge batch with %s (combined CI green; merging in order, %s next)", b.names(run.Task), b.Members[k].Task)
		return true
	case in.Batch == b.ID:
		return false // its turn, and the head and main are what the batch tested: the merge goes on
	case strings.HasPrefix(in.batchWhy, batchWaitWhy):
		run.MergeHold = fmt.Sprintf("hold: in merge batch with %s: %s", b.names(run.Task), strings.TrimPrefix(in.batchWhy, batchWaitWhy))
		return true
	}
	why := in.batchWhy
	if why == "" {
		why = "its merge input is not covered by the batch"
	}
	r.stopBatch(b, batchStopped, run.Task+": "+why)
	return false
}

// batchMerged records a member's merge: main must now hold the tree the batch computed for it. After the last member
// the batch is done; a member merged out of order or a tree that differs stops it.
func (r *Runner) batchMerged(run *Run) {
	b := r.loadBatch(run.Repo)
	if !b.open() {
		return
	}
	i := b.member(run.Task)
	if i < 0 {
		return
	}
	k := b.next()
	b.Members[i].Merged = or(run.MergeSHA, "unknown")
	switch {
	case b.State != batchGreen || k != i:
		r.stopBatch(b, batchStopped, run.Task+" merged before its turn in the batch")
		return
	case run.MergeSHA == "":
		r.stopBatch(b, batchStopped, run.Task+" merged, but its merge commit is unknown: main's tree cannot be checked")
		return
	}
	r.Tools.Git(b.Clone, "fetch", "-q", "origin", b.Base)
	if rc, tree, _ := r.Tools.Git(b.Clone, "rev-parse", run.MergeSHA+"^{tree}"); rc != 0 || firstLine(tree) != b.Members[i].Tree {
		r.stopBatch(b, batchStopped, fmt.Sprintf("the tree of %s after %s (%.12s) is not the tree the batch tested", b.Base, run.Task, run.MergeSHA))
		r.ownerAlert("hivemill-merge-batch", fmt.Sprintf("merge batch %s: %s after %s does not hold the tested tree; main CI tests it", b.ID, b.Base, run.Task))
		return
	}
	if b.next() >= 0 {
		b.Expires = time.Now().Add(refreshSlotTTL)
		_ = r.saveBatch(b)
		return
	}
	b.State = batchDone
	_ = r.saveBatch(b)
	r.Tools.Git(b.Clone, "update-ref", "-d", batchRef(b.ID))
	r.printf("merge batch %s (%s): all merged, %s holds the tested tree\n", b.ID, b.names(""), b.Base)
	r.batchEvent(b)
}

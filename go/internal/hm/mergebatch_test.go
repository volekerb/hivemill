package hm

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"factory/go/internal/gitx"
)

// batchGate is gate_cmd of the batch fixture: red on a checkout that holds a file named BAD.
const batchGate = "zz-batch-gate"

// batchFixture is a ci_gate none project on real git with one merging run per PR, all behind main (main changed a
// workflow file, so none may merge behind it without a refresh). A bare repo stands in for GitHub: the fake gh squash
// merges a PR onto its main as GitHub would, so main's tree after the merges is real.
type batchFixture struct {
	r     *Runner
	s     *SQLite
	bare  string
	work  string // the clone the fake GitHub squash merges in
	seed  string // the clone the test pushes from
	runs  []*Run
	heads []string // each PR's own head
	gates []string // the HEAD of every gate_cmd run
	merge []string // the tasks the fake GitHub merged, in order
	state map[string]string
	sha   map[string]string // PR url -> squash commit
}

// newBatchFixture makes one PR per change, judged in this order, with a green gate on its own head, and an active run
// T-0009 that holds the refresh slot so that the PRs wait (and register) on the first pass.
func newBatchFixture(t *testing.T, changes ...map[string]string) *batchFixture {
	t.Helper()
	r, s := testRunner(t, "")
	tmp := t.TempDir()
	f := &batchFixture{r: r, s: s, bare: filepath.Join(tmp, "origin.git"), work: filepath.Join(tmp, "gh"), seed: filepath.Join(tmp, "seed"),
		state: map[string]string{}, sha: map[string]string{}}
	repo := filepath.Join(tmp, "repo")
	for _, q := range []string{
		`ALTER TABLE goals ADD COLUMN intent TEXT`,
		`ALTER TABLE projects ADD COLUMN gate_cmd TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE projects ADD COLUMN gate_timeout_s INTEGER NOT NULL DEFAULT 3600`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`UPDATE projects SET gate_cmd=?, ci_gate='none', repo_path=? WHERE id='www'`, batchGate, repo); err != nil {
		t.Fatal(err)
	}
	terms := filepath.Join(tmp, "terms.txt")
	_ = os.WriteFile(terms, []byte("zz-private-term\n"), 0o600)
	_ = os.MkdirAll(filepath.Join(r.Env.Home, "ci"), 0o755)
	_ = os.WriteFile(filepath.Join(r.Env.Home, "ci", "scrub_allowlist.txt"), nil, 0o644)
	for k, v := range map[string]string{"noreply_email": "1+t@users.noreply.github.com", "scrub_terms_file": terms} {
		if _, err := s.db.Exec(`INSERT INTO config(key,value) VALUES(?,?)`, k, v); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.SetCfg("alert_cmd", "true")

	sh(t, tmp, "init", "-q", "--bare", "-b", "main", f.bare)
	sh(t, tmp, "clone", "-q", f.bare, f.seed)
	f.write(t, map[string]string{"README.md": "base\n", ".github/workflows/tests.yml": "on: push\n"})
	sh(t, f.seed, "add", "-A")
	sh(t, f.seed, "commit", "-q", "-m", "base")
	sh(t, f.seed, "push", "-q", "origin", "HEAD:main")
	for i, change := range changes {
		task := fmt.Sprintf("T-%04d", i+1)
		branch := "factory/" + strings.ToLower(task)
		sh(t, f.seed, "checkout", "-q", "-B", branch, "origin/main")
		f.write(t, change)
		sh(t, f.seed, "add", "-A")
		sh(t, f.seed, "commit", "-q", "-m", task+": change")
		sh(t, f.seed, "push", "-q", "origin", "HEAD:"+branch)
		f.heads = append(f.heads, sh(t, f.seed, "rev-parse", "HEAD"))
	}
	// main moves on: a workflow file, so every PR needs a refresh (behindOK never holds)
	f.mainCommit(t, ".github/workflows/tests.yml", "on: [push]\n")
	sh(t, tmp, "clone", "-q", f.bare, repo)
	sh(t, tmp, "clone", "-q", f.bare, f.work)

	o := gitx.Options{Home: r.Env.Home, Timeout: time.Minute}
	r.Tools.Git = func(dir string, args ...string) (int, string, string) { return gitx.RC(dir, o, args...) }
	r.Tools.Sh = func(dir string, _ time.Duration, _ []string, a ...string) (int, string) {
		if len(a) == 3 && a[2] == batchGate {
			f.gates = append(f.gates, sh(t, dir, "rev-parse", "HEAD"))
			if _, err := os.Stat(filepath.Join(dir, "BAD")); err == nil {
				return 1, "zz-gate: BAD found\n"
			}
			return 0, "zz-gate: ok\n"
		}
		return 0, ""
	}
	r.Tools.GH = f.gh(t)

	cmd, limit, err := r.readPRGate("www")
	if err != nil {
		t.Fatal(err)
	}
	judged := time.Now().Add(-time.Hour)
	for i := range changes {
		task := fmt.Sprintf("T-%04d", i+1)
		if i > 0 {
			if _, err := s.db.Exec(`INSERT INTO tasks(id,goal_id,title,spec,acceptance,status) VALUES(?,'G-001','zz-test task','spec','1. x - cmd:true => 0','in_progress')`, task); err != nil {
				t.Fatal(err)
			}
		}
		wt := filepath.Join(tmp, "wt-"+task)
		branch := "factory/" + strings.ToLower(task)
		sh(t, tmp, "clone", "-q", "-b", branch, f.bare, wt)
		head := f.heads[i]
		run := &Run{Task: task, Goal: "G-001", Project: "www", Repo: "zz-test/www", Base: "main", Branch: branch, Worktree: wt,
			Head: head, JudgeHead: head, LastGate: gatePassed(head), State: Merging, Round: 1, PRURL: fmt.Sprintf("https://github.com/zz-test/www/pull/%d", i+1),
			LocalCI:  &LocalCI{Head: head, Cmd: cmd, LimitS: int64(limit / time.Second)},
			Verdicts: []Verdict{{Verdict: "MERGE", TS: judged.Add(time.Duration(i) * time.Minute).UTC().Format(time.RFC3339)}}}
		run.CIPosted = fmt.Sprintf("%s:0", head)
		currentGateFixture(t, s, run)
		if err := s.PutRun(run); err != nil {
			t.Fatal(err)
		}
		if err := s.Verdict(task, run.PRURL, head, "pass", "MERGE", "zz-judge"); err != nil {
			t.Fatal(err)
		}
		f.state[run.PRURL] = "OPEN"
		f.runs = append(f.runs, run)
	}
	if err := s.PutRun(&Run{Task: "T-0009", Project: "www", Repo: "zz-test/www", Base: "main", State: Gated}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta("refresh_slot:zz-test/www", "T-0009 "+nowISO()); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *batchFixture) write(t *testing.T, files map[string]string) {
	t.Helper()
	for p, content := range files {
		full := filepath.Join(f.seed, p)
		_ = os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// mainCommit pushes a commit to main by another hand.
func (f *batchFixture) mainCommit(t *testing.T, path, content string) {
	t.Helper()
	sh(t, f.seed, "fetch", "-q", "origin")
	sh(t, f.seed, "checkout", "-q", "-B", "main", "origin/main")
	f.write(t, map[string]string{path: content})
	sh(t, f.seed, "add", "-A")
	sh(t, f.seed, "commit", "-q", "-m", "outside: "+path)
	sh(t, f.seed, "push", "-q", "origin", "HEAD:main")
}

func (f *batchFixture) branchHead(t *testing.T, run *Run) string {
	t.Helper()
	return sh(t, f.bare, "rev-parse", "refs/heads/"+run.Branch)
}

func (f *batchFixture) gh(t *testing.T) func(string, ...string) (int, string, string) {
	return func(_ string, args ...string) (int, string, string) {
		switch {
		case len(args) > 2 && args[0] == "pr" && args[1] == "view":
			i := slices.IndexFunc(f.runs, func(x *Run) bool { return x.PRURL == args[2] })
			if i < 0 {
				return 1, "", "no such PR"
			}
			run := f.runs[i]
			pr := map[string]any{"number": i + 1, "state": f.state[run.PRURL], "headRefOid": f.branchHead(t, run), "headRefName": run.Branch,
				"baseRefName": "main", "mergeable": "MERGEABLE", "title": run.Task + ": change", "body": "zz", "url": run.PRURL,
				"statusCheckRollup": []any{}}
			if sha := f.sha[run.PRURL]; sha != "" {
				pr["mergeCommit"] = map[string]any{"oid": sha}
				pr["mergedAt"] = nowISO()
			}
			b, _ := json.Marshal(pr)
			return 0, string(b), ""
		case len(args) > 2 && args[0] == "pr" && args[1] == "merge":
			i := slices.IndexFunc(f.runs, func(x *Run) bool { return x.PRURL == args[2] })
			at := slices.Index(args, "--match-head-commit")
			if i < 0 || at < 0 || !slices.Contains(args, "--squash") {
				return 1, "", "unexpected merge " + strings.Join(args, " ")
			}
			run := f.runs[i]
			if args[at+1] != f.branchHead(t, run) {
				return 1, "", "head moved"
			}
			sh(t, f.work, "fetch", "-q", "origin")
			sh(t, f.work, "checkout", "-q", "-B", "main", "origin/main")
			sh(t, f.work, "merge", "-q", "--squash", "origin/"+run.Branch)
			sh(t, f.work, "commit", "-q", "-m", run.Task+": change (#"+fmt.Sprint(i+1)+")")
			sh(t, f.work, "push", "-q", "origin", "HEAD:main")
			f.sha[run.PRURL], f.state[run.PRURL] = sh(t, f.work, "rev-parse", "HEAD"), "MERGED"
			f.merge = append(f.merge, run.Task)
			return 0, "", ""
		case args[0] == "pr":
			return 0, "", ""
		case args[0] == "run":
			return 0, "[]", ""
		case args[0] == "api" && strings.HasSuffix(args[1], "/protection"):
			return 0, "false", ""
		case args[0] == "api" && slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "/rules/branches/") }):
			return 0, "[[]]", ""
		case args[0] == "api":
			return 0, "1+t@users.noreply.github.com noreply@github.com", ""
		}
		return 1, "", "no"
	}
}

// pass is one merge pass over the merging runs, in queue order.
func (f *batchFixture) pass(t *testing.T) {
	t.Helper()
	for _, run := range f.runs {
		if run.State != Merging {
			continue
		}
		f.r.Merge(run)
		if err := f.s.PutRun(run); err != nil {
			t.Fatal(err)
		}
	}
}

// freeSlot ends the run that held the refresh slot while the PRs registered.
func (f *batchFixture) freeSlot(t *testing.T) {
	t.Helper()
	if err := f.s.PutRun(&Run{Task: "T-0009", Project: "www", Repo: "zz-test/www", Base: "main", State: Merged}); err != nil {
		t.Fatal(err)
	}
}

func (f *batchFixture) batch(t *testing.T) *mergeBatch {
	t.Helper()
	b := f.r.loadBatch("zz-test/www")
	if b == nil {
		t.Fatal("no merge batch recorded")
	}
	return b
}

func (f *batchFixture) events(t *testing.T) []Event {
	t.Helper()
	all, err := f.r.Log.Read()
	if err != nil {
		t.Fatal(err)
	}
	var out []Event
	for _, e := range all {
		if e.Event == "merge.batch" {
			out = append(out, e)
		}
	}
	return out
}

func (f *batchFixture) tree(t *testing.T, rev string) string {
	t.Helper()
	return sh(t, f.bare, "rev-parse", rev+"^{tree}")
}

// prGates leaves out the main CI runs after the merges (startMainCI): what is left ran on a PR or batch head.
func (f *batchFixture) prGates() []string {
	merged := map[string]bool{}
	for _, s := range f.sha {
		merged[s] = true
	}
	var out []string
	for _, g := range f.gates {
		if !merged[g] {
			out = append(out, g)
		}
	}
	return out
}

func threeChanges() []map[string]string {
	return []map[string]string{{"a.txt": "a\n"}, {"b.txt": "b\n"}, {"c.txt": "c\n"}}
}

func TestMergeBatchGreenMergesAllOnTheTestedTree(t *testing.T) {
	t.Parallel()
	f := newBatchFixture(t, threeChanges()...)
	f.pass(t)
	for _, run := range f.runs {
		if !strings.HasPrefix(run.MergeHold, "hold: waiting for T-0009") {
			t.Fatalf("%s: %q", run.Task, run.MergeHold)
		}
	}
	f.freeSlot(t)
	f.pass(t) // T-0001 takes the slot and forms the batch; the combined CI runs (inline here) and is green
	b := f.batch(t)
	if b.State != batchGreen || len(b.Members) != 3 || len(f.gates) != 1 || f.gates[0] != b.combined() {
		t.Fatalf("batch %+v, gate runs %v", b, f.gates)
	}
	if want := "hold: in merge batch with T-0001, T-0003"; !strings.HasPrefix(f.runs[1].MergeHold, want) {
		t.Fatalf("hold %q, want %q", f.runs[1].MergeHold, want)
	}
	f.pass(t)
	if !slices.Equal(f.merge, []string{"T-0001", "T-0002", "T-0003"}) {
		t.Fatalf("merged %v; holds %q %q %q", f.merge, f.runs[0].MergeHold, f.runs[1].MergeHold, f.runs[2].MergeHold)
	}
	for i, run := range f.runs {
		if run.State != Merged || run.Refreshes != 0 || f.branchHead(t, run) != f.heads[i] {
			t.Fatalf("%s: state %s, refreshes %d: merged at another head than the judged one", run.Task, run.State, run.Refreshes)
		}
	}
	b = f.batch(t)
	if b.State != batchDone || f.tree(t, "main") != sh(t, b.Clone, "rev-parse", b.combined()+"^{tree}") {
		t.Fatalf("batch %s: main's tree is not the tested tree", b.State)
	}
	if g := f.prGates(); len(g) != 1 || g[0] != b.combined() {
		t.Fatalf("gate_cmd ran on %v: want one run, on the combined commit", g)
	}
	ev := f.events(t)
	if len(ev) != 3 || ev[0].Data["state"] != batchTesting || ev[1].Data["state"] != batchGreen || ev[2].Data["state"] != batchDone {
		t.Fatalf("merge.batch events %+v", ev)
	}
	if m, _ := ev[2].Data["merged"].([]any); len(m) != 3 {
		t.Fatalf("done event %+v", ev[2].Data)
	}
	if rc, _, _ := f.r.Tools.Git(b.Clone, "rev-parse", "-q", "--verify", batchRef(b.ID)); rc == 0 {
		t.Fatal("the batch ref outlived the batch")
	}
}

func TestMergeBatchDropsConflictAndOverlap(t *testing.T) {
	t.Parallel()
	// T-0002 adds a directory where T-0001 adds a file: no shared path, but no clean merge either. T-0003 changes
	// T-0001's file: the train's rule keeps it out before any merge is tried.
	f := newBatchFixture(t, map[string]string{"dd": "file\n"}, map[string]string{"dd/x": "dir\n"}, map[string]string{"dd": "other\n"},
		map[string]string{"c.txt": "c\n"})
	f.pass(t)
	f.freeSlot(t)
	f.pass(t)
	b := f.batch(t)
	var tasks []string
	for _, m := range b.Members {
		tasks = append(tasks, m.Task)
	}
	if !slices.Equal(tasks, []string{"T-0001", "T-0004"}) || !slices.Equal(b.Dropped, []string{"T-0002"}) || b.State != batchGreen {
		t.Fatalf("members %v dropped %v state %s", tasks, b.Dropped, b.State)
	}
	if !strings.HasPrefix(f.runs[1].MergeHold, "hold: waiting for merge batch T-0001, T-0004") {
		t.Fatalf("left-out run holds %q", f.runs[1].MergeHold)
	}
	f.pass(t)
	if !slices.Equal(f.merge, []string{"T-0001", "T-0004"}) || f.batch(t).State != batchDone {
		t.Fatalf("merged %v, batch %s", f.merge, f.batch(t).State)
	}
	// the left-out runs go the single way: the next one takes the slot and refreshes alone
	f.pass(t)
	if f.runs[1].State == Merged || f.runs[2].State == Merged {
		t.Fatal("a run left out of the batch merged without a refresh")
	}
}

func TestMergeBatchRedFallsBackToSingleRefresh(t *testing.T) {
	t.Parallel()
	f := newBatchFixture(t, map[string]string{"a.txt": "a\n"}, map[string]string{"b.txt": "b\n"}, map[string]string{"BAD": "x\n"})
	f.pass(t)
	f.freeSlot(t)
	f.pass(t)
	b := f.batch(t)
	if b.State != batchRed || b.RC != 1 || len(f.merge) != 0 {
		t.Fatalf("batch %s rc %d, merged %v", b.State, b.RC, f.merge)
	}
	// the leader went on alone in the same pass: one refresh, as without batches
	if f.runs[0].Refreshes != 1 || f.branchHead(t, f.runs[0]) == f.heads[0] {
		t.Fatalf("leader refreshes %d, hold %q", f.runs[0].Refreshes, f.runs[0].MergeHold)
	}
	for _, run := range f.runs[1:] {
		if run.Refreshes != 0 || !strings.HasPrefix(run.MergeHold, "hold: waiting for T-0001") {
			t.Fatalf("%s: refreshes %d, hold %q", run.Task, run.Refreshes, run.MergeHold)
		}
		if !f.r.batchSkipped(run.Repo, run.Task, run.Head) {
			t.Fatalf("%s may be batched again at the head that went red", run.Task)
		}
	}
	if ev := f.events(t); len(ev) != 2 || ev[1].Data["state"] != batchRed {
		t.Fatalf("merge.batch events %+v", ev)
	}
}

func TestMergeBatchStopsWhenMainMovesOutside(t *testing.T) {
	t.Parallel()
	f := newBatchFixture(t, threeChanges()...)
	f.pass(t)
	f.freeSlot(t)
	f.pass(t)
	// T-0001 merges, then another hand pushes to main before T-0002's turn
	f.r.Merge(f.runs[0])
	_ = f.s.PutRun(f.runs[0])
	if !slices.Equal(f.merge, []string{"T-0001"}) {
		t.Fatalf("merged %v, hold %q", f.merge, f.runs[0].MergeHold)
	}
	f.mainCommit(t, "README.md", "outside\n")
	f.pass(t)
	b := f.batch(t)
	if b.State != batchStopped || !strings.Contains(b.Why, "moved outside the batch") || !slices.Equal(f.merge, []string{"T-0001"}) {
		t.Fatalf("batch %s (%s), merged %v", b.State, b.Why, f.merge)
	}
	if f.runs[1].State == Merged || f.runs[2].State == Merged {
		t.Fatal("a member merged on a main the batch did not test")
	}
	// T-0002, next in line, fell back to the single path in the same pass; T-0003 waits for it as today
	if f.runs[1].Refreshes != 1 || f.branchHead(t, f.runs[1]) == f.heads[1] {
		t.Fatalf("T-0002 refreshes %d, hold %q", f.runs[1].Refreshes, f.runs[1].MergeHold)
	}
	if f.runs[2].Refreshes != 0 || !strings.HasPrefix(f.runs[2].MergeHold, "hold: waiting for T-0002") {
		t.Fatalf("T-0003 refreshes %d, hold %q", f.runs[2].Refreshes, f.runs[2].MergeHold)
	}
}

func TestMergeBatchStopsWhenOutsideCommitConflicts(t *testing.T) {
	t.Parallel()
	f := newBatchFixture(t, threeChanges()...)
	f.pass(t)
	f.freeSlot(t)
	f.pass(t)
	f.mainCommit(t, "b.txt", "outside\n") // T-0002's file, before any member merged
	f.pass(t)
	b := f.batch(t)
	if b.State != batchStopped || len(f.merge) != 0 {
		t.Fatalf("batch %s (%s), merged %v", b.State, b.Why, f.merge)
	}
	if f.runs[1].State == Merged || f.runs[2].State == Merged {
		t.Fatal("a member merged on a main the batch did not test")
	}
}

func TestMergeBatchHeldMemberNeverMerged(t *testing.T) {
	t.Parallel()
	f := newBatchFixture(t, threeChanges()...)
	f.pass(t)
	f.freeSlot(t)
	f.pass(t)
	if f.batch(t).State != batchGreen {
		t.Fatalf("batch %s", f.batch(t).State)
	}
	// the owner holds T-0002 before the merges start
	f.runs[1].State, f.runs[1].MergeHold = Held, "held by hand"
	_ = f.s.PutRun(f.runs[1])
	f.pass(t)
	b := f.batch(t)
	if b.State != batchStopped || !strings.Contains(b.Why, "T-0002 left the merge step") {
		t.Fatalf("batch %s (%s)", b.State, b.Why)
	}
	if len(f.merge) != 0 {
		t.Fatalf("merged %v: the batch went on with a held member", f.merge)
	}
	f.pass(t) // the next pass decides afresh: T-0001 refreshes alone
	if f.runs[0].Refreshes != 1 || len(f.merge) != 0 || f.runs[1].State != Held {
		t.Fatalf("the leader did not fall back to its own refresh: refreshes %d, merged %v", f.runs[0].Refreshes, f.merge)
	}
}

func TestMergeBatchMaxOneIsTodaysPath(t *testing.T) {
	t.Parallel()
	f := newBatchFixture(t, threeChanges()...)
	if err := f.s.SetCfg("merge_batch_max", "1"); err != nil {
		t.Fatal(err)
	}
	f.pass(t)
	f.freeSlot(t)
	f.pass(t)
	if f.r.loadBatch("zz-test/www") != nil || f.s.Meta(batchWaitKey("zz-test/www")) != "" {
		t.Fatal("merge_batch_max=1 wrote batch state")
	}
	if f.runs[0].Refreshes != 1 || f.runs[1].Refreshes != 0 || !strings.HasPrefix(f.runs[1].MergeHold, "hold: waiting for T-0001") {
		t.Fatalf("refreshes %d/%d, hold %q", f.runs[0].Refreshes, f.runs[1].Refreshes, f.runs[1].MergeHold)
	}
	if len(f.gates) != 0 || len(f.merge) != 0 {
		t.Fatalf("gates %v merges %v before the refreshed head's own CI", f.gates, f.merge)
	}
}

func TestMergeBatchOneAtATimeAndNotOnRedMain(t *testing.T) {
	t.Parallel()
	f := newBatchFixture(t, threeChanges()...)
	f.pass(t)
	f.freeSlot(t)
	f.pass(t)
	before := f.s.Meta(batchKey("zz-test/www"))
	if f.batch(t).State != batchGreen {
		t.Fatalf("batch %s", f.batch(t).State)
	}
	// the red-main fix task gets past the open batch; it must not form a second one over it
	_ = f.s.SetRedMain("zz-test/www", map[string]any{"task": "T-0001", "by": "x"})
	_ = f.s.SetFactoryCfg("red_main_freeze", "1")
	in := MergeInput{Head: f.heads[0], Mergeable: "MERGEABLE", CI: "green", Files: []string{"a.txt"}}
	if f.r.formBatch(f.runs[0], in) {
		t.Fatal("a batch formed beside an open one")
	}
	if f.s.Meta(batchKey("zz-test/www")) != before {
		t.Fatal("the open batch record changed")
	}
	// with the batch gone, a red main still forms none
	_ = f.s.SetMeta(batchKey("zz-test/www"), "")
	if f.r.formBatch(f.runs[0], in) {
		t.Fatal("a batch formed on a red main")
	}
}

func TestSweepDropsJobsOfEndedBatches(t *testing.T) {
	f := newLocalCIFake(t, "none", "true")
	b := &mergeBatch{ID: "T-0001-1", Repo: "zz-test/www", Base: "main", State: batchTesting, Job: "batch-T-0001-" + headA[:12],
		Members: []batchMember{{Task: "T-0001", Commit: headA}, {Task: "T-0002", Commit: headA}}, Expires: time.Now().Add(time.Hour)}
	if err := f.r.saveBatch(b); err != nil {
		t.Fatal(err)
	}
	queued := func() *ciJob {
		return &ciJob{Task: "batch-T-0001", Batch: "zz-test/www", Head: headA, Cmd: "true", LimitS: 60, Queued: time.Now(), Started: time.Now(),
			Dir: t.TempDir()}
	}
	if err := f.r.saveCIJob(queued()); err != nil {
		t.Fatal(err)
	}
	f.r.sweepLocalCI()
	if len(f.r.ciJobs()) != 1 {
		t.Fatal("the job of a testing batch was dropped (it has no run)")
	}
	b.State = batchStopped
	_ = f.r.saveBatch(b)
	f.r.sweepLocalCI()
	if len(f.r.ciJobs()) != 0 {
		t.Fatal("the job of a stopped batch survived the sweep")
	}
}

func TestDecideBatchCoversBehindHead(t *testing.T) {
	in := MergeInput{PRState: "OPEN", Mergeable: "MERGEABLE", Head: "h", LaneVerdict: "pass", CI: "green", Tier: "T1", Behind: true,
		MergeClean: true, MainRun: "none", IdentityOK: true, PublicTextOK: true}
	if d := Decide(in); d.Action != "refresh" {
		t.Fatalf("without a batch: %+v", d)
	}
	in.Batch = "T-0001-1"
	if d := Decide(in); d.Action != "merge" {
		t.Fatalf("covered by a green batch: %+v", d)
	}
	in.Tier = "T3"
	if d := Decide(in); d.Action == "merge" {
		t.Fatalf("a batch skipped the tier rule: %+v", d)
	}
	in.Tier, in.RedMain = "T1", true
	if d := Decide(in); d.Action == "merge" {
		t.Fatalf("a batch skipped red main: %+v", d)
	}
}

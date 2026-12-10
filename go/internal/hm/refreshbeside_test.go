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

// besideFixture is a ci_gate none project on real git with two PRs off the same main: R (T-0001), whose refreshed head
// is being re-checked while it holds the refresh slot, and S (T-0002), judged with a green gate and ready to merge. A
// bare repo stands in for GitHub: the fake gh squash merges onto its main.
type besideFixture struct {
	r     *Runner
	s     *SQLite
	bare  string
	seed  string
	work  string
	runs  []*Run
	heads []string
	merge []string
	state map[string]string
	sha   map[string]string
}

const besideGate = "zz-beside-gate"

func newBesideFixture(t *testing.T, rChange, sChange map[string]string) *besideFixture {
	t.Helper()
	r, s := testRunner(t, "")
	tmp := t.TempDir()
	f := &besideFixture{r: r, s: s, bare: filepath.Join(tmp, "origin.git"), seed: filepath.Join(tmp, "seed"), work: filepath.Join(tmp, "gh"),
		state: map[string]string{}, sha: map[string]string{}}
	for _, q := range []string{
		`ALTER TABLE goals ADD COLUMN intent TEXT`,
		`ALTER TABLE projects ADD COLUMN gate_cmd TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE projects ADD COLUMN gate_timeout_s INTEGER NOT NULL DEFAULT 3600`,
		`INSERT INTO tasks(id,goal_id,title,spec,acceptance,status) VALUES('T-0002','G-001','zz-test task','spec','1. x - cmd:true => 0','in_progress')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`UPDATE projects SET gate_cmd=?, ci_gate='none' WHERE id='www'`, besideGate); err != nil {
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
	f.commit(t, "base", map[string]string{"README.md": "base\n", "a.txt": "a\n", ".github/workflows/tests.yml": "on: push\n"})
	sh(t, f.seed, "push", "-q", "origin", "HEAD:main")
	for i, change := range []map[string]string{rChange, sChange} {
		task := fmt.Sprintf("T-%04d", i+1)
		branch := "factory/" + strings.ToLower(task)
		sh(t, f.seed, "checkout", "-q", "-B", branch, "origin/main")
		f.commit(t, task+": change", change)
		sh(t, f.seed, "push", "-q", "origin", "HEAD:"+branch)
		f.heads = append(f.heads, sh(t, f.seed, "rev-parse", "HEAD"))
	}
	sh(t, tmp, "clone", "-q", f.bare, f.work)

	o := gitx.Options{Home: r.Env.Home, Timeout: time.Minute}
	r.Tools.Git = func(dir string, args ...string) (int, string, string) { return gitx.RC(dir, o, args...) }
	r.Tools.GH = f.gh(t)
	cmd, limit, err := r.readPRGate("www")
	if err != nil {
		t.Fatal(err)
	}
	judged := time.Now().Add(-time.Hour)
	for i := range f.heads {
		task := fmt.Sprintf("T-%04d", i+1)
		branch := "factory/" + strings.ToLower(task)
		wt := filepath.Join(tmp, "wt-"+task)
		sh(t, tmp, "clone", "-q", "-b", branch, f.bare, wt)
		head := f.heads[i]
		run := &Run{Task: task, Goal: "G-001", Project: "www", Repo: "zz-test/www", Base: "main", Branch: branch, Worktree: wt,
			Head: head, JudgeHead: head, LastGate: gatePassed(head), State: Merging, Round: 1, PRURL: fmt.Sprintf("https://github.com/zz-test/www/pull/%d", i+1),
			LocalCI: &LocalCI{Head: head, Cmd: cmd, LimitS: int64(limit / time.Second)}, CIPosted: head + ":0",
			Verdicts: []Verdict{{Verdict: "MERGE", TS: judged.Add(time.Duration(i) * time.Minute).UTC().Format(time.RFC3339)}}}
		currentGateFixture(t, s, run)
		if err := s.Verdict(task, run.PRURL, head, "pass", "MERGE", "zz-judge"); err != nil {
			t.Fatal(err)
		}
		f.state[run.PRURL] = "OPEN"
		f.runs = append(f.runs, run)
	}
	// R refreshed and is being re-checked: it holds the slot
	f.runs[0].State, f.runs[0].Refreshes = Gated, 1
	for _, run := range f.runs {
		if err := s.PutRun(run); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetMeta("refresh_slot:zz-test/www", "T-0001 "+nowISO()); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *besideFixture) commit(t *testing.T, msg string, files map[string]string) {
	t.Helper()
	for p, content := range files {
		full := filepath.Join(f.seed, p)
		_ = os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sh(t, f.seed, "add", "-A")
	sh(t, f.seed, "commit", "-q", "-m", msg)
}

// mainCommit pushes a commit to main by another hand.
func (f *besideFixture) mainCommit(t *testing.T, path, content string) {
	t.Helper()
	sh(t, f.seed, "fetch", "-q", "origin")
	sh(t, f.seed, "checkout", "-q", "-B", "main", "origin/main")
	f.commit(t, "outside: "+path, map[string]string{path: content})
	sh(t, f.seed, "push", "-q", "origin", "HEAD:main")
}

func (f *besideFixture) branchHead(t *testing.T, run *Run) string {
	t.Helper()
	return sh(t, f.bare, "rev-parse", "refs/heads/"+run.Branch)
}

func (f *besideFixture) gh(t *testing.T) func(string, ...string) (int, string, string) {
	return func(_ string, args ...string) (int, string, string) {
		find := func() *Run {
			for _, x := range f.runs {
				if len(args) > 2 && x.PRURL == args[2] {
					return x
				}
			}
			return nil
		}
		switch {
		case len(args) > 2 && args[0] == "pr" && args[1] == "view":
			run := find()
			if run == nil {
				return 1, "", "no such PR"
			}
			pr := map[string]any{"number": 1, "state": f.state[run.PRURL], "headRefOid": f.branchHead(t, run), "headRefName": run.Branch,
				"baseRefName": "main", "mergeable": "MERGEABLE", "title": run.Task + ": change", "body": "zz", "url": run.PRURL,
				"statusCheckRollup": []any{}}
			if sha := f.sha[run.PRURL]; sha != "" {
				pr["mergeCommit"], pr["mergedAt"] = map[string]any{"oid": sha}, nowISO()
			}
			b, _ := json.Marshal(pr)
			return 0, string(b), ""
		case len(args) > 2 && args[0] == "pr" && args[1] == "merge":
			run, at := find(), slices.Index(args, "--match-head-commit")
			if run == nil || at < 0 || args[at+1] != f.branchHead(t, run) {
				return 1, "", "refused"
			}
			sh(t, f.work, "fetch", "-q", "origin")
			sh(t, f.work, "checkout", "-q", "-B", "main", "origin/main")
			sh(t, f.work, "merge", "-q", "--squash", "origin/"+run.Branch)
			sh(t, f.work, "commit", "-q", "-m", run.Task+": change")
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

func (f *besideFixture) merge1(t *testing.T, run *Run) {
	t.Helper()
	f.r.Merge(run)
	if err := f.s.PutRun(run); err != nil {
		t.Fatal(err)
	}
}

func TestMergeBesideRefreshSharingNoFile(t *testing.T) {
	t.Parallel()
	f := newBesideFixture(t, map[string]string{"a.txt": "a refreshed\n"}, map[string]string{"c.txt": "c\n"})
	R, S := f.runs[0], f.runs[1]
	f.merge1(t, S)
	if !slices.Equal(f.merge, []string{"T-0002"}) || S.State != Merged {
		t.Fatalf("S held beside a refresh it shares no file with: %q", S.MergeHold)
	}
	all, _ := f.r.Log.Read()
	if !slices.ContainsFunc(all, func(e Event) bool { return e.Event == "merge.beside_refresh" && e.Data["holder"] == "T-0001" }) {
		t.Fatal("no merge.beside_refresh event")
	}
	// R's re-check ends; main moved under it by S only: its head is still fresh enough to merge, with no new refresh
	R.State = Merging
	f.merge1(t, R)
	if !slices.Equal(f.merge, []string{"T-0002", "T-0001"}) || R.State != Merged || R.Refreshes != 1 || f.branchHead(t, R) != f.heads[0] {
		t.Fatalf("R: state %s, refreshes %d, hold %q, merged %v", R.State, R.Refreshes, R.MergeHold, f.merge)
	}
}

func TestMergeBesideRefreshHeldOnSharedFile(t *testing.T) {
	t.Parallel()
	f := newBesideFixture(t, map[string]string{"a.txt": "a refreshed\n"}, map[string]string{"a.txt": "a by S\n", "c.txt": "c\n"})
	S := f.runs[1]
	f.merge1(t, S)
	if len(f.merge) != 0 || S.MergeHold != "hold: shares a.txt with T-0001's refresh (one refresh at a time per repo)" {
		t.Fatalf("merged %v, hold %q", f.merge, S.MergeHold)
	}
}

func TestMergeBesideRefreshHeldWhenItNeedsARefresh(t *testing.T) {
	t.Parallel()
	f := newBesideFixture(t, map[string]string{"a.txt": "a refreshed\n"}, map[string]string{"c.txt": "c\n"})
	f.mainCommit(t, ".github/workflows/tests.yml", "on: [push]\n") // every PR behind it needs a refresh
	S := f.runs[1]
	f.merge1(t, S)
	if len(f.merge) != 0 || S.Refreshes != 0 || S.MergeHold != "hold: waiting for T-0001 to merge (one refresh at a time per repo)" {
		t.Fatalf("merged %v, refreshes %d, hold %q", f.merge, S.Refreshes, S.MergeHold)
	}
}

func TestMergeBesideRefreshHeldOnStrictBase(t *testing.T) {
	t.Parallel()
	f := newBesideFixture(t, map[string]string{"a.txt": "a refreshed\n"}, map[string]string{"c.txt": "c\n"})
	_ = f.s.SetFactoryCfg("stale_policy", "strict")
	S := f.runs[1]
	f.merge1(t, S)
	if len(f.merge) != 0 || S.MergeHold != "hold: waiting for T-0001 to merge (one refresh at a time per repo)" {
		t.Fatalf("merged %v, hold %q", f.merge, S.MergeHold)
	}
	// strict protection on GitHub: the same
	g := newBesideFixture(t, map[string]string{"a.txt": "a refreshed\n"}, map[string]string{"c.txt": "c\n"})
	gh := g.r.Tools.GH
	g.r.Tools.GH = func(in string, args ...string) (int, string, string) {
		if args[0] == "api" && strings.HasSuffix(args[1], "/protection") {
			return 0, "true", ""
		}
		return gh(in, args...)
	}
	g.merge1(t, g.runs[1])
	if len(g.merge) != 0 || g.runs[1].MergeHold != "hold: waiting for T-0001 to merge (one refresh at a time per repo)" {
		t.Fatalf("strict protection: merged %v, hold %q", g.merge, g.runs[1].MergeHold)
	}
}

// The owner's "follow GitHub" rule: a strict flag with no required status checks is not enforced, so a PR behind main
// that shares no file with what main changed merges without a refresh, also beside another run's refresh; with required
// checks it stays strict and the PR waits to refresh as before.
func TestBehindMergesWhenStrictIsNotEnforced(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		protection string
		merges     bool
	}{{"no-required-checks", true}, {"true", false}} {
		t.Run(tc.protection, func(t *testing.T) {
			f := newBesideFixture(t, map[string]string{"a.txt": "a refreshed\n"}, map[string]string{"c.txt": "c\n"})
			gh := f.r.Tools.GH
			f.r.Tools.GH = func(in string, args ...string) (int, string, string) {
				if args[0] == "api" && strings.HasSuffix(args[1], "/protection") {
					return 0, tc.protection, ""
				}
				return gh(in, args...)
			}
			f.mainCommit(t, "d.txt", "d\n") // S is behind main now, with no shared file
			S := f.runs[1]
			f.merge1(t, S)
			if tc.merges && (S.State != Merged || S.Refreshes != 0 || f.branchHead(t, S) != f.heads[1]) {
				t.Fatalf("state %s, refreshes %d, hold %q: a behind PR needed a refresh under an unenforced strict flag", S.State, S.Refreshes, S.MergeHold)
			}
			if !tc.merges && (len(f.merge) != 0 || S.MergeHold != "hold: waiting for T-0001 to merge (one refresh at a time per repo)") {
				t.Fatalf("enforced strict: merged %v, hold %q", f.merge, S.MergeHold)
			}
		})
	}
}

func TestMergeBesideRefreshUnknownFilesHeld(t *testing.T) {
	t.Parallel()
	f := newBesideFixture(t, map[string]string{"a.txt": "a refreshed\n"}, map[string]string{"c.txt": "c\n"})
	S := f.runs[1]
	wait := "hold: waiting for T-0001 to merge (one refresh at a time per repo)"
	if got := f.r.besideRefresh(S, MergeInput{}, "T-0001"); got != wait {
		t.Fatalf("own files unknown: %q", got)
	}
	if got := f.r.besideRefresh(S, MergeInput{Files: []string{".github/workflows/x.yml"}}, "T-0001"); !strings.Contains(got, "changes .github/workflows/x.yml") {
		t.Fatalf("workflow change: %q", got)
	}
	R := f.runs[0]
	R.Branch = "factory/zz-gone" // the refreshing branch cannot be read
	_ = f.s.PutRun(R)
	if got := f.r.besideRefresh(S, MergeInput{Files: []string{"c.txt"}}, "T-0001"); got != wait {
		t.Fatalf("holder files unknown: %q", got)
	}
}

func TestFirstShared(t *testing.T) {
	for _, c := range []struct {
		a, b   []string
		f      string
		shared bool
	}{
		{[]string{"x"}, []string{"y"}, "", false},
		{[]string{"x", "y"}, []string{"y"}, "y", true},
		{nil, []string{"y"}, "", true},
		{[]string{"x"}, nil, "", true},
	} {
		if f, shared := firstShared(c.a, c.b); f != c.f || shared != c.shared {
			t.Errorf("firstShared(%v, %v) = %q %v", c.a, c.b, f, shared)
		}
	}
}

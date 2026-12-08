package hm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newBranchesFix is newCleanFix with one branch of each kind on origin, and a gh that lists their PRs. The task clone
// of T-0001 (factory/t-0001) belongs to a task that is not over, so clean keeps it.
func newBranchesFix(t *testing.T) *cleanFix {
	t.Helper()
	f := newCleanFix(t)
	f.exec(t, `ALTER TABLE projects ADD COLUMN gate_cmd TEXT NOT NULL DEFAULT ''`)
	f.exec(t, `UPDATE tasks SET status='building'`)
	f.exec(t, `UPDATE projects SET base_branch='main'`)

	// each branch is made in a second clone, so the project repository must fetch what it lacks
	other := filepath.Join(t.TempDir(), "other")
	zzGit(t, f.repo, "clone", "-q", f.origin, other)
	heads := map[string]string{}
	branch := func(name string, files ...string) {
		zzGit(t, other, "checkout", "-q", "-B", name, "origin/main")
		for _, file := range files {
			zzWrite(t, filepath.Join(other, file), file+"\n")
			zzGit(t, other, "add", file)
			zzGit(t, other, "commit", "-q", "-m", file)
		}
		zzGit(t, other, "push", "-q", "origin", name)
		heads[name] = zzGit(t, other, "rev-parse", "HEAD")
	}
	branch("pr/merged", "merged.txt")
	branch("pr/closed", "closed.txt")
	branch("pr/open", "open.txt")
	branch("hm/no-pr", "owner.txt")
	branch("hm/squashed", "one.txt", "two.txt") // two commits that main has as one
	branch("pr/moved", "moved.txt")
	branch("pr/fork", "fork.txt")
	branch("factory/t-0002", "reserved.txt")
	branch("factory/t-0003", "retry.txt") // T-0003 waits for a retry
	branch("hm/target")                   // an open PR targets it
	branch("hm/reverted", "undone.txt")
	branch("hm/indent", "code.py")
	zzGit(t, other, "checkout", "-q", "-B", "main", "origin/main")
	zzGit(t, other, "merge", "-q", "--squash", "hm/squashed")
	zzGit(t, other, "commit", "-q", "-m", "squashed")
	zzWrite(t, filepath.Join(other, "later.txt"), "later\n")
	zzGit(t, other, "add", "later.txt")
	zzGit(t, other, "commit", "-q", "-m", "later")
	zzGit(t, other, "cherry-pick", "hm/reverted") // main takes the change and then takes it back
	zzGit(t, other, "revert", "--no-edit", "HEAD")
	zzWrite(t, filepath.Join(other, "code.py"), "    code.py\n") // the same words, indented otherwise
	zzGit(t, other, "add", "code.py")
	zzGit(t, other, "commit", "-q", "-m", "indented")
	zzGit(t, other, "push", "-q", "origin", "main")
	zzGit(t, f.repo, "branch", "hm/local-old", "main")

	f.exec(t, `INSERT INTO tasks (id,goal_id,title,spec,acceptance,status,created,updated)
		SELECT 'T-0002',goal_id,'zz-test','spec','[]','queued',created,updated FROM tasks WHERE id='T-0001'`)
	if err := f.r.Reserve("T-0002", "held for a person"); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `INSERT INTO tasks (id,goal_id,title,spec,acceptance,status,created,updated)
		SELECT 'T-0003',goal_id,'zz-test','spec','[]','queued',created,updated FROM tasks WHERE id='T-0001'`)

	pr := func(n int, state, name, head string, fork bool) map[string]any {
		return map[string]any{"number": n, "state": state, "headRefName": name, "headRefOid": head, "isCrossRepository": fork}
	}
	list, err := json.Marshal([]map[string]any{
		pr(1, "MERGED", "pr/merged", heads["pr/merged"], false),
		pr(2, "CLOSED", "pr/closed", heads["pr/closed"], false),
		pr(3, "OPEN", "pr/open", heads["pr/open"], false),
		pr(4, "MERGED", "pr/moved", strings.Repeat("1", 40), false),
		pr(5, "MERGED", "pr/fork", heads["pr/fork"], true),
		{"number": 6, "state": "OPEN", "headRefName": "elsewhere", "baseRefName": "hm/target", "isCrossRepository": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.r.Tools.GH = func(_ string, args ...string) (int, string, string) {
		if strings.HasPrefix(strings.Join(args, " "), "pr list --repo zz-test/www --state all") {
			return 0, string(list), ""
		}
		return 1, "", "unexpected gh " + strings.Join(args, " ")
	}
	f.r.Tools.Git = func(repo string, args ...string) (int, string, string) {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		var out, errs bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errs
		rc := 0
		if err := cmd.Run(); err != nil {
			rc = 1
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				rc = ee.ExitCode()
			}
		}
		return rc, strings.TrimSpace(out.String()), strings.TrimSpace(errs.String())
	}
	return f
}

func TestBranchesAuditClassifies(t *testing.T) {
	f := newBranchesFix(t)
	got, err := f.r.BranchesAudit(context.Background(), "www", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]BranchRow{}
	for _, row := range got.Rows {
		rows[row.Location+" "+row.Name] = row
	}
	for _, c := range []struct {
		key, class, reason string
		pr, unique         int
	}{
		{"remote main", BranchKeep, "base branch", 0, 0},
		{"remote pr/merged", BranchDeletable, "PR #1 merged at this head", 1, 1},
		{"remote pr/closed", BranchDeletable, "PR #2 closed at this head", 2, 1},
		{"remote pr/open", BranchKeep, "open PR #3", 3, 1},
		{"remote hm/no-pr", BranchOwner, "unique commits and no PR", 0, 1},
		{"remote hm/squashed", BranchDeletable, "no unique commits vs the base branch", 0, 0},
		{"remote pr/moved", BranchOwner, "unique commits and the head is not the head of PR #4", 4, 1},
		{"remote pr/fork", BranchOwner, "unique commits and no PR", 0, 1},
		{"remote factory/t-0001", BranchKeep, "hivemill clean keeps worktree G-001-T-0001: task is building", 0, 1},
		{"worktree factory/t-0001", BranchKeep, "hivemill clean keeps worktree G-001-T-0001: task is building", 0, 1},
		{"remote factory/t-0002", BranchKeep, "task T-0002: reserved for an outside owner: held for a person", 0, 1},
		{"local hm/local-old", BranchDeletable, "no unique commits vs the base branch", 0, 0},
		{"local main", BranchKeep, "base branch", 0, 0},
		{"remote factory/t-0003", BranchKeep, "task T-0003 is queued", 0, 1},
		{"remote hm/target", BranchKeep, "open PR #6 targets it", 0, 0},
		{"remote hm/reverted", BranchOwner, "unique commits and no PR", 0, 1},
		{"remote hm/indent", BranchOwner, "unique commits and no PR", 0, 1},
		{"worktree main", BranchKeep, "base branch", 0, 0},
	} {
		row, ok := rows[c.key]
		if !ok {
			t.Errorf("%s: no row", c.key)
			continue
		}
		if row.Class != c.class || row.Reason != c.reason || row.PR != c.pr || row.Unique != c.unique || len(row.Head) != 40 {
			t.Errorf("%s: %s %q pr %d unique %d head %q, want %s %q pr %d unique %d", c.key, row.Class, row.Reason, row.PR,
				row.Unique, row.Head, c.class, c.reason, c.pr, c.unique)
		}
	}
	for _, totals := range []map[string]int{got.Classes, got.Locations} {
		sum := 0
		for _, n := range totals {
			sum += n
		}
		if sum != len(got.Rows) {
			t.Errorf("totals %v do not add up to %d rows", totals, len(got.Rows))
		}
	}
	var out bytes.Buffer
	got.Print(&out)
	for _, want := range []string{"UNIQUE", "#3 OPEN", "by class: KEEP ", "by location: remote "} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("table lacks %q:\n%s", want, out.String())
		}
	}

	// a second project on the same repository with an older base: the squashed work is not on that base
	zzGit(t, f.repo, "push", "-q", "origin", zzGit(t, f.repo, "rev-parse", "hm/local-old")+":refs/heads/release")
	f.exec(t, `INSERT INTO projects (id,name,repo_path,gh_repo,base_branch)
		SELECT 'www2','www2',repo_path,gh_repo,'release' FROM projects WHERE id='www'`)
	two, err := f.r.BranchesAudit(context.Background(), "www", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range two.Rows {
		if row.Location == "remote" && row.Name == "hm/squashed" && (row.Class != BranchOwner || row.Unique != 2) {
			t.Errorf("squashed against two bases: %s %q unique %d", row.Class, row.Reason, row.Unique)
		}
		if row.Location == "remote" && row.Name == "release" && row.Class != BranchKeep {
			t.Errorf("second base: %s %q", row.Class, row.Reason)
		}
	}
	f.exec(t, `DELETE FROM projects WHERE id='www2'`)

	// a cancelled task whose clone holds work that is nowhere else: clean would save it first, so it is not deletable
	f.exec(t, `UPDATE tasks SET status='cancelled', updated='2020-01-01T00:00:00Z' WHERE id='T-0001'`)
	zzWrite(t, filepath.Join(f.wt, "unsaved.txt"), "unsaved\n")
	dirty, err := f.r.BranchesAudit(context.Background(), "www", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range dirty.Rows {
		if row.Location == "worktree" && row.Name == "factory/t-0001" &&
			(row.Class != BranchKeep || !strings.Contains(row.Reason, "unsaved work")) {
			t.Errorf("unsaved worktree: %s %q", row.Class, row.Reason)
		}
	}

	// a clone commit that only the clone has: compared in the clone once the clone has the newest base commit
	zzGit(t, f.wt, "repack", "-q", "-a", "-d") // the clone stops sharing the objects of the repository
	if err := os.Remove(filepath.Join(f.wt, ".git", "objects", "info", "alternates")); err != nil {
		t.Fatal(err)
	}
	zzGit(t, f.wt, "add", "unsaved.txt")
	zzGit(t, f.wt, "commit", "-q", "-m", "clone only")
	stale := func() BranchRow {
		t.Helper()
		got, err := f.r.BranchesAudit(context.Background(), "www", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range got.Rows {
			if row.Location == "worktree" && row.Name == "factory/t-0001" {
				return row
			}
		}
		t.Fatal("no worktree row")
		return BranchRow{}
	}
	if row := stale(); row.Unique != -1 || row.Class != BranchKeep { // kept for its unsaved work, and not counted against a stale base
		t.Errorf("stale clone: unique %d %s %q", row.Unique, row.Class, row.Reason)
	}
	zzGit(t, f.wt, "fetch", "-q", "origin")
	if row := stale(); row.Unique != 2 {
		t.Errorf("fetched clone: unique %d %s %q", row.Unique, row.Class, row.Reason)
	}

	// an incomplete PR list must not turn into a report
	f.r.Tools.GH = func(string, ...string) (int, string, string) { return 1, "", "rate limit" }
	if _, err := f.r.BranchesAudit(context.Background(), "", time.Now()); err == nil || !strings.Contains(err.Error(), "rate limit") {
		t.Errorf("failed PR list: %v", err)
	}
}

func TestBranchesAuditReadOnly(t *testing.T) {
	f := newBranchesFix(t)
	refs := func() string {
		var all []string
		for _, dir := range []string{f.origin, f.repo, f.wt} {
			all = append(all, zzGit(t, dir, "for-each-ref", "--format=%(refname) %(objectname) %(symref)"),
				zzGit(t, dir, "worktree", "list", "--porcelain"))
		}
		return strings.Join(all, "\n--\n")
	}
	before := refs()
	if _, err := f.r.BranchesAudit(context.Background(), "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if after := refs(); after != before {
		t.Errorf("the audit changed refs:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// a branch deleted on origin after the listing must not fail the audit, and is never deletable
func TestBranchesAuditBranchGone(t *testing.T) {
	f := newBranchesFix(t)
	git, gone := f.r.Tools.Git, false
	f.r.Tools.Git = func(repo string, args ...string) (int, string, string) {
		if len(args) > 0 && args[0] == "fetch" && !gone {
			gone = true
			zzGit(t, f.origin, "update-ref", "-d", "refs/heads/hm/no-pr")
		}
		return git(repo, args...)
	}
	got, err := f.r.BranchesAudit(context.Background(), "www", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !gone {
		t.Fatal("the audit fetched nothing")
	}
	for _, row := range got.Rows {
		if row.Name == "hm/no-pr" && (row.Class != BranchOwner || row.Unique != -1) {
			t.Errorf("gone branch: %s %q unique %d", row.Class, row.Reason, row.Unique)
		}
		if row.Name == "pr/open" && row.Unique != 1 {
			t.Errorf("a branch still there was not fetched: unique %d %q", row.Unique, row.Reason)
		}
	}
}

// a task whose lock another hivemill process holds keeps its worktree and branch, and the audit leaves the lock free
func TestBranchesAuditLockedTask(t *testing.T) {
	f := newBranchesFix(t)
	f.exec(t, `UPDATE tasks SET status='done' WHERE id='T-0001'`)
	l := f.r.lock("T-0001", false)
	if l == nil {
		t.Fatal("no lock")
	}
	got, err := f.r.BranchesAudit(context.Background(), "www", time.Now())
	l.Close()
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range got.Rows {
		if row.Location == "worktree" && row.Name == "factory/t-0001" &&
			(row.Class != BranchKeep || !strings.Contains(row.Reason, "locked by another hivemill process")) {
			t.Errorf("locked task: %s %q", row.Class, row.Reason)
		}
	}
	if _, err := f.r.BranchesAudit(context.Background(), "www", time.Now()); err != nil {
		t.Fatal(err)
	}
	if l := f.r.lock("T-0001", false); l == nil {
		t.Error("the audit left the task locked")
	} else {
		l.Close()
	}
}

// a project with no base of its own works on the default branch: a branch landed only on the other project's base
// still has unique commits for it
func TestBranchesAuditDefaultBase(t *testing.T) {
	f := newBranchesFix(t)
	other := filepath.Join(t.TempDir(), "rel")
	zzGit(t, f.repo, "clone", "-q", f.origin, other)
	zzGit(t, other, "checkout", "-q", "-B", "release", "origin/main")
	zzWrite(t, filepath.Join(other, "rel.txt"), "rel\n")
	zzGit(t, other, "add", "rel.txt")
	zzGit(t, other, "commit", "-q", "-m", "rel")
	zzGit(t, other, "push", "-q", "origin", "release", "release:refs/heads/hm/relcopy")
	f.exec(t, `UPDATE projects SET base_branch='' WHERE id='www'`)
	f.exec(t, `INSERT INTO projects (id,name,repo_path,gh_repo,base_branch)
		SELECT 'www2','www2',repo_path,gh_repo,'release' FROM projects WHERE id='www'`)
	got, err := f.r.BranchesAudit(context.Background(), "www2", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range got.Rows {
		if row.Location == "remote" && row.Name == "hm/relcopy" {
			found = true
			if row.Class != BranchOwner || row.Unique != 1 {
				t.Errorf("work only on release: %s %q unique %d", row.Class, row.Reason, row.Unique)
			}
		}
	}
	if !found {
		t.Error("no hm/relcopy row")
	}
}

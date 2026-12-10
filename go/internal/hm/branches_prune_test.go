package hm

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// pruneFix is the branches fixture with pull refs on origin for the PRs that prove a delete, and an event counter.
func pruneFix(t *testing.T) *cleanFix {
	t.Helper()
	f := newBranchesFix(t)
	for n, name := range map[string]string{"1": "pr/merged", "2": "pr/closed", "3": "pr/open"} {
		zzGit(t, f.origin, "update-ref", "refs/pull/"+n+"/head", zzGit(t, f.origin, "rev-parse", "refs/heads/"+name))
	}
	return f
}

func originRefs(t *testing.T, f *cleanFix) string {
	t.Helper()
	return zzGit(t, f.origin, "for-each-ref", "--format=%(objectname) %(refname)")
}

func localRefs(t *testing.T, f *cleanFix) string {
	t.Helper()
	return zzGit(t, f.repo, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads")
}

func (f *cleanFix) eventCount(t *testing.T, action string) int {
	t.Helper()
	var n int
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM events WHERE action=?`, action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestBranchesPruneDryRunChangesNothing(t *testing.T) {
	f := pruneFix(t)
	remote, local := originRefs(t, f), localRefs(t, f)
	rep, err := f.r.BranchesPrune(context.Background(), PruneOptions{Project: "www", Remote: true, Branches: true}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if originRefs(t, f) != remote || localRefs(t, f) != local {
		t.Error("a dry run changed refs")
	}
	if n := f.eventCount(t, "branch-deleted") + f.eventCount(t, "branch-delete-refused"); n != 0 {
		t.Errorf("a dry run recorded %d events", n)
	}
	would := 0
	for _, row := range rep.Rows {
		if row.Action == pruneDelete {
			would++
		}
	}
	if would == 0 {
		t.Error("the dry run found nothing to delete")
	}
	var out bytes.Buffer
	rep.Print(&out)
	for _, want := range []string{"dry run", "would delete", "before:", "after:", "OWNER list", "hm/no-pr"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestBranchesPruneDeletesOnlyDeletable(t *testing.T) {
	f := pruneFix(t)
	rep, err := f.r.BranchesPrune(context.Background(), PruneOptions{Project: "www", Apply: true}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	remote := map[string]bool{}
	for _, line := range strings.Split(originRefs(t, f), "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			remote[f[1]] = true
		}
	}
	for _, gone := range []string{"pr/merged", "pr/closed", "hm/squashed"} {
		if remote["refs/heads/"+gone] {
			t.Errorf("%s is still on origin", gone)
		}
	}
	for _, kept := range []string{"main", "pr/open", "hm/no-pr", "pr/moved", "pr/fork", "factory/t-0001", "factory/t-0002",
		"factory/t-0003", "hm/target", "hm/reverted", "hm/indent"} {
		if !remote["refs/heads/"+kept] {
			t.Errorf("%s was deleted from origin", kept)
		}
	}
	if !remote["refs/pull/1/head"] {
		t.Error("a pull ref was deleted")
	}
	locals := localRefs(t, f)
	if strings.Contains(locals, "refs/heads/hm/local-old") || !strings.Contains(locals, "refs/heads/main") {
		t.Errorf("local branches after prune:\n%s", locals)
	}
	if n := f.eventCount(t, "branch-deleted"); n != 4 {
		t.Errorf("%d branch-deleted events, want 4", n)
	}
	if n := f.eventCount(t, "branch-delete-refused"); n != 0 {
		t.Errorf("%d refused events", n)
	}
	if rep.After[atRemote] != rep.Before[atRemote]-3 || rep.After[atLocal] != rep.Before[atLocal]-1 {
		t.Errorf("counts before %v after %v", rep.Before, rep.After)
	}
}

func TestBranchesPruneLeaseRefusesMovedBranch(t *testing.T) {
	f := pruneFix(t)
	git := f.r.Tools.Git
	moved := false
	f.r.Tools.Git = func(repo string, args ...string) (int, string, string) {
		if len(args) > 0 && args[0] == "push" && !moved { // after the checks, before the delete
			moved = true
			other := t.TempDir()
			zzGit(t, other, "clone", "-q", f.origin, other+"/c")
			zzGit(t, other+"/c", "checkout", "-q", "-B", "pr/merged", "origin/pr/merged")
			zzWrite(t, other+"/c/late.txt", "late\n")
			zzGit(t, other+"/c", "add", "late.txt")
			zzGit(t, other+"/c", "commit", "-q", "-m", "late")
			zzGit(t, other+"/c", "push", "-q", "origin", "pr/merged")
		}
		return git(repo, args...)
	}
	rep, err := f.r.BranchesPrune(context.Background(), PruneOptions{Project: "www", Apply: true, Remote: true}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !moved {
		t.Fatal("no push was tried")
	}
	if !strings.Contains(originRefs(t, f), "refs/heads/"+firstMoved(rep)) {
		t.Errorf("the moved branch %q was deleted", firstMoved(rep))
	}
	if f.eventCount(t, "branch-delete-refused") != 1 {
		t.Errorf("want one refused event")
	}
}

// firstMoved is the one branch the report says was refused.
func firstMoved(rep *PruneReport) string {
	for _, row := range rep.Rows {
		if row.Action == pruneRefused {
			return row.Name
		}
	}
	return "(none refused)"
}

func TestBranchesPruneApplyOwnerOnly(t *testing.T) {
	f := pruneFix(t)
	remote, local := originRefs(t, f), localRefs(t, f)
	for _, role := range []string{"task", "coder", "planner", "lead"} {
		f.exec(t, `INSERT INTO agents(name,role,status) VALUES(?,?,'live')`, "a-"+role, role)
		f.r.Env.Actor = "a-" + role
		if _, err := f.r.BranchesPrune(context.Background(), PruneOptions{Project: "www", Apply: true}, time.Now()); !errors.Is(err, ErrPruneOwnerOnly) {
			t.Errorf("%s: apply gave %v", role, err)
		}
		if _, err := f.r.BranchesPrune(context.Background(), PruneOptions{Project: "www"}, time.Now()); err != nil {
			t.Errorf("%s: the dry run gave %v", role, err)
		}
	}
	f.r.Env.Actor = "nobody"
	if _, err := f.r.BranchesPrune(context.Background(), PruneOptions{Project: "www", Apply: true}, time.Now()); !errors.Is(err, ErrPruneOwnerOnly) {
		t.Errorf("an unknown actor: %v", err)
	}
	if originRefs(t, f) != remote || localRefs(t, f) != local {
		t.Error("a refused apply changed refs")
	}
	f.r.Env.Actor = "owner"
	if _, err := f.r.BranchesPrune(context.Background(), PruneOptions{Project: "www", Apply: true, Branches: true}, time.Now()); err != nil {
		t.Errorf("the owner: %v", err)
	}
}

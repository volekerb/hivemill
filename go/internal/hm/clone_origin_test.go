package hm

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReusedCloneOriginBeforeFetch(t *testing.T) {
	for _, scenario := range []string{"match", "changed", "missing", "push override", "multiple", "project missing"} {
		t.Run(scenario, func(t *testing.T) {
			r, _, task := cowTestRunner(t)
			wt := filepath.Join(r.Env.Home, "worktrees", task.Goal+"-"+task.ID)
			if err := os.MkdirAll(filepath.Join(wt, ".git"), 0700); err != nil {
				t.Fatal(err)
			}
			expected := "https://github.com/example-org/project.git"
			bad := "https://user:private-value" + "@github.com/example-org/other.git"
			fetched := false
			r.Tools.Git = func(dir string, args ...string) (int, string, string) {
				if len(args) > 1 && args[0] == "remote" && args[1] == "get-url" {
					if dir == task.RepoPath {
						if scenario == "project missing" {
							return 1, "", bad
						}
						return 0, expected, ""
					}
					switch scenario {
					case "changed":
						return 0, bad, ""
					case "missing":
						return 1, "", bad
					case "multiple":
						return 0, expected + "\n" + bad, ""
					case "push override":
						if strings.Contains(strings.Join(args, " "), "--push") {
							return 0, bad, ""
						}
					}
					return 0, expected, ""
				}
				if args[0] == "fetch" {
					fetched = true
					return 0, "", ""
				}
				return 0, "", ""
			}
			_, err := r.Clone(task, "factory/t-0001")
			if scenario == "match" {
				if !fetched {
					t.Fatalf("matching origin did not reach fetch: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrRefused) || fetched {
				t.Fatalf("err=%v fetched=%v", err, fetched)
			}
			if strings.Contains(err.Error(), "private-value") {
				t.Fatal("credential leaked")
			}
		})
	}
}

func TestRemoteReusedCloneOrigin(t *testing.T) {
	r, _, _, x := startedClone(t)
	task, err := r.Store.Task(x.Task)
	if err != nil {
		t.Fatal(err)
	}
	before := mustGit(t, x.Worktree, "rev-parse", "HEAD")
	expected := mustGit(t, task.RepoPath, "remote", "get-url", "origin")
	bad := "https://user:private-value" + "@github.com/example-org/incorrect.git"
	for _, scenario := range []string{"changed", "missing", "push override", "multiple"} {
		t.Run(scenario, func(t *testing.T) {
			if strings.Contains("\n"+mustGit(t, x.Worktree, "remote")+"\n", "\norigin\n") {
				mustGit(t, x.Worktree, "remote", "remove", "origin")
			}
			mustGit(t, x.Worktree, "remote", "add", "origin", expected)
			switch scenario {
			case "changed":
				mustGit(t, x.Worktree, "remote", "set-url", "origin", bad)
			case "missing":
				mustGit(t, x.Worktree, "remote", "remove", "origin")
			case "push override":
				mustGit(t, x.Worktree, "remote", "set-url", "--push", "origin", bad)
			case "multiple":
				mustGit(t, x.Worktree, "remote", "set-url", "--add", "origin", bad)
			}
			_, err = r.remoteWorktree(x.Machine, x.RemoteHome, task, x.Branch)
			if err == nil || !strings.Contains(err.Error(), "origin differs") {
				t.Fatalf("expected origin refusal: %v", err)
			}
			if strings.Contains(err.Error(), "private-value") {
				t.Fatal("credential leaked")
			}
			if got := mustGit(t, x.Worktree, "rev-parse", "HEAD"); got != before {
				t.Fatal("refused clone changed HEAD")
			}
		})
	}
}

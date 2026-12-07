package hm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"factory/go/internal/workercred"
)

func TestSessionCredentialPolicy(t *testing.T) {
	r, s := testRunner(t, "")
	set := func(key, value string) {
		t.Helper()
		if _, err := s.db.Exec(`INSERT OR REPLACE INTO config(key,value) VALUES(?,?)`, key, value); err != nil {
			t.Fatal(err)
		}
	}
	if p, err := r.sessionCredentialPolicy(Launch{Role: "task"}, r.Env.UserHome); err != nil || p != "" {
		t.Fatal("unset policy must leave session unchanged", err)
	}
	set("worker_gh_roles", "coder,judge")
	set("worker_gh_repos", "org/repo,org/tools")
	for _, role := range []string{"task", "task-judge"} {
		p, err := r.sessionCredentialPolicy(Launch{Role: role, Name: "worker-1"}, "/opt/worker")
		var policy workercred.Session
		if err != nil || json.Unmarshal([]byte(p), &policy) != nil {
			t.Fatal(err)
		}
		if policy.TokenPath != "/opt/worker/.config/factory/gh-worker-rw-token" || len(policy.Repos) != 2 {
			t.Fatalf("wrong policy: %+v", policy)
		}
	}
	set("gh_rw_roles", "") // explicit blank must not restore the default write roles
	p, err := r.sessionCredentialPolicy(Launch{Role: "task", Name: "worker-1"}, r.Env.UserHome)
	if err != nil || !strings.Contains(p, "gh-worker-ro-token") {
		t.Fatal("blank write roles ignored", err)
	}
	set("gh_token_ro", filepath.Join(r.Env.UserHome, ".config/factory/custom-token"))
	p, err = r.sessionCredentialPolicy(Launch{Role: "task", Name: "worker-1"}, "/opt/worker")
	if err != nil || !strings.Contains(p, "/opt/worker/.config/factory/custom-token") {
		t.Fatal("placed token path not mapped", err)
	}
	if p, err := r.sessionCredentialPolicy(Launch{Role: "planner"}, r.Env.UserHome); err != nil || p != "" {
		t.Fatal("planner inherited coder policy", err)
	}
	if _, err := s.db.Exec(`DROP TABLE config`); err != nil {
		t.Fatal(err)
	}
	if _, err := r.sessionCredentialPolicy(Launch{Role: "task"}, r.Env.UserHome); err == nil {
		t.Fatal("failed policy read allowed spawn")
	}
}

func TestStartSessionChecksCredentialsBeforeLaunch(t *testing.T) {
	for _, machine := range []string{"", "worker-box"} {
		for _, refuse := range []bool{false, true} {
			t.Run(machine+map[bool]string{true: "refuse", false: "allow"}[refuse], func(t *testing.T) {
				r, s, f := herdrRunner(t)
				if _, err := s.db.Exec(`INSERT INTO config(key,value) VALUES('worker_gh_roles','coder'),('worker_gh_repos','org/repo')`); err != nil {
					t.Fatal(err)
				}
				checks := 0
				check := func(args []string) int {
					checks++
					if !strings.Contains(strings.Join(args, " "), "worker-credential session-check") {
						t.Fatal("wrong preflight")
					}
					if refuse {
						return 4
					}
					return 0
				}
				r.Tools.Sh = func(_ string, _ time.Duration, _ []string, args ...string) (int, string) { return check(args), "" }
				hc := r.Tools.HC
				r.Tools.HC = func(args ...string) (int, string, string) {
					if args[0] == "exec" && strings.Contains(strings.Join(args, " "), "session-check") {
						return check(args), "", ""
					}
					return hc(args...)
				}
				name := "claude-coder-check"
				_, err := r.StartSession(herdrTask(t, s), Launch{Role: "task", Name: name, Cwd: t.TempDir(), Model: "test", Effort: "medium", Machine: machine, PromptFile: r.Env.Home + "/roles/hivemill/task.md", Env: map[string]string{"GH_TOKEN": "wrong"}})
				if (err != nil) != refuse || checks != 1 {
					t.Fatalf("err=%v checks=%d", err, checks)
				}
				if refuse {
					for _, call := range f.calls {
						if call[0] == "run" {
							t.Fatal("refused worker launched")
						}
					}
					return
				}
				b, err := os.ReadFile(filepath.Join(r.Env.StateDir(), "spawn", name+".sh"))
				if err != nil || !strings.Contains(string(b), "worker-credential session ") || !strings.Contains(string(b), "claude --model") {
					t.Fatal("spawn bypasses credential wrapper", err)
				}
			})
		}
	}
}

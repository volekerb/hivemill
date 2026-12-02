package hm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func prContractRunner(t *testing.T) (*Runner, *SQLite, *string, *int) {
	t.Helper()
	r, s := testRunner(t, "contract-coder")
	if _, err := s.db.Exec(`INSERT INTO agents(name,role,goal_id,task_id,status) VALUES('contract-coder','task','G-001','T-0001','live')`); err != nil {
		t.Fatal(err)
	}
	branch := "factory/t-0001"
	calls := 0
	r.Tools.Git = func(string, ...string) (int, string, string) { return 0, branch, "" }
	r.Tools.GH = func(string, ...string) (int, string, string) {
		calls++
		return 0, "https://github.com/zz-test/www/pull/7\n", ""
	}
	return r, s, &branch, &calls
}
func TestPRWrapperRecordedBranchAndRoleBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, branch, recorded, role string
		allow                        bool
	}{
		{"own", "factory/t-0001", "", "task", true},
		{"coder", "factory/t-0001", "", "coder", true},
		{"recorded version", "factory/t-0001-v2", "factory/t-0001-v2", "task", true},
		{"unrecorded version", "factory/t-0001-v2", "", "task", false},
		{"foreign", "factory/t-0002-v2", "factory/t-0002-v2", "task", false},
		{"suffix", "factory/t-0001-v2-extra", "factory/t-0001-v2-extra", "task", false},
		{"prefix", "other/t-0001-v2", "other/t-0001-v2", "task", false},
		{"id suffix", "factory/t-00011", "factory/t-00011", "task", false},
		{"qa", "factory/t-0001", "", "qa", false},
		{"owner", "factory/t-0001", "", "owner", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, s, branch, calls := prContractRunner(t)
			*branch = tc.branch
			if _, err := s.db.Exec(`UPDATE tasks SET branch=? WHERE id='T-0001'`, tc.recorded); err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.Exec(`UPDATE agents SET role=? WHERE name='contract-coder'`, tc.role); err != nil {
				t.Fatal(err)
			}
			for _, action := range []string{"create", "ready"} {
				before := *calls
				_, err := r.PR(action, "T-0001: change", "body", "/wt")
				if (err == nil) != tc.allow || *calls-before != btoi(tc.allow) {
					t.Fatalf("%s err=%v calls=%d", action, err, *calls-before)
				}
			}
		})
	}
}
func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
func TestPRWrapperIgnoresEnvironmentTargets(t *testing.T) {
	r, _, _, _ := prContractRunner(t)
	t.Setenv("GH_REPO", "other/repo")
	t.Setenv("GH_HOST", "other.invalid")
	t.Setenv("FACTORY_TASK", "T-9999")
	called := false
	r.Tools.GH = func(_ string, args ...string) (int, string, string) {
		called = true
		if os.Getenv("GH_REPO") != "" || os.Getenv("GH_HOST") != "" || strings.Join(args, " ") != "pr ready factory/t-0001 --repo zz-test/www" {
			t.Fatalf("target override survived: %v", args)
		}
		return 0, "ready", ""
	}
	if _, err := r.PR("ready", "", "", "/wt"); err != nil || !called {
		t.Fatalf("err=%v called=%v", err, called)
	}
}
func TestPRWrapperPublicTitleAndBodyCaseInsensitive(t *testing.T) {
	for _, field := range []string{"title", "body"} {
		for _, slug := range []string{"zz-test/www", "ZZ-Test/WWW"} {
			t.Run(field+slug, func(t *testing.T) {
				r, s, _, calls := prContractRunner(t)
				if err := s.SetFactoryCfg("public_text_repos", slug); err != nil {
					t.Fatal(err)
				}
				if _, err := s.db.Exec(`UPDATE projects SET gh_repo='ZZ-TEST/Www'`); err != nil {
					t.Fatal(err)
				}
				term := "private-fixture-word"
				p := filepath.Join(t.TempDir(), "terms")
				if err := os.WriteFile(p, []byte(term+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
				t.Setenv("SCRUB_TERMS_FILE", p)
				title, body := "T-0001: change", "clean"
				if field == "title" {
					title += " " + term
				} else {
					body = term
				}
				_, err := r.PR("create", title, body, "/wt")
				if err == nil || strings.Contains(err.Error(), term) || *calls != 0 {
					t.Fatalf("err=%v calls=%d", err, *calls)
				}
			})
		}
	}
}

func TestPRWrapperConfigurationBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, repo, public string
		allow              bool
	}{
		{"missing repository", "", "", false},
		{"invalid repository", "bad repo", "", false},
		{"unreadable public terms", "zz-test/www", "zz-test/www", false},
		{"private owner term", "zz-test/www", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, s, _, calls := prContractRunner(t)
			if _, err := s.db.Exec(`UPDATE projects SET gh_repo=?`, tc.repo); err != nil {
				t.Fatal(err)
			}
			if err := s.SetFactoryCfg("public_text_repos", tc.public); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SCRUB_TERMS_FILE", filepath.Join(t.TempDir(), "missing"))
			_, err := r.PR("create", "T-0001: private-fixture-word", "body", "/wt")
			if (err == nil) != tc.allow || *calls != btoi(tc.allow) {
				t.Fatalf("err=%v calls=%d", err, *calls)
			}
		})
	}
}

package hm

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// preflightFixture is testRunner with a todo task T-0002 of project www and the PATH the gate sees set to one
// directory holding present-tool.
func preflightFixture(t *testing.T) (*Runner, *SQLite) {
	t.Helper()
	r, s := testRunner(t, "")
	for _, alter := range []string{`ALTER TABLE projects ADD COLUMN gate_cmd TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE projects ADD COLUMN gate_timeout_s INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE projects ADD COLUMN pr_gate_cmd TEXT NOT NULL DEFAULT ''`} {
		if _, err := s.db.Exec(alter); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`INSERT INTO tasks(id,goal_id,title,spec,acceptance,status,created,updated)
		VALUES('T-0002','G-001','zz-test todo','spec','1. x - cmd: true => exit 0','todo','x','x')`); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "present-tool"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	return r, s
}

func preflightBlocked(t *testing.T, r *Runner) (ready []Task, reasons []string) {
	t.Helper()
	ready, blocked, err := r.Queue([]string{"www"})
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range blocked {
		if b.Kind == BlockedPreflight {
			reasons = append(reasons, b.Task.ID+" "+b.Reason)
		}
	}
	return ready, reasons
}

func preflightHealth(r *Runner, now time.Time) string {
	for _, c := range r.OwnerChecks(now) {
		if c.Kind == "hivemill-preflight" {
			return c.Text
		}
	}
	return ""
}

func TestProjectPreflightNamesMissingTokenScope(t *testing.T) {
	r, s := preflightFixture(t)
	_ = s.SetCfg("projects", "www")
	git := r.Tools.Git
	r.Tools.Git = func(repo string, args ...string) (int, string, string) {
		if args[0] == "ls-tree" && slices.Contains(args, ".github/workflows") {
			return 0, ".github/workflows\n", ""
		}
		return git(repo, args...)
	}
	scopes, probes := "repo, read:org", 0
	r.Tools.GH = func(_ string, args ...string) (int, string, string) {
		if strings.Join(args, " ") == "api -i user" {
			probes++
			return 0, "HTTP/2.0 200 OK\r\nX-Oauth-Scopes: " + scopes + "\r\n\r\n{}", ""
		}
		return 1, "", "no"
	}

	ready, reasons := preflightBlocked(t, r)
	if len(ready) != 0 || len(reasons) != 1 || !strings.Contains(reasons[0], "T-0002 preflight: push token lacks the `workflow` scope") {
		t.Fatalf("ready %v, preflight reasons %q", ready, reasons)
	}
	if h := preflightHealth(r, time.Now()); !strings.Contains(h, "www: push token lacks the `workflow` scope") {
		t.Fatalf("health does not name the missing scope:\n%s", h)
	}
	if probes != 1 {
		t.Fatalf("the cached result was probed again: %d probes", probes)
	}

	// a session machine runs the push elsewhere, and a repo off github.com pushes with another credential
	_ = s.SetCfg("session_machines", "zz-worker1")
	if got := r.ProjectPreflight(Project{ID: "www", RepoPath: "/nonexistent", GHRepo: "zz-test/www"}); len(got) != 0 {
		t.Fatalf("with a session machine: %q", got)
	}
	_ = s.SetCfg("session_machines", "")
	if _, err := s.db.Exec(`INSERT INTO config(key,value) VALUES('worker_gh_roles','coder')`); err != nil {
		t.Fatal(err)
	}
	if got := r.ProjectPreflight(Project{ID: "www", RepoPath: "/nonexistent", GHRepo: "zz-test/www"}); len(got) != 0 {
		t.Fatalf("with a worker push token: %q", got)
	}
	_, _ = s.db.Exec(`DELETE FROM config WHERE key='worker_gh_roles'`)
	if got := r.ProjectPreflight(Project{ID: "www", RepoPath: "/nonexistent", GHRepo: "ghe.example/zz/www"}); len(got) != 0 {
		t.Fatalf("off github.com: %q", got)
	}

	// the owner adds the scope: the next probe (past the short cache of a failure) passes and the task is dispatched
	scopes = "repo, workflow"
	if got := r.projectPreflight("www", time.Now().Add(time.Minute)); len(got) == 0 {
		t.Fatal("a failure was probed again within its cache")
	}
	if got := r.ProjectPreflight(Project{ID: "www", RepoPath: "/nonexistent", GHRepo: "zz-test/www"}); len(got) != 0 {
		t.Fatalf("a token with the workflow scope: %q", got)
	}
	if got := r.projectPreflight("www", time.Now().Add(preflightFailTTL+time.Minute)); len(got) != 0 {
		t.Fatalf("after the cache: %q", got)
	}

	// a reply without a scopes header (fine-grained token) or a repo without workflows is never held on a guess
	r.Tools.GH = func(string, ...string) (int, string, string) { return 0, "HTTP/2.0 200 OK\r\n\r\n{}", "" }
	if got := r.ProjectPreflight(Project{ID: "www", RepoPath: "/nonexistent", GHRepo: "zz-test/www"}); len(got) != 0 {
		t.Fatalf("no scopes header: %q", got)
	}
	r.Tools.Git = git
	scopes = "repo"
	if got := r.ProjectPreflight(Project{ID: "www", RepoPath: "/nonexistent", GHRepo: "zz-test/www"}); len(got) != 0 {
		t.Fatalf("no workflow files: %q", got)
	}
}

func TestProjectPreflightNamesMissingGateTool(t *testing.T) {
	r, s := preflightFixture(t)
	_ = s.SetCfg("projects", "www")
	gate := "FOO=1 present-tool lint && zz-missing-tool build > out.log 2>&1; ./scripts/check.sh && echo ok"
	if _, err := s.db.Exec(`UPDATE projects SET gate_cmd=? WHERE id='www'`, gate); err != nil {
		t.Fatal(err)
	}
	ready, reasons := preflightBlocked(t, r)
	want := "T-0002 preflight: gate tool `zz-missing-tool` is not on PATH (gate `" + gate + "`)"
	if len(ready) != 0 || len(reasons) != 1 || !strings.HasPrefix(reasons[0], want) {
		t.Fatalf("ready %v, preflight reasons %q", ready, reasons)
	}
	for _, other := range []string{"present-tool", "out.log", "check.sh", "echo", "FOO"} {
		if strings.Contains(reasons[0], "`"+other+"`") {
			t.Fatalf("%s named as missing: %s", other, reasons[0])
		}
	}
	if h := preflightHealth(r, time.Now()); !strings.Contains(h, "www: gate tool `zz-missing-tool` is not on PATH") {
		t.Fatalf("health does not name the missing tool:\n%s", h)
	}

	// a new gate command is probed at once, without waiting for the cache
	if _, err := s.db.Exec(`UPDATE projects SET gate_cmd='present-tool test' WHERE id='www'`); err != nil {
		t.Fatal(err)
	}
	if ready, reasons := preflightBlocked(t, r); len(ready) != 1 || len(reasons) != 0 {
		t.Fatalf("after the gate changed: ready %v, preflight reasons %q", ready, reasons)
	}
	if h := preflightHealth(r, time.Now()); h != "" {
		t.Fatalf("health after the fix: %s", h)
	}
}

func TestProjectPreflightGateTools(t *testing.T) {
	for cmd, want := range map[string]string{
		"pnpm install && pnpm test":                         "pnpm",
		"cd web && CI=1 npm ci; npx vitest run > log 2>&1":  "npm npx",
		"if command -v cargo; then cargo test; fi":          "cargo",
		"make -C go test || { echo failed; exit 1; }":       "",
		"$HOME/bin/gate && ./run.sh && /usr/bin/env go vet": "",
		"(uv run pytest) | tee out":                         "",
		`bash -c "unterminated`:                             "",
		"shopt -s globstar; declare -x A=1; npm test":       "npm",
		"2>/dev/null cargo build":                           "cargo",
		"check() { make test; }; check":                     "",
		"case $X in a|b) go test;; esac":                    "",
		". .venv/bin/activate && pytest":                    "",
		"diff <(sort a) <(sort b)":                          "",
		"(( n++ )) && make":                                 "",
		"x=(a b); echo $x":                                  "",
		"PATH+=:/opt/x; mytool":                             "",
		"[[ -f go.mod && -d go ]] && go test ./...":         "",
		"# full suite\nmake test":                           "",
		"python3 - <<EOF\nimport os; print(1)\nEOF":         "",
		"time -p make test":                                 "make",
		"[ -f go.mod ] && go test ./...":                    "",
		"cp $(which protoc) bin && make":                    "",
		"if true; then cargo test; fi":                      "cargo",
		"export PATH=$PWD/bin:$PATH; mytool":                "",
	} {
		if got := strings.Join(gateTools(cmd), " "); got != want {
			t.Errorf("gateTools(%q) = %q, want %q", cmd, got, want)
		}
	}
}

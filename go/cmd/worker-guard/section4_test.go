package main

import (
	"database/sql"
	"encoding/json"
	_ "modernc.org/sqlite"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The rules of section 4 (Edit/Write persist rules, Read/Grep terms rule, the decisions that read the factory DB and
// are the Python hook's), through the real binary. Each payload is also run through the Python hook and must give
// the same exit and stderr.

const pyHook = "../../../roles/hooks/worker-guard"

func hasEnv(env []string, name string) bool {
	for _, e := range env {
		if strings.HasPrefix(e, name+"=") {
			return true
		}
	}
	return false
}

func absHook(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs(pyHook)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("the checkout marker is needed: %v", err)
	}
	return p
}

func passwdHome(t *testing.T) string {
	t.Helper()
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	return u.HomeDir
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// seedDB creates a factory DB in a new temp home with the given statements (sqlite is Python's: the Go binary
// opens none) and returns the home.
func seedDB(t *testing.T, stmts ...string) string {
	t.Helper()
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(home, "db/factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	rows := func(query string) map[string]string {
		out := map[string]string{}
		r, err := db.Query(query)
		if err != nil {
			return out
		}
		defer r.Close()
		for r.Next() {
			var k string
			var v sql.NullString
			if err := r.Scan(&k, &v); err != nil {
				t.Fatal(err)
			}
			if v.Valid && v.String != "" {
				out[k] = v.String
			}
		}
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	doc := map[string]any{"version": 1, "generated_at": time.Now().UTC().Format(time.RFC3339), "config": rows("SELECT key,value FROM config"), "agent_goals": rows("SELECT name,goal_id FROM agents"), "task_worktrees": rows("SELECT id,worktree FROM tasks")}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "run"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "run/guard-export.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}

	return home
}

func bashPayload(cmd string) []byte {
	return []byte(`{"tool_name":"Bash","tool_input":{"command":` + jsonString(cmd) + `}}`)
}

// withTerms adds an exported terms file to env, as spawn does for the workers: the terms roles are then decided by
// Go itself instead of being delegated for the DB's scrub_terms_file key.
func withTerms(t *testing.T, env ...string) []string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "terms.txt")
	if err := os.WriteFile(f, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return append(env, "SCRUB_TERMS_"+"FILE="+f)
}

// runGuard checks a payload through the real Go entry point. Callers assert the expected verdict.
func runGuard(t *testing.T, hook string, payload []byte, env []string, role string) (int, string) {
	t.Helper()
	return call(t, payload, env, "--role", role, "--py-hook", hook)
}

// Edit/Write payloads: a write to a shell init file is refused, a write under the worktree is allowed (acceptance 5).
func TestEditWriteThroughBinary(t *testing.T) {
	home := passwdHome(t)
	wt, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, tool, path string
		code             int
	}{
		{"bashrc", "Write", home + "/.bashrc", 2},
		{"gitconfig by Edit", "Edit", home + "/.gitconfig", 2},
		{"tilde", "Write", "~/.zshrc", 2},
		{"HOME variable", "Write", "$HOME/.profile", 2},
		{"git config tree", "MultiEdit", home + "/.config/git/config", 2},
		{"dotdot", "Write", home + "/x/../.bashrc", 2},
		{"repo config of a clone", "Write", wt + "/.git/config", 2},
		{"under the worktree", "Write", wt + "/new_file.txt", 0},
		{"relative path", "Edit", "docs/x.md", 0},
		{"notebook path", "NotebookEdit", home + "/.bashrc", 2},
	}
	hook := absHook(t)
	for _, c := range cases {
		payload := `{"tool_name":"` + c.tool + `","tool_input":{"file_path":` + jsonString(c.path) + `,"content":"x"}}`
		if c.tool == "NotebookEdit" {
			payload = `{"tool_name":"NotebookEdit","tool_input":{"notebook_path":` + jsonString(c.path) + `}}`
		}
		if code, stderr := runGuard(t, hook, []byte(payload), nil, "coder"); code != c.code {
			t.Errorf("%s: exit %d %q, want %d", c.name, code, stderr, c.code)
		}
	}
}

// A Read/Grep aimed at the owner-terms file is refused for the terms roles.
func TestTermsToolThroughBinary(t *testing.T) {
	dir := t.TempDir()
	terms := filepath.Join(dir, "terms.txt")
	if err := os.WriteFile(terms, []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hook := absHook(t)
	env := []string{"SCRUB_TERMS_FILE=" + terms}
	for _, c := range []struct {
		payload string
		role    string
		code    int
	}{
		{`{"tool_name":"Read","tool_input":{"file_path":` + jsonString(terms) + `}}`, "coder", 2},
		{`{"tool_name":"Read","tool_input":{"file_path":` + jsonString(terms) + `}}`, "scout", 0},
		{`{"tool_name":"Grep","tool_input":{"pattern":"s","path":` + jsonString(dir) + `}}`, "qa", 2},
		{`{"tool_name":"Grep","tool_input":{"pattern":"s","path":"/nonexistent-dir"}}`, "qa", 0},
		{`{"tool_name":"Read","tool_input":{"file_path":"$SCRUB_TERMS_FILE"}}`, "pm", 2},
		{`{"tool_name":"Read","tool_input":{}}`, "coder", 2},
		{`{"tool_name":"Read","tool_input":{"file_path":"/etc/hostname"}}`, "coder", 0},
	} {
		if code, stderr := runGuard(t, hook, []byte(c.payload), env, c.role); code != c.code {
			t.Errorf("%s as %s: exit %d %q, want %d", c.payload, c.role, code, stderr, c.code)
		}
	}
}

// own_goal comes from the guard export (T-0767): the same exit and stderr as the Python hook, and no Python is run for
// it (the hook path given is unreadable, so any delegation would exit 2 with "failing closed").
func TestOwnGoalFromExport(t *testing.T) {
	hook := absHook(t)
	home := seedDB(t,
		"CREATE TABLE agents (name TEXT PRIMARY KEY, role TEXT, goal_id TEXT)",
		"INSERT INTO agents VALUES ('coder-t-9', 'coder', 'G-005')",
		"INSERT INTO agents VALUES ('nogoal', 'coder', NULL)")
	missing := filepath.Join(t.TempDir(), "missing.py")
	for _, c := range []struct {
		cmd, agent string
		code       int
	}{
		{"factory goal show G-005", "coder-t-9", 0},
		{"factory goal show G-006", "coder-t-9", 2},
		{"factory goal show G-005", "nogoal", 2},
		{"factory goal show G-005", "ghost", 2},
		{"factory goal list", "coder-t-9", 2},
		{"factory task show T-1", "coder-t-9", 0},
	} {
		env := withTerms(t, "FACTORY_HOME="+home, "FACTORY_AGENT="+c.agent)
		if code, stderr := runGuard(t, hook, bashPayload(c.cmd), env, "coder"); code != c.code {
			t.Errorf("%q as %s: exit %d %q, want %d", c.cmd, c.agent, code, stderr, c.code)
		}
		code, stderr := call(t, bashPayload(c.cmd), env, "--role", "coder", "--py-hook", missing)
		if code != c.code || strings.Contains(stderr, "Python hook") {
			t.Errorf("%q as %s without a Python hook: exit %d %q, want %d and no delegation", c.cmd, c.agent, code, stderr, c.code)
		}
	}
}

// T-1617: the three read-only pm commands the guard refused on 2026-11-15 pass (own-goal task list, an awk filter over
// gh pr diff output, a factory heredoc body holding a regex quantifier), and each neighbouring form stays refused.
// Through the real binary and the Python hook, which must agree on exit and stderr.
func TestPmReadOnlyAllows(t *testing.T) {
	hook := absHook(t)
	secrets := filepath.Join(t.TempDir(), "factory") // the directory name is a terms name, as on the live box
	if err := os.MkdirAll(secrets, 0o755); err != nil {
		t.Fatal(err)
	}
	terms := filepath.Join(secrets, "scrub-terms.txt")
	if err := os.WriteFile(terms, []byte("zebracorp\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	home := seedDB(t,
		"CREATE TABLE config (key TEXT PRIMARY KEY, value TEXT)",
		"INSERT INTO config VALUES ('scrub_terms_file', '"+terms+"')",
		"CREATE TABLE agents (name TEXT PRIMARY KEY, role TEXT, goal_id TEXT)",
		"INSERT INTO agents VALUES ('pm-t-9', 'pm', 'G-058')",
		"INSERT INTO agents VALUES ('nogoal', 'pm', NULL)")
	work := t.TempDir()
	lb, rb := "{", "}"
	brace := secrets + "/" + lb + "s,x" + rb + "*"
	q34, q12 := lb+"3,4"+rb, lb+"1,2"+rb
	heredoc := "factory task update T-1607 --acceptance - <<'EOF'\n1. grep -cE 'T-[0-9]" + q34 + "' out.txt -> 3 (factory)\nEOF"
	awkOK := "gh pr diff 703 | awk '/factory_cli/" + lb + `split($0,a,"/");print(a[2])` + rb + "'"
	awkBad := func(tail string) string {
		return "gh pr diff 703 | awk '/factory_cli/" + lb + `split($0,a,",");` + tail + rb + "'"
	}
	for _, c := range []struct {
		cmd, role, agent string
		code             int
	}{
		{"factory task list --goal G-058", "pm", "pm-t-9", 0},
		{"factory task list --goal=G-058", "pm", "pm-t-9", 0},
		{awkOK, "pm", "pm-t-9", 0},
		{"git diff origin/main...HEAD | sed -nE 's/^factory" + q12 + "//p' | sort | uniq -c | head -3", "pm", "pm-t-9", 0},
		{heredoc, "pm", "pm-t-9", 0},
		{heredoc, "coder", "pm-t-9", 0},

		{"factory task list", "pm", "pm-t-9", 2},
		{"factory task list --goal G-059", "pm", "pm-t-9", 2},
		{"factory task list --goal G-058 --all", "pm", "pm-t-9", 2},
		{"factory task --goal G-058 list", "pm", "pm-t-9", 2},
		{"factory task ready --goal G-058", "pm", "pm-t-9", 2},
		{"factory task list --goal G-058", "pm", "nogoal", 2},
		{"factory task list --goal G-058", "pm", "ghost", 2},
		{"factory task list --goal G-058", "coder", "pm-t-9", 2},
		{"factory task list --goal G-058", "qa", "pm-t-9", 2},
		{awkBad(`system("id")`), "pm", "pm-t-9", 2},
		{awkBad(`print>"out"`), "pm", "pm-t-9", 2},
		{awkBad(`print|"sh"`), "pm", "pm-t-9", 2},
		{awkBad(`"id"|getline`), "pm", "pm-t-9", 2},
		{awkOK + " " + brace, "pm", "pm-t-9", 2},
		{"gh pr diff 703 | sed -i 's/factory" + q12 + "/x/' f", "pm", "pm-t-9", 2},
		{"gh pr diff 703 | sed -n 's/factory" + q12 + "/x/p' -i f", "pm", "pm-t-9", 2},
		{"gh pr diff 703 | sed -n 's/factory" + q12 + "/x/w out'", "pm", "pm-t-9", 2},
		{"gh pr diff 703 | sed 's/factory" + q12 + "/x/e'", "pm", "pm-t-9", 2},
		{"factory task update T-1 --acceptance - <<'EOF'\ncat " + terms + "\nEOF", "pm", "pm-t-9", 2},
		{"factory task update T-1 --acceptance - <<'EOF'\nx" + q12 + "\nEOF\ncat " + brace, "pm", "pm-t-9", 2},
		{"factory task update T-1 --acceptance - <<EOF\nx" + q12 + "\nEOF", "pm", "pm-t-9", 2},
		{"cat <<'EOF'\nfactory x" + q12 + "\nEOF", "pm", "pm-t-9", 2},
	} {
		env := []string{"FACTORY_HOME=" + home, "FACTORY_AGENT=" + c.agent, "HOME=" + work, "SCRUB_TERMS_" + "FILE=" + terms}
		payload := []byte(`{"tool_name":"Bash","tool_input":{"command":` + jsonString(c.cmd) + `},"cwd":` + jsonString(work) + `}`)
		if code, stderr := runGuard(t, hook, payload, env, c.role); code != c.code {
			t.Errorf("%q as %s/%s: exit %d %q, want %d", c.cmd, c.role, c.agent, code, stderr, c.code)
		}
	}
}

// The test_sandbox config is read by the Python hook: the blocked uv/uvx runner forms exit 2 with test_sandbox=1 and
// 0 without it (acceptance 8; forms from tests/test_worker_guard_uv_runner.py, expectations from the Python hook).
func TestUvRunnersWithSeededTestSandbox(t *testing.T) {
	hook := absHook(t)
	on := seedDB(t, "CREATE TABLE config (key TEXT PRIMARY KEY, value TEXT)", "INSERT INTO config VALUES ('test_sandbox', '1')")
	off := seedDB(t, "CREATE TABLE config (key TEXT PRIMARY KEY, value TEXT)")
	const url = "https://pypi.example.org/simple"
	blocked := []string{
		"uvx pytest", "uvx --from x pytest", "uvx pytest==8.0", "uv tool run pytest", "uv --quiet tool run py.test",
		"uvx --from x unittest", "uvx 'pytest >=8'", "uvx 'pytest 8'", "uvx --index-url " + url + " pytest",
		"uv -q tool run pytest", "uv tool -q run pytest", "uv tool uvx pytest", "uvx 'pytest[testing]'",
	}
	allowed := []string{"uvx ruff", "uv tool run black", "uvx pytest-cov", "uvx 'ruff >=0.5'"}
	for _, role := range []string{"coder"} { // qa runs the same code: internal/guard/uvseed_test.go covers both roles
		for _, c := range blocked {
			c = withTestPath(c)
			for _, w := range []struct {
				home string
				want int
			}{{on, 2}, {off, 0}} {
				env := withTerms(t, "FACTORY_HOME="+w.home)
				if code, stderr := runGuard(t, hook, bashPayload(c), env, role); code != w.want {
					t.Errorf("%s %q (home %s): exit %d %q, want %d", role, c, w.home, code, stderr, w.want)
				}
			}
		}
		for _, c := range allowed {
			env := withTerms(t, "FACTORY_HOME="+on)
			if code, stderr := runGuard(t, hook, bashPayload(c), env, role); code != 0 {
				t.Errorf("%s %q: exit %d %q, want 0", role, c, code, stderr)
			}
		}
	}
	// other roles are not routed
	env := withTerms(t, "FACTORY_HOME="+on)
	if code, stderr := runGuard(t, hook, bashPayload("uvx pytest"), env, "pm"); code != 0 {
		t.Errorf("pm uvx pytest: exit %d %q, want 0", code, stderr)
	}
}

// The public-text rule is on only when the DB says so, and a coder's push is pinned to the worktree recorded in the
// DB: with a DB file both go to Python, which decides.
func TestPublicTextAndPushPinDelegate(t *testing.T) {
	hook := absHook(t)
	wt, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	off := seedDB(t, "CREATE TABLE config (key TEXT PRIMARY KEY, value TEXT)",
		"CREATE TABLE tasks (id TEXT PRIMARY KEY, worktree TEXT)", "INSERT INTO tasks VALUES ('T-9', '"+wt+"')")
	on := seedDB(t, "CREATE TABLE config (key TEXT PRIMARY KEY, value TEXT)", "INSERT INTO config VALUES ('frozen_repos', 'o/frozen')")
	for _, home := range []string{off, on} {
		for _, cmd := range []string{"git commit -m x", "git tag -a v1 -m x", "gh pr create --title t --body b",
			"gh api repos/o/r/issues -f title=t", "git status", "git push origin HEAD:factory/t-9"} {
			env := withTerms(t, "FACTORY_HOME="+home, "FACTORY_AGENT=coder-t-9")
			payload := []byte(`{"tool_name":"Bash","tool_input":{"command":` + jsonString(cmd) + `},"cwd":` + jsonString(wt) + `}`)
			want := 0
			if home == on && cmd == "git push origin HEAD:factory/t-9" {
				want = 2
			}
			if code, stderr := runGuard(t, hook, payload, env, "coder"); code != want {
				t.Errorf("%q: exit %d %s, want %d", cmd, code, stderr, want)
			}
		}
	}
}

// The scrub_terms_file config key is read by the Python hook: with no exported terms file the Go binary asks it, so a
// terms file known only to the DB is protected exactly as in Python (Bash, Read and Grep).
func TestTermsFileKnownOnlyToTheDB(t *testing.T) {
	hook := absHook(t)
	dir := t.TempDir()
	terms := filepath.Join(dir, "owner-terms.txt")
	if err := os.WriteFile(terms, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	home := seedDB(t, "CREATE TABLE config (key TEXT PRIMARY KEY, value TEXT)",
		"INSERT INTO config VALUES ('scrub_terms_file', '"+terms+"')")
	env := []string{"FACTORY_HOME=" + home}
	for _, c := range []struct {
		payload string
		role    string
		code    int
	}{
		{string(bashPayload("cat " + terms)), "coder", 2},
		{string(bashPayload("ls -la")), "coder", 0},
		{string(bashPayload("cat " + terms)), "cleaner", 0},
		{`{"tool_name":"Read","tool_input":{"file_path":` + jsonString(terms) + `}}`, "coder", 2},
		{`{"tool_name":"Read","tool_input":{"file_path":"/etc/hostname"}}`, "qa", 0},
		{`{"tool_name":"Grep","tool_input":{"pattern":"x","path":` + jsonString(dir) + `}}`, "reviewer", 2},
	} {
		if code, stderr := runGuard(t, hook, []byte(c.payload), env, c.role); code != c.code {
			t.Errorf("%s as %s: exit %d %q, want %d", c.payload, c.role, code, stderr, c.code)
		}
	}
}

// withTestPath names a test file on a pytest form: T-0435 refuses bare pytest (full suite) with or without test_sandbox,
// and the Go guard does not carry that rule, so only the test_sandbox decision is under test here.
func withTestPath(c string) string {
	if strings.Contains(c, "pytest") || strings.Contains(c, "py.test") {
		return c + " tests/test_x.py"
	}
	return c
}

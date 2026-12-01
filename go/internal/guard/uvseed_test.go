package guard

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The blocked uv/uvx runner forms of tests/test_worker_guard_uv_runner.py, run with test_sandbox=1 seeded in a temp DB
// (exit 2) and without it (exit 0). Go finds the runner and reads the test_sandbox row from the guard export written
// next to the DB; the expected exits are those of the Python hook run directly (from this test only) on the same
// payload and DB. The Go guard itself never runs Python (T-2112).

// seedFactoryDB creates <home>/db/factory.db with the statements (sqlite is Python's; Go opens none).
func seedFactoryDB(t *testing.T, stmts ...string) string {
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

	return home
}

func hookPath(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs("../../../roles/hooks/worker-guard")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("the checkout marker is needed: %v", err)
	}
	return p
}

// exitThroughBinaryPath is what main does for a Bash payload: Check, exit 2 for any block or fail-closed refusal.
func exitThroughBinaryPath(t *testing.T, cmd, role string) int {
	t.Helper()
	return exitThroughBinaryPathCwd(t, cmd, "", role)
}

func exitThroughBinaryPathCwd(t *testing.T, cmd, cwd, role string) int {
	t.Helper()
	return exitOf(Check(cmd, cwd, role, false))
}

func TestUvRunnersSeededTestSandbox(t *testing.T) {
	exportTerms(t) // spawn exports it: only the test_sandbox row is left to read
	SetHookPath(hookPath(t))
	t.Cleanup(func() { SetHookPath("") })
	on := seedFactoryDB(t, "CREATE TABLE config (key TEXT PRIMARY KEY, value TEXT)", "INSERT INTO config VALUES ('test_sandbox', '1')")
	off := seedFactoryDB(t, "CREATE TABLE config (key TEXT PRIMARY KEY, value TEXT)")
	writeExport(t, on, exportDoc{Config: map[string]string{"test_sandbox": "1"}}) // the tick's export of the seeded rows
	writeExport(t, off, exportDoc{})                                              // no test_sandbox row
	const url = "https://pypi.example.org/simple"
	blocked := []string{
		"uvx pytest", "uvx --from x pytest", "uvx pytest==8.0", "uv tool run pytest", "uv --quiet tool run py.test",
		"uvx --from x unittest", "uvx 'pytest >=8'", "uvx 'pytest 8'", "uvx --index-url " + url + " pytest",
		"uv -q tool run pytest", "uv tool -q run pytest", "uv tool uvx pytest", "uvx 'pytest[testing]'",
		"uvx pytest" + "@" + "8.0", "uvx 'pytest ; python_version>\"3\"'", "uvx path/to/py.test",
	}
	allowed := []string{"uvx ruff", "uv tool run black", "uvx pytest-cov", "uvx 'ruff >=0.5'", "uvx pytestx"}
	for _, role := range []string{"coder", "qa"} {
		for _, c := range blocked {
			c = withTestPath(c)
			t.Setenv("FACTORY_HOME", on)
			if got := exitThroughBinaryPath(t, c, role); got != 2 {
				t.Errorf("%s %q with test_sandbox=1: exit %d, want 2", role, c, got)
			}
			t.Setenv("FACTORY_HOME", off)
			if got := exitThroughBinaryPath(t, c, role); got != 0 {
				t.Errorf("%s %q without test_sandbox: exit %d, want 0", role, c, got)
			}
		}
		for _, c := range allowed {
			t.Setenv("FACTORY_HOME", on)
			if got := exitThroughBinaryPath(t, c, role); got != 0 {
				t.Errorf("%s %q with test_sandbox=1: exit %d, want 0", role, c, got)
			}
		}
	}
}

// With a DB file and no guard export a payload that needs a DB decision exits 2 whatever --py-hook names: nothing
// falls back to the Python hook (acceptance 4 of the old delegation, T-2112).
func TestUvDBDecisionFailsClosedWithoutTheExport(t *testing.T) {
	clearTermsEnv(t)
	on := seedFactoryDB(t, "CREATE TABLE config (key TEXT PRIMARY KEY, value TEXT)", "INSERT INTO config VALUES ('test_sandbox', '1')")
	t.Setenv("FACTORY_HOME", on)
	for _, hook := range []string{"", filepath.Join(t.TempDir(), "missing.py"), hookPath(t)} {
		resetHookState()
		var stderr bytes.Buffer
		argv := []string{"--role", "coder"}
		if hook != "" {
			argv = append([]string{"--py-hook", hook}, argv...)
		}
		if code := HookMain(argv, strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"uvx ruff"}}`), &bytes.Buffer{}, &stderr); code != 2 || !strings.Contains(stderr.String(), "failing closed") {
			t.Errorf("hook %q: exit %d stderr %q, want 2 failing closed", hook, code, stderr.String())
		}
	}
	resetHookState()
}

// withTestPath names a test file on a pytest form: T-0435 refuses bare pytest (full suite) with or without test_sandbox,
// and the Go guard does not carry that rule, so only the test_sandbox decision is under test here.
func withTestPath(c string) string {
	if strings.Contains(c, "pytest") || strings.Contains(c, "py.test") {
		return c + " tests/test_x.py"
	}
	return c
}

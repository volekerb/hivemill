package install

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestHerdrAppShippedModFiles checks the dashboard files --herdr-app copies from plugins/hivemill/herdr-app: the mod is
// not placed in a layout slot by itself, the example config has exactly the documented keys, and data.js has a
// default for every one of them (ported from tests/test_herdr_app_dashboard.py).
func TestHerdrAppShippedModFiles(t *testing.T) {
	root := filepath.Join("..", "..", "..", "plugins", "hivemill", "herdr-app")
	mod := filepath.Join(root, "mods", "hivemill")
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	var manifest struct {
		Place string `json:"place"`
	}
	if err := json.Unmarshal(read(filepath.Join(mod, "mod.json")), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Place != "none" {
		t.Errorf("mod.json place = %q, want none", manifest.Place)
	}

	var example map[string]json.RawMessage
	if err := json.Unmarshal(read(filepath.Join(root, "dashboard.example.json")), &example); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(example))
	for k := range example {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	want := []string{"alerts", "context_pattern", "demo", "factories", "machine_labels", "machines", "projects", "usage_file"}
	if strings.Join(keys, ",") != strings.Join(want, ",") {
		t.Errorf("dashboard.example.json keys = %v, want %v", keys, want)
	}

	src := string(read(filepath.Join(mod, "data.js")))
	for _, k := range keys {
		if !strings.Contains(src, k+":") {
			t.Errorf("data.js DEFAULTS must know every example key: %s", k)
		}
	}
}

// TestHerdrAppNodeSuite runs the mod's own node tests (plugins/hivemill/herdr-app/tests) when node 22 or newer is
// installed. The TAP reporter is asked for by name, so the summary lines read the same on every node version.
func TestHerdrAppNodeSuite(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on PATH: the mod's tests need node 22 or newer")
	}
	raw, err := exec.Command(node, "--version").Output()
	ver := strings.TrimSpace(string(raw))
	if err != nil {
		t.Fatalf("node --version: %v", err)
	}
	major, err := strconv.Atoi(strings.SplitN(strings.TrimPrefix(ver, "v"), ".", 2)[0])
	if err != nil {
		t.Fatalf("node --version printed %q: %v", ver, err)
	}
	if major < 22 {
		t.Skipf("node %s is older than 22: the mod's tests need node 22 or newer", ver)
	}
	files, err := filepath.Glob(filepath.Join("..", "..", "..", "plugins", "hivemill", "herdr-app", "tests", "*.test.mjs"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no node test files found: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, append([]string{"--test", "--test-reporter=tap"}, files...)...)
	cmd.Env = append(os.Environ(), "NO_COLOR=1", "FORCE_COLOR=0")
	cmd.WaitDelay = 10 * time.Second // a test child that keeps the output pipe open cannot outlive the timeout
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	// The exit code, and the reporter's own summary lines on stdout: no failed and no cancelled tests.
	summary := string(out)
	if err != nil || !strings.Contains(summary, "\n# fail 0\n") || !strings.Contains(summary, "\n# cancelled 0\n") {
		tail := summary + stderr.String()
		if len(tail) > 3000 {
			tail = tail[len(tail)-3000:]
		}
		t.Fatalf("node --test: %v\n%s", err, tail)
	}
}

// Package pluginintegration keeps external-runtime integration tests separate
// from focused guard checks. Full go test ./... still runs these tests.
package pluginintegration

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const iosReleasePath = "plugins/hivemill/scripts/ios-release"

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate repository fixtures")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

func pluginTestTool(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("%s is required in CI: %v", name, err)
		}
		t.Skipf("%s unavailable", name)
	}
	return p
}
func runPluginTestCommand(t *testing.T, limit time.Duration, exe string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = repoRoot(t)
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		if len(out) > 3000 {
			out = out[len(out)-3000:]
		}
		t.Fatalf("plugin test command failed: %v\n%s", err, out)
	}
	return string(out)
}
func TestHivemillPluginIOSNode(t *testing.T) {
	node := pluginTestTool(t, "node")
	version := strings.TrimSpace(runPluginTestCommand(t, 30*time.Second, node, "-p", "process.versions.node.split('.')[0]"))
	major, err := strconv.Atoi(version)
	if err != nil || major < 20 {
		if os.Getenv("CI") != "" {
			t.Fatalf("Node >=20 required, found %q", version)
		}
		t.Skip("Node >=20 required")
	}
	files, err := filepath.Glob(filepath.Join(repoRoot(t), iosReleasePath, "test/*.test.mjs"))
	if err != nil || len(files) == 0 {
		t.Fatal("missing Node tests", err)
	}
	out := runPluginTestCommand(t, 5*time.Minute, node, append([]string{"--test", "--test-reporter=tap"}, files...)...)
	if !strings.Contains(out, "# fail 0") {
		t.Fatal("Node output lacks zero-failure summary")
	}
}
